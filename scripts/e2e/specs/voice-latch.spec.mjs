// A page refreshed in the middle of a 1:1 comes back to the same call: the
// call is in view at once with the other person's face, Join goes back into
// it without ringing anybody or starting a second call, and the person who
// stayed never lost theirs.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");
const livePill = (app) => app.page.locator("button.live-join");

// Sound received over the live connections: total energy and packets. Bytes
// arriving prove nothing (a silent track still sends packets).
const heard = (app) =>
  app.page.evaluate(async () => {
    const t = { energy: 0, packets: 0, live: 0 };
    for (const pc of window.__pcs || []) {
      if (pc.connectionState !== "connected") continue;
      t.live++;
      (await pc.getStats()).forEach((r) => {
        if (r.type !== "inbound-rtp" || r.kind !== "audio") return;
        t.energy += r.totalAudioEnergy || 0;
        t.packets += r.packetsReceived || 0;
      });
    }
    return t;
  });

async function hears(app, waitFor, sleep, who) {
  await waitFor(
    async () => {
      const a = await heard(app);
      await sleep(1500);
      const b = await heard(app);
      return b.live > 0 && b.packets > a.packets && b.energy - a.energy > 1e-4;
    },
    { timeout: 60000, interval: 250, message: `${app.peer.name} to hear ${who} (non-silent audio)` },
  );
}

// The call clock on the bar, in seconds, or -1 when it shows none.
async function clock(app) {
  const m = /(\d+):(\d\d)/.exec(await bar(app).innerText().catch(() => ""));
  return m ? Number(m[1]) * 60 + Number(m[2]) : -1;
}

test("a refresh mid-call shows the live call at once, and Join goes back into the same call", async ({ world, assert, step, waitFor, sleep, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  const kinds = async (peer, kind) => (await peer.messages(dm.channelId)).filter((m) => m.kind === kind).length;

  step("Alice calls, Bashir answers, they hear each other");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  await hears(a, waitFor, sleep, "Bashir");
  await hears(b, waitFor, sleep, "Alice");
  await waitFor(async () => (await clock(a)) >= 0, { timeout: 30000, message: "Alice's call clock to run" });
  const missedBefore = await kinds(alice, "call-missed");

  step("Bashir refreshes: the live call is in his DM header, with Alice's face, within 1.5 s");
  await b.reload();
  const loaded = Date.now();
  await livePill(b).locator(".live-faces .avatar").first().waitFor({ timeout: 1500 });
  assert.ok(Date.now() - loaded <= 1500, "the live call shows within 1.5 s of the page loading");
  assert.ok(/Alice/.test(await b.page.locator("header").filter({ has: livePill(b) }).first().innerText()), "it is Alice's conversation that is open");
  await shot(b, "live call after refresh");
  assert.equal(await ringCard(b).count(), 0, "the refreshed page does not ring for the call it was in");
  assert.equal(await bar(a).count(), 1, "the refresh did not end Alice's call");
  const before = await clock(a);

  step("he clicks Join: the same call, nobody is rung, and they hear each other again");
  await livePill(b).click();
  await bar(b).waitFor({ timeout: 30000 });
  await hears(a, waitFor, sleep, "Bashir");
  await hears(b, waitFor, sleep, "Alice");
  assert.equal(await ringCard(a).count(), 0, "Alice gets no prompt when Bashir comes back");
  assert.equal(await ringCard(b).count(), 0, "nothing rings on Bashir's side");
  await waitFor(async () => /Voice connected/.test(await bar(a).innerText()), { timeout: 30000, message: "Alice connected" });
  assert.ok((await clock(a)) >= before && before >= 0, "Alice's call clock carried on: it is the same call");
  assert.equal(await kinds(alice, "call"), 0, "no call has ended yet on Alice's side");
  await shot(a, "same call after the other side refreshed");

  step("both leave: exactly one call on each side, and no missed call");
  await b.page.getByRole("button", { name: "End call" }).click();
  await bar(b).waitFor({ state: "detached", timeout: 15000 });
  await a.page.getByRole("button", { name: "End call" }).click();
  await bar(a).waitFor({ state: "detached", timeout: 15000 });
  await waitFor(async () => (await kinds(alice, "call")) === 1 && (await kinds(bashir, "call")) === 1, {
    timeout: 30000,
    message: "one call record on each side",
  });
  await sleep(4000); // a second record or a missed-call line would have landed by now
  assert.equal(await kinds(alice, "call"), 1, "exactly one call record for Alice");
  assert.equal(await kinds(bashir, "call"), 1, "exactly one call record for Bashir");
  assert.equal(await kinds(alice, "call-missed"), missedBefore, "no missed call was recorded");
  assert.equal(await kinds(bashir, "call-missed"), missedBefore, "no missed call was recorded on Bashir's side");
});

test("a refresh mid-call that is slow to come back still finds the call live", async ({ world, assert, step, waitFor, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });

  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  await hears(a, waitFor, sleep, "Bashir");

  step("Bashir refreshes and waits past the grace: Alice is told he left, and is still in the call");
  await b.reload();
  await a.page.getByText("Bashir left the call").and(a.page.locator(":not(.sr-only)")).waitFor({ timeout: 30000 });
  assert.equal(await bar(a).count(), 1, "Alice is still in the call");
  assert.equal(await ringCard(b).count(), 0, "Bashir is not rung for the call he was in");

  step("he joins: same call, both hear each other, one record each at the end");
  await livePill(b).click();
  await bar(b).waitFor({ timeout: 30000 });
  await hears(a, waitFor, sleep, "Bashir");
  await hears(b, waitFor, sleep, "Alice");
  assert.equal(await ringCard(a).count(), 0, "Alice gets no prompt");
  await b.page.getByRole("button", { name: "End call" }).click();
  await bar(b).waitFor({ state: "detached", timeout: 15000 });
  await a.page.getByRole("button", { name: "End call" }).click();
  await bar(a).waitFor({ state: "detached", timeout: 15000 });
  const calls = async (peer) => (await peer.messages(dm.channelId)).filter((m) => m.kind === "call").length;
  await waitFor(async () => (await calls(alice)) === 1 && (await calls(bashir)) === 1, { timeout: 30000, message: "one record each" });
  assert.equal((await alice.messages(dm.channelId)).filter((m) => m.kind === "call-missed").length, 0);
});
