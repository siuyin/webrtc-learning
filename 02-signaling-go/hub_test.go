package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// readMessage reads one websocket message with a deadline. The connection
// stays open after the call as long as a message arrives before the deadline.
func readMessage(t *testing.T, conn *websocket.Conn) Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read websocket message: %v", err)
	}
	var msg Message
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatalf("unmarshal websocket message: %v", err)
	}
	return msg
}

// assertNoMessage verifies that no message arrives within the deadline. The
// connection stays open after the call (a background goroutine remains blocked
// on Read, which is acceptable for the life of the test).
func assertNoMessage(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	type result struct {
		msg Message
		ok  bool
	}
	ch := make(chan result, 1)
	go func() {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			ch <- result{ok: false}
			return
		}
		var msg Message
		if json.Unmarshal(data, &msg) != nil {
			ch <- result{ok: false}
			return
		}
		ch <- result{msg: msg, ok: true}
	}()

	select {
	case r := <-ch:
		if r.ok {
			t.Fatalf("expected no websocket message, but got type=%q", r.msg.Type)
		}
	case <-time.After(300 * time.Millisecond):
	}
}

func marshalMsg(msgType string, data []byte) []byte {
	msg := Message{Type: MessageType(msgType), Data: data}
	buf, err := json.Marshal(msg)
	if err != nil {
		panic(err)
	}
	return buf
}

func dialWS(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.Dial(context.Background(), url, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	return conn
}

// consumeLifecycle drains the connection's initial lifecycle messages.
func consumeLifecycle(t *testing.T, conn *websocket.Conn, expect ...string) {
	t.Helper()
	for _, want := range expect {
		msg := readMessage(t, conn)
		if string(msg.Type) != want {
			t.Fatalf("lifecycle type = %q, want %q", msg.Type, want)
		}
	}
}

// TestHubOfferRelayNotDoubleWrapped verifies that an offer sent by client A is
// relayed to client B with the original data payload intact (not double-wrapped),
// and that A does not receive its own signal back.
func TestHubOfferRelayNotDoubleWrapped(t *testing.T) {
	hub := NewHub()
	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=demo")
	defer connA.Close(websocket.StatusNormalClosure, "")

	connB := dialWS(t, srv.URL+"/ws?room=demo")
	defer connB.Close(websocket.StatusNormalClosure, "")

	// A: "joined". B: "joined", "peer-present". A also gets "peer-joined".
	consumeLifecycle(t, connA, "joined", "peer-joined")
	consumeLifecycle(t, connB, "joined", "peer-present")

	offerData := []byte(`{"type":"offer","sdp":"v=0\r\n..."}`)
	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("offer", offerData)); err != nil {
		t.Fatalf("write offer: %v", err)
	}

	// B receives the offer with the original data payload.
	msg := readMessage(t, connB)
	if msg.Type != "offer" {
		t.Fatalf("type = %q, want %q", msg.Type, "offer")
	}
	if !bytes.Equal(msg.Data, offerData) {
		t.Fatalf("data = %s, want %s (double-wrapped?)", msg.Data, offerData)
	}

	// A must not receive its own relayed offer.
	assertNoMessage(t, connA)
}

// TestHubAnswerRelay verifies that answers flow from B back to A.
func TestHubAnswerRelay(t *testing.T) {
	hub := NewHub()
	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=demo")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=demo")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined", "peer-joined")
	consumeLifecycle(t, connB, "joined", "peer-present")

	answerData := []byte(`{"type":"answer","sdp":"v=0\r\n..."}`)
	if err := connB.Write(context.Background(), websocket.MessageText, marshalMsg("answer", answerData)); err != nil {
		t.Fatalf("write answer: %v", err)
	}

	msg := readMessage(t, connA)
	if msg.Type != "answer" {
		t.Fatalf("type = %q, want %q", msg.Type, "answer")
	}
	if !bytes.Equal(msg.Data, answerData) {
		t.Fatalf("data = %s, want %s", msg.Data, answerData)
	}

	assertNoMessage(t, connB)
}

// TestHubRoomIsolation verifies that clients in different rooms never receive
// each other's signals.
func TestHubRoomIsolation(t *testing.T) {
	hub := NewHub()
	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=room-a")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=room-b")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined")
	consumeLifecycle(t, connB, "joined")

	signalData := []byte(`{"sdp":"v=0\r\n..."}`)
	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("offer", signalData)); err != nil {
		t.Fatalf("write offer: %v", err)
	}

	// B must not receive A's signal.
	assertNoMessage(t, connB)
}

// TestHubPeerLeftOnDisconnect verifies that remaining clients receive
// "peer-left" when a client disconnects.
func TestHubPeerLeftOnDisconnect(t *testing.T) {
	hub := NewHub()
	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=demo")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=demo")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined", "peer-joined")
	consumeLifecycle(t, connB, "joined", "peer-present")

	// A disconnects; B should receive "peer-left".
	connA.Close(websocket.StatusNormalClosure, "client A leaving")

	msg := readMessage(t, connB)
	if msg.Type != "peer-left" {
		t.Fatalf("type = %q, want %q", msg.Type, "peer-left")
	}
}

// TestHubIgnoresUnsupportedTypes verifies that unknown message types are
// ignored and do not break the connection.
func TestHubIgnoresUnsupportedTypes(t *testing.T) {
	hub := NewHub()
	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=demo")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=demo")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined", "peer-joined")
	consumeLifecycle(t, connB, "joined", "peer-present")

	// Send an unsupported type from A. It must be ignored, not relayed.
	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("weird-type", nil)); err != nil {
		t.Fatalf("write unsupported type: %v", err)
	}

	// The connection must still be alive: a valid offer sent right after the
	// junk still gets relayed to B. If the junk had been forwarded, this read
	// would return type="weird-type" instead of "offer".
	offerData := []byte(`{"sdp":"v=0\r\n..."}`)
	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("offer", offerData)); err != nil {
		t.Fatalf("write offer after junk: %v", err)
	}
	msg := readMessage(t, connB)
	if msg.Type != "offer" {
		t.Fatalf("type = %q, want %q (junk was forwarded?)", msg.Type, "offer")
	}
}

// TestForwardSignalIsNotDoubleWrapped verifies that forwardSignal produces a
// browser-facing {type, data} message from an internal Signal.
func TestForwardSignalIsNotDoubleWrapped(t *testing.T) {
	sdp := []byte(`{"type":"offer","sdp":"v=0\r\n..."}`)
	sig := Signal{Sender: "peer-a", Type: "offer", Data: sdp}

	payload, err := forwardSignal(sig)
	if err != nil {
		t.Fatalf("forwardSignal: %v", err)
	}

	var msg Message
	if err := json.Unmarshal(payload, &msg); err != nil {
		t.Fatalf("forwarded message is not valid JSON: %v", err)
	}
	if msg.Type != "offer" {
		t.Fatalf("forwarded type = %q, want %q", msg.Type, "offer")
	}
	if !bytes.Equal(msg.Data, sdp) {
		t.Fatalf("forwarded data = %s, want %s (double-wrapped?)", msg.Data, sdp)
	}
}
