// One account, several pages on one core, and calls still just work.
//
// A frozen page (a mobile browser in the background, a page whose event stream
// stays connected with nothing running behind it) used to hold the call room for nobody: the core
// only gave a call up when the page's /events stream closed, so the account's
// other pages took the room as theirs and never rang. And with two live pages
// on one core, both answered the far side's signalling, so the call's audio
// went to whichever won — often a tab nobody was looking at. Now a page holding
// a call beats, a page that stops loses it, and a call's media goes to the one
// page that answered it while the others say where it is.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");
const elsewhere = (app) => app.page.locator(".ring-card", { hasText: "In a call on another device" });
const pcs = (app) => app.page.evaluate(() => (window.__pcs || []).filter((pc) => pc.connectionState !== "closed").length);

async function pair(world) {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  return { alice, bashir, dm };
}

async function call(app, name) {
  await app.openDM(name);
  await app.page.getByRole("button", { name: "Start a call" }).click();
  await bar(app).waitFor({ timeout: 30000 });
}

test("a frozen page holding the call does not stop it ringing on a live one", async ({ world, assert, step, log, waitFor, sleep, shot }) => {
  const { alice, bashir, dm } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const ghost = await bashir.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await b.openDM("Alice");

  step("Alice calls; Bashir answers on one page, which then freezes with its event stream open");
  await call(a, "Bashir");
  await ringCard(ghost).getByRole("button", { name: "Answer" }).click({ timeout: 45000 });
  await bar(ghost).waitFor({ timeout: 30000 });
  await elsewhere(b).waitFor({ timeout: 20000 });
  // Paused in the debugger: no script runs — no beat, no pagehide — while the
  // page's event stream stays open, which is what a frozen page looks like to
  // the core.
  const cdp = await ghost.ctx.newCDPSession(ghost.page);
  await cdp.send("Debugger.enable");
  await cdp.send("Debugger.pause");
  const frozenAt = Date.now();
  const ran = await Promise.race([ghost.page.evaluate(() => 1).catch(() => 0), sleep(1500).then(() => 0)]);
  assert.equal(ran, 0, "the ghost page still runs script");
  assert.equal(await bashir.rpc("VoiceHeldElsewhere", "probe"), dm.channelId, "the ghost's stream is attached and holds the call");
  log(`seats while the ghost is paused: ${JSON.stringify(await bashir.rpc("VoiceSeats"))}`);

  step("Alice hangs up and calls again while the paused page still holds the room");
  await a.page.getByRole("button", { name: "End call" }).first().click();
  await bar(a).waitFor({ state: "detached", timeout: 30000 });
  await sleep(1000);
  const calledAt = Date.now();
  await call(a, "Bashir");
  log(`still held by the ghost when Alice called again: ${JSON.stringify(await bashir.rpc("VoiceSeats"))}`);

  step("the live page rings within 20 s, and answering it carries audio both ways");
  await ringCard(b).waitFor({ timeout: 20000 });
  const rangIn = (Date.now() - calledAt) / 1000;
  log(`rang ${rangIn.toFixed(1)} s after the call, ${((Date.now() - frozenAt) / 1000).toFixed(1)} s after the pause`);
  await shot(b, "live page ringing");
  assert.ok(rangIn <= 20, `the live page rang after ${rangIn}s`);
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  await bar(b).waitFor({ timeout: 30000 });
  const inB = await b.waitForMedia("audio");
  const inA = await a.waitForMedia("audio");
  log(`inbound on Bashir's live page: ${JSON.stringify(inB)}; on Alice's: ${JSON.stringify(inA)}`);
  assert.ok(inB.audio > 0 && inA.audio > 0);
  const seats = await bashir.rpc("VoiceSeats");
  log(`seats after answering: ${JSON.stringify(seats)}`);
  assert.equal(Object.keys(seats.seats).length, 1, "one page holds the call");
  assert.ok(dm.channelId in seats.seats);
});

