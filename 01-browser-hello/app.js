const status = document.getElementById("status");
const log = document.getElementById("log");

function writeLog(message) {
  log.textContent += message + "\n";
  console.log(message);
}

// Each browser tab represents one peer.
const pc = new RTCPeerConnection({
  iceServers: [
    { urls: "stun:stun.l.google.com:19302" }
  ]
});

// Peer A creates the DataChannel.
// Peer B receives it through the ondatachannel event.
let dataChannel = null;

function setupDataChannel(channel) {
  dataChannel = channel;

  dataChannel.onopen = () => {
    writeLog("DataChannel opened!");
    status.textContent = "Connected";
  };

  dataChannel.onclose = () => {
    writeLog("DataChannel closed");
    status.textContent = "Disconnected";
  };

  dataChannel.onmessage = async (event) => {
    writeLog("Received: " + event.data);
    try {
      console.log(await pc.getStats());
    } catch (error) {
      writeLog("Error: " + error.message);
    }
  };
}

// Peer B receives the DataChannel created by Peer A.
pc.ondatachannel = (event) => {
  writeLog("Received DataChannel");
  setupDataChannel(event.channel);
};

// Monitor the connection state.
pc.onconnectionstatechange = () => {
  writeLog("Connection state: " + pc.connectionState);
};

// Monitor ICE gathering.
pc.onicegatheringstatechange = () => {
  writeLog("ICE gathering: " + pc.iceGatheringState);
};

// Peer A: Create SDP offer.
document.getElementById("createOffer").onclick = async () => {
  try {
    const channel = pc.createDataChannel("chat");
    setupDataChannel(channel);

    const offer = await pc.createOffer();
    await pc.setLocalDescription(offer);

    document.getElementById("localOffer").value =
      JSON.stringify(pc.localDescription);
    writeLog("Offer created. Gathering ICE candidates — wait for “Gathering complete” before copying.");
    setHint(
      "localOfferHint",
      "Gathering ICE candidates… 0 so far. Please wait for “Gathering complete” before copying.",
      "waiting"
    );

    await watchIceGathering({
      textareaId: "localOffer",
      hintId: "localOfferHint",
      kind: "offer",
      peer: "Peer B",
    });
  } catch (error) {
    writeLog("Error: " + error.message);
  }
};

// Peer B: Accept SDP offer and generate answer.
document.getElementById("acceptOffer").onclick = async () => {
  try {
    const offer = JSON.parse(
      document.getElementById("remoteOffer").value
    );

    await pc.setRemoteDescription(offer);

    const answer = await pc.createAnswer();
    await pc.setLocalDescription(answer);

    document.getElementById("localAnswer").value =
      JSON.stringify(pc.localDescription);
    writeLog("Answer created. Gathering ICE candidates — wait for “Gathering complete” before copying.");
    setHint(
      "localAnswerHint",
      "Gathering ICE candidates… 0 so far. Please wait for “Gathering complete” before copying.",
      "waiting"
    );

    await watchIceGathering({
      textareaId: "localAnswer",
      hintId: "localAnswerHint",
      kind: "answer",
      peer: "Peer A",
    });
  } catch (error) {
    writeLog("Error: " + error.message);
  }
};

// Peer A: Accept SDP answer.
document.getElementById("acceptAnswer").onclick = async () => {
  try {
    const answer = JSON.parse(
      document.getElementById("remoteAnswer").value
    );

    await pc.setRemoteDescription(answer);

    writeLog("Answer accepted.");
  } catch (error) {
    writeLog("Error: " + error.message);
  }
};

// Send a message through the DataChannel.
document.getElementById("sendMessage").onclick = async () => {
  const message = document.getElementById("message").value;

  if (!dataChannel || dataChannel.readyState !== "open") {
    writeLog("DataChannel is not ready.");
    return;
  }

  dataChannel.send(message);
  writeLog("Sent: " + message);

  try {
    console.log(await pc.getStats());
  } catch (error) {
    writeLog("Error: " + error.message);
  }
};

// Count how many ICE candidates appear in an SDP blob.
function countCandidates(sdp) {
  if (!sdp) return 0;
  return (sdp.match(/a=candidate:/g) || []).length;
}

function setHint(id, text, state) {
  const el = document.getElementById(id);
  el.textContent = text;
  el.className = "hint";
  if (state) el.classList.add(state);
}

// Watch ICE gathering: fill the textarea and hint as candidates arrive,
// resolve when gathering completes or after a fallback timeout.
// Listeners stay attached after the timeout so the final green state still
// appears whenever gathering finishes.
function watchIceGathering({ textareaId, hintId, kind, peer, timeoutMs = 1500 }) {
  return new Promise((resolve) => {
    let done = false;
    let timer = null;

    const finish = () => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      pc.removeEventListener("icecandidate", handler);
      pc.removeEventListener("icegatheringstatechange", handler);
      const n = pc.localDescription ? countCandidates(pc.localDescription.sdp) : 0;
      setHint(
        hintId,
        `✓ Gathering complete (${n} candidates) — copy this to ${peer}.`,
        "ready"
      );
      writeLog(`ICE gathering complete — Local ${kind} is ready to copy to ${peer}.`);
      resolve(true);
    };

    const fallback = () => {
      const n = pc.localDescription ? countCandidates(pc.localDescription.sdp) : 0;
      setHint(
        hintId,
        `Still gathering ICE candidates after ${timeoutMs} ms… The textarea above keeps updating — wait for the green “Gathering complete” message before copying.`,
        "waiting"
      );
    };

    const handler = (event) => {
      const desc = pc.localDescription;
      const textarea = document.getElementById(textareaId);
      if (desc && textarea) {
        textarea.value = JSON.stringify(desc);
      }
      const n = desc ? countCandidates(desc.sdp) : 0;
      setHint(hintId, `Gathering ICE candidates… ${n} so far. Please wait for “Gathering complete” before copying.`, "waiting");
      if (pc.iceGatheringState === "complete") {
        finish();
      }
    };

    // Initial state: write what we have now.
    const initialDesc = pc.localDescription;
    const initialTextarea = document.getElementById(textareaId);
    if (initialDesc && initialTextarea) {
      initialTextarea.value = JSON.stringify(initialDesc);
    }
    const initialN = initialDesc ? countCandidates(initialDesc.sdp) : 0;
    setHint(
      hintId,
      `Gathering ICE candidates… ${initialN} so far. Please wait for “Gathering complete” before copying.`,
      "waiting"
    );

    if (pc.iceGatheringState === "complete") {
      finish();
      return;
    }

    timer = setTimeout(fallback, timeoutMs);
    pc.addEventListener("icecandidate", handler);
    pc.addEventListener("icegatheringstatechange", handler);
  });
}

