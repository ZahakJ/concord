import assert from "node:assert/strict";

// The rendezvous relay's credentials must begin an allocation within five
// minutes. While a call is up its servers are asked for again, every
// connection is given them, a peer who joins later gathers with them, and a
// late ICE restart asks first when what it holds is old.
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
  const p1 = mesh.addPeer("m");
  const p2 = mesh.addPeer("n");
  p2.relay = { iceServer: { urls: ["turn:member:1?transport=tcp"], username: "m", credential: "p" } };
  assert.equal(p1.pc.config.iceServers[1].username, "u0");

  // Young servers: nothing is asked.
  mesh._tick();
  await tick(5);
  assert.equal(asked, 0, "servers a minute old were asked for again");

  // Three minutes on: asked once, however many ticks pass meanwhile.
  mesh._iceAt -= 3 * MIN + 1000;
  mesh._tick();
  mesh._tick();
  await tick(5);
  assert.equal(asked, 1, "one refresh, not one per tick");
  assert.equal(mesh.iceServers[1].username, "u1");
  assert.equal(p1.pc.configs.at(-1).iceServers[1].username, "u1", "a connection was not given the fresh servers");
  assert.deepEqual(
    p2.pc.configs.at(-1).iceServers.map((s) => s.username),
    [undefined, "u1", "m"],
    "a connection with a member relay lost it, or kept the old servers",
  );

  // A peer who joins later gathers with what was fetched last.
  const p3 = mesh.addPeer("o");
  assert.equal(p3.pc.config.iceServers[1].username, "u1");

  // A failed ask keeps the servers there are, and is tried again later.
  answer = () => {
    throw new Error("gateway down");
  };
  mesh._iceAt -= 3 * MIN + 1000;
  mesh._tick();
  await tick(5);
  assert.equal(mesh.iceServers[1].username, "u1", "a failed refresh dropped the servers");
  assert.ok(Date.now() - mesh._iceAt < 3 * MIN, "a failed refresh is asked again on every tick");

  // An ICE restart with servers older than four minutes asks first, then restarts.
  answer = () => turn(++asked);
  mesh._iceAt = Date.now() - 4 * MIN - 1000;
  order.length = 0;
  p1.pc.connectionState = "failed";
  await mesh._renegotiate("m", p1, true);
  assert.equal(order.indexOf("restart") > order.indexOf("config") && order.indexOf("config") >= 0, true, `order: ${order}`);
  assert.equal(p1.pc.configs.at(-1).iceServers[1].username, `u${asked}`);

  // A restart with young servers does not wait on the gateway.
  const before = asked;
  await mesh._renegotiate("m", p1, true);
  assert.equal(asked, before, "a restart with young servers asked again");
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
