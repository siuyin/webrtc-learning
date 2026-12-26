package main

import (
	"log"
	"net/http"

	"webrtc-learning/02-signaling-go/hub"
	"webrtc-learning/02-signaling-go/pubtxt"
	"webrtc-learning/02-signaling-go/web"
)

func main() {
	h := hub.New()

	mux := web.NewMux(h, pubtxt.Content)

	log.Println("WebRTC signaling server listening on :8080")
	if err := http.ListenAndServe(":8080", mux); err != nil {
		log.Fatal(err)
	}
}
