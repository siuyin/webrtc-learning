package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// maxRoomLength is the maximum number of characters allowed in a room name.
	maxRoomLength = 64
	// maxMessageSize is the maximum WebSocket message size in bytes.
	maxMessageSize = 1 << 20
	// writeTimeout is the per-recipient WebSocket write deadline.
	writeTimeout = 5 * time.Second
)

// MessageType is the kind of a signaling message (offer, answer, candidate,
// or a lifecycle event such as joined/peer-left).
type MessageType string

const (
	MsgTypeOffer     MessageType = "offer"
	MsgTypeAnswer    MessageType = "answer"
	MsgTypeCandidate MessageType = "candidate"

	EventJoined      MessageType = "joined"
	EventPeerJoined  MessageType = "peer-joined"
	EventPeerPresent MessageType = "peer-present"
	EventPeerLeft    MessageType = "peer-left"
)

// Message is the browser-facing WebSocket wire format: { type: string; data: ... }.
type Message struct {
	Type MessageType     `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// ClientID uniquely identifies a WebSocket connection.
type ClientID string

// Room is a signaling room name.
type Room string

// Signal is an internal signal routed within a room over a Go channel,
// replacing the former NATS envelope.
type Signal struct {
	Sender ClientID
	Type   MessageType
	Data   []byte
}

// RoomClients is the set of clients currently in a room.
type RoomClients map[*Client]struct{}

// Rooms maps a room name to its room state.
type Rooms map[string]*room

// Client holds a WebSocket connection, its room, a unique id, and a write mutex.
type Client struct {
	conn    *websocket.Conn
	room    Room
	id      ClientID
	writeMu sync.Mutex
}

// room holds the clients of a single signaling room and its in-process signal
// channel. A dedicated worker goroutine (room.run) consumes signals and
// forwards them to every local client except the sender.
type room struct {
	mu      sync.Mutex
	clients RoomClients
	signals chan Signal
	quit    chan struct{}
}

// Hub holds the rooms map and one room (signal channel + worker goroutine)
// per room.
type Hub struct {
	mu    sync.Mutex
	rooms Rooms
}

// NewHub constructs a hub with an empty rooms map.
func NewHub() *Hub {
	return &Hub{rooms: make(Rooms)}
}

func newRoom() *room {
	return &room{
		clients: make(RoomClients),
		signals: make(chan Signal, 256),
		quit:    make(chan struct{}),
	}
}

// run consumes signals from the room's channel and forwards them to all local
// clients except the sender. It exits when quit is closed.
func (r *room) run() {
	for {
		select {
		case sig := <-r.signals:
			r.forward(sig)
		case <-r.quit:
			return
		}
	}
}

// forward snapshots the room's recipients (excluding the sender) under the
// room lock, then writes to each client outside the lock.
func (r *room) forward(sig Signal) {
	r.mu.Lock()
	recipients := r.recipientsExcluding(sig.Sender)
	r.mu.Unlock()

	payload, err := forwardSignal(sig)
	if err != nil {
		log.Printf("marshal forward message: %v", err)
		return
	}

	for _, c := range recipients {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		err := c.Write(ctx, payload)
		cancel()
		if err != nil {
			log.Printf("forward error: %v", err)
		}
	}
}

// recipientsExcluding returns a snapshot of the room's clients, excluding the
// client with the given id. The caller must hold r.mu.
func (r *room) recipientsExcluding(sender ClientID) []*Client {
	var recipients []*Client
	for c := range r.clients {
		if c.id != sender {
			recipients = append(recipients, c)
		}
	}
	return recipients
}

// Add registers a client in its room and starts the room's signal worker on
// first use. Returns the number of local clients in the room after the add.
func (h *Hub) Add(c *Client) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.rooms[string(c.room)]
	if r == nil {
		r = newRoom()
		h.rooms[string(c.room)] = r
		go r.run()
	}

	r.mu.Lock()
	r.clients[c] = struct{}{}
	r.mu.Unlock()

	return len(r.clients)
}

// Remove unregisters a client from its room and stops the room's signal worker
// when no local clients remain.
func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.rooms[string(c.room)]
	if r == nil {
		return
	}

	r.mu.Lock()
	delete(r.clients, c)
	empty := len(r.clients) == 0
	r.mu.Unlock()

	if empty {
		delete(h.rooms, string(c.room))
		close(r.quit)
	}
}

// publish sends a signal to the room's channel for fan-out to local clients.
// senderID is the id of the originating client, or empty for server-generated
// signals. The send is non-blocking: if the room is closing (channel full or
// worker already exiting) the signal is dropped.
func (h *Hub) publish(room Room, msgType MessageType, data []byte, senderID ClientID) {
	h.mu.Lock()
	r := h.rooms[string(room)]
	h.mu.Unlock()
	if r == nil {
		return
	}

	select {
	case r.signals <- Signal{Sender: senderID, Type: msgType, Data: data}:
	default:
		log.Printf("publish: dropping signal for room %q (room closing)", room)
	}
}

// forwardSignal builds the browser-facing WebSocket message from an internal
// Signal. The signal already carries `type` at the top level, so we forward
// only `Data` as the message data.
func forwardSignal(sig Signal) ([]byte, error) {
	return json.Marshal(Message{
		Type: sig.Type,
		Data: sig.Data,
	})
}

// Write sends a text frame to the client, serialized against concurrent writes.
func (c *Client) Write(ctx context.Context, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	return c.conn.Write(ctx, websocket.MessageText, data)
}

// SendEvent sends a server-generated event to this client only.
func (c *Client) SendEvent(event MessageType) error {
	data, err := json.Marshal(Message{Type: event})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()

	return c.Write(ctx, data)
}

// HandleWebSocket handles one WebSocket signaling connection in a room.
func (h *Hub) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	room := Room(r.URL.Query().Get("room"))

	if room == "" || len(room) > maxRoomLength {
		http.Error(w, "Invalid room", http.StatusBadRequest)
		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		log.Printf("WebSocket accept error: %v", err)
		return
	}

	conn.SetReadLimit(maxMessageSize)

	client := &Client{
		conn: conn,
		room: room,
		id:   newConnectionID(),
	}

	count := h.Add(client)

	defer func() {
		h.Remove(client)
		if err := conn.Close(websocket.StatusNormalClosure, "Leaving room"); err != nil {
			log.Printf("WebSocket close error: %v", err)
		}
		h.publish(client.room, EventPeerLeft, nil, "")
	}()

	log.Printf("Client joined room %q (%d peers)", room, count)

	// Tell this client that it has joined.
	if err := client.SendEvent(EventJoined); err != nil {
		log.Printf("send joined event: %v", err)
	}

	// Tell other clients about the new peer; tell this client that a peer is
	// already present.
	if count > 1 {
		h.publish(client.room, EventPeerJoined, nil, client.id)
		if err := client.SendEvent(EventPeerPresent); err != nil {
			log.Printf("send peer-present event: %v", err)
		}
	}

	h.readLoop(client, r.Context())
}

// readLoop reads messages from the client until the connection closes,
// publishing offer/answer/candidate signals to the room and ignoring other
// types.
func (h *Hub) readLoop(client *Client, ctx context.Context) {
	for {
		_, data, err := client.conn.Read(ctx)
		if err != nil {
			log.Printf("Client disconnected: %v", err)
			return
		}

		var msg Message
		if err := json.Unmarshal(data, &msg); err != nil {
			log.Printf("Invalid JSON: %v", err)
			continue
		}

		switch msg.Type {
		case MsgTypeOffer, MsgTypeAnswer, MsgTypeCandidate:
			h.publish(client.room, msg.Type, msg.Data, client.id)

		default:
			log.Printf("Ignoring unsupported message type: %s", msg.Type)
		}
	}
}

func run() error {
	hub := NewHub()

	staticSub, err := StaticSub()
	if err != nil {
		return err
	}

	http.HandleFunc("/ws", hub.HandleWebSocket)

	http.Handle(
		"/",
		http.FileServer(http.FS(staticSub)),
	)

	log.Println("WebRTC signaling server listening on :8080")

	return http.ListenAndServe(":8080", nil)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// newConnectionID returns a unique per-connection identifier.
func newConnectionID() ClientID {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ClientID(fmt.Sprintf("%d", time.Now().UnixNano()))
	}
	return ClientID(hex.EncodeToString(b))
}
