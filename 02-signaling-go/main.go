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

type Message struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Signal is an internal signal routed within a room over a Go channel,
// replacing the former NATS envelope.
type Signal struct {
	Sender string
	Type   string
	Data   []byte
}

type Client struct {
	conn    *websocket.Conn
	room    string
	id      string
	writeMu sync.Mutex
}

// room holds the clients of a single signaling room and its in-process
// signal channel. A dedicated worker goroutine (room.run) consumes signals
// and forwards them to every local client except the sender.
type room struct {
	mu      sync.Mutex
	clients map[*Client]struct{}
	signals chan Signal
	quit    chan struct{}
}

type Hub struct {
	mu    sync.Mutex
	rooms map[string]*room
}

func NewHub() *Hub {
	return &Hub{rooms: make(map[string]*room)}
}

func newRoom() *room {
	return &room{
		clients: make(map[*Client]struct{}),
		signals: make(chan Signal, 256),
		quit:    make(chan struct{}),
	}
}

// run consumes signals from the room's channel and forwards them to all
// local clients except the sender. It exits when quit is closed.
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
	var recipients []*Client
	for c := range r.clients {
		if c.id != sig.Sender {
			recipients = append(recipients, c)
		}
	}
	r.mu.Unlock()

	payload, err := forwardSignal(sig)
	if err != nil {
		log.Printf("marshal forward message: %v", err)
		return
	}

	for _, c := range recipients {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := c.Write(ctx, payload)
		cancel()
		if err != nil {
			log.Printf("forward error: %v", err)
		}
	}
}

// Add registers a client in its room and starts the room's signal worker on
// first use. Returns the number of local clients in the room after the add.
func (h *Hub) Add(c *Client) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.rooms[c.room]
	if r == nil {
		r = newRoom()
		h.rooms[c.room] = r
		go r.run()
	}

	r.mu.Lock()
	r.clients[c] = struct{}{}
	r.mu.Unlock()

	return len(r.clients)
}

// Remove unregisters a client from its room and stops the room's signal
// worker when no local clients remain.
func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.rooms[c.room]
	if r == nil {
		return
	}

	r.mu.Lock()
	delete(r.clients, c)
	empty := len(r.clients) == 0
	r.mu.Unlock()

	if empty {
		delete(h.rooms, c.room)
		close(r.quit)
	}
}

// publish sends a signal to the room's channel for fan-out to local clients.
// senderID is the id of the originating client, or empty for server-generated
// signals. The send is non-blocking: if the room is closing (channel full or
// worker already exiting) the signal is dropped.
func (h *Hub) publish(room, msgType string, data []byte, senderID string) {
	h.mu.Lock()
	r := h.rooms[room]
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

func (c *Client) Write(ctx context.Context, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	return c.conn.Write(ctx, websocket.MessageText, data)
}

// SendEvent sends a server-generated event to this client only.
func (c *Client) SendEvent(event string) error {
	data, err := json.Marshal(Message{Type: event})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return c.Write(ctx, data)
}

func (h *Hub) HandleWebSocket(
	w http.ResponseWriter,
	r *http.Request,
) {
	room := r.URL.Query().Get("room")

	if room == "" || len(room) > 64 {
		http.Error(w, "Invalid room", http.StatusBadRequest)
		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		log.Printf("WebSocket accept error: %v", err)
		return
	}

	conn.SetReadLimit(1 << 20)

	client := &Client{
		conn: conn,
		room: room,
		id:   newConnectionID(),
	}

	count := h.Add(client)

	defer func() {
		h.Remove(client)
		conn.Close(
			websocket.StatusNormalClosure,
			"Leaving room",
		)
		h.publish(client.room, "peer-left", nil, "")
	}()

	log.Printf("Client joined room %q (%d peers)", room, count)

	// Tell this client that it has joined.
	client.SendEvent("joined")

	// Tell other clients about the new peer; tell this client that a peer is
	// already present.
	if count > 1 {
		h.publish(client.room, "peer-joined", nil, client.id)
		client.SendEvent("peer-present")
	}

	for {
		_, data, err := conn.Read(r.Context())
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
		case "offer", "answer", "candidate":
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
func newConnectionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
