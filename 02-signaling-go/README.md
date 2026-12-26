## Run the application
WebRTC requires a secure browser context. `localhost` qualifies, so no HTTPS certificate is needed locally.

From the `02-signaling-go` directory:

go run .

First run downloads the dependencies:

github.com/coder/websocket v1.8.17

The Go server:

- Serves the static UI embedded at compile time (`//go:embed static`) at `http://localhost:8080/`.
- Exposes WebSocket signaling at `ws://localhost:8080/ws?room=<room>`.
- Routes signals between clients in the same room via in-process Go channels (one channel + worker goroutine per room). Nothing is exposed outside the process.
- Listens on `:8080` (check the terminal output for `WebRTC signaling server listening on :8080`).

Because the static assets are embedded, the binary can be run from any working directory:

go build -o wrtcsig .
./wrtcsig   # run from anywhere

Open two browser tabs:

- Tab A: http://localhost:8080
- Tab B: http://localhost:8080

Both tabs run exactly the same JavaScript. Their roles are determined by which actions you take (offer vs. answer), and they are paired through the room name.

## Perform the connection
Follow these steps in order.

1. Join the same room on both tabs

   - Enter a room name (default `demo`) in the Room input — use the same value on both tabs.
   - Click Connect to Server on each tab.
   - Expected: the Activity log shows `Connected to Go signaling server`, Server status shows `Connected`.
   - First tab to join: log shows `Joined signaling room`.
   - Second tab to join: first tab sees `Another peer joined`; second tab sees `Another peer is already in the room`.
   - **Create Offer** becomes enabled on both tabs once at least two peers are present.

2. Negotiate the WebRTC connection automatically

   - Click **Create Offer** on Tab A.
   - Tab A: `Sent SDP offer` — offer and trickle ICE candidates are relayed through the Go server (fan-out via the embedded NATS bus).
   - Tab B: `Received SDP offer` → `Sent SDP answer` → answer and candidates flow back through the server.
   - Wait for `DataChannel opened!` and WebRTC status `connected`.

3. Send a message

   - Wait for the DataChannel to open.
   - Type `Hello World!` in Tab A and click Send.
   - Tab B should display:

   Received: Hello World!

   You can also send a message in the opposite direction.

## Connection flow

```mermaid
sequenceDiagram
    participant A as Browser A
    participant S as Go Signaling Server
    participant B as Browser B

    A->>S: ws connect, room=demo
    S->>A: joined
    B->>S: ws connect, room=demo
    S->>B: peer-present
    S->>A: peer-joined (relay)
    A->>S: offer (Create Offer)
    S->>B: offer (relay)
    B->>B: setRemoteDescription(offer)
    B->>B: createAnswer()
    B->>B: setLocalDescription(answer)
    B->>S: answer (relay)
    S->>A: answer (relay)
    A->>A: setRemoteDescription(answer)

    loop ICE candidates (trickle)
        A->>S: candidate
        S->>B: candidate (relay)
        B->>S: candidate
        S->>A: candidate (relay)
    end

    Note over A,B: ICE connectivity checks

    A->>B: DataChannel message
    B->>A: DataChannel message
```

## How signaling works here

Unlike `01-browser-hello`, where you copy-paste SDP blobs between tabs by hand, this chapter automates signaling through the Go server:

- **Room-scoped relay.** Clients connect to `/ws?room=<room>` (room must be 1–64 characters). The hub forwards `offer`, `answer`, and `candidate` messages only to other clients in the same room. Unknown message types are ignored.
- **In-process channel fan-out.** Instead of an external message bus, each room has its own Go channel and worker goroutine. The hub publishes each signal to the room's channel; the worker forwards the browser payload to every local client except the sender. The browser sees the original `{ "type": "...", "data": ... }` format — there is no intermediate envelope, so there is no double-wrap risk.
- **Trickle ICE.** As soon as `pc.onicecandidate` fires, the local tab sends `{ type: "candidate", data: event.candidate.toJSON() }` to the server. Candidates are relayed immediately rather than waiting for ICE gathering to finish — this is the real trickle-ICE example (01 still waits for “Gathering complete” before copying).
- **Candidate queueing.** A remote candidate can arrive before `pc.remoteDescription` is set. Incoming candidates are queued in `pendingCandidates`, and `processPendingCandidates()` drains them right after `setRemoteDescription(offer/answer)` completes.
- **Lifecycle events.** The server sends `joined`, `peer-joined`, `peer-present`, and `peer-left` so the UI can enable/disable **Create Offer** and show peer presence.
- **WebSocket handling.** `sendSignal()` serializes `{ type, data }` JSON; read limit is 1 MiB; per-recipient writes have a 5-second timeout; errors are logged by the Go server.

## Code layout

The signaling server is split into reusable, importable packages so external
programs can reuse the pieces without depending on `main`:

