package hub_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"webrtc-learning/02-signaling-go/hub"
	"webrtc-learning/02-signaling-go/signal"
)

// fakePeer captures writes so tests can assert which peers received what.
type fakePeer struct {
	id     signal.ClientID
	writes chan []byte
	err    error
}

func newFakePeer(id signal.ClientID) *fakePeer {
	return &fakePeer{id: id, writes: make(chan []byte, 16)}
}

func (p *fakePeer) Write(_ context.Context, data []byte) error {
	if p.err != nil {
		return p.err
	}
	p.writes <- data
	return nil
}

// readWrite drains one write with a deadline.
func readWrite(t *testing.T, p *fakePeer) []byte {
	t.Helper()
	select {
	case data := <-p.writes:
		return data
	case <-time.After(5 * time.Second):
		t.Fatalf("peer %q: timed out waiting for write", p.id)
		return nil
	}
}

// assertNoWrite verifies no write arrives within the deadline.
func assertNoWrite(t *testing.T, p *fakePeer) {
	t.Helper()
	select {
	case data := <-p.writes:
		t.Fatalf("peer %q: unexpected write %s", p.id, data)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAddReturnsPeerCount(t *testing.T) {
	h := hub.New()
	a := newFakePeer(signal.ClientID("a"))
	b := newFakePeer(signal.ClientID("b"))
	if got := h.Add("demo", "a", a); got != 1 {
		t.Fatalf("Add = %d, want 1", got)
	}
	if got := h.Add("demo", "b", b); got != 2 {
		t.Fatalf("Add = %d, want 2", got)
	}
}

func TestPublishExcludesSender(t *testing.T) {
	h := hub.New()
	a := newFakePeer(signal.ClientID("a"))
	b := newFakePeer(signal.ClientID("b"))
	h.Add("demo", "a", a)
	h.Add("demo", "b", b)

	h.Publish("demo", signal.Signal{Sender: "a", Type: signal.MsgTypeOffer, Data: []byte(`{"sdp":1}`)})

	if got := readWrite(t, b); string(got) != `{"type":"offer","data":{"sdp":1}}` {
		t.Fatalf("peer b got %s, want relayed offer", got)
	}
	assertNoWrite(t, a)
}

func TestPublishToOtherRoomIsolated(t *testing.T) {
	h := hub.New()
	a := newFakePeer(signal.ClientID("a"))
	b := newFakePeer(signal.ClientID("b"))
	h.Add("room-a", "a", a)
	h.Add("room-b", "b", b)

	h.Publish("room-a", signal.Signal{Sender: "a", Type: signal.MsgTypeOffer, Data: []byte(`{}`)})
	assertNoWrite(t, b)
}

func TestRemoveLastClientTearsDownRoom(t *testing.T) {
	h := hub.New()
	a := newFakePeer(signal.ClientID("a"))
	h.Add("demo", "a", a)
	h.Remove("demo", "a")

	// Publishing to the torn-down room must be safe and non-blocking.
	h.Publish("demo", signal.Signal{Sender: "a", Type: signal.MsgTypeOffer, Data: []byte(`{}`)})
	assertNoWrite(t, a)
}

func TestRemoveUnknownRoomIsNoop(t *testing.T) {
	h := hub.New()
	h.Remove("no-such-room", "a") // should not panic
}

func TestWriteErrorDoesNotBlockOtherPeers(t *testing.T) {
	h := hub.New()
	a := newFakePeer(signal.ClientID("a"))
	b := newFakePeer(signal.ClientID("b"))
	d := newFakePeer(signal.ClientID("d"))
	a.err = errors.New("broken pipe")
	h.Add("demo", "a", a)
	h.Add("demo", "b", b)
	h.Add("demo", "d", d)

	// c is the sender; a has a broken pipe but must not block b and d.
	h.Publish("demo", signal.Signal{Sender: "c", Type: signal.MsgTypeCandidate, Data: []byte(`{}`)})

	if got := readWrite(t, b); string(got) != `{"type":"candidate","data":{}}` {
		t.Fatalf("peer b got %s, want relayed candidate", got)
	}
	if got := readWrite(t, d); string(got) != `{"type":"candidate","data":{}}` {
		t.Fatalf("peer d got %s, want relayed candidate", got)
	}
	assertNoWrite(t, a)
}

func TestConcurrentAddAndPublish(t *testing.T) {
	h := hub.New()
	const peers = 20
	ps := make([]*fakePeer, peers)
	var wg sync.WaitGroup
	for i := 0; i < peers; i++ {
		id := signal.ClientID(rune('a' + i))
		p := newFakePeer(id)
		ps[i] = p
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.Add("demo", id, p)
		}()
	}
	wg.Wait()

	sender := ps[0]
	h.Publish("demo", signal.Signal{Sender: sender.id, Type: signal.MsgTypeOffer, Data: []byte(`{}`)})

	// Every other peer should receive the relayed signal; the sender must not.
	for i := 1; i < peers; i++ {
		if got := readWrite(t, ps[i]); string(got) != `{"type":"offer","data":{}}` {
			t.Fatalf("peer %q got %s, want relayed offer", ps[i].id, got)
		}
	}
	assertNoWrite(t, sender)
}

func TestZeroValueHub(t *testing.T) {
	var h hub.Hub
	a := newFakePeer(signal.ClientID("a"))
	if got := h.Add("demo", "a", a); got != 1 {
		t.Fatalf("Add on zero-value Hub = %d, want 1", got)
	}
	h.Publish("demo", signal.Signal{Sender: "a", Type: signal.MsgTypeOffer, Data: []byte(`{}`)})
	assertNoWrite(t, a)
	h.Remove("demo", "a")
}
