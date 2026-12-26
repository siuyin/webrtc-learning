// Package hub routes signals between clients in a room over in-process Go
// channels. It is transport-neutral: callers provide a Peer implementation,
// so the package imports neither net/http nor github.com/coder/websocket.
package hub

import (
	"context"
	"log"
	"sync"
	"time"

	"webrtc-learning/02-signaling-go/signal"
)

// Peer is a destination for relayed signals. Implementations are typically
// backed by a WebSocket connection.
type Peer interface {
	Write(ctx context.Context, data []byte) error
}

// room holds the clients of a single signaling room and its in-process
// signal channel. A dedicated worker goroutine (room.run) consumes signals
// and forwards them to every local client except the sender.
type room struct {
	mu      sync.Mutex
	clients map[signal.ClientID]Peer
	signals chan signal.Signal
	quit    chan struct{}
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
func (r *room) forward(sig signal.Signal) {
	r.mu.Lock()
	recipients := r.recipientsExcluding(sig.Sender)
	r.mu.Unlock()

	payload, err := sig.Payload()
	if err != nil {
		log.Printf("marshal forward message: %v", err)
		return
	}

	for _, p := range recipients {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := p.Write(ctx, payload)
		cancel()
		if err != nil {
			log.Printf("forward error: %v", err)
		}
	}
}

// recipientsExcluding returns a snapshot of the room's peers, excluding the
// peer with the given id. The caller must hold r.mu.
func (r *room) recipientsExcluding(sender signal.ClientID) []Peer {
	var recipients []Peer
	for id, p := range r.clients {
		if id != sender {
			recipients = append(recipients, p)
		}
	}
	return recipients
}

// Hub routes signals between clients in rooms. The zero value is usable;
// New() is provided for explicit construction.
type Hub struct {
	mu    sync.Mutex
	rooms map[signal.Room]*room
}

// New constructs a hub with an empty rooms map.
func New() *Hub {
	return &Hub{rooms: make(map[signal.Room]*room)}
}

// roomOrCreate returns the room for name, creating it (and starting its
// worker) on first use. The caller must hold h.mu.
func (h *Hub) roomOrCreate(name signal.Room) *room {
	if h.rooms == nil {
		h.rooms = make(map[signal.Room]*room)
	}
	r := h.rooms[name]
	if r == nil {
		r = &room{
			clients: make(map[signal.ClientID]Peer),
			signals: make(chan signal.Signal, 256),
			quit:    make(chan struct{}),
		}
		h.rooms[name] = r
		go r.run()
	}
	return r
}

// Add registers peer in room under id and starts the room's signal worker on
// first use. Returns the number of local clients in the room after the add.
func (h *Hub) Add(room signal.Room, id signal.ClientID, peer Peer) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.roomOrCreate(room)

	r.mu.Lock()
	r.clients[id] = peer
	r.mu.Unlock()

	return len(r.clients)
}

// Remove unregisters peer id from room and stops the room's signal worker
// when no local clients remain.
func (h *Hub) Remove(room signal.Room, id signal.ClientID) {
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.rooms[room]
	if r == nil {
		return
	}

	r.mu.Lock()
	delete(r.clients, id)
	empty := len(r.clients) == 0
	r.mu.Unlock()

	if empty {
		delete(h.rooms, room)
		close(r.quit)
	}
}

// Publish sends sig to the room's channel for fan-out to local clients. The
// signal's Sender is excluded from delivery. The send is non-blocking: if
// the room is closing (channel full or worker already exiting) the signal is
// dropped.
func (h *Hub) Publish(room signal.Room, sig signal.Signal) {
	h.mu.Lock()
	r := h.rooms[room]
	h.mu.Unlock()
	if r == nil {
		return
	}

	select {
	case r.signals <- sig:
	default:
		log.Printf("publish: dropping signal for room %q (room closing)", room)
	}
}
