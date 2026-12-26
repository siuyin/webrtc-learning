// Package web adapts the hub to HTTP/WebSocket. It exposes NewMux, a reusable
// http.ServeMux that registers /ws for signaling and / for static assets, so
// external programs can mount the signaling server under their own router.
package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"webrtc-learning/02-signaling-go/hub"
	"webrtc-learning/02-signaling-go/signal"
)

const (
	// maxRoomLength is the maximum number of characters allowed in a room name.
	maxRoomLength = 64
	// maxMessageSize is the maximum WebSocket message size in bytes.
	maxMessageSize = 1 << 20
	// writeTimeout is the per-recipient WebSocket write deadline.
	writeTimeout = 5 * time.Second
)

// client adapts a WebSocket connection to hub.Peer.
type client struct {
	conn    *websocket.Conn
	room    signal.Room
	id      signal.ClientID
	writeMu sync.Mutex
}

// Write sends a text frame, serialized against concurrent writes.
func (c *client) Write(ctx context.Context, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	return c.conn.Write(ctx, websocket.MessageText, data)
}

// SendEvent sends a server-generated event to this client only.
func (c *client) SendEvent(event signal.MessageType) error {
	data, err := json.Marshal(signal.Message{Type: event})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()

	return c.Write(ctx, data)
}

// NewMux returns a ServeMux that registers /ws for signaling (backed by h)
// and / for static assets served from staticFS.
func NewMux(h *hub.Hub, staticFS fs.FS) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		handleWebSocket(h, w, r)
	})
	mux.Handle("/", http.FileServer(http.FS(staticFS)))
	return mux
}

// handleWebSocket handles one WebSocket signaling connection in a room.
func handleWebSocket(h *hub.Hub, w http.ResponseWriter, r *http.Request) {
	room := signal.Room(r.URL.Query().Get("room"))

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

	c := &client{
		conn: conn,
		room: room,
		id:   newConnectionID(),
	}

	count := h.Add(room, c.id, c)

	defer func() {
		h.Remove(room, c.id)
		if err := conn.Close(websocket.StatusNormalClosure, "Leaving room"); err != nil {
			log.Printf("WebSocket close error: %v", err)
		}
		h.Publish(room, signal.Signal{Type: signal.EventPeerLeft})
	}()

	log.Printf("Client joined room %q (%d peers)", room, count)

	// Tell this client that it has joined.
	if err := c.SendEvent(signal.EventJoined); err != nil {
		log.Printf("send joined event: %v", err)
	}

	// Tell other clients about the new peer; tell this client that a peer is
	// already present.
	if count > 1 {
		h.Publish(room, signal.Signal{Type: signal.EventPeerJoined, Sender: c.id})
		if err := c.SendEvent(signal.EventPeerPresent); err != nil {
			log.Printf("send peer-present event: %v", err)
		}
	}

	readLoop(c, h, r.Context())
}

// readLoop reads messages from the client until the connection closes,
// publishing offer/answer/candidate signals to the room and ignoring other
// types.
func readLoop(c *client, h *hub.Hub, ctx context.Context) {
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			log.Printf("Client disconnected: %v", err)
			return
		}

		var msg signal.Message
		if err := json.Unmarshal(data, &msg); err != nil {
			log.Printf("Invalid JSON: %v", err)
			continue
		}

		if signal.IsRelay(msg.Type) {
			h.Publish(c.room, signal.Signal{Sender: c.id, Type: msg.Type, Data: msg.Data})
			continue
		}

		log.Printf("Ignoring unsupported message type: %s", msg.Type)
	}
}

// newConnectionID returns a unique per-connection identifier.
func newConnectionID() signal.ClientID {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return signal.ClientID(fmt.Sprintf("%d", time.Now().UnixNano()))
	}
	return signal.ClientID(hex.EncodeToString(b))
}