test("two live pages: the call's media goes to the one that answered", async ({ world, assert, step, log, waitFor, shot }) => {
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b1 = await bashir.open({ viewport: "laptop", watchMedia: true });
  const b2 = await bashir.open({ viewport: "laptop", watchMedia: true });

  step("Alice calls; both of Bashir's pages ring; he answers on one");
  await call(a, "Bashir");
  await ringCard(b1).waitFor({ timeout: 45000 });
  await ringCard(b2).waitFor({ timeout: 45000 });
  await ringCard(b1).getByRole("button", { name: "Answer" }).click();
  await bar(b1).waitFor({ timeout: 30000 });

  step("audio arrives on the page that answered; the other says where the call is and has no connection");
  const in1 = await b1.waitForMedia("audio");
  await a.waitForMedia("audio");
  await elsewhere(b2).waitFor({ timeout: 20000 });
  await ringCard(b2).waitFor({ state: "detached", timeout: 10000 });
  await shot(b2, "in a call on another device");
  const made = await b2.page.evaluate(() => (window.__pcs || []).length);
  log(`answering page inbound: ${JSON.stringify(in1)}; other page: ${made} peer connection(s) ever made, ${JSON.stringify(await b2.inbound())}`);
  assert.ok(in1.audio > 0);
  assert.equal(made, 0, "the page that did not answer made no peer connection");
  assert.equal(await bar(b2).count(), 0);

  step("Take it here: the call moves to the second page, and the first lets go of it");
  await elsewhere(b2).getByRole("button", { name: "Take it here" }).click();
  await bar(b2).waitFor({ timeout: 30000 });
  const in2 = await b2.waitForMedia("audio");
  await waitFor(async () => (await pcs(b1)) === 0, { timeout: 20000, message: "the first page to drop its connection" });
  await elsewhere(b1).waitFor({ timeout: 20000 });
  await a.waitForMedia("audio");
  log(`after Take it here: second page inbound ${JSON.stringify(in2)}; first page open connections ${await pcs(b1)}`);
});

// The callee hears the caller. Reported: Avicenna calls zman, zman answers,
// zman hears nothing while Avicenna hears zman — and the other way round both
// hear each other. So the callee's side is checked for audio that is PLAYED,
// not only received, on both ways in: the ring's Answer, and "Live · Join" in
// the conversation.
async function hearsCaller({ a, b, assert, log, waitFor }, how) {
  const inB = await b.waitForMedia("audio");
  const inA = await a.waitForMedia("audio");
  const play = await waitFor(
    async () => {
      const p = await b.audioPlayback();
      return p.playing && p.energy > 0 && p.level > 0 ? p : null;
    },
    { timeout: 20000, message: `the callee (${how}) to play the caller's audio` },
  );
  const back = await a.audioPlayback();
  log(`${how}: callee inbound ${JSON.stringify(inB)}, playback ${JSON.stringify(play)}`);
  log(`${how}: caller inbound ${JSON.stringify(inA)}, playback ${JSON.stringify(back)}`);
  assert.ok(inB.audio > 0 && play.playing && play.level > 0);
  assert.ok(back.playing, "the caller plays the callee's audio too");
}

test("the callee hears the caller after Answer", async ({ world, assert, step, log, waitFor }) => {
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  step("Alice calls, Bashir answers from the ring card");
  await call(a, "Bashir");
  await ringCard(b).getByRole("button", { name: "Answer" }).click({ timeout: 45000 });
  await bar(b).waitFor({ timeout: 30000 });
  await hearsCaller({ a, b, assert, log, waitFor }, "Answer");
});

test("the callee hears the caller after Live · Join", async ({ world, assert, step, log, waitFor }) => {
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await b.openDM("Alice");
  step("Alice calls, Bashir joins from the conversation's Live · Join");
  await call(a, "Bashir");
  await b.page.getByRole("button", { name: /Live.*Join/ }).click({ timeout: 45000 });
  await bar(b).waitFor({ timeout: 30000 });
  await hearsCaller({ a, b, assert, log, waitFor }, "Live · Join");
});

// Alone in a voice room in a tab that has been hidden for a while: Chrome then
// runs the page's own timers once a minute (no peer connection exempts it), so
// a beat on setInterval went quiet and the core took the call away after
// fifteen seconds. The beat runs on a worker's timer instead. Here the page's
// timers are slowed the way Chrome slows them, and the call must outlive the
// deadline.
test("alone in a voice room with the page's timers throttled, the call is kept", async ({ world, assert, step, log, sleep }) => {
  const [bashir] = await world.peers(1);
  await world.guild({ name: "Studio", members: [bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await b.page.evaluate(() => {
    // Intensive throttling: a timer of a second or more fires once a minute.
    const si = window.setInterval;
    const st = window.setTimeout;
    window.setInterval = (fn, ms, ...a) => si(fn, ms >= 1000 ? 60000 : ms, ...a);
    window.setTimeout = (fn, ms, ...a) => st(fn, ms >= 1000 ? 60000 : ms, ...a);
  });
  step("Bashir joins the Lounge alone, and nobody else ever comes");
  await b.openGuild("Studio");
  await b.page.locator(".channel", { hasText: "Lounge" }).first().click();
  await b.page.locator(".voice-bar, .voice-line").first().waitFor({ timeout: 45000 });
  assert.equal(await pcs(b), 0, "alone: no peer connection to exempt the page");
  step("past the fifteen-second deadline, the core still has him in the room");
  await sleep(22000);
  const seats = await bashir.rpc("VoiceSeats");
  log(`seats after 22 s with the page's timers throttled: ${JSON.stringify(seats)}`);
  assert.equal(Object.keys(seats.seats).length, 1, "the page lost its seat");
  assert.equal(await b.page.locator(".voice-bar, .voice-line").count() > 0, true, "the call bar is gone");
});
