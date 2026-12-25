# WebRTC Glossary

Definitions of terms used across the `webrtc-learning` chapters. Entries are
grouped by theme and alphabetical within each group. Where a term appears in a
specific exercise, a `See:` note points to that folder.

---

## Core concepts

### WebRTC
**Web Real-Time Communication.** A free, open-source project and collection of
browser APIs that enable real-time audio, video, and arbitrary data exchange
directly between browsers without an intermediary media server. Browsers in two
tabs (or different machines) can talk peer-to-peer once a connection is
negotiated. Each `PeerConnection` links exactly two peers, so WebRTC itself is a
point-to-point system — a fully connected mesh of `n` peers requires **n(n−1)/2**
`PeerConnection`s (e.g. 4 peers → 6 connections, 10 peers → 45). Larger sessions
typically use a media server (SFU/MCU) to avoid this overhead.

### PeerConnection (`RTCPeerConnection`)
The central WebRTC API object. It manages the network path between two peers:
ICE candidate gathering, DTLS/SRTP setup, media and DataChannel handling, and
connection state. Every WebRTC session creates at least one
`RTCPeerConnection` per peer.

### Signaling server
A server peers use to exchange SDP offers/answers and ICE candidates before a
direct path exists. WebRTC does not define a signaling protocol — any channel
(WebSocket, HTTP POST, email, copy-paste) works as long as both peers receive
the other's descriptions.

`02-signaling-go` implements one in Go: `/ws?room=…` broadcasts
`offer` / `answer` / `candidate` JSON to other peers in the same room, and
serves the static UI at `http://localhost:8080/`. Fan-out uses an embedded
NATS server (one loopback NATS per Go process) publishing to a per-room
subject; the browser protocol is unchanged. *See:
[02-signaling-go](./02-signaling-go).*

### NATS
A lightweight publish/subscribe messaging system. In `02-signaling-go` the
NATS server is embedded in the Go binary (`github.com/nats-io/nats-server/v2`)
and used as the internal signaling bus: each room maps to a NATS subject
(`webrtc.<base64url(room)>.signal`), and the Go server publishes `offer`,
`answer`, and `candidate` envelopes there so local peers in the same room
receive them. Embedding keeps the project a single self-contained binary with
no external NATS process; connecting several nodes to a shared NATS server is
the natural path to multi-node signaling. *See: [02-signaling-go](./02-signaling-go).*

### Secure context
A browser execution environment required for WebRTC APIs: `https://` origins
plus `http://localhost`. In chapter `01-browser-hello` you run a local HTTP
server and open `http://localhost:8000`, which qualifies.

### Offer/Answer model
The SDP negotiation dance:
1. Peer A creates an `offer`, sets it as its local description.
2. Peer A sends the offer to Peer B via signaling.
3. Peer B sets it as remote description, creates an `answer`, sets it as local
   description, and sends the answer back.
4. Peer A sets the answer as remote description.
After this, both peers agree on codecs, transport parameters, and media
sections.

`01-browser-hello` performs this manually via copy-paste between tabs.
`02-signaling-go` automates the same exchange over WebSocket through the Go
signaling server, including trickle ICE candidates sent as they arrive. *See:
[01-browser-hello](./01-browser-hello),
[02-signaling-go](./02-signaling-go).*

---

## Signaling & SDP

### SDP (Session Description Protocol)
A text format for describing multimedia sessions — codecs, media types, IP
addresses, ports, transport parameters. WebRTC uses SDP as the payload of
offers and answers (`sessionDescription.type` is `offer` or `answer`). It is
*not* sent over the wire to the remote peer directly; it is exchanged via
signaling.

### Session description
The local or remote SDP held by an `RTCPeerConnection`, exposed as
`pc.localDescription` and `pc.remoteDescription`. Before connection these may
be `null`.

### `createOffer()`
Asks the local `PeerConnection` to generate an SDP offer describing what it can
send/receive and its ICE credentials. Returns a promise resolving to an
`RTCSessionDescriptionInit` object.

### `createAnswer()`
Asks the local `PeerConnection` to generate an SDP answer in response to a
remote offer that has been set with `setRemoteDescription`. The answer must be
compatible with the offer's media sections and codecs.

### `setLocalDescription()`
Applies a locally generated description (offer or answer) to the
`PeerConnection` and kicks off ICE gathering for that description. Called on
both sides during negotiation; *see:
[01-browser-hello](./01-browser-hello),
[02-signaling-go](./02-signaling-go).*

### `setRemoteDescription()`
Applies a description received from the remote peer (offer or answer) to the
`PeerConnection`. This tells the local side what the remote side can do and
prepares ICE connectivity checks; *see:
[01-browser-hello](./01-browser-hello),
[02-signaling-go](./02-signaling-go).*

