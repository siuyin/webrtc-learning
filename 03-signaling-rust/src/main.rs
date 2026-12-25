use axum::{
    Router,
    body::Body,
    extract::{
        Query, State,
        ws::{Message, WebSocket, WebSocketUpgrade},
    },
    http::{StatusCode, Uri, header},
    response::{IntoResponse, Response},
    routing::get,
};
use futures_util::{SinkExt, StreamExt};
use include_dir::{Dir, include_dir};
use serde::Deserialize;
use serde_json::json;
use std::{
    collections::HashMap,
    sync::{
        Arc, Mutex,
        atomic::{AtomicU64, Ordering},
    },
};
use tokio::sync::mpsc;

// --------------------------------------------------
// Shared application state
// --------------------------------------------------

type ClientId = u64;
type ClientSender = mpsc::UnboundedSender<String>;
type RoomClients = HashMap<ClientId, ClientSender>;
type Rooms = HashMap<String, RoomClients>;

struct Hub {
    rooms: Mutex<Rooms>,
    next_client_id: AtomicU64,
}

impl Hub {
    fn new() -> Self {
        Self {
            rooms: Mutex::new(HashMap::new()),
            next_client_id: AtomicU64::new(1),
        }
    }

    fn next_id(&self) -> ClientId {
        self.next_client_id.fetch_add(1, Ordering::Relaxed)
    }

    // Register a client in a room.
    fn add(&self, room: &str, id: ClientId, tx: ClientSender) -> usize {
        let mut rooms = self.rooms.lock().unwrap();

        let clients = rooms.entry(room.to_string()).or_default();

        clients.insert(id, tx);

        clients.len()
    }

    // Remove a client from a room.
    fn remove(&self, room: &str, id: ClientId) {
        let mut rooms = self.rooms.lock().unwrap();

        if let Some(clients) = rooms.get_mut(room) {
            clients.remove(&id);

            if clients.is_empty() {
                rooms.remove(room);
            }
        }
    }

    // Snapshot the senders of every client in the room except `sender_id`.
    fn recipients(&self, room: &str, sender_id: ClientId) -> Vec<ClientSender> {
        let rooms = self.rooms.lock().unwrap();

        let mut recipients = Vec::new();
        if let Some(clients) = rooms.get(room) {
            for (id, tx) in clients {
                if *id != sender_id {
                    recipients.push(tx.clone());
                }
            }
        }
        recipients
    }

    // Forward a message to every other client in the room.
    fn broadcast(&self, room: &str, sender_id: ClientId, message: String) {
        // Senders are captured while locked; the lock is released when
        // `recipients` returns.
        let recipients = self.recipients(room, sender_id);

        // No mutex is held while sending messages.
        for tx in recipients {
            let _ = tx.send(message.clone());
        }
    }

    // Send a server-generated event to one client.
    fn send_event(&self, tx: &ClientSender, event: &str) {
        let message = json!({
            "type": event
        })
        .to_string();

        let _ = tx.send(message);
    }
}

// --------------------------------------------------
// WebSocket handler
// --------------------------------------------------

#[derive(Deserialize)]
struct ConnectParams {
    room: String,
}

async fn websocket_handler(
    ws: WebSocketUpgrade,
    Query(params): Query<ConnectParams>,
    State(hub): State<Arc<Hub>>,
) -> Response {
    let room = params.room;

    if room.is_empty() || room.len() > 64 {
        return (StatusCode::BAD_REQUEST, "Invalid room").into_response();
    }

    ws.on_upgrade(move |socket| handle_socket(socket, hub, room))
}

// --------------------------------------------------
// Individual client connection
// --------------------------------------------------

/// Classification of a parsed JSON text frame.
#[derive(Debug, PartialEq, Eq)]
enum Signal {
    /// A signal worth relaying to other peers (`offer`, `answer`, `candidate`).
    Relay,
    /// A message we log but do not relay. Holds the type string when present.
    Unsupported(Option<String>),
}

/// Classify a JSON text frame: `Relay` for `offer`/`answer`/`candidate`,
/// `Unsupported` for anything else.
fn classify_signal(json: &str) -> Result<Signal, serde_json::Error> {
    let value: serde_json::Value = serde_json::from_str(json)?;

    match value["type"].as_str() {
        Some("offer") | Some("answer") | Some("candidate") => Ok(Signal::Relay),
        Some(other) => Ok(Signal::Unsupported(Some(other.to_string()))),
        None => Ok(Signal::Unsupported(None)),
    }
}

/// What to do after handling an incoming WebSocket frame.
#[derive(Debug, PartialEq, Eq)]
enum Flow {
    Continue,
    Stop,
}

