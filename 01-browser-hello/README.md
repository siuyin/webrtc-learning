## Run the application
WebRTC requires a secure browser context. localhost qualifies, so we can use a simple local HTTP server.

From the 01-browser-hello directory:
python3 -m http.server 8000


Open two browser tabs:
- Tab A: http://localhost:8000
- Tab B: http://localhost:8000

Both tabs run exactly the same JavaScript. Their roles are determined by which buttons you press.

## Perform the connection
Follow these steps in order.  
1. Create the offer on Tab A
   
   Click Create Offer.
   
   Watch the hint below **Local offer** — wait for the green **“Gathering complete”** message before copying. The textarea fills in stages as candidates arrive.
   
   Copy the contents of the Local offer textarea.

2. Accept the offer on Tab B
   
   Paste the copied offer into Remote offer.
   
   Click Accept Offer.
   
   Watch the hint below **Local answer** — wait for the green **“Gathering complete”** message before copying. The textarea fills in stages as candidates arrive.
   
   Copy the generated Local answer.

3. Complete negotiation on Tab A
   
   Paste Tab B's answer into Remote answer.
   
   Click Accept Answer.

4. Send a message
   
   Wait for the DataChannel to open.
   
   Type Hello World! in Tab A and click Send.

Expected result  
Tab B should display:
```
Received: Hello World!
```

You can also send a message in the opposite direction.

## Connection flow

```mermaid
sequenceDiagram
    participant A as Browser A
    participant B as Browser B

    A->>A: createDataChannel()
    A->>A: createOffer()
    A->>A: setLocalDescription()
    Note over A: ICE gathering

    A->>B: Copy SDP Offer
    B->>B: setRemoteDescription()
    B->>B: createAnswer()
    B->>B: setLocalDescription()
    Note over B: ICE gathering

    B->>A: Copy SDP Answer
    A->>A: setRemoteDescription()

    Note over A,B: ICE connectivity checks

    A->>B: DataChannel message
    B->>A: DataChannel message
```

## Why the Local offer fills in stages instead of appearing all at once

When you click **Create Offer** on Tab A:

1. `createDataChannel("chat")` → `createOffer()` → `setLocalDescription(offer)` — the browser builds the SDP locally right away.
2. The **Local offer** textarea is filled **immediately** with what the browser has so far, and the hint below it turns amber: `Gathering ICE candidates… 0 so far`.
3. Each time a new ICE candidate (host or STUN) is found, the `icecandidate` event fires and the textarea updates automatically with the growing candidate count. ICE connectivity checks run in the background; `pc.onicegatheringstatechange` logs `gathering` → `complete`.
4. When `iceGatheringState` reaches `complete`, the hint turns green: `✓ Gathering complete (N candidates) — copy this to Peer B.` and the Activity log confirms it.
5. If STUN is slow or blocked, a 1500 ms fallback timeout shows an amber “Still gathering…” message — but the textarea keeps updating in the background, and the green “Gathering complete” hint still appears whenever gathering finishes.

**Accept Offer** works the same way for Tab B’s **Local answer**.

Only copy the textarea into **Remote offer** / **Remote answer** once you see the green **“Gathering complete”** hint; otherwise you paste an incomplete SDP missing candidates.

The fallback timeout does **not** cancel gathering — listeners stay attached, so late STUN candidates are still added to the textarea.


## Code flow in app.js

Both browser tabs load the same `app.js`; which buttons you press determines whether the tab acts as Peer A or Peer B.

### Setup (lines 1–57)

- `status`, `log` DOM refs, and `writeLog(message)` — appends a line to the `#log` element and to `console.log`.
- `pc = new RTCPeerConnection({ iceServers: [{ urls: "stun:stun.l.google.com:19302" }] })` — created once at load; every tab gets its own peer connection.
- `dataChannel` starts `null`. `setupDataChannel(channel)` stores it and wires `onopen` (logs + status "Connected"), `onclose`, and `onmessage` (logs `Received: …`, then `console.log(await pc.getStats())` wrapped in `try/catch`).
- `pc.ondatachannel` — Peer B receives Peer A's channel here and calls `setupDataChannel(event.channel)`.
- `pc.onconnectionstatechange` and `pc.onicegatheringstatechange` log state transitions to the activity log.

