use serde_json::json;
use std::{
    collections::HashMap,
    sync::{
        Mutex,
        atomic::{AtomicU64, Ordering},
    },
};
use tokio::sync::mpsc;

pub type ClientId = u64;
pub type Sender = mpsc::UnboundedSender<String>;
pub type RoomClients = HashMap<ClientId, Sender>;
pub type Rooms = HashMap<String, RoomClients>;

pub struct Hub {
    rooms: Mutex<Rooms>,
    next_client_id: AtomicU64,
}

impl Hub {
    pub fn new() -> Self {
        Self {
            rooms: Mutex::new(HashMap::new()),
            next_client_id: AtomicU64::new(1),
        }
    }

    pub fn next_id(&self) -> ClientId {
        self.next_client_id.fetch_add(1, Ordering::Relaxed)
    }

    /// Register a client in a room. Returns the number of peers now in the room.
    pub fn add(&self, room: &str, id: ClientId, tx: Sender) -> usize {
        let mut rooms = self.rooms.lock().unwrap();

        let clients = rooms.entry(room.to_string()).or_default();

        clients.insert(id, tx);

        clients.len()
    }

    /// Remove a client from a room. Drops the room entry when empty.
    pub fn remove(&self, room: &str, id: ClientId) {
        let mut rooms = self.rooms.lock().unwrap();

        if let Some(clients) = rooms.get_mut(room) {
            clients.remove(&id);

            if clients.is_empty() {
                rooms.remove(room);
            }
        }
    }

    /// Snapshot the senders of every client in the room except `sender_id`.
    pub fn recipients(&self, room: &str, sender_id: ClientId) -> Vec<Sender> {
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

    /// Forward a message to every other client in the room.
    ///
    /// Senders are captured while locked; the lock is released when
    /// `recipients` returns, so no mutex is held while sending messages.
    pub fn broadcast(&self, room: &str, sender_id: ClientId, message: String) {
        let recipients = self.recipients(room, sender_id);

        for tx in recipients {
            let _ = tx.send(message.clone());
        }
    }

    /// Send a server-generated event to one client.
    pub fn send_event(&self, tx: &Sender, event: &str) {
        let message = json!({
            "type": event
        })
        .to_string();

        let _ = tx.send(message);
    }
}

impl Default for Hub {
    fn default() -> Self {
        Self::new()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::sync::mpsc;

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
    fn remove_unknown_room_is_noop() {
        let hub = Hub::new();
        hub.remove("no-such-room", 1);

        let rooms = hub.rooms.lock().unwrap();
        assert!(rooms.is_empty());
    }

    #[test]
    fn send_event_sends_type_only_json() {
        let hub = Hub::new();
        let (tx, mut rx) = mpsc::unbounded_channel::<String>();
        hub.send_event(&tx, "joined");
        let msg = rx.try_recv().unwrap();
        assert_eq!(msg, r#"{"type":"joined"}"#);
    }
}
