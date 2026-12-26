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

## Code flow in main.go

Both tabs load `static/app.js`; the Go side is a pure signaling relay with no WebRTC of its own.

| Component | File | Lines | Purpose |
|---|---|---|---|
| `MessageType` / event consts | main.go | 28–35 | Readable names for the protocol message types and lifecycle events. |
| `Message` struct | main.go | 42–45 | JSON wire format: `{ type: string; data: json.RawMessage }`. |
| `ClientID`, `Room` | main.go | 48–51 | Readable names for connection ids and room names. |
| `Signal` | main.go | 55–59 | Internal signal routed within a room over a Go channel: `{ sender, type, data }`. |
| `RoomClients`, `Rooms` | main.go | 62–65 | Readable types for the per-room client set and the rooms map. |
| `Client` | main.go | 68–77 | Holds a WebSocket connection, its room, a unique `id`, and `writeMu`. |
| `room` | main.go | 78–86 | Per-room state: client set, signal channel, and quit channel. |
| `Hub` | main.go | 87–91 | Rooms map; one `room` (channel + worker goroutine) per room. |
| `NewHub` | main.go | 93–95 | Constructor: empty rooms map. |
| `newRoom` | main.go | 97–105 | Constructs a room with its signal channel and quit channel. |
| `room.run` | main.go | 107–115 | Consumes signals from the room's channel until `quit` is closed. |
| `room.forward` | main.go | 120–141 | Snapshots recipients (excluding sender) under the room lock, then writes outside the lock. |
| `room.recipientsExcluding` | main.go | 143–153 | Returns a snapshot of room clients excluding the sender (caller holds `mu`). |
| `Hub.Add` | main.go | 155–173 | Puts client into its room; starts the room's signal worker on first use; returns local room size. |
| `Hub.Remove` | main.go | 175–197 | Deletes client from room; stops and deletes the room's worker when empty. |
| `Hub.publish` | main.go | 199–215 | Sends a `Signal` to the room's channel for fan-out; non-blocking, drops if room is closing. |
| `forwardSignal` | main.go | 217–224 | Builds the browser-facing `{type, data}` message from an internal `Signal`. |
| `Client.Write` | main.go | 225–231 | Mutex-serialized `websocket.Write` of text frames. |
| `Client.SendEvent` | main.go | 233–244 | Marshals and sends a server-generated event (`joined`, `peer-present`). |
| `Hub.HandleWebSocket` | main.go | 246–299 | Validates room, accepts connection, sets read limit, adds client, sends `joined`/`peer-joined`/`peer-present`, then runs the read loop; deferred cleanup sends `peer-left`. |
| `Hub.readLoop` | main.go | 300–323 | Reads messages until the connection closes, publishing `offer`/`answer`/`candidate` and ignoring other types. |
| `run` | main.go | 324–342 | Builds the hub, embedded static FS, registers `/ws` and `/`, serves `:8080`. |
| `main` | main.go | 344–348 | Calls `run()` and fatals on error. |
| `newConnectionID` | main.go | 351–359 | Returns a unique per-connection identifier. |
| `staticFS` / `StaticSub` | embed.go | 8–17 | `//go:embed static` and `fs.Sub(staticFS, "static")` for serving embedded assets. |

Every hub method holds its mutex only while inspecting/mutating shared maps; WebSocket writes happen outside the lock to avoid holding `mu` across network I/O. Channel sends are non-blocking from the caller's perspective.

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
