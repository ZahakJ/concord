// A message built to cost its readers far more than its sender (the renderer's
// own marks typed into the text, quotes nested without end, an announcement
// token with a number in it) must not freeze or blank the chat of whoever opens
// it. It was stored, so on 0.69.35 the chat froze again on every open.
//
// The hostile sender runs E2E_OLD_BIN when it is set: from 0.69.36 the core
// strips control characters on send, so only an older (or hostile) core still
// puts the marks on the wire, and that is what the reader has to survive. The
// second test stores them on an older build and opens them on this one.
import path from "node:path";
import { test } from "../harness.mjs";
import { HOSTILE } from "../fixtures/hostile-markdown.mjs";

// What the open chat may cost: the whole feed's HTML, and how long the page
// may take to answer once the channel is open.
const MAX_FEED_HTML = 2_000_000;
const MAX_ANSWER_MS = 2000;

async function sendHostile(sender, channelId) {
  for (const h of HOSTILE) await sender.sendRaw(channelId, h.body);
  await sender.send(channelId, "after the hostile ones");
}

// Opens the channel on `app` and measures: until the canary row shows, then
// how long a trivial evaluate takes, then the feed's HTML size.
async function openAndMeasure(app, channel, guild, { assert, log, waitFor }) {
  const t0 = Date.now();
  await app.openChannel(channel, guild);
  await app.waitForMessage("after the hostile ones", { timeout: 30000 });
  const shown = Date.now() - t0;
  const t1 = Date.now();
  const html = await Promise.race([
    app.page.evaluate(() => [...document.querySelectorAll(".msg")].reduce((n, r) => n + r.innerHTML.length, 0)),
    new Promise((_, rej) => setTimeout(() => rej(new Error("the page did not answer")), 15000)),
  ]);
  const answer = Date.now() - t1;
  log(`canary shown after ${shown}ms; page answered in ${answer}ms; feed HTML ${html} characters`);
  assert.ok(answer < MAX_ANSWER_MS, `the page answers in time: ${answer}ms`);
  assert.ok(html < MAX_FEED_HTML, `the feed stays small: ${html} characters`);
  // Every hostile row is still a row: drawn safely, or as its plain fallback.
  // (A phone's window of rows is shorter than the six.)
  const rows = await app.page.locator(".msg").count();
  if (!app.isPhone) assert.ok(rows >= HOSTILE.length + 1, `every message has a row: ${rows}`);
  await waitFor(async () => (await app.composer().isEditable()) && true, { timeout: 5000, message: "the composer to stay usable" });
  const thrown = app.errors.filter((e) => /Invalid string length|Maximum call stack|RangeError/.test(e));
  assert.deepEqual(thrown, [], "no renderer error reaches the page");
}

test("hostile messages leave the chat usable, on a desktop and a phone", async ({ world, assert, step, log, waitFor }) => {
  const old = process.env.E2E_OLD_BIN;
  const [alice] = await world.peers(1, { start: false });
  if (old) alice.bin = path.resolve(old);
  await alice.start();
  await alice.unlock();
  const [bashir] = await world.peers(1, { names: ["Bashir"] });
  const g = await world.guild({ name: "Hostile", members: [alice, bashir] });
  const general = g.allChannels[0];

  step(`Alice (${old ? "an older core" : "this core"}) sends the hostile messages`);
  await sendHostile(alice, general.id);
  await bashir.waitForMessage(general.id, "after the hostile ones");

  step("Bashir opens the chat on a desktop");
  await openAndMeasure(await bashir.open(), general.name, "Hostile", { assert, log, waitFor });
  step("and on a phone");
  await openAndMeasure(await bashir.open({ viewport: "phone" }), general.name, "Hostile", { assert, log, waitFor });
});

test("hostile messages stored by an older build open safely after the upgrade", async ({ world, assert, step, log, waitFor }) => {
  const old = process.env.E2E_OLD_BIN;
  if (!old) {
    log("E2E_OLD_BIN not set: skipped (point it at concord-web 0.69.35)");
    return;
  }
  const [alice, bashir] = await world.peers(2, { start: false });
  for (const p of [alice, bashir]) {
    p.bin = path.resolve(old);
    await p.start();
    await p.unlock();
  }
  const g = await world.guild({ name: "Hostile", members: [alice, bashir] });
  const general = g.allChannels[0];
  await sendHostile(alice, general.id);
  await bashir.waitForMessage(general.id, "after the hostile ones");

  step("Bashir upgrades with the messages in his database");
  bashir.bin = undefined;
  await bashir.restart();
  const stored = await bashir.messages(general.id);
  assert.ok(stored.length >= HOSTILE.length + 1, `the stored rows are all there: ${stored.length}`);
  assert.ok(
    stored.every((m) => !/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(m.content || "")),
    "the core hands the page no control characters from stored history",
  );
  await openAndMeasure(await bashir.open(), general.name, "Hostile", { assert, log, waitFor });
});