### m-line (media section)
A line in SDP beginning with `m=` that describes a single media stream — its
type (`audio`, `video`, `application`), transport port, protocol, and formats.
WebRTC DataChannels appear as `m=application`.

### WebSocket
A full-duplex TCP connection from a browser to a server, commonly used as the
signaling channel so the server can push offers/answers/candidates to peers
without polling.

`02-signaling-go` opens `ws://<host>/ws?room=<room>` in `static/app.js`,
sends `{ type, data }` JSON messages, and handles `onopen/onmessage/onclose/onerror`.
The Go side routes on `/ws`, validates the room parameter, and broadcasts to
peers in the same room. *See: [02-signaling-go](./02-signaling-go).*

### Trickle ICE vs. non-trickle ICE
- **Non-trickle:** Wait until all ICE candidates are gathered, then send the
  complete SDP (with all `a=candidate` lines) in one message. Chapter
  `01-browser-hello` does this via `watchIceGathering()`: the textarea fills
  only after the green **“Gathering complete”** hint appears, then is copied
  by hand. *See: [01-browser-hello](./01-browser-hello).*
- **Trickle:** Send the initial SDP without candidates, then send each ICE
  candidate individually as it is discovered. Faster connection setup but more
  signaling messages. `02-signaling-go` does this: `pc.onicecandidate` sends
  `{ type: "candidate", data: event.candidate.toJSON() }` over the WebSocket
  immediately, and candidates arriving before the remote description are
  queued in `pendingCandidates`. *See: [02-signaling-go](./02-signaling-go).*

### `addIceCandidate()`
Applies a remote ICE candidate (carrying an `a=candidate:` line) to the
`PeerConnection`. If `remoteDescription` is not yet set, the candidate must be
buffered until it is. *See: [02-signaling-go](./02-signaling-go).*

### `RTCIceCandidate` / `candidate.toJSON()`
The type of an ICE candidate object produced by `pc.onicecandidate`.
`candidate.toJSON()` serializes it (`candidate`, `sdpMid`, `sdpMLineIndex`,
`usernameFragment`) into a form safe to send over signaling; the receiver
passes the parsed object to `addIceCandidate()`. *See:
[02-signaling-go](./02-signaling-go).*

### Signaling room
A server-side grouping key (in `02-signaling-go`, the `?room=<room>` query
parameter). The hub broadcasts `offer`, `answer`, and `candidate` messages only
to other clients in the same room, so multiple independent WebRTC pairs can
share one signaling server. Room names are base64url encoded before being used
as NATS subjects so characters such as `.`, `*`, and `>` cannot become subject
tokens or wildcards. *See: [02-signaling-go](./02-signaling-go).*

### Candidate queueing (`pendingCandidates`)
Pattern for handling ICE candidates that arrive before `setRemoteDescription()`
has been called: store them in a queue, then drain with `addIceCandidate()`
once negotiation begins (`processPendingCandidates()` in `02-signaling-go`).
*See: [02-signaling-go](./02-signaling-go).*

### Signaling server events
Application-level messages sent by the Go signaling server to coordinate peers
— `joined`, `peer-joined`, `peer-present`, and `peer-left` — distinct from the
`offer` / `answer` / `candidate` messages they relay between clients. *See:
[02-signaling-go](./02-signaling-go).*

---

## NAT traversal & ICE

### NAT (Network Address Translation)
A router function that rewrites private IP/port pairs to a public IP/port so
multiple devices behind one router share a single public address. NAT breaks
direct peer-to-peer connections because a peer's local address is not reachable
from the public internet.

### ICE (Interactive Connectivity Establishment)
The framework WebRTC uses to find the best network path between two peers
despite NATs and firewalls. Each side gathers candidate addresses, exchanges
them via signaling, runs connectivity checks, and selects a working candidate
pair.

### STUN
**Session Traversal Utilities for NAT.** A lightweight protocol where a client
queries a STUN server on the public internet; the server replies with the
client's public IP and port as seen from outside the NAT. Used to gather
"server reflexive" candidates. Example in `01-browser-hello`:
`stun:stun.l.google.com:19302`.

### TURN
**Traversal Using Relays around NAT.** When direct or server-reflexive paths
fail (symmetric NAT, strict firewalls), media is relayed through a TURN server
that both peers can reach. More reliable than STUN but costs bandwidth on the
relay.

### ICE candidate
A possible transport address for a peer, carried in SDP as an `a=candidate:…`
line. Contains IP, port, transport protocol (TCP/UDP), candidate type, and
foundation. Collected during ICE gathering.

`02-signaling-go` serializes each gathered candidate with
`event.candidate.toJSON()`, sends it as `{ type: "candidate", data: … }` over
the WebSocket, and calls `addIceCandidate(msg.data)` on receipt — directly
or via `pendingCandidates` if the remote description is not set yet. *See:
[02-signaling-go](./02-signaling-go).*

