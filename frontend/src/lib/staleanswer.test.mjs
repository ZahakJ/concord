import assert from "node:assert/strict";

// A slow path: answers that come back after a newer offer replaced the one
// they answer. An answer to an offer whose ICE credentials were replaced (an
// ICE restart) is dropped rather than applied to the newer offer; an offer
// the relay confirmed delivered is not made again on the short deadline.
let ufrags = 0;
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
  async createOffer(o) {
    if (o?.iceRestart || !this.ufrag) this.ufrag = `u${++ufrags}`;
    return { type: "offer", sdp: `v=0\r\na=ice-ufrag:${this.ufrag}\r\n` };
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

{
  const sent = [];
  const mesh = new VoiceMesh({
    selfPeerId: "a",
    channelId: "room",
    relay: async (to, b) => sent.push(JSON.parse(b)),
    onPeerStatus() {},
  });
  const peer = mesh.addPeer("m");
  peer.pc.onnegotiationneeded();
  await tick(20);
  const first = sent.find((m) => m.description?.type === "offer");
  assert.equal(first.o, 1, "offers are numbered");
  assert.equal(peer.offerDelivered, true, "a relay that resolved counts as delivered");

  // The short deadline passes: a delivered offer is still owed its answer,
  // not made again.
  peer.offerSentAt = Date.now() - 4000;
  mesh._tick();
  await tick(20);
  assert.equal(sent.filter((m) => m.description?.type === "offer").length, 1, "no re-offer on top of a delivered offer at 4 s");

  // An ICE restart replaces it; then the answer to the first comes back.
  await mesh._renegotiate("m", peer, true);
  await tick(20);
  assert.equal(peer.offerSeq, 2);
  const applied = [];
  const srd = peer.pc.setRemoteDescription.bind(peer.pc);
  peer.pc.setRemoteDescription = async (d) => {
    applied.push(d);
    return srd(d);
  };
  await mesh.handleSignal("m", JSON.stringify({ channelId: "room", s: "x", ao: 1, description: { type: "answer", sdp: "v=0\r\n" } }), "room");
  assert.equal(applied.length, 0, "the answer to the replaced offer was dropped");
  assert.equal(peer.pc.signalingState, "have-local-offer", "still waiting for the answer to the restart");
  await mesh.handleSignal("m", JSON.stringify({ channelId: "room", s: "x", ao: 2, description: { type: "answer", sdp: "v=0\r\n" } }), "room");
  assert.equal(applied.length, 1, "the answer to the current offer applies");
  assert.equal(peer.pc.signalingState, "stable");
  mesh.removePeer("m");
}

{
  // An answer with no number (an older client) applies as before, and so
  // does one to a re-offer that kept the same credentials.
  const sent = [];
  const mesh = new VoiceMesh({ selfPeerId: "a", channelId: "room", relay: (to, b) => sent.push(JSON.parse(b)), onPeerStatus() {} });
  const peer = mesh.addPeer("m");
  peer.pc.onnegotiationneeded();
  await tick(20);
  assert.equal(peer.offerDelivered, false, "a relay that returns no promise says nothing about delivery");
  await mesh._renegotiate("m", peer, false);
  await tick(20);
  await mesh.handleSignal("m", JSON.stringify({ channelId: "room", s: "x", ao: 1, description: { type: "answer", sdp: "v=0\r\n" } }), "room");
  assert.equal(peer.pc.signalingState, "stable", "same credentials: the earlier answer applies");
  mesh.removePeer("m");
}

{
  // Answering: the answer echoes the offer's number.
  const sent = [];
  const mesh = new VoiceMesh({ selfPeerId: "z", channelId: "room", relay: (to, b) => sent.push(JSON.parse(b)), onPeerStatus() {} });
  await mesh.handleSignal("m", JSON.stringify({ channelId: "room", s: "x", o: 7, description: { type: "offer", sdp: "v=0\r\n" } }), "room");
  await tick(20);
  const ans = sent.find((m) => m.description?.type === "answer");
  assert.equal(ans?.ao, 7, "the answer names the offer it answers");
  mesh.removePeer("m");
}
console.log("staleanswer: ok");
process.exit(0);
