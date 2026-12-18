import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// A peek never carries sound. This reads the module as text, the way
// csp.test.mjs reads the page's CSP, then exercises its pure parts with a
// stub WebRTC.
const src = readFileSync(new URL("./peek.js", import.meta.url), "utf8");
const start = src.indexOf("// ---- assertions");
const end = src.indexOf("// ---- end assertions ----");
assert.ok(start > 0 && end > start, "peek.js marks its assertion helpers");
const outside = src.slice(0, start) + src.slice(end);
for (const banned of ["getUserMedia", "getDisplayMedia", "addTrack(", "localStream", "sendStream", "micStream", '"audio"', "'audio'"]) {
  assert.ok(!outside.includes(banned), `peek.js contains ${banned} outside its assertions`);
}
assert.ok(!/from\s+["']\.\/voice\.js["']/.test(src) && !/import\(["']\.\/voice\.js/.test(src), "peek.js imports voice.js");
assert.equal((src.match(/addTransceiver\(/g) || []).length, 1, "exactly one call adds media");
assert.ok(/addTransceiver\(track, \{ direction: "sendonly"/.test(src), "and it is sendonly, with no stream");
console.log("peek: source ok");

// ---- a stub WebRTC, enough to construct the classes ----
const made = [];
class FakeSender {
  constructor(track) {
    this.track = track;
    this.params = { encodings: [{}] };
  }
  getParameters() {
    return structuredClone(this.params);
  }
  async setParameters(p) {
    this.params = p;
  }
  async replaceTrack(t) {
    this.track = t;
  }
}
class FakePC {
  constructor(cfg) {
    this.cfg = cfg;
    this.transceivers = [];
    this.signalingState = "stable";
    this.connectionState = "new";
    made.push(this);
  }
  addTransceiver(track, init) {
    const t = { sender: new FakeSender(track), receiver: { track: { kind: track.kind } }, direction: init.direction, init };
    this.transceivers.push(t);
    return t;
  }
  createDataChannel() {
    return { readyState: "connecting", send() {}, close() {} };
  }
  getSenders() {
    return this.transceivers.map((t) => t.sender);
  }
  getTransceivers() {
    return this.transceivers;
  }
  close() {
    this.connectionState = "closed";
  }
}
globalThis.RTCPeerConnection = FakePC;
globalThis.crypto ??= (await import("node:crypto")).webcrypto;

const { assertPeekSdp, PeekSend, PeekRecv, encodingFor, peekNonce, PEEK_TIERS } = await import("./peek.js");

// ---- 15. assertPeekSdp ----
const head = "v=0\r\no=- 1 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0 1\r\n";
const video = (dir) => `m=video 9 UDP/TLS/RTP/SAVPF 96\r\nc=IN IP4 0.0.0.0\r\na=mid:0\r\n${dir ? `a=${dir}\r\n` : ""}a=rtpmap:96 VP8/90000\r\n`;
const app = "m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=mid:1\r\n";
const audio = (dir) => `m=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=mid:2\r\na=${dir}\r\na=rtpmap:111 opus/48000/2\r\n`;
assert.ok(assertPeekSdp(head + video("sendonly") + app, "offer"), "video sendonly + data is an offer");
assert.ok(assertPeekSdp(head + video("sendonly"), "offer"), "video alone is an offer");
assert.ok(assertPeekSdp(head + video("recvonly") + app, "answer"), "recvonly answer");
assert.ok(assertPeekSdp(head + video("inactive") + app, "answer"), "inactive answer");
for (const [sdp, role, why] of [
  [head + video("sendonly") + app + audio("sendonly"), "offer", "an audio section"],
  [head + video("sendonly") + audio("inactive"), "offer", "even an inactive audio section"],
  [head + video("recvonly") + audio("recvonly"), "answer", "audio in an answer"],
  [head + audio("sendrecv") + video("sendonly"), "offer", "audio before video"],
  [head + video("sendonly") + video("sendonly"), "offer", "two video sections"],
  [head + video("sendrecv") + app, "offer", "sendrecv"],
  [head + video("") + app, "offer", "no direction (sendrecv)"],
  [head + video("recvonly") + app, "offer", "recvonly in an offer"],
  [head + video("sendonly") + app, "answer", "sendonly in an answer"],
  [head + video("sendrecv") + app, "answer", "sendrecv in an answer"],
  [head + video("sendonly") + app + app, "offer", "two data sections"],
  [head + app, "offer", "no video"],
  [head + video("sendonly") + "m=text 9 RTP/AVP 0\r\n", "offer", "another kind of section"],
  ["", "offer", "empty"],
  [null, "offer", "not a string"],
  [head + video("sendonly"), "pranswer", "another role"],
]) {
  assert.ok(!assertPeekSdp(sdp, role), `accepted ${why}`);
}
console.log("peek: assertPeekSdp ok");

// ---- 16. PeekSend refuses anything but one video track ----
assert.throws(() => new PeekSend({ track: { kind: "audio" } }), /video only/);
assert.throws(() => new PeekSend({ track: null }), /video only/);
assert.throws(() => new PeekSend({}), /video only/);
assert.equal(made.length, 0, "no connection was made for a refused track");
const vt = { kind: "video", getSettings: () => ({ height: 1080 }), stop() {}, contentHint: "" };
const ps = new PeekSend({ track: vt, kind: "screen", tier: "thumb", iceServers: [{ urls: "stun:x" }], iceTransportPolicy: "relay" });
assert.equal(made.length, 1);
assert.equal(made[0].cfg.iceTransportPolicy, "relay", "Hide my IP covers peeks");
assert.equal(made[0].transceivers.length, 1);
assert.equal(made[0].transceivers[0].init.direction, "sendonly");
assert.equal(made[0].transceivers[0].init.streams, undefined, "no stream rides along");
assert.equal(made[0].transceivers[0].init.sendEncodings[0].scaleResolutionDownBy, 6, "1080 -> 180");
assert.equal(vt.contentHint, "detail");
ps.close("test");
assert.equal(made[0].connectionState, "closed");
assert.equal(made[0].transceivers[0].sender.track, null, "the clone is taken off on close");
// PeekRecv adds nothing.
const pr = new PeekRecv({});
assert.equal(made[1].transceivers.length, 0, "the watcher adds nothing to its connection");
pr.close();

// Tiers.
assert.deepEqual(encodingFor("view", { height: 1440 }), { active: true, maxBitrate: 800_000, maxFramerate: 15, scaleResolutionDownBy: 2 });
assert.equal(encodingFor("thumb", { height: 120 }).scaleResolutionDownBy, 1, "never scaled up");
assert.equal(PEEK_TIERS.thumb.fps, 5);
assert.match(peekNonce(), /^[a-z0-9]{12}$/);
console.log("peek: PeekSend/PeekRecv ok");
process.exit(0); // the classes' timers
