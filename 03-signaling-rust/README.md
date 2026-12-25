## Build and run

WebRTC requires a secure browser context. `localhost` qualifies, so no HTTPS certificate is needed locally.

Run all commands from the `03-signaling-rust` directory. Static assets are embedded at compile time with `include_dir`, so the binary runs from **any** directory — no `./static` folder needed at runtime.

### Debug build

```sh
cargo run
```
or, to build then run the binary directly:

```sh
cargo build
./target/debug/signaling-rust   # run from any directory
```

First run downloads the dependencies:

axum v0.8 (ws)
tokio v1 (full)
serde
include_dir v0.7 (embedded static assets)
serde_json
futures-util v0.3
http, http-body-util, tower (dev-dependencies, used by router tests)

### Release build

```sh
cargo build --release
./target/release/signaling-rust   # run from any directory
```

### Static release build (Linux amd64, static-pie)

Produces a statically linked binary that has no dynamic libc dependency:

```sh
RUSTFLAGS="-C target-feature=+crt-static" cargo build --release --target x86_64-unknown-linux-gnu
./target/x86_64-unknown-linux-gnu/release/signaling-rust   # run from any directory
```

You can verify the result with `file target/x86_64-unknown-linux-gnu/release/signaling-rust`.

### Tests

```sh
cargo test
cargo test --release
```

For the static target:

```sh
RUSTFLAGS="-C target-feature=+crt-static" cargo test --release --target x86_64-unknown-linux-gnu
```

`cargo test` runs **32** unit tests across the four modules: `assets.rs` (6), `hub.rs` (8), `signal.rs` (11), `web.rs` (7). None require a bound port — router tests drive `app` directly with synthetic requests.

The Rust server:

- Serves the static UI (compiled into the binary) at `http://localhost:8080/`.
- Exposes WebSocket signaling at `ws://localhost:8080/ws?room=<room>`.
- Listens on `0.0.0.0:8080` (check the terminal output for `Rust signaling server listening on :8080`).
- Runs an in-memory signaling hub; no external process is required.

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

Unlike `01-browser-hello`, where you copy-paste SDP blobs between tabs by hand, this chapter automates signaling through the Rust server:

- **Room-scoped relay.** Clients connect to `/ws?room=<room>` (room must be 1–64 bytes). The hub forwards `offer`, `answer`, and `candidate` messages only to other clients in the same room. Unknown message types are ignored.
- **In-memory hub.** `src/hub.rs` holds `Hub` with `rooms: Mutex<Rooms>` and `next_client_id: AtomicU64`. Type aliases `ClientId` (`u64`), `Sender` (`mpsc::UnboundedSender<String>`), `RoomClients`, and `Rooms` live in `src/hub.rs` (lines 11–14). `recipients` snapshots cloned sender handles under the lock and `broadcast` sends outside the lock, skipping the originating client.
- **Raw forwarding.** The server forwards the client's JSON text unchanged, so the browser receives exactly `{"type":"offer","data":{...}}` — no intermediate envelope, so there is no double-wrapping risk.
- **Lifecycle events.** The server sends `joined`, `peer-joined`, `peer-present`, and `peer-left` as `{"type": "..."}` messages with no `data` field; the client reads `msg.type` only for these.
- **WebSocket handling.** `sendSignal()` serializes `{ type, data }` JSON; close/error frames break the read/write loop; binary, ping, and pong frames are ignored.
- **Trickle ICE.** As soon as `pc.onicecandidate` fires, the local tab sends `{ type: "candidate", data: event.candidate.toJSON() }` to the server. Candidates are relayed immediately rather than waiting for ICE gathering to finish — this is the real trickle-ICE example (01 still waits for “Gathering complete” before copying).
- **Candidate queueing.** A remote candidate can arrive before `pc.remoteDescription` is set. Incoming candidates are queued in `pendingCandidates`, and `processPendingCandidates()` drains them right after `setRemoteDescription(offer/answer)` completes.

## Code flow

| Module | Purpose |
|---|---|
| `src/lib.rs` | Module declarations: `hub`, `signal`, `web`, `assets`. |
| `src/hub.rs` | In-memory signaling hub: `ClientId`, `Sender`, `Rooms` type aliases; `Hub` with `add`/`remove`/`recipients`/`broadcast`/`send_event`. Room-scoped relay, skipping the sender. |
| `src/signal.rs` | `Signal`, `Flow`, `classify()`, `handle_frame()`: classify JSON frames (`Relay` for `offer`/`answer`/`candidate`, `Unsupported` otherwise) and handle one incoming WebSocket frame. |
| `src/web.rs` | `ConnectParams`, `validate_room()`, `websocket_handler()`, `handle_socket()`, `app()`: HTTP/WebSocket layer; room validation (1–64 bytes, else 400), client lifecycle, read/write select loop, router build. |
| `src/assets.rs` | Embedded static assets (`include_dir!("static")`), `content_type()`, `static_handler()` serving `index.html` fallback and 404s. |
| `src/main.rs` | Entry point: build `Hub`, build `app`, bind `0.0.0.0:8080`, serve. (~15 lines; no protocol logic). |

Each client connection runs one `tokio::select!` task (`web.rs:handle_socket`) over the split WebSocket receiver and its per-client `mpsc::unbounded_channel`. Outgoing messages are queued by `broadcast`/`send_event` and drained onto the split WebSocket sender half by that same task, so no lock is held around WebSocket writes.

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
| Binary | Single self-contained Go binary | Rust binary built with `cargo build` / `cargo build --release`; build artifacts live in `target/` (git-ignored). Static release build supported via `--target x86_64-unknown-linux-gnu` with `+crt-static`. |
| ICE model | Trickle ICE | Trickle ICE |
| UI flow | Connect to room → Create Offer → send | Connect to room → Create Offer → send |
| Room concept | `?room=<room>` scopes which peers exchange messages | `?room=<room>` scopes which peers exchange messages |
| Binary scope | Runnable from any directory | Runnable from any directory (assets embedded at compile time) |