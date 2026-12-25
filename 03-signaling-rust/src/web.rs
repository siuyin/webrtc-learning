use std::sync::Arc;

use axum::{
    Router,
    extract::{
        Query, State,
        ws::{WebSocket, WebSocketUpgrade},
    },
    http::StatusCode,
    response::{IntoResponse, Response},
    routing::get,
};
use futures_util::{SinkExt, StreamExt};

use super::hub::Hub;
use super::signal::{Flow, handle_frame};

#[derive(serde::Deserialize)]
pub struct ConnectParams {
    pub room: String,
}

/// Validate the room query parameter before upgrading the WebSocket.
///
/// Returns an HTTP 400 when the room is empty or longer than 64 bytes.
pub fn validate_room(room: &str) -> Result<(), Response> {
    if room.is_empty() || room.len() > 64 {
        return Err((StatusCode::BAD_REQUEST, "Invalid room").into_response());
    }
    Ok(())
}

pub async fn websocket_handler(
    ws: WebSocketUpgrade,
    Query(params): Query<ConnectParams>,
    State(hub): State<Arc<Hub>>,
) -> Response {
    let room = params.room;

    if let Err(response) = validate_room(&room) {
        return response;
    }

    ws.on_upgrade(move |socket| handle_socket(socket, hub, room))
}

/// Individual client connection.
///
/// Registers the client, sends lifecycle events, then runs the read/write
/// select loop until the connection ends, after which it cleans up.
pub async fn handle_socket(socket: WebSocket, hub: Arc<Hub>, room: String) {
    let id = hub.next_id();

    // Queue of messages waiting to be sent to this client's browser.
    let (to_client_tx, mut to_client_rx): (super::hub::Sender, _) =
        tokio::sync::mpsc::unbounded_channel::<String>();

    // Register the client.
    let count = hub.add(&room, id, to_client_tx.clone());

    println!("Client {} joined room '{}' ({} peers)", id, room, count);

    // Notify this client.
    hub.send_event(&to_client_tx, "joined");

    // Notify existing clients.
    if count > 1 {
        hub.broadcast(
            &room,
            id,
            serde_json::json!({"type": "peer-joined"}).to_string(),
        );

        hub.send_event(&to_client_tx, "peer-present");
    }

    // Split WebSocket into independent reader/writer halves.
    let (mut ws_sender, mut ws_receiver) = socket.split();

    // Wait for the next event from either the browser or the outgoing queue.
    loop {
        tokio::select! {

            // Browser -> server: a frame arrived from the browser.
            frame = ws_receiver.next() => {
                if handle_frame(frame, &hub, &room, id) == Flow::Stop {
                    break;
                }
            }

            // Server -> browser: a queued message is ready to send.
            queued = to_client_rx.recv() => {
                let Some(message) = queued else {
                    break;
                };
                if ws_sender.send(axum::extract::ws::Message::Text(message.into())).await.is_err() {
                    break;
                }
            }
        }
    }

    // Clean up when the connection ends.
    hub.remove(&room, id);

    hub.broadcast(
        &room,
        id,
        serde_json::json!({"type": "peer-left"}).to_string(),
    );

    println!("Client {} left room '{}'", id, room);
}

/// Build the application router with the given hub as shared state.
pub fn app(hub: Arc<Hub>) -> Router {
    Router::new()
        .route("/ws", get(websocket_handler))
        .fallback_service(get(super::assets::static_handler))
        .with_state(hub)
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::Body;
    use http_body_util::BodyExt as _;
    use tower::ServiceExt as _;

    async fn body_to_string(resp: Response) -> String {
        let collected = resp
            .into_body()
            .collect()
            .await
            .expect("reading response body should not fail");
        String::from_utf8_lossy(&collected.to_bytes()).to_string()
    }

    #[test]
    fn validate_room_rejects_empty_and_too_long() {
        assert!(validate_room("").is_err());
        let long = "a".repeat(65);
        assert!(validate_room(&long).is_err());
    }

    #[test]
    fn validate_room_accepts_valid_room() {
        assert!(validate_room("demo").is_ok());
        assert!(validate_room(&"a".repeat(64)).is_ok());
    }

    #[tokio::test]
    async fn ws_missing_room_returns_400() {
        let hub = Arc::new(Hub::new());
        let app = app(hub);
        let req = http::Request::builder()
            .uri("/ws")
            .body(Body::empty())
            .unwrap();
        let resp = app.oneshot(req).await.unwrap();
        assert_eq!(resp.status(), StatusCode::BAD_REQUEST);
    }

    #[tokio::test]
    async fn ws_empty_room_returns_400() {
        let hub = Arc::new(Hub::new());
        let app = app(hub);
        let req = http::Request::builder()
            .uri("/ws?room=")
            .body(Body::empty())
            .unwrap();
        let resp = app.oneshot(req).await.unwrap();
        assert_eq!(resp.status(), StatusCode::BAD_REQUEST);
    }

    #[tokio::test]
    async fn ws_too_long_room_returns_400() {
        let hub = Arc::new(Hub::new());
        let app = app(hub);
        let long = "a".repeat(65);
        let req = http::Request::builder()
            .uri(format!("/ws?room={long}"))
            .body(Body::empty())
            .unwrap();
        let resp = app.oneshot(req).await.unwrap();
        assert_eq!(resp.status(), StatusCode::BAD_REQUEST);
    }

    #[tokio::test]
    async fn root_serves_index_html() {
        let hub = Arc::new(Hub::new());
        let app = app(hub);
        let req = http::Request::builder()
            .uri("/")
            .body(Body::empty())
            .unwrap();
        let resp = app.oneshot(req).await.unwrap();
        assert_eq!(resp.status(), StatusCode::OK);
        let body = body_to_string(resp).await;
        assert!(body.contains("<!DOCTYPE html>"));
    }

    #[tokio::test]
    async fn missing_asset_returns_404() {
        let hub = Arc::new(Hub::new());
        let app = app(hub);
        let req = http::Request::builder()
            .uri("/does-not-exist.txt")
            .body(Body::empty())
            .unwrap();
        let resp = app.oneshot(req).await.unwrap();
        assert_eq!(resp.status(), StatusCode::NOT_FOUND);
    }
}
