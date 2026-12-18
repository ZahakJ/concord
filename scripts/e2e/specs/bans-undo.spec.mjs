// Lifting a ban does not ask; the toast's Undo bans again with the same reason.
import { test } from "../harness.mjs";

test("unban is immediate and Undo restores the ban with its reason", async ({ world, assert, step, waitFor }) => {
  const peers = await world.peers(3, { names: ["Alice", "Bashir", "Dalia"] });
  const [alice, , dalia] = peers;
  const g = await world.guild({ name: "Pottery", members: peers });
  await alice.rpc("BanMember", g.id, dalia.fingerprint, "Spam in #general");
  await waitFor(async () => (await alice.rpc("Bans", g.id)).length === 1, { message: "the ban landed" });
  const a = await alice.open({ viewport: { width: 1440, height: 900 } });
  await a.openChannel("general", "Pottery");
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
  await a.dialog().getByRole("button", { name: /^Banned members/ }).first().click();
  step("Unban: no dialog, the ban is gone, an Undo is offered");
  await a.dialog().getByRole("button", { name: "Unban" }).first().click();
  await waitFor(async () => (await alice.rpc("Bans", g.id)).length === 0, { message: "the ban was lifted" });
  assert.equal(await a.page.getByRole("alertdialog").count(), 0, "no confirm dialog");
  step("Undo bans again, reason kept");
  await a.page.getByRole("button", { name: "Undo" }).first().click();
  await waitFor(async () => (await alice.rpc("Bans", g.id)).length === 1, { message: "Undo restored the ban" });
  const [b] = await alice.rpc("Bans", g.id);
  assert.equal(b.reason, "Spam in #general");
  await a.dialog().getByText("Spam in #general", { exact: false }).first().waitFor();
});
