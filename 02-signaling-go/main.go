package main

import (
	"log"
	"net/http"

	"webrtc-learning/02-signaling-go/hub"
	"webrtc-learning/02-signaling-go/web"
)

func main() {
	h := hub.New()

	staticContent, err := StaticContent()
	if err != nil {
		log.Fatalf("static assets: %v", err)
	}

	mux := web.NewMux(h, staticContent)

	log.Println("WebRTC signaling server listening on :8080")
	if err := http.ListenAndServe(":8080", mux); err != nil {
		log.Fatal(err)
	}
}