/// Handle one incoming frame from the browser.
///
/// Returns `Flow::Stop` when the connection should end (close frame, stream
/// end, or transport error), otherwise `Flow::Continue`.
fn handle_incoming(
    incoming: Option<Result<Message, axum::Error>>,
    hub: &Hub,
    room: &str,
    id: ClientId,
) -> Flow {
    match incoming {
        Some(Ok(Message::Text(text))) => {
            let data = text.to_string();

            match classify_signal(&data) {
                Ok(Signal::Relay) => hub.broadcast(room, id, data),
                Ok(Signal::Unsupported(other)) => {
                    println!("Client {} sent unsupported message: {:?}", id, other);
                }
                Err(error) => {
                    println!("Invalid JSON from client {}: {}", id, error);
                }
            }

            Flow::Continue
        }
        Some(Ok(Message::Close(_))) | None => Flow::Stop,
        Some(Ok(_)) => Flow::Continue, // Ignore binary, ping and pong messages.
        Some(Err(error)) => {
            println!("WebSocket error for client {}: {}", id, error);
            Flow::Stop
        }
    }
}

async fn handle_socket(socket: WebSocket, hub: Arc<Hub>, room: String) {
    let id = hub.next_id();

    // Queue of messages waiting to be sent to this client's browser.
    let (to_client_tx, mut to_client_rx): (ClientSender, _) = mpsc::unbounded_channel::<String>();

    // Register the client.
    let count = hub.add(&room, id, to_client_tx.clone());

    println!("Client {} joined room '{}' ({} peers)", id, room, count);

    // Notify this client.
    hub.send_event(&to_client_tx, "joined");

    // Notify existing clients.
    if count > 1 {
        hub.broadcast(&room, id, json!({"type": "peer-joined"}).to_string());

        hub.send_event(&to_client_tx, "peer-present");
    }

    // Split WebSocket into independent reader/writer halves.
    let (mut ws_sender, mut ws_receiver) = socket.split();

    // Wait for the next event from either the browser or the outgoing queue.
    loop {
        tokio::select! {

            // Browser -> server: a frame arrived from the browser.
            frame = ws_receiver.next() => {
                if handle_incoming(frame, &hub, &room, id) == Flow::Stop {
                    break;
                }
            }

            // Server -> browser: a queued message is ready to send.
            queued = to_client_rx.recv() => {
                let Some(message) = queued else {
                    break;
                };
                if ws_sender.send(Message::Text(message.into())).await.is_err() {
                    break;
                }
            }
        }
    }

    // Clean up when the connection ends.
    hub.remove(&room, id);

    hub.broadcast(&room, id, json!({"type": "peer-left"}).to_string());

    println!("Client {} left room '{}'", id, room);
}

// --------------------------------------------------
// Embedded static assets
// --------------------------------------------------

// The `static/` directory is compiled into the binary so the server runs
// from any working directory (like `//go:embed static` in chapter 02).
static STATIC_DIR: Dir = include_dir!("static");

fn content_type(path: &str) -> &'static str {
    if path.ends_with(".html") {
        "text/html; charset=utf-8"
    } else if path.ends_with(".js") {
        "application/javascript"
    } else if path.ends_with(".css") {
        "text/css; charset=utf-8"
    } else {
        "application/octet-stream"
    }
}

async fn static_handler(uri: Uri) -> Response {
    let path = uri.path();
    let path = path.strip_prefix('/').unwrap_or(path);

    // Resolve the actual file to serve: directory-style requests fall back
    // to `index.html` (mirrors `ServeDir` default behavior).
    let resolved_path = if path.is_empty() || path.ends_with('/') {
        format!("{path}index.html")
    } else {
        path.to_string()
    };

    let file = STATIC_DIR.get_file(&resolved_path);

    match file {
        Some(file) => Response::builder()
            .header(header::CONTENT_TYPE, content_type(&resolved_path))
            .body(Body::from(file.contents().to_vec()))
            .unwrap(),
        None => (StatusCode::NOT_FOUND, "not found").into_response(),
    }
}

// --------------------------------------------------
// Application entry point
// --------------------------------------------------

#[tokio::main]
async fn main() {
    let hub = Arc::new(Hub::new());

    let app = Router::new()
        .route("/ws", get(websocket_handler))
        .fallback_service(get(static_handler))
        .with_state(hub);

    let listener = tokio::net::TcpListener::bind("0.0.0.0:8080").await.unwrap();

    println!("Rust signaling server listening on :8080");

    axum::serve(listener, app).await.unwrap();
}

