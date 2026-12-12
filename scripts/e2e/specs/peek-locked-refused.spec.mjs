// A locked room refuses peeks. Alice shares her screen in Lounge and locks it:
// Carol cannot peek, and a raw "want" from her node gets "deny locked" and no
// connection. Unlocked, Carol peeks; Alice locks again and Carol's picture
// stops within a second, the peek saying why.
import { test } from "../harness.mjs";
import { withPeek, joinRoom, channelId, pcReport, signalsFrom, peekState } from "../peekkit.mjs";

async function lockButton(app, label) {
  if (!(await app.page.getByRole("button", { name: label }).count())) {
    await app.page.getByRole("button", { name: /^Return/ }).first().click();
  }
  await app.page.getByRole("button", { name: label }).first().click();
}

test("a locked room refuses a peek and ends the ones in progress", async ({ world, assert, step, waitFor, log, sleep }) => {
  const [alice, carol] = await world.peers(2, { names: ["Alice", "Carol"] });
  await world.guild({ name: "Studio", members: [alice, carol], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const c = await carol.open({ viewport: "laptop", watchMedia: true });
  await withPeek(a);
  await withPeek(c);
  const lounge = await channelId(carol, "Lounge");

  step("Alice shares her screen in Lounge and locks it");
  await joinRoom(a, "Studio", "Lounge");
  await a.page.getByRole("button", { name: "Share screen" }).first().click();
  await lockButton(a, "Lock call");
  await a.page.getByRole("button", { name: "Unlock call" }).first().waitFor({ timeout: 10000 });
  await sleep(4500); // past the door's settling time
  await c.openGuild("Studio");
  await waitFor(() => c.page.evaluate((ch) => !window.__concordPeek.canPeek(ch), lounge), { timeout: 15000, message: "Carol to know the room is locked" });
  assert.equal(await c.page.evaluate((ch) => window.__concordPeek.startPeek(ch), lounge), false, "Carol's page asked to peek at a locked room");

  step("Carol's node asks anyway: deny locked, no connection, no picture");
  const pcsBefore = (await pcReport(a)).length;
  const heard = signalsFrom(carol, alice.peerId);
  await carol.rpc("PeekVoice", lounge, "");
  const renew = setInterval(() => carol.rpc("PeekVoice", lounge, "").catch(() => {}), 2000);
  try {
    await sleep(1000);
    await carol.rpc("RelaySignal", alice.peerId, JSON.stringify({ peek: lounge, t: "want", n: "raw-1", kind: "screen", tier: "thumb" }));
    const deny = await waitFor(() => heard.list().find((m) => m.n === "raw-1"), { timeout: 10000, message: "Alice's answer to the raw want" });
    assert.equal(deny.t, "deny");
    assert.equal(deny.why, "locked");
    await sleep(2000);
  } finally {
    clearInterval(renew);
    await carol.rpc("UnpeekVoice", lounge, "").catch(() => {});
  }
  assert.ok(!heard.list().some((m) => m.t === "offer"), "a locked room offered a peek");
  assert.equal((await pcReport(a)).length, pcsBefore, "Alice made a connection for the raw want");
  assert.equal((await c.inbound()).video, 0, "Carol received a picture from a locked room");
  heard.close();

  step("Alice unlocks; Carol peeks and sees the screen");
  await lockButton(a, "Unlock call");
  await a.page.getByRole("button", { name: "Lock call" }).first().waitFor({ timeout: 10000 });
  await waitFor(() => c.page.evaluate((ch) => window.__concordPeek.canPeek(ch), lounge), { timeout: 15000, message: "Carol to know the room is open" });
  await waitFor(() => c.page.evaluate((ch) => window.__concordPeek.roomSources(ch).length > 0, lounge), { timeout: 15000, message: "the share to be peekable again" });
  assert.ok(await c.page.evaluate((ch) => window.__concordPeek.startPeek(ch), lounge));
  await waitFor(async () => (await peekState(c))?.state === "live", { timeout: 30000, message: "Carol's peek to go live" });
  await c.waitForMedia("video");

  step("Alice locks: Carol's picture stops within a second");
  await lockButton(a, "Lock call");
  const t0 = Date.now();
  await waitFor(async () => (await peekState(c))?.state === "locked", { timeout: 1000, interval: 50, message: "Carol's peek to end as locked" });
  const took = Date.now() - t0;
  log(`Carol's peek ended ${took} ms after the lock was pressed`);
  await waitFor(async () => !(await pcReport(c)).some((p) => p.state !== "closed"), { timeout: 1000, message: "Carol's connection to close" });
  await waitFor(async () => !(await pcReport(a)).some((p) => p.state !== "closed" && p.peek), { timeout: 2000, message: "Alice's peek to close" });
  const v1 = (await c.inbound()).video;
  await sleep(1500);
  assert.equal((await c.inbound()).video, v1, "video still arriving after the lock");
});
