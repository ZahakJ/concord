// Two sides that offer at once must still end up in one call, whatever the
// other side does about it. Perfect negotiation has the polite side (the
// higher peer id) roll back its own offer and answer; a client that does not
// (Brahma's Pocket did not, and four calls went silent) left our impolite
// side ignoring its offer while it ignored ours. Here the polite side is made
// to behave that way: it sends its own offer and refuses ours. The call must
// still carry audio both ways. Every description both sides set is printed,
// for the first negotiation and for a renegotiation of ours afterwards.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();

// Every description a page sets, logged with its SDP.
function logSdp() {
  for (const m of ["setLocalDescription", "setRemoteDescription"]) {
    const orig = RTCPeerConnection.prototype[m];
    RTCPeerConnection.prototype[m] = function (desc) {
      (window.__specPcs ||= new Set()).add(this);
      const p = orig.call(this, desc);
      Promise.resolve(p).then(
        () => {
          const d = m === "setLocalDescription" ? this.localDescription : this.remoteDescription;
          if (d?.sdp) console.log(`SDP ${m === "setLocalDescription" ? "local" : "remote"} ${d.type}\n${d.sdp}`);
          else if (desc?.type === "rollback") console.log(`SDP local rollback`);
        },
        () => {},
      );
      return p;
    };
  }
}

// A peer that keeps its own offer in glare: an incoming offer is held until
// this side has had time to make its own, and then refused while that one is
// outstanding. Its descriptions are logged too.
function keepsItsOwnOffer() {
  // It does not hold its first offer back either (INITIAL_HOLD_MS).
  const st = window.setTimeout;
  window.setTimeout = function (fn, ms, ...rest) {
    return st.call(this, fn, ms === 1750 ? 0 : ms, ...rest);
  };
  for (const m of ["setLocalDescription", "setRemoteDescription"]) {
    const orig = RTCPeerConnection.prototype[m];
    RTCPeerConnection.prototype[m] = function (desc) {
      const p = orig.call(this, desc);
      Promise.resolve(p).then(
        () => {
          const d = m === "setLocalDescription" ? this.localDescription : this.remoteDescription;
          if (d?.sdp) console.log(`SDP ${m === "setLocalDescription" ? "local" : "remote"} ${d.type}\n${d.sdp}`);
        },
        () => {},
      );
      return p;
    };
  }
  const srd = RTCPeerConnection.prototype.setRemoteDescription;
  RTCPeerConnection.prototype.setRemoteDescription = async function (desc) {
    if (desc && desc.type === "offer") {
      await new Promise((r) => setTimeout(r, 1500));
      if (this.signalingState === "have-local-offer") {
        console.log("glare: keeping our own offer");
        throw new DOMException("glare: keeping our own offer", "InvalidStateError");
      }
    }
    return srd.call(this, desc);
  };
}

test("glare with a peer that never yields still connects, audio both ways", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Glare", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  // The polite side by our rule is the one with the higher peer id: that is
  // the one that should yield, so that is the one made not to.
  const stubborn = alice.peerId > bashir.peerId ? alice : bashir;
  const other = stubborn === alice ? bashir : alice;
  step(`${stubborn.name} keeps its own offer; ${other.name} is the impolite side`);
  const s = await stubborn.open({ viewport: "laptop", watchMedia: true, init: keepsItsOwnOffer });
  const o = await other.open({ viewport: "laptop", watchMedia: true, init: logSdp });
  for (const app of [s, o]) await app.openGuild("Glare");
  const dump = (label) => {
    for (const [app, who] of [
      [o, `${other.name} (ours)`],
      [s, `${stubborn.name} (stubborn)`],
    ]) {
      for (const line of app.console.filter((l) => l.includes("SDP ") && !l.startsWith("~"))) console.log(`--- ${label} ${who} ${line}`);
      // Mark what has been printed, so the next dump prints only what is new.
      app.console = app.console.map((l) => (l.includes("SDP ") && !l.startsWith("~") ? `~${l}` : l));
    }
  };

  step("both join at once: both offer");
  await Promise.all([room(s, "Lounge").click(), room(o, "Lounge").click()]);
  await Promise.all([bar(s).waitFor({ timeout: 45000 }), bar(o).waitFor({ timeout: 45000 })]);

  step("the call connects and audio flows both ways");
  try {
    await s.waitForMedia("audio", { timeout: 45000 });
    await o.waitForMedia("audio", { timeout: 45000 });
  } finally {
    dump("FIRST");
  }
  await waitFor(async () => (await o.inbound()).connected === 1 && (await s.inbound()).connected === 1, {
    timeout: 30000,
    message: "one connection each way",
  });
  const refused = s.console.filter((l) => /keeping our own offer/.test(l)).length;
  assert.ok(refused > 0, "the stubborn side did refuse an offer (the glare happened)");

  step("a renegotiation of ours afterwards, for comparison");
  const pcs = await o.page.evaluate(() => {
    for (const pc of window.__specPcs || []) if (pc.connectionState === "connected") pc.restartIce();
    return window.__specPcs?.size || 0;
  });
  assert.ok(pcs > 0, "found our connection to renegotiate");
  await waitFor(async () => o.console.some((l) => /^\[log\] SDP local offer/.test(l)), {
    timeout: 20000,
    message: "our renegotiation offer",
  });
  await s.waitForMedia("audio", { timeout: 30000 });
  dump("RENEG");
  await shot(o, "connected through glare");
});