### `icecandidate` event
Fired on `RTCPeerConnection` each time a new ICE candidate is gathered;
`event.candidate === null` (end-of-candidates) together with
`iceGatheringState === "complete"` signals the local description is final.
In `01-browser-hello` each event updates the textarea and hint so you can
watch candidates arrive in real time; in `02-signaling-go` each event relays
the candidate over WebSocket immediately. *See:
[01-browser-hello](./01-browser-hello),
[02-signaling-go](./02-signaling-go).*

### Candidate types
- **host** — local LAN address (e.g. `192.168.1.42`).
- **srflx** — server reflexive: public IP/port learned from STUN.
- **prflx** — peer reflexive: learned from the remote peer's connectivity checks.
- **relay** — TURN relay address.

### ICE connectivity checks
STUN-based probes exchanged between candidate pairs after descriptions are set.
The pair that succeeds becomes the active media path.

### STUN/TURN server configuration
Passed to `RTCPeerConnection` as `iceServers`, an array of objects with `urls`
and optional `username`/`credential` for TURN authentication. In
`01-browser-hello`:
```js
{ iceServers: [{ urls: "stun:stun.l.google.com:19302" }] }
```

### `ice-ufrag` / `ice-pwd`
**ICE username fragment** and **ICE password.** Random strings in the SDP used
to authenticate ICE connectivity checks between peers so third parties can't
inject or hijack checks.

---

## Media, DataChannel & transport

### DataChannel (`RTCDataChannel`)
A bidirectional, arbitrary-data channel over WebRTC (built on SCTP over DTLS).
Reliable or unreliable, ordered or unordered. Created with
`pc.createDataChannel("label")`; the remote peer receives it via
`pc.ondatachannel`. Both `01-browser-hello` and `02-signaling-go` create a
`chat` DataChannel for exchanging text messages. *See:
[01-browser-hello](./01-browser-hello),
[02-signaling-go](./02-signaling-go).*

### MediaStream and MediaStreamTrack
A `MediaStream` is a group of `MediaStreamTrack`s (audio or video). Tracks are
added to a `PeerConnection` so they are sent to the remote peer, and received
tracks surface via `pc.ontrack`.

### `getUserMedia()`
Browser API (`navigator.mediaDevices.getUserMedia`) that asks the user for
camera/microphone permission and returns a `MediaStream` from local devices.

### Codec
An encoder/decoder for audio or video (e.g. Opus, VP8, VP9, AV1, H.264). The
offer/answer exchange negotiates a mutually supported codec per media section.

### RTP / SRTP
**Real-time Transport Protocol** carries media; **Secure RTP** encrypts it.
WebRTC always uses SRTP (keys negotiated via DTLS).

### DTLS and DTLS fingerprint
**Datagram Transport Layer Security** secures the WebRTC transport and
negotiates SRTP keys. The SDP contains an `a=fingerprint` line (typically
SHA-256 of the certificate) that peers verify during the DTLS handshake to
prevent man-in-the-middle attacks.

### SCTP
**Stream Control Transmission Protocol.** The protocol underneath WebRTC
DataChannels, running over DTLS. Provides reliable and unreliable message
delivery.

---

## States

### `signalingState`
Tracks the offer/answer exchange progress on a `PeerConnection`:
`stable`, `have-local-offer`, `have-remote-offer`, `have-local-pranswer`,
`have-remote-pranswer`, `closed`. Starts `stable`, moves through the offer/
answer dance, returns to `stable` once complete.

### `iceGatheringState`
Tracks ICE candidate gathering: `new`, `gathering`, `complete`. In
`01-browser-hello` the `onicegatheringstatechange` handler logs these and
`watchIceGathering()` waits for `complete`; `02-signaling-go` does not wait
for `complete` before sending the SDP — candidates are trickled immediately
instead. *See:
[01-browser-hello](./01-browser-hello),
[02-signaling-go](./02-signaling-go).*

### `iceConnectionState`
Tracks the ICE connectivity check progress: `new`, `checking`, `connected`,
`completed`, `disconnected`, `failed`, `closed`. `connected` means a working
candidate pair was found; `completed` means all checks finished.

### `connectionState`
Aggregate `PeerConnection` state combining signaling and ICE: `new`,
`connecting`, `connected`, `disconnected`, `failed`, `closed`. The
`onconnectionstatechange` handler in `01-browser-hello` logs transitions;
`02-signaling-go` updates the `rtcStatus` span and logs transitions as well.
*See:
[01-browser-hello](./01-browser-hello),
[02-signaling-go](./02-signaling-go).*

---

## How to use this glossary

Read entries as you work through each chapter. When a term first appears in an
exercise, its `See:` note tells you which folder contains the live code.
Terms without a `See:` note are background concepts referenced across multiple
chapters.