import assert from "node:assert/strict";

// The first offer does not wait for the member relay: it goes at once, and
// the relay, when it arrives, is gathered by an ICE restart, but only if no
// path has come up by then.
globalThis.$state = (x) => x;
const made = [];
globalThis.RTCPeerConnection = class {
  constructor() {
    this.signalingState = "stable";
    this.connectionState = "new";
    this.iceConnectionState = "new";
    this.restarts = 0;
    this.configs = [];
    made.push(this);
  }
  addTrack() {}
  addTransceiver() {}
  getSenders() {
    return [];
  }
  getTransceivers() {
    return [];
  }
  setConfiguration(c) {
    this.configs.push(c);
  }
  // As in a browser: restartIce() queues negotiationneeded. The mesh makes
  // its own ICE-restart offer beside it, and must not make a second one.
  restartIce() {
    this.restarts++;
    setTimeout(() => this.onnegotiationneeded?.(), 0);
  }
  async createOffer() {
    return { type: "offer", sdp: "v=0\r\n" };
  }
  async setRemoteDescription(d) {
    this.remoteDescription = d;
    this.signalingState = d.type === "offer" ? "have-remote-offer" : "stable";
    this.onsignalingstatechange?.();
  }
  async createAnswer() {
    return { type: "answer", sdp: "v=0\r\n" };
  }
  async setLocalDescription(d) {
    this.localDescription = d;
    this.signalingState = d?.type === "offer" ? "have-local-offer" : "stable";
    this.onsignalingstatechange?.();
  }
  async addIceCandidate() {}
  async getStats() {
    return new Map();
  }
  close() {}
};
const { VoiceMesh } = await import("./voice.js");
const tick = (ms) => new Promise((r) => setTimeout(r, ms));

for (const connectedFirst of [false, true]) {
  let release;
  const relay = new Promise((r) => (release = r));
  const sent = [];
  const mesh = new VoiceMesh({
    selfPeerId: "a", // impolite toward "m": it offers first
    channelId: "room",
    relay: (to, b) => sent.push(JSON.parse(b)),
    onPeerStatus() {},
    relayFor: () => relay,
  });
  const peer = mesh.addPeer("m");
  peer.pc.onnegotiationneeded();
  await tick(20);
  const offers = () => sent.filter((m) => m.description?.type === "offer").length;
  assert.equal(offers(), 1, "the first offer went before the relay answered");
  // Their answer: the first exchange is done.
  await mesh.handleSignal("m", JSON.stringify({ channelId: "room", s: "x", description: { type: "answer", sdp: "v=0\r\n" } }), "room");
  if (connectedFirst) peer.pc.iceConnectionState = "connected";
  else peer.pc.iceConnectionState = "checking";
  release({ iceServer: { urls: ["turn:127.0.0.1:1?transport=tcp"], username: "u", credential: "p" } });
  await tick(20);
  assert.equal(peer.pc.configs.length, 1, "the relay was added to the connection");
  if (connectedFirst) {
    assert.equal(peer.pc.restarts, 0, "a path already up: no restart for the relay");
    assert.equal(offers(), 1);
  } else {
    // The exchange has only just completed: its checks get a moment first.
    assert.equal(peer.pc.restarts, 0, "no restart while the first checks have just begun");
    assert.equal(offers(), 1);
    // Two seconds on, still no path (the watchdog asks again every tick).
    peer.stableAt -= 2500;
    mesh._relayArrived("m", peer);
    await tick(20);
    assert.equal(peer.pc.restarts, 1, "no path yet: ICE restarted to gather with the relay");
    assert.equal(offers(), 2, "and the restart offer went out, once: one offer, one answer");
  }
  mesh.removePeer("m");
}
console.log("relaylate: ok");
process.exit(0);