### Button handlers

| UI action | Lines | Code path |
|---|---|---|
| **Create Offer** | 60–86 | `createDataChannel("chat")` → `setupDataChannel` → `await pc.createOffer()` → `await pc.setLocalDescription(offer)` → write `JSON.stringify(pc.localDescription)` into `#localOffer` → log → `setHint` → `await watchIceGathering({...})` |
| **Accept Offer** | 89–118 | `JSON.parse(#remoteOffer)` → `await pc.setRemoteDescription(offer)` → `await pc.createAnswer()` → `await pc.setLocalDescription(answer)` → write `pc.localDescription` into `#localAnswer` → log → `setHint` → `await watchIceGathering({...})` |
| **Accept Answer** | 121–133 | `JSON.parse(#remoteAnswer)` → `await pc.setRemoteDescription(answer)` → log "Answer accepted." |
| **Send** | 136–152 | read `#message`; if `!dataChannel` or `readyState !== "open"`, log "DataChannel is not ready."; otherwise `dataChannel.send(message)` → log "Sent: …" → `console.log(await pc.getStats())` wrapped in `try/catch` |

Every handler is wrapped in `try/catch` and reports failures via `writeLog("Error: " + error.message)`.

### `watchIceGathering()` (lines 171–237)

Takes `{ textareaId, hintId, kind, peer, timeoutMs }` (default timeout 1500 ms) and returns a Promise:

- Writes `pc.localDescription` into the target textarea **immediately**, then again on every `icecandidate` event — so candidates stream in as they are gathered.
- On each event, updates the hint below the textarea with the candidate count (`Gathering ICE candidates… N so far`) in amber.
- When `iceGatheringState === "complete"`: removes listeners, sets the hint to green (`✓ Gathering complete (N candidates) — copy this to Peer B.`), logs completion, resolves.
- If no completion after `timeoutMs`: shows an amber “Still gathering…” warning but **keeps listeners attached** — the textarea and green completion message still arrive whenever gathering finishes.

### `countCandidates(sdp)` (lines 155–158) and `setHint(id, text, state)` (lines 160–165)

Small helpers: `countCandidates` counts `a=candidate:` lines in an SDP blob; `setHint` rewrites a hint element and swaps its `.waiting` / `.ready` CSS class.

### Event-driven flow (no button)

- On Peer B, `pc.ondatachannel` fires when Peer A creates the DataChannel; `setupDataChannel` runs there too.
- When the channel opens, `dataChannel.onopen` fires in **both** tabs and sets status to "Connected".
- `dataChannel.onmessage` logs `Received: …` whenever a message arrives from the other tab, then `await`s `pc.getStats()` inside `try/catch` (errors go to `writeLog`).
- State listeners log ICE gathering progress (`gathering` → `complete`) and connection state transitions along the way.

### Inspecting connection stats (`pc.getStats()`)

Both message-related handlers now call `console.log(await pc.getStats())` wrapped in `try/catch`. `getStats()` returns a Promise that resolves to an `RTCStatsReport` — a map of stat objects keyed by ID, covering the connection. The report is printed to the browser **DevTools console**, not the page Activity log, so open DevTools to inspect it.

It runs on **both** ends for every message:
- Receiver tab: inside `dataChannel.onmessage` after logging `Received: …`.
- Sender tab: right after `dataChannel.send(message)`.

Useful entries to look for:
- `type: "data-channel"` — `messagesSent`, `messagesReceived`, `bytesSent`, `bytesReceived`.
- `type: "candidate-pair"` — `currentRoundTripTime`, `nominated`, `availableOutgoingBitrate`.
- `type: "transport"` — DTLS/SRTP transport stats.

If `getStats()` rejects (e.g. the connection isn't established yet), the error is caught and written to the Activity log via `writeLog("Error: " + error.message)`.

This is the same flow shown in the `## Connection flow` sequence diagram; **Create Offer** and **Accept Offer** fill their textareas immediately and then watch `watchIceGathering()` until the green **“Gathering complete”** hint appears (see `## Why the Local offer fills in stages instead of appearing all at once`).
