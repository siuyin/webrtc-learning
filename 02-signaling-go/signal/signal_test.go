package signal_test

import (
	"encoding/json"
	"testing"

	"webrtc-learning/02-signaling-go/signal"
)

func TestWireMessageIsValidJSON(t *testing.T) {
	msg := signal.Message{Type: signal.MsgTypeOffer, Data: []byte(`{"sdp":"v=0"}`)}
	buf, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var round signal.Message
	if err := json.Unmarshal(buf, &round); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if round.Type != signal.MsgTypeOffer {
		t.Fatalf("type = %q, want %q", round.Type, signal.MsgTypeOffer)
	}
	if string(round.Data) != `{"sdp":"v=0"}` {
		t.Fatalf("data = %s, want %s", round.Data, `{"sdp":"v=0"}`)
	}
}

func TestSignalPayloadIsNotDoubleWrapped(t *testing.T) {
	sdp := []byte(`{"type":"offer","sdp":"v=0\r\n..."}`)
	sig := signal.Signal{Sender: "peer-a", Type: signal.MsgTypeOffer, Data: sdp}

	payload, err := sig.Payload()
	if err != nil {
		t.Fatalf("payload: %v", err)
	}

	var msg signal.Message
	if err := json.Unmarshal(payload, &msg); err != nil {
		t.Fatalf("payload is not valid JSON: %v", err)
	}
	if msg.Type != signal.MsgTypeOffer {
		t.Fatalf("payload type = %q, want %q", msg.Type, signal.MsgTypeOffer)
	}
	if string(msg.Data) != string(sdp) {
		t.Fatalf("payload data = %s, want %s (double-wrapped?)", msg.Data, sdp)
	}
}

func TestIsRelayClassifiesTypes(t *testing.T) {
	for _, mt := range []signal.MessageType{signal.MsgTypeOffer, signal.MsgTypeAnswer, signal.MsgTypeCandidate} {
		if !signal.IsRelay(mt) {
			t.Fatalf("IsRelay(%q) = false, want true", mt)
		}
	}
	for _, mt := range []signal.MessageType{signal.EventJoined, signal.EventPeerLeft, "weird-type"} {
		if signal.IsRelay(mt) {
			t.Fatalf("IsRelay(%q) = true, want false", mt)
		}
	}
}

func TestClientIDAndRoomAreStrings(t *testing.T) {
	var id signal.ClientID = "peer-a"
	var room signal.Room = "demo"
	if string(id) != "peer-a" || string(room) != "demo" {
		t.Fatal("ClientID and Room must behave as strings")
	}
}
