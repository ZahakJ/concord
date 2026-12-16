// "Since you were away" lives in the Inbox, one block per guild, and survives
// being used. It used to be a card in the feed, drawn only under one channel's
// NEW divider: tapping a channel on it dismissed it, and coming back to a
// channel already read left it nowhere to draw. Now going somewhere from the
// summary ticks that item and keeps it; a guild's block goes once everything on
// it has been visited, or when it is cleared.
import { test } from "../harness.mjs";

const HOUR = 3600_000;

// Bashir last read every channel of the guild six hours ago, then Alice wrote
// in three of them and named him once. Returns his page, open on the guild.
async function awayFromGuild({ world, waitFor, step }) {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Away", members: [alice, bashir], channels: ["forge", "lounge"] });
  const general = g.allChannels.find((c) => c.name === "general").id;
  const { forge, lounge } = g.channels;

  step("Bashir read the whole guild six hours ago");
  const then = Date.now() - 6 * HOUR;
  for (const c of g.allChannels) await bashir.rpc("MarkRead", c.id, then);

  step("and since then Alice has been busy");
  await alice.send(general, "@Bashir the forge is lit, come and look");
  await alice.send(forge, "first pour of the morning");
  await alice.send(forge, "second pour, cleaner");
  await alice.send(lounge, "kettle is on");
  for (const [ch, t] of [[general, "the forge is lit"], [forge, "second pour"], [lounge, "kettle is on"]]) {
    await bashir.waitForMessage(ch, (m) => m.content.includes(t));
  }
  await waitFor(async () => ((await bashir.rpc("Inbox", [], 0, 50, false))?.entries || []).length > 0, {
    timeout: 30000,
    message: "the mention to reach Bashir's inbox",
  });

  // The page keeps its own copy of the marks and starts from it, so it is
  // written as a page closed six hours ago would have left it.
  const iso = new Date(then).toISOString();
  const marks = Object.fromEntries(g.allChannels.map((c) => [c.id, iso]));
  await bashir.rpc("WritePageValues", { "concord.lastRead": JSON.stringify(marks) }, []);
  const b = await bashir.open();
  await waitFor(async () => (await b.composer().getAttribute("placeholder"))?.includes("general"), {
    message: "the app to land in #general",
  });
  return b;
}

const summary = (b) => b.page.getByRole("region", { name: "Since you were away" });
const guildBlock = (b) => summary(b).getByRole("group", { name: "Away" });
const chip = (b, name) => guildBlock(b).locator(".chans li").filter({ hasText: name });
const hit = (b) => guildBlock(b).locator(".hits li").first();
const isDone = async (loc) => /\bdone\b/.test((await loc.getAttribute("class")) || "");

async function openInbox(b) {
  await b.closeModals();
  await b.page.getByRole("button", { name: /^Inbox/ }).first().click();
  await b.dialog().waitFor({ timeout: 10000 });
}

async function landedIn(b, waitFor, name) {
  await waitFor(async () => (await b.composer().getAttribute("placeholder"))?.includes(name), {
    message: `the composer to target #${name}`,
  });
}

test("the Inbox's away summary stays while you visit what it lists, and goes once all of it is visited", async (t) => {
  const { assert, step, waitFor } = t;
  const b = await awayFromGuild(t);

  step("the Inbox opens with the guild's block at the top");
  await openInbox(b);
  await guildBlock(b).waitFor({ timeout: 20000 });
  const names = await guildBlock(b).locator(".chans .cname").allTextContents();
  assert.deepEqual([...names].sort(), ["forge", "general", "lounge"], "a chip per channel with something new");
  assert.equal(await guildBlock(b).locator(".hits li").count(), 1, "the mention is listed");

  step("a chip takes him to #forge; back in the Inbox, #forge is ticked and the rest are not");
  await chip(b, "forge").getByRole("button").click();
  await landedIn(b, waitFor, "forge");
  await b.waitForMessage("second pour");
  await openInbox(b);
  await guildBlock(b).waitFor({ timeout: 10000 });
  assert.ok(await isDone(chip(b, "forge")), "#forge is marked visited");
  assert.ok(!(await isDone(chip(b, "lounge"))), "#lounge is not");
  assert.ok(!(await isDone(hit(b))), "nor the mention");

  step("the mention, then #general");
  await hit(b).getByRole("button").click();
  await landedIn(b, waitFor, "general");
  await openInbox(b);
  assert.ok(await isDone(hit(b)), "the mention is marked visited");
  assert.ok(await isDone(chip(b, "forge")), "and #forge still is");
  await chip(b, "general").getByRole("button").click();
  await landedIn(b, waitFor, "general");

  step("the last one, #lounge, and the guild's block is gone");
  await openInbox(b);
  await chip(b, "lounge").getByRole("button").click();
  await landedIn(b, waitFor, "lounge");
  await openInbox(b);
  await b.page.getByRole("button", { name: "Refresh" }).click().catch(() => {});
  await guildBlock(b).waitFor({ state: "detached", timeout: 10000 });
  assert.equal(await summary(b).count(), 0, "no summary with nothing in it");
  assert.deepEqual(b.errors, [], "no page errors");
});

test("clearing a guild in the Inbox's away summary removes it for good", async (t) => {
  const { assert, step } = t;
  const b = await awayFromGuild(t);

  await openInbox(b);
  await guildBlock(b).waitFor({ timeout: 20000 });
  step("he clears it");
  await guildBlock(b).getByRole("button", { name: "Clear Away from the summary" }).click();
  await guildBlock(b).waitFor({ state: "detached", timeout: 10000 });

  step("it stays cleared across going somewhere and opening the Inbox again");
  await b.closeModals();
  await b.openChannel("forge");
  await b.waitForMessage("second pour");
  await openInbox(b);
  await b.dialog().getByText("the forge is lit").first().waitFor({ timeout: 10000 });
  assert.equal(await summary(b).count(), 0, "not back");
});
