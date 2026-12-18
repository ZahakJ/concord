// Time to first audio: from the click that completes a call (Answer, or the
// second person joining a room) to the first audio decoded on each end. On
// loopback the handshake is all there is, so this is what the code costs.
// Every case prints its numbers; each must be under TTFA_MS on both ends.
import { test } from "../harness.mjs";

const TTFA_MS = Number(process.env.TTFA_MS || 1500);
const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

function answersOnly() {
  RTCPeerConnection.prototype.createOffer = function () {
    return Promise.reject(new DOMException("this side only answers", "InvalidStateError"));
  };
}

// Starts a 10 ms poll in the page for the first decoded audio sample.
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

async function measure(apps, t0, waitFor) {
  await waitFor(async () => (await Promise.all(apps.map(firstAudio))).every(Boolean), {
    timeout: 30000,
    message: "first audio on both ends",
  });
  return Promise.all(apps.map(async (app) => (await firstAudio(app)) - t0));
}

function report(label, ms, assert) {
  console.log(`TTFA ${label}: ${ms.map((m) => `${m} ms`).join(" / ")}`);
  for (const m of ms) assert.ok(m < TTFA_MS, `${label}: first audio after ${m} ms (limit ${TTFA_MS})`);
}

test("time to first audio: a DM call, from Answer", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "T", members: [alice, bashir] });
  await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await ringCard(b).waitFor({ timeout: 45000 });
  await Promise.all([watchFirstAudio(a), watchFirstAudio(b)]);
  step("Bashir answers");
  const t0 = Date.now();
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  report("DM call (caller / callee)", await measure([a, b], t0, waitFor), assert);
});

for (const order of ["lower id first", "higher id first"]) {
  test(`time to first audio: a voice room, ${order}`, async ({ world, assert, step, waitFor }) => {
    const [alice, bashir] = await world.peers(2);
    await world.guild({ name: "T", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
    const lo = alice.peerId < bashir.peerId ? alice : bashir;
    const hi = lo === alice ? bashir : alice;
    const [firstP, secondP] = order === "lower id first" ? [lo, hi] : [hi, lo];
    const f = await firstP.open({ viewport: "laptop", watchMedia: true });
    const s = await secondP.open({ viewport: "laptop", watchMedia: true });
    for (const app of [f, s]) await app.openGuild("T");
    await room(f, "Lounge").click();
    await bar(f).waitFor({ timeout: 45000 });
    await Promise.all([watchFirstAudio(f), watchFirstAudio(s)]);
    step("the second one joins");
    const t0 = Date.now();
    await room(s, "Lounge").click();
    report(`room, ${order} (first / second)`, await measure([f, s], t0, waitFor), assert);
  });
}

for (const role of ["polite", "impolite"]) {
  test(`time to first audio: an answer-only peer, we are ${role}`, async ({ world, assert, step, waitFor }) => {
    const [alice, bashir] = await world.peers(2);
    await world.guild({ name: "T", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
    const hi = alice.peerId > bashir.peerId ? alice : bashir;
    const lo = hi === alice ? bashir : alice;
    const usP = role === "polite" ? hi : lo;
    const themP = usP === hi ? lo : hi;
    const them = await themP.open({ viewport: "laptop", watchMedia: true, init: answersOnly });
    const us = await usP.open({ viewport: "laptop", watchMedia: true });
    for (const app of [them, us]) await app.openGuild("T");
    await room(them, "Lounge").click();
    await bar(them).waitFor({ timeout: 45000 });
    await Promise.all([watchFirstAudio(them), watchFirstAudio(us)]);
    step("we join");
    const t0 = Date.now();
    await room(us, "Lounge").click();
    report(`answer-only peer, we are ${role} (us / them)`, await measure([us, them], t0, waitFor), assert);
  });
}
