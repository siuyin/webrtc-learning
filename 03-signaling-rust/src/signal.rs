use super::hub::{ClientId, Hub};
use axum::extract::ws::Message;

/// Classification of a parsed JSON text frame.
#[derive(Debug, PartialEq, Eq)]
pub enum Signal {
    /// A signal worth relaying to other peers (`offer`, `answer`, `candidate`).
    Relay,
    /// A message we log but do not relay. Holds the type string when present.
    Unsupported(Option<String>),
}

/// Classify a JSON text frame: `Relay` for `offer`/`answer`/`candidate`,
/// `Unsupported` for anything else.
pub fn classify(json: &str) -> Result<Signal, serde_json::Error> {
    let value: serde_json::Value = serde_json::from_str(json)?;

    match value["type"].as_str() {
        Some("offer") | Some("answer") | Some("candidate") => Ok(Signal::Relay),
        Some(other) => Ok(Signal::Unsupported(Some(other.to_string()))),
        None => Ok(Signal::Unsupported(None)),
    }
}

/// What to do after handling an incoming WebSocket frame.
#[derive(Debug, PartialEq, Eq)]
pub enum Flow {
    Continue,
    Stop,
}

/// Handle one incoming frame from the browser.
///
/// Returns `Flow::Stop` when the connection should end (close frame, stream
/// end, or transport error), otherwise `Flow::Continue`.
pub fn handle_frame(
    incoming: Option<Result<Message, axum::Error>>,
    hub: &Hub,
    room: &str,
    id: ClientId,
) -> Flow {
    match incoming {
        Some(Ok(Message::Text(text))) => {
            let data = text.to_string();

            match classify(&data) {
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

#[cfg(test)]
mod tests {
    use super::super::hub::Hub;
    use super::*;
    use axum::extract::ws::Message;

    #[test]
    fn classify_relays_offer_answer_and_candidate() {
        assert_eq!(
            classify(r#"{"type":"offer","data":{}}"#).unwrap(),
            Signal::Relay
        );
        assert_eq!(
            classify(r#"{"type":"answer","data":{}}"#).unwrap(),
            Signal::Relay
        );
        assert_eq!(
            classify(r#"{"type":"candidate","data":{}}"#).unwrap(),
            Signal::Relay
        );
    }

    #[test]
    fn classify_reports_unsupported_type() {
        assert_eq!(
            classify(r#"{"type":"hello"}"#).unwrap(),
            Signal::Unsupported(Some("hello".to_string()))
        );
    }

    #[test]
    fn classify_reports_missing_or_non_string_type() {
        assert_eq!(classify(r#"{}"#).unwrap(), Signal::Unsupported(None));
        assert_eq!(
            classify(r#"{"type":123}"#).unwrap(),
            Signal::Unsupported(None)
        );
    }

    #[test]
    fn classify_rejects_invalid_json() {
        assert!(classify("not json").is_err());
    }

    #[test]
    fn handle_frame_relays_offer_to_peers() {
        let hub = Hub::new();
        let id_a = hub.next_id();
        let id_b = hub.next_id();
        let (tx_a, mut rx_a) = tokio::sync::mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = tokio::sync::mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        let flow = handle_frame(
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
    fn handle_frame_relays_answer_and_candidate_to_peers() {
        let hub = Hub::new();
        let id_a = hub.next_id();
        let id_b = hub.next_id();
        let (tx_a, mut rx_a) = tokio::sync::mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = tokio::sync::mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_frame(
                Some(Ok(Message::Text(r#"{"type":"answer"}"#.to_string().into()))),
                &hub,
                "room",
                id_a,
            ),
            Flow::Continue
        );
        assert_eq!(
            handle_frame(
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
    fn handle_frame_ignores_unsupported_text() {
        let hub = Hub::new();
        let id_a = hub.next_id();
        let id_b = hub.next_id();
        let (tx_a, _rx_a) = tokio::sync::mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = tokio::sync::mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_frame(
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
    fn handle_frame_ignores_invalid_json() {
        let hub = Hub::new();
        let id_a = hub.next_id();
        let id_b = hub.next_id();
        let (tx_a, _rx_a) = tokio::sync::mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = tokio::sync::mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_frame(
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
    fn handle_frame_stops_on_close_frame() {
        let hub = Hub::new();
        let id_a = hub.next_id();
        let (tx_a, _rx_a) = tokio::sync::mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);

        assert_eq!(
            handle_frame(Some(Ok(Message::Close(None))), &hub, "room", id_a,),
            Flow::Stop
        );
    }

    #[test]
    fn handle_frame_stops_on_stream_end() {
        let hub = Hub::new();
        let id_a = hub.next_id();
        let (tx_a, _rx_a) = tokio::sync::mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);

        assert_eq!(handle_frame(None, &hub, "room", id_a), Flow::Stop);
    }

    #[test]
    fn handle_frame_ignores_binary_frame() {
        let hub = Hub::new();
        let id_a = hub.next_id();
        let id_b = hub.next_id();
        let (tx_a, _rx_a) = tokio::sync::mpsc::unbounded_channel::<String>();
        let (tx_b, mut rx_b) = tokio::sync::mpsc::unbounded_channel::<String>();
        hub.add("room", id_a, tx_a);
        hub.add("room", id_b, tx_b);

        assert_eq!(
            handle_frame(
                Some(Ok(Message::Binary(vec![1, 2, 3].into()))),
                &hub,
                "room",
                id_a,
            ),
            Flow::Continue
        );
        assert!(rx_b.try_recv().is_err());
    }
}
