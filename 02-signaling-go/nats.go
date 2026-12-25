package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

// Envelope is the internal NATS message that carries a browser-facing signal
// between Go signaling nodes. The browser never sees the Sender field.
type Envelope struct {
	Sender string          `json:"sender"`
	Type   string          `json:"type"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// NewEmbeddedNATS starts an in-process NATS server bound to loopback on a
// random port and connects a client to it. Nothing is exposed outside the
// process.
func NewEmbeddedNATS() (*server.Server, *nats.Conn, error) {
	opts := &server.Options{
		Host:   "127.0.0.1",
		Port:   -1,
		NoLog:  true,
		NoSigs: true,
	}

	ns, err := server.NewServer(opts)
	if err != nil {
		return nil, nil, fmt.Errorf("create embedded NATS server: %w", err)
	}

	go ns.Start()
	if !ns.ReadyForConnections(10 * time.Second) {
		ns.Shutdown()
		return nil, nil, fmt.Errorf("embedded NATS server did not become ready")
	}

	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		ns.Shutdown()
		return nil, nil, fmt.Errorf("connect to embedded NATS: %w", err)
	}

	log.Printf("Embedded NATS server listening on %s", ns.ClientURL())
	return ns, nc, nil
}

// roomSubject derives a NATS subject for a room. The room name is base64url
// encoded (no padding) so that characters such as '.', '*', and '>' from user
// input cannot become NATS subject tokens or wildcards.
func roomSubject(room string) string {
	return "webrtc." + base64.RawURLEncoding.EncodeToString([]byte(room)) + ".signal"
}

// roomFromSubject reverses roomSubject. Returns false for malformed subjects.
func roomFromSubject(subject string) (string, bool) {
	const prefix = "webrtc."
	const suffix = ".signal"
	if !strings.HasPrefix(subject, prefix) || !strings.HasSuffix(subject, suffix) {
		return "", false
	}
	enc := subject[len(prefix) : len(subject)-len(suffix)]
	b, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || len(b) == 0 {
		return "", false
	}
	return string(b), true
}

// newConnectionID returns a unique per-connection identifier.
func newConnectionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
