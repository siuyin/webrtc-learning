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

  dataChannel.onmessage = (event) => {
    writeLog("Received: " + event.data);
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

    await waitForIceGathering();

    document.getElementById("localOffer").value =
      JSON.stringify(pc.localDescription);

    writeLog("Offer created. Copy it to Peer B.");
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

    await waitForIceGathering();

    document.getElementById("localAnswer").value =
      JSON.stringify(pc.localDescription);

    writeLog("Answer created. Copy it to Peer A.");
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
document.getElementById("sendMessage").onclick = () => {
  const message = document.getElementById("message").value;

  if (!dataChannel || dataChannel.readyState !== "open") {
    writeLog("DataChannel is not ready.");
    return;
  }

  dataChannel.send(message);
  writeLog("Sent: " + message);
};

// Wait until ICE gathering completes.
function waitForIceGathering() {
  return new Promise((resolve) => {
    if (pc.iceGatheringState === "complete") {
      resolve();
      return;
    }

    pc.addEventListener("icegatheringstatechange", function handler() {
      if (pc.iceGatheringState === "complete") {
        pc.removeEventListener(
          "icegatheringstatechange",
          handler
        );
        resolve();
      }
    });
  });
}

