// Settings on a phone: the overview (search, the account card, then a big tile
// per section), each section a full page with a back bar, and Back returns to
// the overview. Every door is a thumb-sized target, and nothing on any page is
// wider than the screen.
import { test } from "../harness.mjs";

test("phone settings are an overview of big tiles with a back bar", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "phone" });
  const dlg = await app.openSettings();
  step("search leads, then the account card and the tiles");
  const box = dlg.getByRole("combobox", { name: "Search settings" });
  await box.waitFor();
  assert.equal(await app.page.locator('nav[aria-label="Settings sections"]').count(), 0, "no rail on a phone");
  const doors = dlg.locator("[data-settings-door]");
  assert.ok((await doors.count()) >= 8, "a door for every section");
  const boxes = await doors.evaluateAll((els) => els.map((e) => e.getBoundingClientRect().toJSON()));
  const boxTop = (await box.boundingBox()).y;
  assert.ok(boxes.every((b) => b.y > boxTop), "the search box is above every door");
  assert.ok(boxes.every((b) => b.height >= 56 && b.width >= 140), "every door is a big target");
  const tiles = boxes.slice(1);
  assert.ok(new Set(tiles.map((b) => Math.round(b.x))).size === 2, "the tiles sit two across");
  const sections = await app.settingsSections();
  for (const title of sections) {
    step(title);
    await app.settingsSection(title);
    const d = app.dialog();
    await app.page.getByRole("heading", { name: title, exact: true }).waitFor();
    const back = d.getByRole("button", { name: "Back", exact: true });
    const bb = await back.boundingBox();
    assert.ok(bb && bb.y < 120, "the back bar is at the top");
    const wide = await d.evaluate((el) => el.scrollWidth - el.clientWidth);
    assert.ok(wide <= 1, `${title} scrolls sideways by ${wide}px`);
  }
  step("Back returns to the overview");
  await app.dialog().getByRole("button", { name: "Back", exact: true }).click();
  await app.dialog().getByRole("combobox", { name: "Search settings" }).waitFor();
  await app.dialog().locator("[data-settings-door]").first().waitFor();
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});
