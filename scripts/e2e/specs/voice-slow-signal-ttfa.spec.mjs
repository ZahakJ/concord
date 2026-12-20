// Time to first audio when signals are slow. Between two homes the first
// offer and answer can take several seconds to cross (the far node is reached
// through a relay circuit before a direct connection exists). One side's
// page applies everything it receives SIGNAL_DELAY_MS late, so the first
// answer lands after the watchdog's offer deadline. A slow-but-alive answer
// must still connect the call within a second or two of arriving: it used to
// set off a re-offer and an ICE restart that crossed with it, and the call
// sat silent for most of half a minute.
import { test } from "../harness.mjs";
import { fixme } from "../callkit.mjs";

const DELAY_MS = Number(process.env.SIGNAL_DELAY_MS || 4500);
const TTFA_MS = Number(process.env.TTFA_MS || DELAY_MS + 3000);
const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

// Every call signal reaching this page arrives ms late, in order: what a slow
// node-to-node path does to it. Applied where the core's event stream hands
// signals to the page, so the call code sees them late, not partly applied.
function slowSignals(ms) {
  const add = EventSource.prototype.addEventListener;
  EventSource.prototype.addEventListener = function (name, fn, ...rest) {
    if (name !== "voice-signal" || typeof fn !== "function") return add.call(this, name, fn, ...rest);
    return add.call(this, name, (e) => setTimeout(() => fn.call(this, e), ms), ...rest);
  };
}

async function watchFirstAudio(app) {
  await app.page.evaluate(() => {
    window.__firstAudioAt = 0;
    clearInterval(window.__firstAudioPoll);
    window.__firstAudioPoll = setInterval(async () => {
      for (const pc of window.__pcs || []) {
        if (pc.connectionState === "closed") continue;
        (await pc.getStats()).forEach((r) => {
          if (r.type === "inbound-rtp" && r.kind === "audio" && (r.totalSamplesReceived || r.packetsReceived) > 0 && !window.__firstAudioAt) {
            window.__firstAudioAt = Date.now();
            clearInterval(window.__firstAudioPoll);
          }
        });
      }
    }, 10);
  });
}
const firstAudio = (app) => app.page.evaluate(() => window.__firstAudioAt || 0);

for (const relay of [false, true]) {
  for (const slow of ["polite", "impolite"]) {
  // With the polite side's inbound slow, its hold on its first offer ends
  // before the far offer arrives, so it rolls that offer back: 9.2 s to
  // audio direct, and relay-only the rolled-back connection fails its checks
  // at once and never recovers. Open; see the 2026-12-20 worklog.
  const reg = slow === "polite" ? (n, f, o) => fixme(n, f, o, "polite side slow: rollback of a first offer") : test;
  reg(`time to first audio with slow signals: a DM call${relay ? ", relay only" : ""}, the ${slow} side's inbound slow`, async ({ world, assert, step, waitFor }) => {
    const [alice, bashir] = await world.peers(2);
    await world.guild({ name: "T", members: [alice, bashir] });
    await world.dm(alice, bashir);
    if (relay) {
      for (const p of [alice, bashir]) {
        p.env.CONCORD_GUEST_BASE = world.gateway;
        p.env.CONCORD_DEV_STAGED_RELAY = "1";
        await p.restart();
      }
    }
    // The polite side is the one with the higher peer id (lib/voice.js).
    const politeP = alice.peerId > bashir.peerId ? alice : bashir;
    const slowP = slow === "polite" ? politeP : politeP === alice ? bashir : alice;
    const prefs = relay ? { hideCallIp: true } : undefined;
    const init = (p) => (p === slowP ? `(${slowSignals})(${DELAY_MS})` : undefined);
    const a = await alice.open({ viewport: "laptop", watchMedia: true, prefs, init: init(alice) });
    const b = await bashir.open({ viewport: "laptop", watchMedia: true, prefs, init: init(bashir) });
    await a.openDM("Bashir");
    await a.page.getByRole("button", { name: "Start a call" }).click();
    await ringCard(b).waitFor({ timeout: 45000 });
    await Promise.all([watchFirstAudio(a), watchFirstAudio(b)]);
    step(`Bashir answers; ${slowP.name}'s signals arrive ${DELAY_MS} ms late`);
    const t0 = Date.now();
    await ringCard(b).getByRole("button", { name: "Answer" }).click();
    await waitFor(async () => (await firstAudio(a)) && (await firstAudio(b)), { timeout: 90000, message: "first audio on both ends" });
    const ms = [(await firstAudio(a)) - t0, (await firstAudio(b)) - t0];
    console.log(`TTFA slow signals${relay ? ", relay" : ""}, ${slow} slow (caller / callee): ${ms[0]} ms / ${ms[1]} ms`);
    for (const x of ms) assert.ok(x < TTFA_MS, `first audio after ${x} ms (limit ${TTFA_MS})`);
    await bar(a).waitFor();
  }, { timeout: 240000 });
  }
}
