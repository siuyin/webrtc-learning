# Adding Audio and Video

This chapter turns the signaling app from `03-signaling-rust` into a one-to-one audio/video call.

The signaling server did not change. Every Rust module (`hub`, `signal`, `web`, `assets`) and every message type (`joined`, `peer-present`, `offer`, `answer`, `candidate`) is identical to `03`. What changed is the browser: instead of opening a `RTCDataChannel` and exchanging text, each peer now opens a camera and microphone, adds those tracks to the `RTCPeerConnection`, and renders the remote peer's media in a `<video>` element.

Read this chapter if you want to understand:

- how media tracks get into an SDP offer,
- how remote tracks surface via `ontrack`,
- how local preview and hang-up work,
- what breaks when you move from manual offer creation to automatic offer creation.

## Prerequisites

You should be comfortable with `03-signaling-rust` (or `02-signaling-go`) before starting here:

- opening a WebSocket signaling connection,
- creating an `RTCPeerConnection` with STUN,
- offer/answer with `setLocalDescription` and `setRemoteDescription`,
- trickle ICE and candidate queueing when a candidate arrives before remote SDP,
- `createDataChannel` / `ondatachannel` for text messaging.

You also need a browser that supports `navigator.mediaDevices.getUserMedia`, which is every modern browser, but camera/microphone access requires a secure context — `localhost` qualifies.

## 03 vs 04 at a glance

| | `03-signaling-rust/static/app.js` | `04-audio-video/static/app.js` |
|---|---|---|
| Purpose | Exchange text over a DataChannel | Send camera and microphone media |
| Media APIs | None | `getUserMedia()`, `addTrack()`, `ontrack` |
| Local preview | None | `<video id="localVideo">` with `srcObject` |
| Remote content | `ondatachannel` → `setupDataChannel()` | `ontrack` → `<video id="remoteVideo">` |
| Negotiation trigger | Manual **Create Offer** button | Automatic after camera start + peer presence |
| Negotiation payload | `m=application` (DataChannel) | `m=audio` + `m=video` media lines |
| DataChannel chat | Yes (`dataChannel.send()`) | Removed |
| Activity log | Detailed `#log` element | Removed; status is one `#status` element |
| Cleanup | None | Hang Up button stops tracks and closes the peer connection |
| Socket handler | One large `ws.onmessage` switch | `handleSignalingMessage()` plus small named handlers |
| Lines of code | 231 | 347 |

The most important conceptual shift: **03 negotiates a DataChannel; 04 negotiates media.** Everything else — STUN, ICE candidates, offer/answer, signaling relay — works the same way.

## Signaling plane vs media plane

Before reading the code, keep two planes separate in your mind.

```mermaid
flowchart LR
    subgraph Signaling["Signaling plane — relayed"]
        S[Rust signaling server]
    end

    A[Browser A] <-->|"offer / answer / ICE candidates"| S
    S <-->|"offer / answer / ICE candidates"| B[Browser B]

    A ==>|"SRTP audio + video (direct)"| B

    style Signaling fill:#f5f5f5
```

- **Signaling plane.** The peers never talk directly for SDP or ICE. Both tabs connect to the same room on the WebSocket server, which relays `offer`, `answer`, and `candidate` messages. This is exactly `03`.
- **Media plane.** Once ICE connectivity checks succeed, browsers send audio and video to each other directly over SRTP. The signaling server never sees media bytes.

In `03`, the only thing that crossed the media plane was DataChannel text (SCTP over DTLS). In `04`, the media plane carries real-time audio and video tracks. The SDP offer therefore contains `m=audio` and `m=video` media descriptions instead of just `m=application`.

## HTML changes

`04-audio-video/static/index.html` replaces the log-and-chat UI with video elements and media controls:

