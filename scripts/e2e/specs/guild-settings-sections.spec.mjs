// Guild settings wear the app settings' parts (SettingsSection, the page's
// one-line purpose), so the two settings surfaces read as one system:
// Overview opens with its purpose and puts Identity and Banner on cards; the
// Channels page puts each category on a card; the channel editor has About,
// Messages and a red-edged Danger zone whose Delete still asks first.
import { test } from "../harness.mjs";

test("guild settings: purpose lines, section cards, and the channel's danger zone", async ({ world, assert, step, shot }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Workshop", members: [alice] });
  const a = await alice.open({ viewport: "desktop" });
  await a.openChannel("general", "Workshop");
  const { page } = a;
  const dlg = a.dialog();

  step("Overview: its purpose under the title, Identity and Banner on cards");
  await page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  assert.equal(await dlg.locator(".page-lead").count(), 0, "a guild page still carries a purpose line");
  for (const label of ["Identity", "Banner"]) {
    await dlg.locator(".set-sec .sec-label", { hasText: label }).first().waitFor();
  }
  assert.ok(await dlg.locator(".set-sec .card input").first().isVisible(), "the guild name is not on the Identity card");
  await shot(a, "overview");

  step("Channels: a searchable list, no purpose paragraph");
  await dlg.getByRole("button", { name: /^Channels/ }).click();
  await dlg.getByRole("searchbox", { name: "Search channels" }).waitFor();
  assert.equal(await dlg.locator(".page-lead").count(), 0, "the Channels list still carries a purpose line");
  await dlg.locator('[data-channel="general"]').waitFor();
  await shot(a, "channels");

  step("the channel editor: About, Messages, and a Danger zone whose Delete confirms");
  await dlg.getByRole("button", { name: "Edit #general" }).click();
  for (const label of ["About", "Messages"]) await dlg.locator(".set-sec .sec-label", { hasText: label }).first().waitFor();
  assert.equal(await dlg.locator(".page-lead").count(), 0, "the editor repeats the Channels page's purpose line");
  const danger = dlg.locator(".set-sec.danger");
  await danger.waitFor();
  assert.match(await danger.innerText(), /Danger zone[\s\S]*Delete #general/);
  await shot(a, "channel editor");
  await danger.getByRole("button", { name: "Delete channel" }).click();
  await page.getByRole("dialog").getByText("Delete #general?").waitFor();
  await page.keyboard.press("Escape");
  assert.ok(((await alice.guilds()).find((x) => x.id === g.id)?.channels || []).some((c) => c.name === "general"), "general went without a confirmation");
});
