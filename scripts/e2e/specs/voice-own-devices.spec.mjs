// A call belongs to the person, not to one of their devices. When one device
// answers, the others stop ringing and say where the call is; "Switch here"
// moves it, and the people on the other end see one of them the whole way
// through: no second tile, no second voice.
import { test } from "../harness.mjs";

// A call in progress: the sidebar bar on a computer, the pill on a phone.
const bar = (app) => app.page.locator(".voice-bar:visible, .voice-line:visible, .call-pill:visible").first();
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");
// The card on a computer, the one line on a phone (OwnDeviceLine).
const ownCard = (app) => app.page.locator(".ring-card.own-device-call, .odl");
const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();

async function threeOfUs(world, channels = []) {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Calls", members: [alice, bashir], channels });
  const phone = await world.linkDevice(alice, { name: "AlicePhone" });
  await world.settleGuild({ id: g.id, name: g.name }, [alice, phone]);
  return { alice, bashir, phone, g };
}

test("answering on one device stops the ring on the other, and Switch here moves the call", async ({ world, assert, step, waitFor, sleep, shot }) => {
  const { alice, bashir, phone } = await threeOfUs(world);
  const dm = await world.dm(bashir, alice);
  await waitFor(async () => (await phone.guilds()).some((x) => x.id === dm.id), {
    timeout: 60000,
    message: "the phone to have the conversation",
  });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const p = await phone.open({ viewport: "phone", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });

  step("Bashir calls Alice: both her devices ring");
  await b.openDM("Alice");
  await b.page.getByRole("button", { name: "Start a call" }).click();
  await bar(b).waitFor({ timeout: 30000 });
  await ringCard(a).waitFor({ timeout: 45000 });
  await ringCard(p).waitFor({ timeout: 45000 });
  await shot(p, "phone ringing");

  step("Alice answers on the laptop: the phone stops ringing and says where the call is");
  await ringCard(a).getByRole("button", { name: "Answer" }).click();
  await a.waitForMedia("audio");
  await b.waitForMedia("audio");
  await ringCard(p).waitFor({ state: "detached", timeout: 15000 });
  await ownCard(p).waitFor({ timeout: 20000 });
  assert.match(await ownCard(p).innerText(), /In call on/);
  // On the phone it is one slim line under the top bar, not a ring-sized
  // card laid over the header and its navigation.
  {
    const line = await ownCard(p).boundingBox();
    const bars = p.page.locator(".mtopbar:visible");
    const top = (await bars.count()) ? await bars.first().boundingBox() : null;
    assert.ok(line.height <= 64, `the phone's line is ${line.height}px tall`);
    assert.ok(!top || line.y >= top.y + top.height - 1, `the line (y ${line.y}) covers the top bar (to ${top && top.y + top.height})`);
  }
  await shot(p, "in call on the laptop");
  // Through several heartbeats: it does not start ringing again.
  for (let i = 0; i < 3; i++) {
    await sleep(3000);
    assert.equal(await ringCard(p).count(), 0, "the phone is not rung for a call the laptop holds");
  }

  step("Switch here on the phone: the call moves, and Bashir's call carries on throughout");
  const watch = watchBar(b);
  await ownCard(p).getByRole("button", { name: "Switch here" }).click();
  await bar(p).waitFor({ timeout: 30000 });
  await bar(a).waitFor({ state: "detached", timeout: 30000 });
  await p.waitForMedia("audio");
  await b.waitForMedia("audio");
  const seen = await watch.stop();
  assert.ok(!seen.some((t) => /Reconnecting|Calling/.test(t)), `Bashir's bar wavered: ${JSON.stringify([...new Set(seen)])}`);
  assert.equal(await b.page.getByText("Alice left the call").and(b.page.locator(":not(.sr-only)")).count(), 0);
  await waitFor(async () => (await b.inbound()).connected === 1, { timeout: 30000, message: "Bashir to hold one connection, to the phone" });
  await shot(b, "after the switch");

  step("and the laptop now says the call is on the phone");
  await ownCard(a).waitFor({ timeout: 20000 });
  await shot(a, "laptop after the switch");
});

test("in a voice channel the room sees one of you while the call moves", async ({ world, assert, step, waitFor, shot }) => {
  const { bashir, alice, phone } = await threeOfUs(world, [{ name: "Lounge", type: "voice" }]);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const p = await phone.open({ viewport: "phone", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  for (const app of [b, a]) {
    await app.openGuild("Calls");
    await room(app, "Lounge").click();
    await bar(app).waitFor({ timeout: 45000 });
  }
  await a.waitForMedia("audio");
  await b.waitForMedia("audio");

  step("the phone is told the laptop is in Lounge");
  await ownCard(p).waitFor({ timeout: 30000 });
  assert.match(await ownCard(p).innerText(), /In call on[\s\S]*Lounge/);
  await shot(p, "in Lounge on the laptop");

  step("Switch here: Bashir sees exactly one Alice in Lounge at every moment");
  const alices = () => b.page.locator(".vc-member", { hasText: "Alice" }).count();
  const counts = [];
  let sampling = true;
  const sampler = (async () => {
    while (sampling) {
      counts.push(await alices().catch(() => -1));
      await new Promise((r) => setTimeout(r, 200));
    }
  })();
  await ownCard(p).getByRole("button", { name: "Switch here" }).click();
  await bar(p).waitFor({ timeout: 30000 });
  await bar(a).waitFor({ state: "detached", timeout: 30000 });
  await p.waitForMedia("audio");
  await b.waitForMedia("audio");
  await new Promise((r) => setTimeout(r, 4000));
  sampling = false;
  await sampler;
  assert.ok(counts.length > 10, "sampled the switch");
  assert.ok(counts.every((n) => n === 1), `Bashir's Lounge showed ${JSON.stringify(counts)} Alices`);
  await waitFor(async () => (await b.inbound()).connected === 1, { timeout: 30000, message: "Bashir to hold one connection" });
  await shot(b, "one Alice");
});

// watchBar samples a page's call bar text until stop() and returns what it saw.
function watchBar(app) {
  const seen = [];
  let on = true;
  const loop = (async () => {
    while (on) {
      const t = await bar(app).first().innerText().catch(() => "");
      seen.push(t);
      await new Promise((r) => setTimeout(r, 200));
    }
  })();
  return {
    async stop() {
      on = false;
      await loop;
      return seen;
    },
  };
}
