// Rolling back a first offer breaks that transceiver for the rest of the call:
// the remote track on it never unmutes (WebKit bug 329796; Chromium has the
// same latch), and in Safari a track that never unmutes is silence. So two
// sides joining at once must not both open with an offer: the polite side
// holds its first offer back and answers. And where a first offer was rolled
// back anyway (a client that does not hold), the side whose offer won moves
// its voice to a fresh m-line, which the other side receives unmuted.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();

// Logs offers made and rollbacks (explicit, or an offer taken on top of our
// own), and keeps the page's connections for inspection.
function watchNegotiation() {
  const sld = RTCPeerConnection.prototype.setLocalDescription;
  RTCPeerConnection.prototype.setLocalDescription = function (desc) {
    (window.__specPcs ||= new Set()).add(this);
    if (desc?.type === "rollback") console.log("ROLLBACK explicit");
    if (desc?.type === "offer" || (!desc && this.signalingState !== "have-remote-offer")) console.log("OFFER made");
    return sld.apply(this, arguments);
  };
  const srd = RTCPeerConnection.prototype.setRemoteDescription;
  RTCPeerConnection.prototype.setRemoteDescription = function (desc) {
    (window.__specPcs ||= new Set()).add(this);
    if (desc?.type === "offer" && this.signalingState === "have-local-offer") console.log("ROLLBACK implicit");
    return srd.apply(this, arguments);
  };
}

// A client that does not hold its first offer and is slow to take the other
// side's: it opens with an offer, then rolls it back when the other offer
// lands on top of it. The way Pocket and older Concord clients behaved.
function opensWithAnOffer() {
  // watchNegotiation, inlined: an init script is sent as source on its own.
  const sld = RTCPeerConnection.prototype.setLocalDescription;
  RTCPeerConnection.prototype.setLocalDescription = function (desc) {
    (window.__specPcs ||= new Set()).add(this);
    if (desc?.type === "rollback") console.log("ROLLBACK explicit");
    if (desc?.type === "offer" || (!desc && this.signalingState !== "have-remote-offer")) console.log("OFFER made");
    return sld.apply(this, arguments);
  };
  const srd0 = RTCPeerConnection.prototype.setRemoteDescription;
  RTCPeerConnection.prototype.setRemoteDescription = function (desc) {
    (window.__specPcs ||= new Set()).add(this);
    if (desc?.type === "offer" && this.signalingState === "have-local-offer") console.log("ROLLBACK implicit");
    return srd0.apply(this, arguments);
  };
  const st = window.setTimeout;
  window.setTimeout = function (fn, ms, ...rest) {
    return st.call(this, fn, ms === 1750 ? 0 : ms, ...rest); // INITIAL_HOLD_MS
  };
  const srd = RTCPeerConnection.prototype.setRemoteDescription;
  RTCPeerConnection.prototype.setRemoteDescription = async function (desc) {
    if (desc?.type === "offer") await new Promise((r) => st(r, 1000));
    return srd.apply(this, arguments);
  };
}

// The remote voice on every live connection of a page: is any still muted?
const remoteAudio = (app) =>
  app.page.evaluate(() => {
    const out = [];
    for (const pc of window.__specPcs || []) {
      if (pc.connectionState !== "connected") continue;
      for (const t of pc.getTransceivers()) {
        if (t.receiver.track.kind !== "audio") continue;
        if (!/recv/.test(t.currentDirection || "")) continue;
        out.push({ mid: t.mid, muted: t.receiver.track.muted });
      }
    }
    return out;
  });

async function joinAtOnce(a, b, name) {
  for (const app of [a, b]) await app.openGuild(name);
  await Promise.all([room(a, "Lounge").click(), room(b, "Lounge").click()]);
  await Promise.all([bar(a).waitFor({ timeout: 45000 }), bar(b).waitFor({ timeout: 45000 })]);
}

test("joining at once: the polite side holds its first offer, nobody rolls back", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "First", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const politeP = alice.peerId > bashir.peerId ? alice : bashir;
  const otherP = politeP === alice ? bashir : alice;
  step(`${politeP.name} is polite and should wait; ${otherP.name} offers`);
  const p = await politeP.open({ viewport: "laptop", watchMedia: true, init: watchNegotiation });
  const o = await otherP.open({ viewport: "laptop", watchMedia: true, init: watchNegotiation });

  await joinAtOnce(p, o, "First");
  step("audio both ways, on tracks that are live");
  await p.waitForMedia("audio", { timeout: 45000 });
  await o.waitForMedia("audio", { timeout: 45000 });
  await waitFor(async () => (await p.inbound()).connected === 1 && (await o.inbound()).connected === 1, {
    timeout: 30000,
    message: "one connection each way",
  });
  const rolled = [...p.console, ...o.console].filter((l) => l.includes("ROLLBACK"));
  assert.deepEqual(rolled, [], "nobody rolled back");
  assert.equal(p.console.filter((l) => l.includes("OFFER made")).length, 0, `${politeP.name} did not open with an offer`);
  for (const [app, who] of [
    [p, politeP.name],
    [o, otherP.name],
  ]) {
    const got = await remoteAudio(app);
    assert.ok(got.length > 0, `${who} receives audio`);
    assert.ok(
      got.every((t) => !t.muted),
      `${who}'s remote voice is unmuted: ${JSON.stringify(got)}`,
    );
  }
});

test("a peer that rolled back its first offer still gets our voice unmuted", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Rolled", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const politeP = alice.peerId > bashir.peerId ? alice : bashir;
  const otherP = politeP === alice ? bashir : alice;
  step(`${politeP.name} opens with an offer anyway and rolls it back`);
  const p = await politeP.open({ viewport: "laptop", watchMedia: true, init: opensWithAnOffer });
  const o = await otherP.open({ viewport: "laptop", watchMedia: true, init: watchNegotiation });

  await joinAtOnce(p, o, "Rolled");
  await p.waitForMedia("audio", { timeout: 45000 });
  await o.waitForMedia("audio", { timeout: 45000 });
  assert.ok(
    p.console.some((l) => l.includes("ROLLBACK")),
    `${politeP.name} did roll its first offer back (the case under test happened)`,
  );

  step(`${otherP.name}'s voice reaches ${politeP.name} on a track that unmutes`);
  let last = [];
  await waitFor(
    async () => {
      last = await remoteAudio(p);
      return last.length > 0 && last.some((t) => !t.muted);
    },
    { timeout: 20000, message: `an unmuted remote voice on ${politeP.name}` },
  ).catch((e) => {
    throw new Error(`${e.message}: ${JSON.stringify(last)}`);
  });
  const back = await remoteAudio(o);
  assert.ok(
    back.length > 0 && back.some((t) => !t.muted),
    `${politeP.name}'s voice reaches ${otherP.name} unmuted: ${JSON.stringify(back)}`,
  );
});