```html
<button id="connectButton">Connect</button>
<button id="startButton" disabled>Start Camera</button>
<button id="hangupButton" disabled>Hang Up</button>

<p id="status">Disconnected</p>

<div class="videos">
  <div>
    <h3>Local Video</h3>
    <video id="localVideo" autoplay muted playsinline></video>
  </div>
  <div>
    <h3>Remote Video</h3>
    <video id="remoteVideo" autoplay playsinline></video>
  </div>
</div>
```

- **`connectButton`** — same job as `03`'s Connect: opens the WebSocket to the room.
- **`startButton`** — new. Starts the camera and microphone, creates the peer connection, and adds local tracks.
- **`hangupButton`** — new. Stops all local tracks, clears both videos, closes the peer connection.
- **`localVideo`** — local camera preview. `muted` is essential: without it, the local video's audio output would cause feedback when the remote audio is also playing.
- **`remoteVideo`** — the remote peer's camera and microphone.
- **`#status`** — one-line human-readable status. The detailed `#log` from `03` is gone; diagnostic output now goes mostly to `console.log`.

The DataChannel chat input and **Send** button are removed because this chapter focuses on media, not text.

## app.js walkthrough in call order

`04-audio-video/static/app.js` is 347 lines organized into ten numbered sections. Here is each section, what changed from `03`, and why it matters.

### 1. Connect to the signaling server

`03` built the WebSocket URL conditionally (`wss:` on HTTPS, `ws:` otherwise). `04` hardcodes `ws://`:

```js
// 04 (line 43–45)
ws = new WebSocket(
  `ws://${location.host}/ws?room=${encodeURIComponent(room)}`
);
```

`localhost` is a secure context so plain `ws` works locally, but this would break on a real HTTPS deployment. `03`'s protocol sniffing is the more robust pattern.

`ws.onopen` enables **Start Camera** (instead of **Create Offer**), because media capture must happen before any offer can be created.

### 2. Start local camera and microphone

This is the biggest new block, triggered by **Start Camera**:

```js
// 04 (lines 75–105)
startButton.onclick = async () => {
  try {
    localStream = await navigator.mediaDevices.getUserMedia({
      audio: true,
      video: true
    });

    localVideo.srcObject = localStream;

    await createPeerConnection();

    // Add local media tracks to the peer connection.
    for (const track of localStream.getTracks()) {
      pc.addTrack(track, localStream);
    }

    startButton.disabled = true;
    hangupButton.disabled = false;
    setStatus("Camera and microphone ready");

    if (peerPresent) {
      await createOffer();
    }
  } catch (error) {
    console.error(error);
    setStatus("Unable to start media: " + error.message);
  }
};
```

What happens, in order:

1. `getUserMedia({ audio: true, video: true })` asks the browser for camera and microphone permission. If the user denies it, or no device exists, the `catch` runs and the call never starts.
2. `localVideo.srcObject = localStream` shows the local camera preview immediately.
3. `createPeerConnection()` builds the `RTCPeerConnection`.
4. `pc.addTrack(track, localStream)` attaches every track from the stream to the peer connection. **This is what puts audio and video into the SDP offer.** Without `addTrack`, the offer would contain no media lines and nothing would ever appear in `remoteVideo`.
5. If the other peer is already in the room, `createOffer()` starts negotiation automatically. There is no **Create Offer** button.

### 3. Create the peer connection

`04` pulls `rtcConfig` into a top-level constant and creates the connection lazily:

```js
// 04 (lines 111–145)
async function createPeerConnection() {
  if (pc) {
    return;
  }

  pc = new RTCPeerConnection(rtcConfig);

  pc.onicecandidate = (event) => {
    if (event.candidate) {
      sendSignal({ type: "candidate", data: event.candidate });
    }
  };

  pc.ontrack = (event) => {
    console.log("Remote track received:", event.track.kind);
    if (event.streams[0]) {
      remoteVideo.srcObject = event.streams[0];
    }
  };

  pc.onconnectionstatechange = () => {
    console.log("Connection state:", pc.connectionState);
    setStatus("WebRTC: " + pc.connectionState);
  };

  pc.oniceconnectionstatechange = () => {
    console.log("ICE state:", pc.iceConnectionState);
  };
}
```

Changes from `03`:

- `pc.ontrack` replaces `pc.ondatachannel`. When the remote peer adds tracks and they are negotiated, the browser fires `ontrack`. `event.streams[0]` is the `MediaStream` the remote peer passed to `addTrack`; assigning it to `remoteVideo.srcObject` plays the remote camera and microphone.
- `sendSignal` now takes a pre-built object (`{ type, data }`) instead of separate `type` and `data` arguments.

### 4. Create and send the SDP offer

```js
// 04 (lines 151–173)
async function createOffer() {
  if (!pc || makingOffer) {
    return;
  }

  try {
    makingOffer = true;

    const offer = await pc.createOffer();
    await pc.setLocalDescription(offer);

    sendSignal({ type: "offer", data: pc.localDescription });
  } catch (error) {
    console.error("Offer error:", error);
  } finally {
    makingOffer = false;
  }
}
```

`03` created the DataChannel before `createOffer`; `04` has already added media tracks by the time `createOffer` runs, so the offer now contains `m=audio` and `m=video`. The `makingOffer` flag prevents overlapping offer creation — important now that offers fire automatically instead of from a button the user presses deliberately.

### 5. Handle signaling messages

`03` had one `switch` inside `ws.onmessage`. `04` dispatches to small named handlers:

```js
// 04 (lines 179–221)
async function handleSignalingMessage(message) {
  switch (message.type) {
    case "joined":      setStatus("Joined room"); break;
    case "peer-joined": peerPresent = true; setStatus("Another peer joined"); break;
    case "peer-present":
      peerPresent = true;
      setStatus("Another peer is already present");
      if (localStream && !pc?.localDescription) {
        await createOffer();
      }
      break;
    case "peer-left":
      peerPresent = false;
      closePeerConnection();
      setStatus("Other peer left");
      break;
    case "offer":   await handleOffer(message.data); break;
    case "answer":  await handleAnswer(message.data); break;
    case "candidate": await handleCandidate(message.data); break;
  }
}
```

All five `03` message types still exist. The difference is structure: each case is now one or two lines delegating to a focused function, which makes the media-specific logic easier to follow.

### 6. Handle an incoming SDP offer

```js
// 04 (lines 227–254)
async function handleOffer(offer) {
  if (!localStream) {
    setStatus("Incoming call: start your camera first");
    return;
  }

  await createPeerConnection();

  if (pc.getSenders().length === 0) {
    for (const track of localStream.getTracks()) {
      pc.addTrack(track, localStream);
    }
  }

  await pc.setRemoteDescription(offer);

  const answer = await pc.createAnswer();
  await pc.setLocalDescription(answer);

  sendSignal({ type: "answer", data: pc.localDescription });

  await processPendingCandidates();
}
```

Compare with `03` (lines 143–157): `03` answered immediately because media was never involved. `04` must refuse or defer an offer if the callee has not started its camera — otherwise there are no local tracks to answer with, and the negotiated session would have no media in that direction. `getSenders().length === 0` guards against adding tracks twice if this function is reached more than once.

`processPendingCandidates()` now runs **after** sending the answer rather than before it. This is valid because `setRemoteDescription(answer)` has already installed the remote description, so queued candidates can be applied immediately.

### 7. Handle an incoming SDP answer

```js
// 04 (lines 260–268)
async function handleAnswer(answer) {
  if (!pc) {
    return;
  }

  await pc.setRemoteDescription(answer);
  await processPendingCandidates();
}
```

Same shape as `03`. Once the answer is installed, both sides have each other's media descriptions and ICE candidates can complete the direct connection.

### 8. Handle an incoming ICE candidate

```js
// 04 (lines 274–290)
async function handleCandidate(candidate) {
  if (!pc) {
    pendingCandidates.push(candidate);
    return;
  }

  if (!pc.remoteDescription) {
    pendingCandidates.push(candidate);
    return;
  }

  try {
    await pc.addIceCandidate(candidate);
  } catch (error) {
    console.error("ICE candidate error:", error);
  }
}
```

`03` queued only when `!pc.remoteDescription`. `04` also queues when `pc` does not exist yet (a candidate can arrive before the callee has even created its peer connection). `processPendingCandidates` drains the queue after any `setRemoteDescription` call.

### 9. Send signaling messages

```js
// 04 (lines 309–313)
function sendSignal(message) {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify(message));
  }
}
```

`03`'s `sendSignal(type, data)` built the object inside; `04`'s caller builds it. Functionally identical.

### 10. Hang up

`03` had no cleanup at all. `04` adds:

```js
// 04 (lines 319–344)
hangupButton.onclick = () => {
  closePeerConnection();

  if (localStream) {
    localStream.getTracks().forEach(track => track.stop());
    localStream = null;
  }

  localVideo.srcObject = null;
  startButton.disabled = false;
  hangupButton.disabled = true;
  setStatus("Call ended");
};

