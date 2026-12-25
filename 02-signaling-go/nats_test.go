package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoomSubjectRoundTrip(t *testing.T) {
	for _, room := range []string{"demo", "room A", "a.b", "a*b", "a>b", "webrtc.foo.signal"} {
		subject := roomSubject(room)
		got, ok := roomFromSubject(subject)
		if !ok {
			t.Fatalf("roomFromSubject(%q) failed for room %q", subject, room)
		}
		if got != room {
			t.Fatalf("round-trip mismatch: room %q -> subject %q -> room %q", room, subject, got)
		}
	}
}

func TestRoomSubjectWildcardSafety(t *testing.T) {
	// Rooms containing NATS subject metacharacters must not produce subjects
	// that act as wildcards or cross token boundaries.
	badRooms := []string{"a.b", "a*b", "a>b", "a.b*c", ".", "*", ">", ".."}
	for _, room := range badRooms {
		subject := roomSubject(room)
		if strings.Contains(subject, "*") || strings.Contains(subject, ">") {
			t.Fatalf("room %q produced subject %q containing a NATS wildcard", room, subject)
		}
		if strings.Contains(subject, "..") {
			t.Fatalf("room %q produced subject %q with an empty token", room, subject)
		}
		// Distinct rooms must produce distinct subjects.
		for _, other := range badRooms {
			if other == room {
				continue
			}
			if roomSubject(room) == roomSubject(other) {
				t.Fatalf("rooms %q and %q collide on subject %q", room, other, subject)
			}
		}
	}
}

func TestRoomFromSubjectRejectsMalformed(t *testing.T) {
	for _, subject := range []string{"", "webrtc", "webrtc.", "foo.signal", "webrtc..signal"} {
		if _, ok := roomFromSubject(subject); ok {
			t.Fatalf("roomFromSubject(%q) should reject malformed subject", subject)
		}
	}
}

func TestForwardPayloadIsNotDoubleWrapped(t *testing.T) {
	sdp := []byte(`{"type":"offer","sdp":"v=0\r\n..."}`)
	env := Envelope{Sender: "peer-a", Type: "offer", Data: sdp}

	payload, err := forwardPayload(env)
	if err != nil {
		t.Fatalf("forwardPayload: %v", err)
	}

	var msg Message
	if err := json.Unmarshal(payload, &msg); err != nil {
		t.Fatalf("forwarded message is not valid JSON: %v", err)
	}
	if msg.Type != "offer" {
		t.Fatalf("forwarded type = %q, want %q", msg.Type, "offer")
	}

	var inner map[string]interface{}
	if err := json.Unmarshal(msg.Data, &inner); err != nil {
		t.Fatalf("msg.data is not valid JSON: %v", err)
	}
	if _, ok := inner["sdp"]; !ok {
		t.Fatalf("msg.data missing sdp; double-wrapped? got %s", msg.Data)
	}
	if _, ok := inner["data"]; ok {
		t.Fatalf("msg.data contains a nested data field; double-wrapped? got %s", msg.Data)
	}
	if strings.Contains(string(msg.Data), `"data"`) {
		t.Fatalf("msg.data appears double-wrapped: %s", msg.Data)
	}
}
