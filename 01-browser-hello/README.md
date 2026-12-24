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
   
   Copy the contents of the Local offer textarea.

2. Accept the offer on Tab B
   
   Paste the copied offer into Remote offer.
   
   Click Accept Offer.
   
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

## Why "Create Offer" does not respond immediately

When you click **Create Offer** on Tab A, the button handler runs several steps before anything appears in the **Local offer** textarea:

1. `createDataChannel("chat")` — creates the DataChannel on Peer A. Because a channel now exists, the SDP will contain an `m=application` section.
2. `createOffer()` — asynchronously builds the SDP offer: codecs, DTLS fingerprints, ICE username/password (ufrag/pwd), and the DataChannel section.
3. `setLocalDescription(offer)` — applies the offer locally and starts **ICE gathering** in the background. The browser contacts `stun:stun.l.google.com:19302` to discover candidate addresses.
4. `waitForIceGathering()` — waits until `iceGatheringState === "complete"`. As candidates arrive, `a=candidate:...` lines are inserted into the SDP.

Only after ICE gathering completes does the code run:

```js
document.getElementById("localOffer").value =
  JSON.stringify(pc.localDescription);
writeLog("Offer created. Copy it to Peer B.");
```

So the textarea stays empty during the STUN round trip. If STUN is slow or blocked, gathering can take several seconds until the browser's timeout, making it look stuck. Check the Activity log and DevTools console for `ICE gathering:` state changes and any `Error:` line.

**Accept Offer** on Tab B pauses the same way because it also waits for ICE gathering before filling the **Local answer** textarea.

Possible improvements to make it feel immediate:
- Log "Creating offer…" and set status to "Gathering ICE…" at the very start of the handler.
- Write the offer into the textarea right after `setLocalDescription`, then refresh it as ICE candidates arrive (trickle ICE).
- Add a timeout to `waitForIceGathering()` so a blocked STUN server cannot stall the button forever.
- Add UI text such as "Gathering network candidates… this can take a few seconds." next to the button.
