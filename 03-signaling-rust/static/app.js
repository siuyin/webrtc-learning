const serverStatus = document.getElementById("serverStatus");
const rtcStatus = document.getElementById("rtcStatus");
const log = document.getElementById("log");

let ws = null;
let pc = null;
let dataChannel = null;

// ICE candidates may arrive before the remote SDP description.
const pendingCandidates = [];

function writeLog(message) {
  log.textContent += message + "\n";
  console.log(message);
}

function sendSignal(type, data) {
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    writeLog("Signaling server is not connected.");
    return;
  }

  ws.send(JSON.stringify({ type, data }));
}

// Configure the DataChannel.
function setupDataChannel(channel) {
  dataChannel = channel;

  dataChannel.onopen = () => {
    writeLog("DataChannel opened!");
    rtcStatus.textContent = "Connected";
  };

  dataChannel.onclose = () => {
    writeLog("DataChannel closed");
    rtcStatus.textContent = "Disconnected";
  };

  dataChannel.onmessage = (event) => {
    writeLog("Received: " + event.data);
  };
}

// Process candidates received before the SDP offer/answer.
async function processPendingCandidates() {
  while (pendingCandidates.length > 0) {
    const candidate = pendingCandidates.shift();

    await pc.addIceCandidate(candidate);
    writeLog("Added queued ICE candidate");
  }
}

// Establish a WebRTC connection.
function createPeerConnection() {
  pc = new RTCPeerConnection({
    iceServers: [
      { urls: "stun:stun.l.google.com:19302" }
    ]
  });

  // Peer A creates the DataChannel.
  // Peer B receives it through ondatachannel.
  pc.ondatachannel = (event) => {
    writeLog("Received DataChannel");
    setupDataChannel(event.channel);
  };

  // Send ICE candidates through our Rust server.
  pc.onicecandidate = (event) => {
    if (event.candidate) {
      sendSignal("candidate", event.candidate.toJSON());
    }
  };

  pc.onconnectionstatechange = () => {
    rtcStatus.textContent = pc.connectionState;
    writeLog("Connection state: " + pc.connectionState);
  };

  pc.oniceconnectionstatechange = () => {
    writeLog("ICE state: " + pc.iceConnectionState);
  };

  return pc;
}

// Connect to the Rust signaling server.
document.getElementById("connect").onclick = () => {
  const room = document.getElementById("room").value.trim();

  if (!room) {
    writeLog("Please enter a room name.");
    return;
  }

  if (ws && ws.readyState === WebSocket.OPEN) {
    writeLog("Already connected to signaling server.");
    return;
  }

  createPeerConnection();

  const protocol =
    location.protocol === "https:" ? "wss:" : "ws:";

  const url =
    `${protocol}//${location.host}/ws?room=${encodeURIComponent(room)}`;

  ws = new WebSocket(url);

  ws.onopen = () => {
    serverStatus.textContent = "Connected";
    writeLog("Connected to Rust signaling server");
  };

  ws.onmessage = async (event) => {
    try {
      const msg = JSON.parse(event.data);

      switch (msg.type) {

        case "joined":
          writeLog("Joined signaling room");
          break;

        case "peer-joined":
          writeLog("Another peer joined");
          document.getElementById("createOffer").disabled = false;
          break;

        case "peer-present":
          writeLog("Another peer is already in the room");
          document.getElementById("createOffer").disabled = false;
          break;

        case "peer-left":
          writeLog("Another peer left");
          document.getElementById("createOffer").disabled = true;
          break;

        case "offer":
          writeLog("Received SDP offer");

          await pc.setRemoteDescription(msg.data);

          await processPendingCandidates();

          const answer = await pc.createAnswer();

          await pc.setLocalDescription(answer);

          sendSignal("answer", pc.localDescription);

          writeLog("Sent SDP answer");
          break;

        case "answer":
          writeLog("Received SDP answer");

          await pc.setRemoteDescription(msg.data);

          await processPendingCandidates();

          writeLog("SDP negotiation completed");
          break;

        case "candidate":
          if (pc.remoteDescription) {
            await pc.addIceCandidate(msg.data);
            writeLog("Added remote ICE candidate");
          } else {
            pendingCandidates.push(msg.data);
            writeLog("Queued ICE candidate");
          }
          break;

        default:
          writeLog("Unknown message: " + msg.type);
      }

    } catch (error) {
      writeLog("Signaling error: " + error.message);
    }
  };

  ws.onclose = () => {
    serverStatus.textContent = "Disconnected";
    document.getElementById("createOffer").disabled = true;
    writeLog("Signaling connection closed");
  };

  ws.onerror = () => {
    writeLog("WebSocket error");
  };
};

// Create an SDP offer.
document.getElementById("createOffer").onclick = async () => {
  try {
    const channel = pc.createDataChannel("chat");
    setupDataChannel(channel);

    const offer = await pc.createOffer();

    await pc.setLocalDescription(offer);

    sendSignal("offer", pc.localDescription);

    writeLog("Sent SDP offer");

  } catch (error) {
    writeLog("Offer error: " + error.message);
  }
};

// Send a DataChannel message.
document.getElementById("sendMessage").onclick = () => {
  const message = document.getElementById("message").value;

  if (!dataChannel || dataChannel.readyState !== "open") {
    writeLog("DataChannel is not ready");
    return;
  }

  dataChannel.send(message);

  writeLog("Sent: " + message);
};