function closePeerConnection() {
  if (pc) {
    pc.close();
    pc = null;
  }
  remoteVideo.srcObject = null;
  pendingCandidates = [];
  makingOffer = false;
}
```

- `track.stop()` releases the camera and microphone hardware (the browser's indicator light should go off).
- `pc.close()` tears down ICE, DTLS, and SRTP.
- `pendingCandidates = []` and `makingOffer = false` reset state so the same tab can start a new call.

Note that hang-up is local-only: it does not send a message to the peer. The other side learns about it through `connectionstatechange` or ICE failure, not through a signaling message.

## Sequence diagram

This is the reliable happy path with two tabs:

```mermaid
sequenceDiagram
    participant A as Tab A
    participant S as Rust Signaling Server
    participant B as Tab B

    A->>S: ws connect, room=demo
    S->>A: joined
    A->>A: getUserMedia → localVideo
    A->>A: createPeerConnection + addTrack

    B->>S: ws connect, room=demo
    S->>B: peer-present
    S->>A: peer-joined

    B->>B: getUserMedia → localVideo
    B->>B: createPeerConnection + addTrack
    B->>B: createOffer (has m=audio, m=video)
    B->>S: offer (relay)
    S->>A: offer

    A->>A: setRemoteDescription(offer)
    A->>A: addTrack (if not already)
    A->>A: createAnswer
    A->>A: setLocalDescription(answer)
    A->>S: answer (relay)
    S->>B: answer

    B->>A: setRemoteDescription(answer)

    loop ICE candidates (trickle)
        A->>S: candidate
        S->>B: candidate (relay)
        B->>S: candidate
        S->>A: candidate (relay)
    end

    Note over A,B: ICE connectivity checks succeed
    A->>B: ontrack → remoteVideo plays
    B->>A: ontrack → remoteVideo plays
```

A and B run identical JavaScript; their roles are decided by which tab starts its camera second and therefore sends the offer.

## Running it

Build and run the server exactly as in `03`:

```sh
cargo run
```

Open two tabs on `http://localhost:8080`, both using the same room name (default `demo`).

Reliable order for a first successful call:

1. Tab A: Connect → Start Camera.
2. Tab B: Connect → Start Camera. (Tab B sees `peer-present` and sends the offer.)
3. Both: wait for `WebRTC: connected` and for remote video to appear.
4. Either: Hang Up.

**Why this order matters.** `handleOffer()` returns early if `!localStream`. If Tab B starts its camera and sends an offer before Tab A has started its camera, Tab A drops the offer ("Incoming call: start your camera first"). Tab B is left waiting with no answer. Start media on both sides before expecting negotiation to complete.

### Media sanity check first