| Package | Import path | Purpose |
|---|---|---|
| `signal` | `webrtc-learning/02-signaling-go/signal` | Protocol types (`Message`, `Signal`, `ClientID`, `Room`, `MessageType`) and pure helpers (`Payload`, `IsRelay`). Dependency-free. |
| `hub` | `webrtc-learning/02-signaling-go/hub` | Transport-neutral room fan-out: one buffered channel + worker goroutine per room, `Hub.Add`/`Remove`/`Publish`. No HTTP or WebSocket imports. |
| `web` | `webrtc-learning/02-signaling-go/web` | HTTP/WebSocket adapter: `NewMux(hub, staticFS)` registers `/ws` (signaling) and `/` (static assets). |
| root | `webrtc-learning/02-signaling-go` | `main.go` wires `hub.New()`, the embedded static FS, and `web.NewMux` together and serves `:8080`. `embed.go` holds `//go:embed static`. |

| Component | File | Lines | Purpose |
|---|---|---|---|
| `main` | main.go | 6–20 | Wires hub, embedded static FS, and `web.NewMux`; serves `:8080`. `func main` is near the top of the file. |
| `StaticContent` | embed.go | 8–17 | `//go:embed static` and `fs.Sub(staticFS, "static")` for serving embedded assets. |
| `signal.Message`, `Signal`, `ClientID`, `Room`, `MessageType` | signal/signal.go | ~17–59 | Protocol wire format and internal signal routed within a room. |
| `signal.Payload`, `signal.IsRelay` | signal/signal.go | ~62–82 | Converts a `Signal` to the browser-facing `{type, data}` message; classifies relayable types. |
| `hub.Peer`, `hub.Hub`, `hub.New` | hub/hub.go | ~18–80 | Transport-neutral peer interface, hub constructor, `Add`/`Remove`/`Publish`. |
| `hub.room.run`, `hub.room.forward` | hub/hub.go | ~28–67 | Per-room signal worker: consumes channel, snapshots recipients excluding sender, writes outside the lock. |
| `web.NewMux` | web/web.go | ~45–57 | Builds `*http.ServeMux` registering `/ws` and `/`. |
| `web.client`, `web.handleWebSocket`, `web.readLoop` | web/web.go | ~24–105 | WebSocket adapter implementing `hub.Peer`, room validation, lifecycle events, read loop. |

Every hub method holds its mutex only while inspecting/mutating shared maps; WebSocket writes happen outside the lock to avoid holding `mu` across network I/O. Channel sends are non-blocking from the caller's perspective.

## Example: reusing the packages

```go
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
		log.Fatal(err)
	}
	mux := web.NewMux(h, staticContent)
	log.Println("listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", mux))
}
```

## Code flow in static/app.js

| Component | Lines | Purpose |
|---|---|---|
| Globals | 1–10 | `ws`, `pc`, `dataChannel`, `pendingCandidates` (candidates arriving before remote SDP). |
| `writeLog()` | 12–15 | Appends to `#log` and `console.log`. |
| `sendSignal()` | 17–24 | Sends `{ type, data }` over the open WebSocket. |
| `setupDataChannel()` | 27–43 | Wires `onopen`/`onclose`/`onmessage` on a DataChannel; logs messages and sets `rtcStatus`. |
| `processPendingCandidates()` | 46–53 | Drains `pendingCandidates` via `pc.addIceCandidate` after `setRemoteDescription`. |
| `createPeerConnection()` | 56–87 | Creates `RTCPeerConnection` with STUN; wires `ondatachannel`, `onicecandidate` (trickle relay), `onconnectionstatechange`, `oniceconnectionstatechange`. |
| Connect to Server | 90–197 | Room check, builds `ws://<host>/ws?room=…`, `onopen/onmessage/onclose/onerror`; async switch handles `joined`/`peer-joined`/`peer-present`/`peer-left`/`offer`/`answer`/`candidate`. |
| Create Offer | 200–216 | `createDataChannel("chat")`, `createOffer`, `setLocalDescription`, `sendSignal("offer", pc.localDescription)`. |
| Send | 219–230 | Guard-clause for open DataChannel, then `dataChannel.send(message)`. |

Event-driven flow (no button):

- On Peer B, `pc.ondatachannel` fires when Peer A creates the DataChannel; `setupDataChannel` runs there too.
- Incoming **offer**: `setRemoteDescription` → `processPendingCandidates` → `createAnswer` → `setLocalDescription` → `sendSignal("answer")`.
- Incoming **answer**: `setRemoteDescription` → `processPendingCandidates` → negotiation complete.
- Incoming **candidate**: added immediately if remote description is set, else queued.
- `onmessage` logs `Received: …` whenever a DataChannel message arrives.

## Differences from 01-browser-hello

| | 01-browser-hello | 02-signaling-go |
|---|---|---|
| Signaling | Manual copy-paste of SDP blobs between tabs | Automatic via Go WebSocket signaling server |
| Internal fan-out | In-memory hub writes directly to each client | Go channel per room + worker goroutine |
| Static assets | Served from `./static` at runtime | Compiled into the binary (`//go:embed static`) |
| ICE model | Wait for gathering to complete, then copy full SDP | Trickle ICE: candidates relayed as they arrive |
| Server | Simple local HTTP server (`python3 -m http.server`) | Go server (`coder/websocket`) at `:8080` |
| UI flow | Four manual steps (offer, accept offer, accept answer, send) | Connect to room → Create Offer → send |
| Room concept | None (any two tabs pair implicitly) | `?room=<room>` scopes which peers exchange messages |
| Binary scope | N/A | Single self-contained binary; runnable from any directory |
