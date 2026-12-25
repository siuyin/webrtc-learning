## Run the application

WebRTC requires a secure browser context. `localhost` qualifies, so no HTTPS certificate is needed locally.

From the `03-signaling-rust` directory:

cargo run

First run downloads the dependencies:

axum v0.8 (ws)
tokio v1 (full)
serde
include_dir v0.7 (embedded static assets)
serde_json
futures-util v0.3

The Rust server:

- Serves the static UI (compiled into the binary) at `http://localhost:8080/`.
- Exposes WebSocket signaling at `ws://localhost:8080/ws?room=<room>`.
- Listens on `0.0.0.0:8080` (check the terminal output for `Rust signaling server listening on :8080`).
- Runs an in-memory signaling hub; no external process is required.

Static assets are embedded at compile time with `include_dir`, so the binary runs from **any** directory — no `./static` folder needed at runtime.

Open two browser tabs:

- Tab A: http://localhost:8080
- Tab B: http://localhost:8080

Both tabs run exactly the same JavaScript. Their roles are determined by which actions you take (offer vs. answer), and they are paired through the room name.

## Perform the connection

Follow these steps in order.

1. Join the same room on both tabs

   - Enter a room name (default `demo`) in the Room input — use the same value on both tabs.
   - Click Connect to Server on each tab.
   - Expected: the Activity log shows `Connected to Rust signaling server`, Server status shows `Connected`.
   - First tab to join: log shows `Joined signaling room`.
   - Second tab to join: first tab sees `Another peer joined`; second tab sees `Another peer is already in the room`.
   - **Create Offer** becomes enabled on both tabs once at least two peers are present.

2. Negotiate the WebRTC connection automatically

   - Click **Create Offer** on Tab A.
   - Tab A: `Sent SDP offer` — offer and trickle ICE candidates are relayed through the Rust server to Tab B.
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
    participant S as Rust Signaling Server
    participant B as Browser B

    A->>S: ws connect, room=demo
    S->>A: joined
    B->>S: ws connect, room=demo
    S->>B: peer-present
    S->>N: broadcast peer-joined to A
    N->>A: peer-joined (relay)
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

Unlike `01-browser-hello`, where you copy-paste SDP blobs between tabs by hand, this chapter automates signaling through the Rust server:

- **Room-scoped relay.** Clients connect to `/ws?room=<room>` (room must be 1–64 bytes). The hub forwards `offer`, `answer`, and `candidate` messages only to other clients in the same room. Unknown message types are ignored.
- **In-memory hub.** A `Mutex<HashMap<String, HashMap<u64, mpsc::UnboundedSender<String>>>>` maps each room to its connected clients, each with a unique `u64` client id and an outgoing `mpsc::unbounded_channel`. `broadcast` clones sender handles under the lock and sends outside the lock, skipping the originating client.
- **Raw forwarding.** The server forwards the client's JSON text unchanged, so the browser receives exactly `{"type":"offer","data":{...}}` — no intermediate envelope, so there is no double-wrapping risk.
- **Lifecycle events.** The server sends `joined`, `peer-joined`, `peer-present`, and `peer-left` as `{"type": "..."}` messages with no `data` field; the client reads `msg.type` only for these.
- **WebSocket handling.** `sendSignal()` serializes `{ type, data }` JSON; close/error frames break the read/write loop; binary, ping, and pong frames are ignored.
- **Trickle ICE.** As soon as `pc.onicecandidate` fires, the local tab sends `{ type: "candidate", data: event.candidate.toJSON() }` to the server. Candidates are relayed immediately rather than waiting for ICE gathering to finish — this is the real trickle-ICE example (01 still waits for “Gathering complete” before copying).
- **Candidate queueing.** A remote candidate can arrive before `pc.remoteDescription` is set. Incoming candidates are queued in `pendingCandidates`, and `processPendingCandidates()` drains them right after `setRemoteDescription(offer/answer)` completes.

## Code flow in src/main.rs

| Component | Lines | Purpose |
|---|---|---|
| `Hub` | 28–31 | `Mutex` over rooms map + `AtomicU64` client id counter |
| `Hub::new` | 34–39 | Constructor: empty rooms, id starting at 1 |
| `Hub::next_id` | 41–43 | Allocate the next client id (relaxed atomic) |
| `Hub::add` | 46–61 | Insert client into its room; return number of peers |
| `Hub::remove` | 64–74 | Remove client; drop the room entry when empty |
| `Hub::broadcast` | 77–102 | Clone recipient senders under the lock, then send the message to every room member except `sender_id` |
| `Hub::send_event` | 105–115 | Send `{"type": event}` to one client |
| `ConnectParams` | 122–125 | Deserialize `?room=<room>` query |
| `websocket_handler` | 127–144 | Validate room length (1–64 bytes, else HTTP 400); upgrade WebSocket |
| `handle_socket` | 150–273 | Register client, send `joined`/`peer-present`/`peer-joined`, `tokio::select!` loop over incoming frames and outgoing channel, cleanup + `peer-left` |
| `main` | 279–299 | Router (`/ws`, `static_handler` fallback serving embedded assets), bind `0.0.0.0:8080`, serve |

Every client gets its own writer task: outgoing messages are pushed into an `mpsc::unbounded_channel` by `broadcast`/`send_event`, and a single task drains it onto the split WebSocket sender half, so no locking is needed around WS writes.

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

## Differences from 02-signaling-go

| | 02-signaling-go | 03-signaling-rust |
|---|---|---|
| Language/framework | Go + `coder/websocket` v1.8.17 | Rust 2024 + `axum 0.8` (`ws`) |
| Signaling bus | Embedded NATS (`nats-server/v2` + `nats.go`), per-room subject `webrtc.<base64url(room)>.signal` | In-memory `Hub` with per-client `mpsc` channels |
| Room fan-out | NATS publish/subscribe; sender filtered by `Envelope.Sender` | `broadcast` clones senders under lock, skips `sender_id` |
| Forwarded payload | `Envelope.Data` (inner payload); earlier double-wrap bug fixed by passing `msg.Data` not whole `data` | Original client JSON text forwarded unchanged — no double-wrap possible |
| Static assets | `//go:embed static`, served via `fs.Sub` (binary runs from any dir) | `include_dir` v0.7 compiled into the binary (binary runs from any dir) |
| Binary | Single self-contained Go binary | Rust binary; cargo build artifacts live in `target/` |
| ICE model | Trickle ICE | Trickle ICE |
| UI flow | Connect to room → Create Offer → send | Connect to room → Create Offer → send |
| Room concept | `?room=<room>` scopes which peers exchange messages | `?room=<room>` scopes which peers exchange messages |
| Binary scope | Runnable from any directory | Runnable from any directory (assets embedded at compile time) |