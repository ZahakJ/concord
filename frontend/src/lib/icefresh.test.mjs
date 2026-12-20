import assert from "node:assert/strict";

// The rendezvous relay's credentials must begin an allocation within five
// minutes, and one credential holds two allocations. While a call is up its
// servers are asked for again; every connection, and every ICE restart,
// gathers with a credential of its own.
globalThis.$state = (x) => x;
const made = [];
const order = [];
globalThis.RTCPeerConnection = class {
  constructor(config) {
    this.config = config;
    this.signalingState = "stable";
    this.connectionState = "new";
    this.iceConnectionState = "new";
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
    order.push("config");
  }
  restartIce() {
    order.push("restart");
  }
  async createOffer() {
    return { type: "offer", sdp: "v=0\r\n" };
  }
  async setRemoteDescription(d) {
    this.signalingState = d.type === "offer" ? "have-remote-offer" : "stable";
  }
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
  close() {
    this.signalingState = "closed";
  }
};
const { VoiceMesh } = await import("./voice.js");
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const turn = (n) => [{ urls: ["stun:rdv:3478"] }, { urls: ["turn:rdv:3478?transport=tcp"], username: `u${n}`, credential: "p" }];
const MIN = 60 * 1000;

{
  let asked = 0;
  let answer = () => turn(++asked);
  const mesh = new VoiceMesh({
    selfPeerId: "a",
    channelId: "room",
    relay() {},
    onPeerStatus() {},
    iceServers: turn(0),
    refreshIce: async () => answer(),
  });
  // The first connection takes the servers the call started with, and the
  // next set is asked for at once.
  const p1 = mesh.addPeer("m");
  assert.equal(p1.pc.config.iceServers[1].username, "u0");
  await tick(5);
  assert.equal(asked, 1, "the next connection's servers were not asked for");

  // The relay lets one credential hold two allocations, and an engine takes
  // one per local network: a second connection on the first one's credential
  // found it spent. Each connection gathers with a credential of its own.
  const p2 = mesh.addPeer("n");
  assert.equal(p2.pc.config.iceServers[1].username, "u1", "two connections share one relay credential");
  await tick(5);
  const p3 = mesh.addPeer("o");
  assert.equal(p3.pc.config.iceServers[1].username, "u2");
  await tick(5);

  // Two at once: the second has to share until a set comes, then is given it.
  answer = () => new Promise((r) => setTimeout(() => r(turn(++asked)), 20));
  const p4 = mesh.addPeer("p");
  const p5 = mesh.addPeer("q");
  assert.equal(p4.pc.config.iceServers[1].username, "u3");
  assert.equal(p5.sharedIce, true, "a connection on a credential already in use is not marked");
  await tick(60);
  assert.equal(p5.pc.configs.at(-1).iceServers[1].username, `u${asked - 1}`, "the waiting connection was not given its own");
  assert.notEqual(p5.pc.configs.at(-1).iceServers[1].username, "u3");
  answer = () => turn(++asked);
  await tick(30);

  // The periodic refresh keeps the set in hand young and gives it to nobody.
  p2.relay = { iceServer: { urls: ["turn:member:1?transport=tcp"], username: "m", credential: "p" } };
  const before = p1.pc.configs.length;
  mesh._iceAt -= 3 * MIN + 1000;
  mesh._tick();
  mesh._tick();
  await tick(5);
  assert.equal(p1.pc.configs.length, before, "a refresh pushed one credential to every connection");

  // A failed ask keeps the servers there are, and is tried again later, not
  // in a loop.
  const n = asked;
  answer = () => {
    throw new Error("gateway down");
  };
  mesh._iceAt -= 3 * MIN + 1000;
  mesh._tick();
  await tick(20);
  assert.equal(mesh.iceServers[1].username, `u${n}`, "a failed refresh dropped the servers");
  assert.ok(Date.now() - mesh._iceAt < 3 * MIN, "a failed refresh is asked again on every tick");

  // An answer without the relay (the gateway's budget spent) is a failure too.
  answer = () => [{ urls: ["stun:rdv:3478"] }];
  mesh._iceAt -= 3 * MIN + 1000;
  mesh._tick();
  await tick(5);
  assert.equal(mesh.iceServers[1].username, `u${n}`, "a relay-less answer replaced the relay");

  // An ICE restart gathers with a credential of its own, set before the
  // restart, keeping the member relay.
  answer = () => turn(++asked);
  order.length = 0;
  p2.pc.connectionState = "failed";
  await mesh._renegotiate("n", p2, true);
  assert.ok(order.indexOf("config") >= 0 && order.indexOf("restart") > order.indexOf("config"), `order: ${order}`);
  const got = p2.pc.configs.at(-1).iceServers.map((s) => s.username);
  assert.equal(got[2], "m", "a restart lost the member relay");
  assert.notEqual(got[1], "u1", "a restart gathered again on the credential it already spent");
  const again = got[1];
  await mesh._renegotiate("n", p2, true);
  assert.notEqual(p2.pc.configs.at(-1).iceServers[1].username, again, "two restarts shared one credential");
  mesh.stop();
}

{
  // No refresh given (the browser suite's relay-only mode): never asked.
  const mesh = new VoiceMesh({ selfPeerId: "a", channelId: "room", relay() {}, onPeerStatus() {}, iceServers: turn(0) });
  mesh.addPeer("m");
  mesh._iceAt -= 10 * MIN;
  mesh._tick();
  await tick(5);
  assert.equal(mesh.iceServers[1].username, "u0");
  mesh.stop();
}

console.log("icefresh: ok");