If you see no local video at all, the problem is usually camera permissions, not WebRTC. Open `test/media-test.html` directly in the browser and click **Start camera**. It exercises only `getUserMedia` and `srcObject`, with no signaling server involved. Fix permission or device issues there before debugging the full call.

## Code comparison: 03 → 04

| `03` pattern | `04` replacement | Why |
|---|---|---|
| `setupDataChannel(channel)` | removed | No text DataChannel in this chapter |
| `pc.ondatachannel = ...` | `pc.ontrack = ...` | Remote media replaces remote text |
| `createDataChannel("chat")` | `getUserMedia(...)` then `pc.addTrack(...)` | Media tracks must exist before the offer |
| `dataChannel.send(message)` | removed | Media flows automatically over SRTP once negotiated |
| **Create Offer** button | **Start Camera** button + automatic `createOffer()` | Offer now depends on local media being ready |
| `ws.onmessage` inline `switch` | `handleSignalingMessage()` + `handleOffer/Answer/Candidate` | Separated concerns for readability |
| No cleanup | Hang Up: stop tracks, `pc.close()`, reset state | Camera/microphone are real hardware; release them |
| `sendSignal("offer", pc.localDescription)` | `sendSignal({ type: "offer", data: pc.localDescription })` | Caller builds the message object |

## Caveats and exercises

This is a teaching implementation, not a production video app. Know the limitations:

1. **No perfect-negotiation or glare handling.** `makingOffer` only stops overlapping `createOffer()` calls. If both sides offer at the same time, `handleOffer` does not inspect `signalingState`, so simultaneous offers can fail or leave one side in `have-local-offer`. Production apps use "rollback" or restart ICE.

2. **No offer queue.** An offer that arrives before `localStream` is ready is dropped, not queued. If you want any tab order to work, buffer incoming offers and process them after Start Camera.

3. **Hang-up is local-only.** No `peer-left` or custom message is sent to the peer. The remote tab only discovers the call ended through connection-state or ICE failure.

4. **Local tracks are not stopped on `peer-left`.** When the remote peer leaves, `closePeerConnection()` runs but `localStream` keeps going, so your camera stays active. Stop tracks there if you want the camera to release when the call ends.

5. **Hardcoded `ws://`.** `03` derived `wss:` from `location.protocol`; `04` does not. Use `wss` behind HTTPS in production.

6. **No renegotiation.** Tracks are added once at call start. Adding a screen share, toggling video off, or changing resolution later requires `onnegotiationneeded` and a new offer/answer round.

### Suggested exercises

Each one targets a real gap above:

1. **Make any start order work.** When `handleOffer` sees `!localStream`, store the offer in a variable. When Start Camera finishes and the stored offer exists, run the answer path against it. Verify by starting Tab A's camera after Tab B has already offered.
2. **Stop local media when the peer leaves.** In the `peer-left` case, call the same track-stopping logic as Hang Up. Verify the browser's camera indicator light goes off.
3. **Send hang-up over signaling.** Add a `"bye"` message type, send it in Hang Up, and close the peer connection when the other tab receives it. Verify both tabs show "Call ended" without refreshing.
4. **Restore protocol sniffing.** Make `04` build `wss://` when the page is loaded over HTTPS, matching `03`'s approach.

## What you learned

By the end of this chapter you should be able to:

- capture camera and microphone with `getUserMedia`,
- attach tracks to an `RTCPeerConnection` with `addTrack`,
- render remote tracks with `ontrack` and `remoteVideo.srcObject`,
- explain why an offer now carries `m=audio` and `m=video`,
- manage the call lifecycle: start media, negotiate, render, and clean up on hang-up,
- contrast the signaling plane (SDP/ICE via WebSocket) with the media plane (audio/video directly between browsers).

The signaling machinery — rooms, offer/answer, trickle ICE, candidate queueing — is unchanged from `03`. Only the payload being negotiated changed, from a text DataChannel to real-time audio and video.
