// A 1:1 the other person left for good says so, instead of looking live:
// messages there went to a group of one and a call rang nobody. The composer
// gives way to one quiet line, "<name> left this conversation", with a
// "Message <name>" button that opens a fresh conversation with them (they
// cannot be invited back into the one they left), and the header's call
// button is disabled.
import { test } from "../harness.mjs";

test("a DM the other person left says so, disables the call, and offers to message them", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Mutual", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);

  step("Bashir leaves the DM for good");
  await bashir.rpc("E2ELeaveForGood", dm.id);
  const view = async () => (await alice.guilds()).find((g) => g.id === dm.id);
  // Seated faces are the people in the group; wait until Bashir is not one.
  await waitFor(async () => !((await view())?.dmFaces || []).some((f) => !f.pending), {
    timeout: 90000,
    interval: 1000,
    message: "Bashir to be out of the DM's group on Alice's side",
  });

  const a = await alice.open({ viewport: "laptop" });
  // Not a.openDM: that waits for a composer, which is the thing that goes.
  await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  await a.page.locator(".dm-item").filter({ has: a.page.locator(".dm-name", { hasText: "Bashir" }) }).first().click();
  const strip = a.page.locator(".locked-strip");
  await strip.waitFor({ state: "visible", timeout: 15000 });
  assert.match(await strip.innerText(), /Bashir left this conversation/);
  assert.equal(await a.page.locator("textarea.draft").count(), 0, "a composer that sends to nobody");
  const call = a.page.getByRole("button", { name: "Start a call", exact: true }).first();
  assert.ok(await call.isDisabled(), "the call button still rings nobody");
  await shot(a, "dm left");

  step("Message Bashir opens a fresh conversation, and he is in it");
  await strip.getByRole("button", { name: "Message Bashir" }).click();
  await a.page.locator("textarea.draft").waitFor({ state: "visible", timeout: 15000 });
  assert.equal(await strip.count(), 0, "the strip stays after messaging him again");
  // A fresh one: a node refuses an invite pushed into a group it left.
  const fresh = await waitFor(
    async () => (await alice.guilds()).find((g) => g.kind === "dm" && g.id !== dm.id && g.dmPeer === bashir.fingerprint),
    { timeout: 15000, message: "a new DM with Bashir on Alice's side" },
  );
  assert.ok(!fresh.dmLeft, "the new conversation is marked left");
  await waitFor(async () => (await bashir.guilds()).some((g) => g.id === fresh.id), {
    timeout: 90000,
    interval: 1000,
    message: "Bashir to be in the new conversation",
  });
  await a.send("hello again");
  await bashir.waitForMessage(fresh.channels[0].id, "hello again");
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});
