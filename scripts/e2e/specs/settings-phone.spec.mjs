// Settings on a phone: one stacked list (search, then the sections as cards of
// rows), each section a full page with a back bar, and Back returns to the
// list. Nothing on any page is wider than the screen.
import { test } from "../harness.mjs";

test("phone settings are a stacked list with a back bar", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "phone" });
  const dlg = await app.openSettings();
  step("search leads, then section cards");
  await dlg.getByRole("combobox", { name: "Search settings" }).waitFor();
  assert.equal(await app.page.locator('nav[aria-label="Settings sections"]').count(), 0, "no rail on a phone");
  const cards = dlg.locator("section.set-sec");
  assert.ok((await cards.count()) >= 4, "the sections are grouped on cards");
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
  step("Back returns to the list");
  await app.dialog().getByRole("button", { name: "Back", exact: true }).click();
  await app.dialog().getByRole("combobox", { name: "Search settings" }).waitFor();
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});
