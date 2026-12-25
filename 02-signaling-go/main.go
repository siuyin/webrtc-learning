package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/nats-io/nats.go"
)

type Message struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

type Client struct {
	conn    *websocket.Conn
	room    string
	id      string
	writeMu sync.Mutex
}

type Hub struct {
	mu    sync.Mutex
	rooms map[string]map[*Client]bool
	nc    *nats.Conn
	subs  map[string]*nats.Subscription // room -> subscription (one per node per room)
}

func NewHub(nc *nats.Conn) *Hub {
	return &Hub{
		rooms: make(map[string]map[*Client]bool),
		nc:    nc,
		subs:  make(map[string]*nats.Subscription),
	}
}

// Add registers a client in its room and ensures a NATS subscription exists
// for that room (one per Go node). Returns the number of local clients in the
// room after the add.
func (h *Hub) Add(c *Client) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.rooms[c.room] == nil {
		h.rooms[c.room] = make(map[*Client]bool)
	}
	h.rooms[c.room][c] = true
	count := len(h.rooms[c.room])

	if h.subs[c.room] == nil && h.nc != nil {
		sub, err := h.nc.Subscribe(roomSubject(c.room), h.handleNATSMessage)
		if err != nil {
			log.Printf("NATS subscribe error for room %q: %v", c.room, err)
		} else {
			h.subs[c.room] = sub
		}
	}

	return count
}

// Remove unregisters a client from its room and tears down the room's NATS
// subscription when no local clients remain.
func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()

	clients := h.rooms[c.room]
	if clients == nil {
		return
	}

	delete(clients, c)

	if len(clients) == 0 {
		delete(h.rooms, c.room)
		if sub := h.subs[c.room]; sub != nil {
			sub.Unsubscribe()
			delete(h.subs, c.room)
		}
	}
}

// publish sends a signal to the NATS subject for a room. senderID is the id
// of the originating client, or empty for server-generated signals.
func (h *Hub) publish(room, msgType string, data []byte, senderID string) {
	if h.nc == nil {
		return
	}

	env := Envelope{
		Sender: senderID,
		Type:   msgType,
		Data:   data,
	}

	buf, err := json.Marshal(env)
	if err != nil {
		log.Printf("marshal NATS envelope: %v", err)
		return
	}

	if err := h.nc.Publish(roomSubject(room), buf); err != nil {
		log.Printf("NATS publish error: %v", err)
	}
}

// forwardPayload builds the browser-facing WebSocket message from a NATS
// envelope. The envelope already carries `type` at the top level, so we
// forward only `Data` as the message data — passing the whole client message
// here would double-wrap the signal and break setRemoteDescription.
func forwardPayload(env Envelope) ([]byte, error) {
	return json.Marshal(Message{
		Type: env.Type,
		Data: env.Data,
	})
}

// handleNATSMessage is the NATS subscription callback. It forwards the
// browser-facing payload to every local client in the room except the
// originating client (identified by Envelope.Sender).
func (h *Hub) handleNATSMessage(m *nats.Msg) {
	var env Envelope
	if err := json.Unmarshal(m.Data, &env); err != nil {
		log.Printf("Invalid NATS envelope: %v", err)
		return
	}

	room, ok := roomFromSubject(m.Subject)
	if !ok {
		log.Printf("Unknown NATS subject: %s", m.Subject)
		return
	}

	h.mu.Lock()
	clients := h.rooms[room]
	var recipients []*Client
	for c := range clients {
		if c.id != env.Sender {
			recipients = append(recipients, c)
		}
	}
	h.mu.Unlock()

	payload, err := forwardPayload(env)
	if err != nil {
		log.Printf("marshal forward message: %v", err)
		return
	}

	for _, c := range recipients {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := c.Write(ctx, payload)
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

	// Tell other clients about the new peer via NATS; tell this client that a
	// peer is already present.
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
			// Relay the inner payload only. `data` is the whole client
			// message {type, data}; forwarding it would double-wrap the
			// signal, so we send msg.Data so the receiver gets
			// {type, data} exactly as the browser expects.
			h.publish(client.room, msg.Type, msg.Data, client.id)

		default:
			log.Printf("Ignoring unsupported message type: %s", msg.Type)
		}
	}
}

func run() error {
	ns, nc, err := NewEmbeddedNATS()
	if err != nil {
		return err
	}
	defer ns.Shutdown()
	defer nc.Close()

	hub := NewHub(nc)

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
