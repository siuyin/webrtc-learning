const roomInput = document.getElementById("roomInput");
const connectButton = document.getElementById("connectButton");
const startButton = document.getElementById("startButton");
const hangupButton = document.getElementById("hangupButton");
const statusElement = document.getElementById("status");

const localVideo = document.getElementById("localVideo");
const remoteVideo = document.getElementById("remoteVideo");

let ws = null;
let pc = null;
let localStream = null;

let peerPresent = false;
let makingOffer = false;
let pendingCandidates = [];

// STUN configuration
const rtcConfig = {
  iceServers: [
    {
      urls: "stun:stun.l.google.com:19302"
    }
  ]
};

function setStatus(message) {
  statusElement.textContent = message;
}

// --------------------------------------------------
// 1. Connect to signaling server
// --------------------------------------------------

connectButton.onclick = () => {
  const room = roomInput.value.trim();

  if (!room) {
    setStatus("Please enter a room name");
    return;
  }

  ws = new WebSocket(
    `ws://${location.host}/ws?room=${encodeURIComponent(room)}`
  );

  ws.onopen = () => {
    setStatus("Connected to signaling server");
    connectButton.disabled = true;
    startButton.disabled = false;
  };

  ws.onmessage = async (event) => {
    const message = JSON.parse(event.data);

    await handleSignalingMessage(message);
  };

  ws.onclose = () => {
    setStatus("Disconnected from signaling server");
    connectButton.disabled = false;
    startButton.disabled = true;
    hangupButton.disabled = true;
  };

  ws.onerror = () => {
    setStatus("Signaling connection error");
  };
};

// --------------------------------------------------
// 2. Start local camera and microphone
// --------------------------------------------------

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

    // If the other peer is already present, initiate the call.
    if (peerPresent) {
      await createOffer();
    }

  } catch (error) {
    console.error(error);
    setStatus("Unable to start media: " + error.message);
  }
};

// --------------------------------------------------
// 3. Create peer connection
// --------------------------------------------------

async function createPeerConnection() {
  if (pc) {
    return;
  }

  pc = new RTCPeerConnection(rtcConfig);

  // Send ICE candidates through signaling server.
  pc.onicecandidate = (event) => {
    if (event.candidate) {
      sendSignal({
        type: "candidate",
        data: event.candidate
      });
    }
  };

  // Receive remote media.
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

// --------------------------------------------------
// 4. Create and send SDP offer
// --------------------------------------------------

async function createOffer() {
  if (!pc || makingOffer) {
    return;
  }

  try {
    makingOffer = true;

    const offer = await pc.createOffer();

    await pc.setLocalDescription(offer);

    sendSignal({
      type: "offer",
      data: pc.localDescription
    });

  } catch (error) {
    console.error("Offer error:", error);
  } finally {
    makingOffer = false;
  }
}

// --------------------------------------------------
// 5. Handle signaling messages
// --------------------------------------------------

async function handleSignalingMessage(message) {
  console.log("Signaling message:", message);

  switch (message.type) {

    case "joined":
      setStatus("Joined room");
      break;

    case "peer-joined":
      peerPresent = true;
      setStatus("Another peer joined");
      break;

    case "peer-present":
      peerPresent = true;
      setStatus("Another peer is already present");

      // If media is ready, initiate the call.
      if (localStream && !pc?.localDescription) {
        await createOffer();
      }
      break;

    case "peer-left":
      peerPresent = false;
      closePeerConnection();
      setStatus("Other peer left");
      break;

    case "offer":
      await handleOffer(message.data);
      break;

    case "answer":
      await handleAnswer(message.data);
      break;

    case "candidate":
      await handleCandidate(message.data);
      break;
  }
}

// --------------------------------------------------
// 6. Handle incoming SDP offer
// --------------------------------------------------

async function handleOffer(offer) {
  if (!localStream) {
    setStatus("Incoming call: start your camera first");
    return;
  }

  await createPeerConnection();

  // Add local tracks if they haven't already been added.
  if (pc.getSenders().length === 0) {
    for (const track of localStream.getTracks()) {
      pc.addTrack(track, localStream);
    }
  }

  await pc.setRemoteDescription(offer);

  const answer = await pc.createAnswer();

  await pc.setLocalDescription(answer);

  sendSignal({
    type: "answer",
    data: pc.localDescription
  });

  await processPendingCandidates();
}

// --------------------------------------------------
// 7. Handle incoming SDP answer
// --------------------------------------------------

async function handleAnswer(answer) {
  if (!pc) {
    return;
  }

  await pc.setRemoteDescription(answer);

  await processPendingCandidates();
}

// --------------------------------------------------
// 8. Handle incoming ICE candidate
// --------------------------------------------------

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

// Process candidates received before remote SDP was installed.
async function processPendingCandidates() {
  while (pendingCandidates.length > 0) {
    const candidate = pendingCandidates.shift();

    try {
      await pc.addIceCandidate(candidate);
    } catch (error) {
      console.error("Pending ICE candidate error:", error);
    }
  }
}

// --------------------------------------------------
// 9. Send signaling messages
// --------------------------------------------------

function sendSignal(message) {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify(message));
  }
}

// --------------------------------------------------
// 10. Hang up
// --------------------------------------------------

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

// --------------------------------------------------

