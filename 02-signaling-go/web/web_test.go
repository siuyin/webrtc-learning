package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"webrtc-learning/02-signaling-go/hub"
	"webrtc-learning/02-signaling-go/signal"
	"webrtc-learning/02-signaling-go/web"
)

func readMessage(t *testing.T, conn *websocket.Conn) signal.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read websocket message: %v", err)
	}
	var msg signal.Message
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatalf("unmarshal websocket message: %v", err)
	}
	return msg
}

func assertNoMessage(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	type result struct {
		msg signal.Message
		ok  bool
	}
	ch := make(chan result, 1)
	go func() {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			ch <- result{ok: false}
			return
		}
		var msg signal.Message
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
	msg := signal.Message{Type: signal.MessageType(msgType), Data: data}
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

func consumeLifecycle(t *testing.T, conn *websocket.Conn, expect ...string) {
	t.Helper()
	for _, want := range expect {
		msg := readMessage(t, conn)
		if string(msg.Type) != want {
			t.Fatalf("lifecycle type = %q, want %q", msg.Type, want)
		}
	}
}

func newMux(t *testing.T) *http.ServeMux {
	t.Helper()
	static := fstest.MapFS{
		"index.html": {Data: []byte(`<!DOCTYPE html><html></html>`)},
		"app.js":     {Data: []byte(`console.log("app");`)},
	}
	return web.NewMux(hub.New(), static)
}

func TestMuxServesStatic(t *testing.T) {
	mux := newMux(t)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/index.html")
	if err != nil {
		t.Fatalf("get index.html: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	if !bytes.Contains(body, []byte("<!DOCTYPE html>")) {
		t.Fatalf("index.html missing doctype, got %s", body)
	}

	resp, err = http.Get(srv.URL + "/missing.txt")
	if err != nil {
		t.Fatalf("get missing.txt: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing.txt status = %d, want 404", resp.StatusCode)
	}
}

func TestRelayOfferNotDoubleWrapped(t *testing.T) {
	mux := newMux(t)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=demo")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=demo")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined", "peer-joined")
	consumeLifecycle(t, connB, "joined", "peer-present")

	offerData := []byte(`{"type":"offer","sdp":"v=0\r\n..."}`)
	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("offer", offerData)); err != nil {
		t.Fatalf("write offer: %v", err)
	}

	msg := readMessage(t, connB)
	if msg.Type != signal.MsgTypeOffer {
		t.Fatalf("type = %q, want %q", msg.Type, signal.MsgTypeOffer)
	}
	if !bytes.Equal(msg.Data, offerData) {
		t.Fatalf("data = %s, want %s (double-wrapped?)", msg.Data, offerData)
	}
	assertNoMessage(t, connA)
}

func TestRelayAnswerAndCandidate(t *testing.T) {
	mux := newMux(t)
	srv := httptest.NewServer(mux)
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
	if msg.Type != signal.MsgTypeAnswer || !bytes.Equal(msg.Data, answerData) {
		t.Fatalf("expected answer relay, got type=%q data=%s", msg.Type, msg.Data)
	}

	candidateData := []byte(`{"candidate":"candidate:..."}`)
	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("candidate", candidateData)); err != nil {
		t.Fatalf("write candidate: %v", err)
	}
	msg = readMessage(t, connB)
	if msg.Type != signal.MsgTypeCandidate || !bytes.Equal(msg.Data, candidateData) {
		t.Fatalf("expected candidate relay, got type=%q data=%s", msg.Type, msg.Data)
	}
}

func TestRoomIsolation(t *testing.T) {
	mux := newMux(t)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=room-a")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=room-b")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined")
	consumeLifecycle(t, connB, "joined")

	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("offer", []byte(`{}`))); err != nil {
		t.Fatalf("write offer: %v", err)
	}
	assertNoMessage(t, connB)
}

func TestPeerLeftOnDisconnect(t *testing.T) {
	mux := newMux(t)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=demo")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=demo")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined", "peer-joined")
	consumeLifecycle(t, connB, "joined", "peer-present")

	connA.Close(websocket.StatusNormalClosure, "client A leaving")
	msg := readMessage(t, connB)
	if msg.Type != signal.EventPeerLeft {
		t.Fatalf("type = %q, want %q", msg.Type, signal.EventPeerLeft)
	}
}

func TestIgnoresUnsupportedTypes(t *testing.T) {
	mux := newMux(t)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	connA := dialWS(t, srv.URL+"/ws?room=demo")
	defer connA.Close(websocket.StatusNormalClosure, "")
	connB := dialWS(t, srv.URL+"/ws?room=demo")
	defer connB.Close(websocket.StatusNormalClosure, "")

	consumeLifecycle(t, connA, "joined", "peer-joined")
	consumeLifecycle(t, connB, "joined", "peer-present")

	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("weird-type", nil)); err != nil {
		t.Fatalf("write unsupported type: %v", err)
	}

	offerData := []byte(`{"sdp":"v=0\r\n..."}`)
	if err := connA.Write(context.Background(), websocket.MessageText, marshalMsg("offer", offerData)); err != nil {
		t.Fatalf("write offer after junk: %v", err)
	}
	msg := readMessage(t, connB)
	if msg.Type != signal.MsgTypeOffer {
		t.Fatalf("type = %q, want %q (junk was forwarded?)", msg.Type, signal.MsgTypeOffer)
	}
}

func TestRejectsInvalidRooms(t *testing.T) {
	mux := newMux(t)
	for _, room := range []string{"", strings.Repeat("a", 65)} {
		req := httptest.NewRequest(http.MethodGet, "http://example.com/ws?room="+room, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("room %q status = %d, want 400", room, rec.Code)
		}
	}

	// 64 characters is accepted (not a 400).
	req := httptest.NewRequest(http.MethodGet, "http://example.com/ws?room="+strings.Repeat("a", 64), nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code == http.StatusBadRequest {
		t.Fatalf("64-char room status = %d, want != 400", rec.Code)
	}
}
