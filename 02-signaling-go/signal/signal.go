// Package signal defines the WebRTC signaling wire format and the internal
// signal routed between peers. It is dependency-free so other programs can
// import it without pulling in HTTP or WebSocket code.
package signal

import (
	"encoding/json"
)

// MessageType is the kind of a signaling message: offer, answer, candidate,
// or a lifecycle event such as joined/peer-left.
type MessageType string

const (
	MsgTypeOffer     MessageType = "offer"
	MsgTypeAnswer    MessageType = "answer"
	MsgTypeCandidate MessageType = "candidate"

	EventJoined      MessageType = "joined"
	EventPeerJoined  MessageType = "peer-joined"
	EventPeerPresent MessageType = "peer-present"
	EventPeerLeft    MessageType = "peer-left"
)

// Message is the browser-facing WebSocket wire format: { type, data }.
type Message struct {
	Type MessageType     `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// ClientID uniquely identifies a WebSocket connection.
type ClientID string

// Room is a signaling room name.
type Room string

// Signal is an internal signal routed within a room. The browser never sees
// Sender; it only sees the resulting { type, data } message.
type Signal struct {
	Sender ClientID
	Type   MessageType
	Data   []byte
}

// Payload marshals s into the browser-facing { type, data } message. The
// signal's Sender field is intentionally not included.
func (s Signal) Payload() ([]byte, error) {
	return json.Marshal(Message{
		Type: s.Type,
		Data: s.Data,
	})
}

// IsRelay reports whether msgType should be relayed to other peers in the
// room. Lifecycle events and unknown types are not relayed.
func IsRelay(msgType MessageType) bool {
	switch msgType {
	case MsgTypeOffer, MsgTypeAnswer, MsgTypeCandidate:
		return true
	default:
		return false
	}
}
