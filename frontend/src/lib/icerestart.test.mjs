import assert from "node:assert/strict";

// A path that stops carrying anything mid-call (wifi to cellular) is restarted
// promptly: about two seconds of "disconnected", or "failed" at once, and our
// side sends the ICE-restart offer whichever role it holds. A peer that never
// offers (Pocket) depends on that: nobody else will.
globalThis.$state = (x) => x;
const restarts = [];
globalThis.RTCPeerConnection = class {
  constructor() {
    this.signalingState = "stable";
    this.connectionState = "new";
    this.iceConnectionState = "new";
  }
  addTrack() {}
  addTransceiver() {}
  getSenders() {
    return [];
  }
  getTransceivers() {
    return [];
  }
  restartIce() {
    restarts.push(this);
  }
  async createOffer(opts) {
    return { type: "offer", sdp: "v=0\r\n", iceRestart: !!opts?.iceRestart };
  }
  async setRemoteDescription() {}
  async createAnswer() {
    return { type: "answer", sdp: "v=0\r\n" };
  }
  async setLocalDescription(d) {
    this.localDescription = d;
    this.signalingState = d?.type === "offer" ? "have-local-offer" : "stable";
  }
  async addIceCandidate() {}
  async getStats() {
    return new Map();
  }
  close() {}
};
const { VoiceMesh } = await import("./voice.js");

for (const [self, role] of [
  ["a", "impolite"],
  ["z", "polite"],
]) {
  for (const [state, since, should] of [
    ["disconnected", 2100, true],
    ["disconnected", 500, false],
    ["failed", 0, true],
  ]) {
    restarts.length = 0;
    const sent = [];
    const mesh = new VoiceMesh({ selfPeerId: self, channelId: "room", relay: (to, b) => sent.push(JSON.parse(b)), onPeerStatus() {} });
    const peer = mesh.addPeer("m");
    assert.equal(peer.polite, role === "polite");
    await peer.relayReady;
    // A call that was working, everStable, attempts spent long ago.
    peer.everStable = true;
    peer.pc.connectionState = state;
    peer.stateSince = Date.now() - since;
    mesh._tick();
    await new Promise((r) => setTimeout(r, 20));
    const offered = sent.some((m) => m.description?.type === "offer");
    assert.equal(restarts.length > 0 && offered, should, `${role}, ${state} for ${since} ms: ICE restart ${should ? "expected" : "not expected"}`);
    mesh.removePeer("m");
  }
}
console.log("icerestart: ok");
process.exit(0);
