// A message that arrives in the channel you are reading, scrolled to the end,
// is read the moment it lands: no NEW divider is drawn over it. The divider's
// place was taken once, from the read mark at the moment the channel opened,
// so anything that arrived afterwards was "newer than where you left off" and
// got the divider and its Mark as read button, under the reader's eyes.
// Scrolled up into history, the same arrival is unread and does get one.
import { test } from "../harness.mjs";

test("a message arriving while you read the channel gets no NEW divider", async ({ world, assert, step, sleep, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Live", members: [alice, bashir], channels: ["talk"] });
  const talk = g.channels.talk;

  step("Bashir has read talk to its end");
  await alice.send(talk, "an old line");
  const old = await bashir.waitForMessage(talk, "an old line");
  await bashir.rpc("MarkRead", talk, Date.parse(old.sent));

  const b = await bashir.open({ viewport: "laptop" });
  await b.openChannel("talk", "Live");
  await b.waitForMessage("an old line");
  assert.equal(await b.page.locator(".feed .new-divider").count(), 0, "a divider with nothing new");

  step("Alice writes while Bashir is reading, at the bottom");
  await alice.send(talk, "fresh while you watch");
  await b.waitForMessage("fresh while you watch");
  await sleep(800);
  assert.equal(
    await b.page.locator(".feed .new-divider").count(),
    0,
    "the NEW divider was drawn over a message that arrived while the channel was being read",
  );
  // Read, too: the mark moved past it.
  const fresh = await bashir.waitForMessage(talk, "fresh while you watch");
  await waitFor(
    async () =>
      (await b.page.evaluate(
        (id) => Date.parse(JSON.parse(window.__concordPageStore.get("concord.lastRead") || "{}")[id] || 0),
        talk,
      )) >= Date.parse(fresh.sent),
    { timeout: 10000, message: "the arrival to be marked read" },
  );
});
