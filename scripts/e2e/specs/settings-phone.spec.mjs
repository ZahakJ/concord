// Settings on a phone: the overview (search, the account line, then a row per
// section under its group's heading), each section a full page with a back
// bar, and Back returns to the overview. Every door is a thumb-sized target,
// no row sits alone beside an empty cell (at 360, 390 and 412 wide), and
// nothing on any page is wider than the screen.
import { test } from "../harness.mjs";

for (const width of [360, 412]) {
  test(`the You list at ${width}px: one column, full-width rows, nothing orphaned`, async ({ world, assert }) => {
    const [alice] = await world.peers(1);
    const app = await alice.open({ viewport: { width, height: 800 }, mobile: true });
    const dlg = await app.openSettings();
    const doors = dlg.locator("[data-settings-door]");
    await doors.first().waitFor();
    const boxes = await doors.evaluateAll((els) => els.map((e) => e.getBoundingClientRect().toJSON()));
    assert.ok(boxes.length >= 9, "a door for every page");
    assert.equal(new Set(boxes.map((b) => Math.round(b.x))).size, 1, "every door starts on one leading edge");
    assert.ok(boxes.every((b) => b.width >= width - 48), "every door runs the width of the page: no half-width tile, so no orphan");
    assert.ok(boxes.every((b) => b.height >= 48), "every door is a thumb-sized target");
    for (let i = 1; i < boxes.length; i++) assert.ok(boxes[i].y >= boxes[i - 1].y + boxes[i - 1].height - 1, "doors stack, none beside another");
    // Every page's glyph is coloured: no grey tile among coloured ones.
    const hues = await dlg.locator("[data-settings-door] .glyph").evaluateAll((els) =>
      els.map((e) => getComputedStyle(e.parentElement).getPropertyValue("--hue").trim()),
    );
    for (const h of hues) {
      const [r, g, b] = [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));
      assert.ok((Math.max(r, g, b) - Math.min(r, g, b)) / Math.max(r, g, b) >= 0.45, `a grey glyph (${h}) among coloured ones`);
    }
    const wide = await dlg.evaluate((el) => el.scrollWidth - el.clientWidth);
    assert.ok(wide <= 1, `the list scrolls sideways by ${wide}px`);
    assert.deepEqual(app.errors, [], app.errors.join("\n"));
  });
}

test("phone settings are an overview of rows with a back bar", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "phone" });
  const dlg = await app.openSettings();
  step("search leads, then the account line and the rows");
  const box = dlg.getByRole("combobox", { name: "Search settings" });
  await box.waitFor();
  assert.equal(await app.page.locator('nav[aria-label="Settings sections"]').count(), 0, "no rail on a phone");
  const doors = dlg.locator("[data-settings-door]");
  assert.ok((await doors.count()) >= 8, "a door for every section");
  const boxes = await doors.evaluateAll((els) => els.map((e) => e.getBoundingClientRect().toJSON()));
  const boxTop = (await box.boundingBox()).y;
  assert.ok(boxes.every((b) => b.y > boxTop), "the search box is above every door");
  assert.ok(boxes.every((b) => b.height >= 48 && b.width >= 300), "every door is a big target");
  const rows = boxes.slice(1);
  assert.ok(new Set(rows.map((b) => Math.round(b.x))).size === 1, "the rows share one leading edge: a list, not a grid with a last row");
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