// --------------------------------------------------
// Tests
// --------------------------------------------------

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn embedded_static_contains_index_html() {
        let file = STATIC_DIR
            .get_file("index.html")
            .expect("index.html should be embedded");
        assert!(!file.contents().is_empty());
        let content = String::from_utf8_lossy(file.contents());
        assert!(content.contains("<!DOCTYPE html>"));
    }

    #[test]
    fn embedded_static_contains_app_js() {
        let file = STATIC_DIR
            .get_file("app.js")
            .expect("app.js should be embedded");
        assert!(!file.contents().is_empty());
    }

    #[test]
    fn content_type_matches_extension() {
        assert_eq!(content_type("index.html"), "text/html; charset=utf-8");
        assert_eq!(content_type("app.js"), "application/javascript");
        assert_eq!(content_type("style.css"), "text/css; charset=utf-8");
        assert_eq!(content_type("unknown.bin"), "application/octet-stream");
    }

    #[tokio::test]
    async fn static_handler_serves_index_html_for_root() {
        let uri: Uri = "/".parse().unwrap();
        let resp = static_handler(uri).await;
        assert_eq!(resp.status(), StatusCode::OK);
        assert_eq!(
            resp.headers()[header::CONTENT_TYPE],
            "text/html; charset=utf-8"
        );
        let body = body_to_string(resp).await;
        assert!(body.contains("<!DOCTYPE html>"));
    }

    #[tokio::test]
    async fn static_handler_serves_app_js() {
        let uri: Uri = "/app.js".parse().unwrap();
        let resp = static_handler(uri).await;
        assert_eq!(resp.status(), StatusCode::OK);
        assert_eq!(
            resp.headers()[header::CONTENT_TYPE],
            "application/javascript"
        );
        let body = body_to_string(resp).await;
        assert!(!body.is_empty());
    }

    #[tokio::test]
    async fn static_handler_returns_404_for_missing() {
        let uri: Uri = "/does-not-exist.txt".parse().unwrap();
        let resp = static_handler(uri).await;
        assert_eq!(resp.status(), StatusCode::NOT_FOUND);
    }

    #[test]
    fn next_id_starts_at_one_and_increments() {
        let hub = Hub::new();
        let id1: ClientId = hub.next_id();
        let id2: ClientId = hub.next_id();
        assert_eq!(id1, 1);
        assert_eq!(id2, 2);
    }

    #[test]
    fn add_returns_number_of_clients_in_room() {
        let hub = Hub::new();
        let (tx1, _rx1) = mpsc::unbounded_channel::<String>();
        let (tx2, _rx2) = mpsc::unbounded_channel::<String>();
        assert_eq!(hub.add("room", hub.next_id(), tx1), 1);
        assert_eq!(hub.add("room", hub.next_id(), tx2), 2);
    }

    #[test]
    fn broadcast_skips_sender_and_other_rooms() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let id_b: ClientId = hub.next_id();
        let id_c: ClientId = hub.next_id();
        let (tx_a, mut rx_a) = mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = mpsc::unbounded_channel::<String>();
        let (tx_c, mut rx_c) = mpsc::unbounded_channel::<String>();
        hub.add("room-a", id_a, tx_a);
        hub.add("room-a", id_b, tx_b);
        hub.add("room-b", id_c, tx_c);

        hub.broadcast("room-a", id_a, "hello".to_string());

        assert_eq!(rx_b.try_recv(), Ok("hello".to_string()));
        assert!(rx_a.try_recv().is_err());
        assert!(rx_c.try_recv().is_err());
    }

    #[test]
    fn broadcast_reaches_all_other_clients_in_room() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let id_b: ClientId = hub.next_id();
        let id_c: ClientId = hub.next_id();
        let (tx_a, mut rx_a) = mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = mpsc::unbounded_channel::<String>();
        let (tx_c, mut rx_c) = mpsc::unbounded_channel::<String>();
        hub.add("room-a", id_a, tx_a);
        hub.add("room-a", id_b, tx_b);
        hub.add("room-a", id_c, tx_c);

        hub.broadcast("room-a", id_a, "hello".to_string());

        assert_eq!(rx_b.try_recv(), Ok("hello".to_string()));
        assert_eq!(rx_c.try_recv(), Ok("hello".to_string()));
        assert!(rx_a.try_recv().is_err());
    }

    #[test]
    fn broadcast_to_room_with_no_clients_is_noop() {
        let hub = Hub::new();
        let (tx, mut rx) = mpsc::unbounded_channel::<String>();
        // Client is in a different room; "empty-room" has no members.
        hub.add("other-room", hub.next_id(), tx);

        hub.broadcast("empty-room", 1, "hello".to_string());

        assert!(rx.try_recv().is_err());
    }

    #[test]
    fn remove_last_client_deletes_empty_room() {
        let hub = Hub::new();
        let id: ClientId = hub.next_id();
        let (tx, _rx) = mpsc::unbounded_channel::<String>();
        hub.add("room", id, tx);
        hub.remove("room", id);

        let rooms = hub.rooms.lock().unwrap();
        assert!(!rooms.contains_key("room"));
    }

    #[test]
    fn send_event_sends_type_only_json() {
        let hub = Hub::new();
        let (tx, mut rx) = mpsc::unbounded_channel::<String>();
        hub.send_event(&tx, "joined");
        let msg = rx.try_recv().unwrap();
        assert_eq!(msg, r#"{"type":"joined"}"#);
    }

    #[test]
    fn classify_signal_relays_offer_answer_and_candidate() {
        assert_eq!(
            classify_signal(r#"{"type":"offer","data":{}}"#).unwrap(),
            Signal::Relay
        );
        assert_eq!(
            classify_signal(r#"{"type":"answer","data":{}}"#).unwrap(),
            Signal::Relay
        );
        assert_eq!(
            classify_signal(r#"{"type":"candidate","data":{}}"#).unwrap(),
            Signal::Relay
        );
    }

    #[test]
    fn classify_signal_reports_unsupported_type() {
        assert_eq!(
            classify_signal(r#"{"type":"hello"}"#).unwrap(),
            Signal::Unsupported(Some("hello".to_string()))
        );
    }

    #[test]
    fn classify_signal_reports_missing_or_non_string_type() {
        assert_eq!(classify_signal(r#"{}"#).unwrap(), Signal::Unsupported(None));
        assert_eq!(
            classify_signal(r#"{"type":123}"#).unwrap(),
            Signal::Unsupported(None)
        );
    }

    #[test]
    fn classify_signal_rejects_invalid_json() {
        assert!(classify_signal("not json").is_err());
    }

    #[test]
    fn handle_incoming_relays_offer_to_peers() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let id_b: ClientId = hub.next_id();
        let (tx_a, mut rx_a) = mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        let flow = handle_incoming(
            Some(Ok(Message::Text(r#"{"type":"offer"}"#.to_string().into()))),
            &hub,
            "room",
            id_a,
        );

        assert_eq!(flow, Flow::Continue);
        assert_eq!(rx_b.try_recv(), Ok(r#"{"type":"offer"}"#.to_string()));
        assert!(rx_a.try_recv().is_err());
    }

    #[test]
    fn handle_incoming_relays_answer_and_candidate_to_peers() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let id_b: ClientId = hub.next_id();
        let (tx_a, mut rx_a) = mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_incoming(
                Some(Ok(Message::Text(r#"{"type":"answer"}"#.to_string().into()))),
                &hub,
                "room",
                id_a,
            ),
            Flow::Continue
        );
        assert_eq!(
            handle_incoming(
                Some(Ok(Message::Text(
                    r#"{"type":"candidate"}"#.to_string().into()
                ))),
                &hub,
                "room",
                id_a,
            ),
            Flow::Continue
        );
        assert_eq!(rx_b.try_recv(), Ok(r#"{"type":"answer"}"#.to_string()));
        assert_eq!(rx_b.try_recv(), Ok(r#"{"type":"candidate"}"#.to_string()));
        assert!(rx_a.try_recv().is_err());
    }

    #[test]
    fn handle_incoming_ignores_unsupported_text() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let id_b: ClientId = hub.next_id();
        let (tx_a, _rx_a) = mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_incoming(
                Some(Ok(Message::Text(r#"{"type":"hello"}"#.to_string().into()))),
                &hub,
                "room",
                id_a,
            ),
            Flow::Continue
        );
        assert!(rx_b.try_recv().is_err());
    }

    #[test]
    fn handle_incoming_ignores_invalid_json() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let id_b: ClientId = hub.next_id();
        let (tx_a, _rx_a) = mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_incoming(
                Some(Ok(Message::Text("not json".to_string().into()))),
                &hub,
                "room",
                id_a,
            ),
            Flow::Continue
        );
        assert!(rx_b.try_recv().is_err());
    }

    #[test]
    fn handle_incoming_stops_on_close_frame() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let (tx_a, _rx_a) = mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);

        assert_eq!(
            handle_incoming(Some(Ok(Message::Close(None))), &hub, "room", id_a,),
            Flow::Stop
        );
    }

    #[test]
    fn handle_incoming_stops_on_stream_end() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let (tx_a, _rx_a) = mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);

        assert_eq!(handle_incoming(None, &hub, "room", id_a), Flow::Stop);
    }

    #[test]
    fn handle_incoming_ignores_binary_frame() {
        let hub = Hub::new();
        let id_a: ClientId = hub.next_id();
        let id_b: ClientId = hub.next_id();
        let (tx_a, _rx_a) = mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_incoming(
                Some(Ok(Message::Binary(vec![1, 2, 3].into()))),
                &hub,
                "room",
                id_a,
            ),
            Flow::Continue
        );
        assert!(rx_b.try_recv().is_err());
    }

    async fn body_to_string(resp: Response) -> String {
        use http_body_util::BodyExt as _;
        let collected = resp
            .into_body()
            .collect()
            .await
            .expect("reading response body should not fail");
        String::from_utf8_lossy(&collected.to_bytes()).to_string()
    }
}
