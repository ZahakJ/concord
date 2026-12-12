import assert from "node:assert/strict";

// 18. The mesh makes no peer connection for a peek blob, whatever channel it
// names: the only connection that carries the microphone is never created
// for, or fed by, somebody who is only watching.
globalThis.$state = (x) => x; // voice.js reaches a runes module; nothing here reads it
let made = 0;
globalThis.RTCPeerConnection = class {
  constructor() {
    made++;
    this.signalingState = "stable";
    this.connectionState = "new";
  }
  addTrack() {}
  addTransceiver() {}
  getSenders() {
    return [];
  }
  getTransceivers() {
    return [];
  }
  async setRemoteDescription() {}
  async createAnswer() {
    return { type: "answer", sdp: "v=0\r\n" };
  }
  async setLocalDescription() {}
  async addIceCandidate() {}
  close() {}
};
const { VoiceMesh } = await import("./voice.js");
const sent = [];
const mesh = new VoiceMesh({ selfPeerId: "me", channelId: "room", relay: (to, b) => sent.push([to, b]) });
const offer = { type: "offer", sdp: "v=0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\n" };
for (const blob of [
  { peek: "room", t: "offer", n: "x", sdp: offer.sdp },
  { peek: "room", t: "want", n: "x", kind: "screen" },
  { peek: "room", channelId: "room", description: offer },
  { peek: "", channelId: "room", description: offer },
  { peek: null, channelId: "room", description: offer },
  { peek: "room", t: "ice", n: "x", c: {} },
]) {
  await mesh.handleSignal("watcher", JSON.stringify(blob), "room");
}
assert.equal(made, 0, `the mesh made ${made} connection(s) for peek blobs`);
assert.equal(mesh.peers.size, 0);
assert.equal(sent.length, 0, "the mesh answered a peek blob");
// The control: a mesh blob from somebody let in does make one.
await mesh.handleSignal("member", JSON.stringify({ channelId: "room", s: "a", description: offer }), "room");
assert.equal(made, 1, "a mesh offer still makes its connection");
console.log("peekmesh: ok");
process.exit(0);
