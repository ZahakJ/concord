// A 1:1 the other person has left for good (an agent declining a chat, or a
// cancelled pairing, does that) keeps their name. It used to fall back to
// "Direct message", the name every DM is stored under, so two such rows in
// the list could not be told apart.
import { test } from "../harness.mjs";

test("a DM the other person left still carries their name", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir, dana] = await world.peers(3);
  await world.guild({ name: "Mutual", members: [alice, bashir, dana] });
  const withBashir = await world.dm(alice, bashir);
  const withDana = await world.dm(alice, dana);

  step("both leave their DM with Alice for good");
  await bashir.rpc("E2ELeaveForGood", withBashir.id);
  await dana.rpc("E2ELeaveForGood", withDana.id);
  const view = async (id) => (await alice.guilds()).find((g) => g.id === id);
  // Seated faces are the people in the group; wait until neither is.
  const gone = async (id) => !((await view(id))?.dmFaces || []).some((f) => !f.pending);
  await waitFor(async () => (await gone(withBashir.id)) && (await gone(withDana.id)), {
    timeout: 90000,
    interval: 1000,
    message: "Alice's DMs to lose the people who left",
  });

  step("the DM list still names each conversation after its person");
  const a = await alice.open();
  await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  await a.page.locator(".dm-item").first().waitFor({ state: "visible" });
  await a.settled();
  await shot(a, "dm-list");
  const vb = await view(withBashir.id);
  const vd = await view(withDana.id);
  assert.equal(vb.name, bashir.name);
  assert.equal(vb.dmPeer, bashir.fingerprint);
  assert.equal(vd.name, dana.name);
  const names = await a.page.locator(".dm-item .dm-name").allTextContents();
  assert.ok(!names.some((n) => n.trim().startsWith("Direct message")), `DM list: ${names.join(" | ")}`);
  assert.ok(names.some((n) => n.includes(bashir.name)) && names.some((n) => n.includes(dana.name)), `DM list: ${names.join(" | ")}`);
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});
