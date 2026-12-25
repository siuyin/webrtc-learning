## Run the application
WebRTC requires a secure browser context. `localhost` qualifies, so no HTTPS certificate is needed locally.

From the `02-signaling-go` directory:

go run .

First run downloads the dependencies:

github.com/coder/websocket v1.8.17
github.com/nats-io/nats.go v1.56.0
github.com/nats-io/nats-server/v2 v2.15.4

The Go server:

- Serves the static UI embedded at compile time (`//go:embed static`) at `http://localhost:8080/`.
- Exposes WebSocket signaling at `ws://localhost:8080/ws?room=<room>`.
- Starts an embedded NATS server on loopback (`127.0.0.1:<random port>`) used as the internal signaling bus. Nothing is exposed outside the process, and no external NATS installation is required.
- Listens on `:8080` (check the terminal output for `WebRTC signaling server listening on :8080` and `Embedded NATS server listening on ...`).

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
    participant N as Embedded NATS
    participant B as Browser B

    A->>S: ws connect, room=demo
    S->>N: subscribe webrtc.<room>.signal
    S->>A: joined
    B->>S: ws connect, room=demo
    S->>N: subscribe webrtc.<room>.signal
    S->>B: peer-present
    S->>N: publish peer-joined
    N->>A: peer-joined (relay)
    A->>S: offer (Create Offer)
    S->>N: publish offer
    N->>B: offer (relay)
    B->>B: setRemoteDescription(offer)
    B->>B: createAnswer()
    B->>B: setLocalDescription(answer)
    B->>S: answer (relay)
    S->>N: publish answer
    N->>A: answer (relay)
    A->>A: setRemoteDescription(answer)

    loop ICE candidates (trickle)
        A->>S: candidate
        S->>N: publish candidate
        N->>B: candidate (relay)
        B->>S: candidate
        S->>N: publish candidate
        N->>A: candidate (relay)
    end

    Note over A,B: ICE connectivity checks

    A->>B: DataChannel message
    B->>A: DataChannel message
```

## How signaling works here

Unlike `01-browser-hello`, where you copy-paste SDP blobs between tabs by hand, this chapter automates signaling through the Go server:

- **Room-scoped relay.** Clients connect to `/ws?room=<room>` (room must be 1–64 characters). The hub forwards `offer`, `answer`, and `candidate` messages only to other clients in the same room. Unknown message types are ignored.
- **Embedded NATS fan-out.** Instead of writing directly to each peer's WebSocket, the Go server publishes each signal to a NATS subject derived from the room (`webrtc.<base64url(room)>.signal`). A single NATS subscription per room per node forwards the message to every local client except the sender (identified by an opaque `sender` field in the internal envelope). The browser still sees the original `{ "type": "...", "data": ... }` format — the NATS envelope is internal only.
- **Room name encoding.** Room names are base64url encoded before being placed in a NATS subject so characters such as `.`, `*`, and `>` from user input cannot become NATS subject tokens or wildcards. Two different rooms never receive each other's messages.
- **Trickle ICE.** As soon as `pc.onicecandidate` fires, the local tab sends `{ type: "candidate", data: event.candidate.toJSON() }` to the server. Candidates are relayed immediately rather than waiting for ICE gathering to finish — this is the real trickle-ICE example (01 still waits for “Gathering complete” before copying).
- **Candidate queueing.** A remote candidate can arrive before `pc.remoteDescription` is set. Incoming candidates are queued in `pendingCandidates`, and `processPendingCandidates()` drains them right after `setRemoteDescription(offer/answer)` completes.
- **Lifecycle events.** The server sends `joined`, `peer-joined`, `peer-present`, and `peer-left` so the UI can enable/disable **Create Offer** and show peer presence.
- **WebSocket handling.** `sendSignal()` serializes `{ type, data }` JSON; read limit is 1 MiB; per-recipient writes have a 5-second timeout; errors are logged by the Go server.

## Code flow in main.go

Both tabs load `static/app.js`; the Go side is a pure signaling relay with no WebRTC of its own.

| Component | File | Lines | Purpose |
|---|---|---|---|
| `Message` struct | main.go | 14–17 | JSON wire format: `{ type: string; data: json.RawMessage }`. |
| `Envelope` | nats.go | 13–17 | Internal NATS message: `{ sender, type, data }`. Browser never sees `sender`. |
| `Client` | main.go | 20–29 | Holds a WebSocket connection, its room, a unique `id`, and `writeMu`. |
| `Hub` | main.go | 27–33 | Rooms map plus the NATS connection and per-room subscriptions. |
| `NewHub` | main.go | 34–41 | Constructor wiring the NATS connection into the hub. |
| `Hub.Add` | main.go | 45–66 | Puts client into its room; ensures one NATS subscription per room; returns local room size. |
| `Hub.Remove` | main.go | 69–88 | Deletes client from room; deletes empty room entry and tears down its NATS subscription. |
| `Hub.publish` | main.go | 91–112 | Marshals an `Envelope` and publishes to the room's NATS subject. |
| `Hub.handleNATSMessage` | main.go | 116–156 | NATS callback: forwards the browser payload to local room clients except the sender. |
| `Client.Write` | main.go | 158–164 | Mutex-serialized `websocket.Write` of text frames. |
| `Client.SendEvent` | main.go | 166–176 | Marshals and sends a server-generated event (`joined`, `peer-present`). |
| `Hub.HandleWebSocket` | main.go | 178–249 | Validates room, accepts connection, sets read limit, adds client, sends `joined`/`peer-joined`/`peer-present`, then reads messages: publishes `offer`/`answer`/`candidate` via NATS, ignores others; deferred cleanup sends `peer-left`. |
| `run` | main.go | 251–276 | Starts embedded NATS, builds the embedded static FS, registers `/ws` and `/`, serves `:8080`. |
| `main` | main.go | 278–282 | Calls `run()` and fatals on error. |
| `staticFS` / `StaticSub` | embed.go | 8–17 | `//go:embed static` and `fs.Sub(staticFS, "static")` for serving embedded assets. |

Every hub method holds its mutex only while inspecting/mutating shared maps; WebSocket writes happen outside the lock to avoid holding `mu` across network I/O. NATS publishes are non-blocking from the caller's perspective.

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
| Internal fan-out | In-memory hub writes directly to each client | Embedded NATS pub/sub per room |
| Static assets | Served from `./static` at runtime | Compiled into the binary (`//go:embed static`) |
| ICE model | Wait for gathering to complete, then copy full SDP | Trickle ICE: candidates relayed as they arrive |
| Server | Simple local HTTP server (`python3 -m http.server`) | Go server (`coder/websocket` + embedded NATS) at `:8080` |
| UI flow | Four manual steps (offer, accept offer, accept answer, send) | Connect to room → Create Offer → send |
| Room concept | None (any two tabs pair implicitly) | `?room=<room>` scopes which peers exchange messages |
| Binary scope | N/A | Single self-contained binary; runnable from any directory |
