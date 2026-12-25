use axum::{
    extract::{
        ws::{Message, WebSocket, WebSocketUpgrade},
        Query, State,
    },
    http::StatusCode,
    response::{IntoResponse, Response},
    routing::get,
    Router,
};
use futures_util::{SinkExt, StreamExt};
use serde::Deserialize;
use serde_json::json;
use std::{
    collections::HashMap,
    sync::{
        atomic::{AtomicU64, Ordering},
        Arc, Mutex,
    },
};
use tokio::sync::mpsc;
use tower_http::services::ServeDir;

// --------------------------------------------------
// Shared application state
// --------------------------------------------------

struct Hub {
    rooms: Mutex<HashMap<String, HashMap<u64, mpsc::UnboundedSender<String>>>>,
    next_client_id: AtomicU64,
}

impl Hub {
    fn new() -> Self {
        Self {
            rooms: Mutex::new(HashMap::new()),
            next_client_id: AtomicU64::new(1),
        }
    }

    fn next_id(&self) -> u64 {
        self.next_client_id.fetch_add(1, Ordering::Relaxed)
    }

    // Register a client in a room.
    fn add(
        &self,
        room: &str,
        id: u64,
        tx: mpsc::UnboundedSender<String>,
    ) -> usize {
        let mut rooms = self.rooms.lock().unwrap();

        let clients = rooms
            .entry(room.to_string())
            .or_default();

        clients.insert(id, tx);

        clients.len()
    }

    // Remove a client from a room.
    fn remove(&self, room: &str, id: u64) {
        let mut rooms = self.rooms.lock().unwrap();

        if let Some(clients) = rooms.get_mut(room) {
            clients.remove(&id);

            if clients.is_empty() {
                rooms.remove(room);
            }
        }
    }

    // Forward a message to every other client in the room.
    fn broadcast(
        &self,
        room: &str,
        sender_id: u64,
        message: String,
    ) {
        let recipients = {
            let rooms = self.rooms.lock().unwrap();

            rooms
                .get(room)
                .map(|clients| {
                    clients
                        .iter()
                        .filter(|(id, _)| **id != sender_id)
                        .map(|(_, tx)| tx.clone())
                        .collect::<Vec<_>>()
                })
                .unwrap_or_default()
        };

        // No mutex is held while sending messages.
        for tx in recipients {
            let _ = tx.send(message.clone());
        }
    }

    // Send a server-generated event to one client.
    fn send_event(
        &self,
        tx: &mpsc::UnboundedSender<String>,
        event: &str,
    ) {
        let message = json!({
            "type": event
        }).to_string();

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
        return (
            StatusCode::BAD_REQUEST,
            "Invalid room",
        ).into_response();
    }

    ws.on_upgrade(move |socket| {
        handle_socket(socket, hub, room)
    })
}

// --------------------------------------------------
// Individual client connection
// --------------------------------------------------

async fn handle_socket(
    socket: WebSocket,
    hub: Arc<Hub>,
    room: String,
) {
    let id = hub.next_id();

    // Each client gets an outgoing message queue.
    let (tx, mut rx) = mpsc::unbounded_channel::<String>();

    // Register the client.
    let count = hub.add(&room, id, tx.clone());

    println!(
        "Client {} joined room '{}' ({} peers)",
        id, room, count
    );

    // Notify this client.
    hub.send_event(&tx, "joined");

    // Notify existing clients.
    if count > 1 {
        hub.broadcast(
            &room,
            id,
            json!({"type": "peer-joined"}).to_string(),
        );

        hub.send_event(&tx, "peer-present");
    }

    // Split WebSocket into independent reader/writer halves.
    let (mut sender, mut receiver) = socket.split();

    // Process incoming and outgoing messages concurrently.
    loop {
        tokio::select! {

            // Messages arriving from the browser.
            incoming = receiver.next() => {
                match incoming {

                    Some(Ok(Message::Text(text))) => {
                        let data = text.to_string();

                        match serde_json::from_str::<serde_json::Value>(&data) {
                            Ok(value) => {
                                match value["type"].as_str() {
                                    Some("offer")
                                    | Some("answer")
                                    | Some("candidate") => {
                                        hub.broadcast(
                                            &room,
                                            id,
                                            data,
                                        );
                                    }

                                    other => {
                                        println!(
                                            "Client {} sent unsupported message: {:?}",
                                            id, other
                                        );
                                    }
                                }
                            }

                            Err(error) => {
                                println!(
                                    "Invalid JSON from client {}: {}",
                                    id, error
                                );
                            }
                        }
                    }

                    Some(Ok(Message::Close(_))) | None => {
                        break;
                    }

                    Some(Ok(_)) => {
                        // Ignore binary, ping and pong messages.
                    }

                    Some(Err(error)) => {
                        println!(
                            "WebSocket error for client {}: {}",
                            id, error
                        );
                        break;
                    }
                }
            }

            // Messages queued for this browser.
            outgoing = rx.recv() => {
                match outgoing {
                    Some(data) => {
                        if sender.send(Message::Text(data.into())).await.is_err() {
                            break;
                        }
                    }

                    None => break,
                }
            }
        }
    }

    // Clean up when the connection ends.
    hub.remove(&room, id);

    hub.broadcast(
        &room,
        id,
        json!({"type": "peer-left"}).to_string(),
    );

    println!(
        "Client {} left room '{}'",
        id, room
    );
}

// --------------------------------------------------
// Application entry point
// --------------------------------------------------

#[tokio::main]
async fn main() {
    let hub = Arc::new(Hub::new());

    let app = Router::new()
        .route("/ws", get(websocket_handler))
        .fallback_service(ServeDir::new("static"))
        .with_state(hub);

    let listener = tokio::net::TcpListener::bind(
        "0.0.0.0:8080"
    )
    .await
    .unwrap();

    println!("Rust signaling server listening on :8080");

    axum::serve(listener, app)
        .await
        .unwrap();
}

