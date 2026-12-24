package main

import (
	"context"
	"encoding/json"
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

type Client struct {
	conn    *websocket.Conn
	room    string
	writeMu sync.Mutex
}

type Hub struct {
	mu    sync.Mutex
	rooms map[string]map[*Client]bool
}

func NewHub() *Hub {
	return &Hub{
		rooms: make(map[string]map[*Client]bool),
	}
}

// Add a client to a room.
func (h *Hub) Add(c *Client) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.rooms[c.room] == nil {
		h.rooms[c.room] = make(map[*Client]bool)
	}

	h.rooms[c.room][c] = true

	return len(h.rooms[c.room])
}

// Remove a client from its room.
func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()

	clients := h.rooms[c.room]
	delete(clients, c)

	if len(clients) == 0 {
		delete(h.rooms, c.room)
	}
}

// Forward a message to every other client in the room.
func (h *Hub) Broadcast(sender *Client, data []byte) {
	h.mu.Lock()

	var recipients []*Client

	for client := range h.rooms[sender.room] {
		if client != sender {
			recipients = append(recipients, client)
		}
	}

	h.mu.Unlock()

	for _, client := range recipients {
		ctx, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)

		err := client.Write(ctx, data)
		cancel()

		if err != nil {
			log.Printf("Forward error: %v", err)
		}
	}
}

func (c *Client) Write(ctx context.Context, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	return c.conn.Write(ctx, websocket.MessageText, data)
}

// Send a server-generated event.
func (c *Client) SendEvent(event string) error {
	data, err := json.Marshal(Message{
		Type: event,
	})

	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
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
	}

	count := h.Add(client)

	defer func() {
		h.Remove(client)
		conn.Close(
			websocket.StatusNormalClosure,
			"Leaving room",
		)

		h.Broadcast(client, []byte(`{"type":"peer-left"}`))
	}()

	log.Printf("Client joined room %q (%d peers)", room, count)

	// Tell this client that it has joined.
	client.SendEvent("joined")

	// Tell existing clients about the new peer.
	if count > 1 {
		h.Broadcast(client, []byte(`{"type":"peer-joined"}`))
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
			// Forward the original JSON without interpreting it.
			h.Broadcast(client, data)

		default:
			log.Printf("Ignoring unsupported message type: %s", msg.Type)
		}
	}
}

func main() {
	hub := NewHub()

	http.HandleFunc("/ws", hub.HandleWebSocket)

	http.Handle(
		"/",
		http.FileServer(http.Dir("./static")),
	)

	log.Println("WebRTC signaling server listening on :8080")

	log.Fatal(http.ListenAndServe(":8080", nil))
}
