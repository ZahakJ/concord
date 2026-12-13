// Settings search: a few letters find a setting on any page, and picking it
// goes to that page and lights the row. Every entry in the search index must
// land on something real — a renamed row that the index still offers would
// open a page and light nothing.
import { test } from "../harness.mjs";
import { SETTINGS_INDEX } from "../../../frontend/src/lib/settingsearch.js";

const lit = (app) => app.dialog().locator(".set-jump");

test("search jumps to a row on another page and lights it (desktop)", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "desktop" });
  const dlg = await app.openSettings();
  const box = dlg.getByRole("combobox", { name: "Search settings" });

  step("typing narrows to matching settings, page named under each");
  await box.fill("receipts");
  const opts = dlg.getByRole("option");
  await opts.first().waitFor();
  assert.match(await opts.first().textContent(), /Read receipts.*Privacy & safety/);
  assert.equal(await dlg.locator("button.r-item").count(), 0, "results stand in for the sections");

  step("Enter goes to Privacy and lights Read receipts");
  await box.press("Enter");
  const rail = app.page.locator('nav[aria-label="Settings sections"]');
  await waitFor(async () => (await rail.locator('button.r-item[aria-current="page"]').textContent()).includes("Privacy"), {
    message: "Privacy to open",
  });
  await lit(app).first().waitFor();
  assert.match(await lit(app).first().textContent(), /Read receipts/);
  const box2 = app.dialog().getByRole("combobox", { name: "Search settings" });
  assert.equal(await box2.inputValue(), "", "the box is cleared after a pick");
  // The lit row is on screen, not just in the DOM.
  const vis = await lit(app).first().evaluate((el) => {
    const r = el.getBoundingClientRect();
    const p = el.closest(".pane").getBoundingClientRect();
    return r.top >= p.top && r.bottom <= p.bottom;
  });
  assert.ok(vis, "the lit row is scrolled into the pane");

  step("the light goes out by itself");
  await waitFor(async () => (await lit(app).count()) === 0, { timeout: 5000, message: "the highlight to clear" });

  step("a search for a row on the page already open lights it in place");
  await box2.fill("show deleted");
  await box2.press("Enter");
  await lit(app).first().waitFor();
  assert.match(await lit(app).first().textContent(), /Show deleted messages/);

  step("nothing matching says so");
  await box2.fill("zzqqxx");
  await app.dialog().getByText("Nothing in Settings matches").waitFor();
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});

test("every search entry lands on a row", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "desktop" });
  await app.openSettings();
  const missed = [];
  // Rows only a phone or the native app draws are not offered here.
  for (const e of SETTINGS_INDEX.filter((x) => !x.when)) {
    step(`${e.kind} › ${e.title}`);
    const box = app.dialog().getByRole("combobox", { name: "Search settings" });
    await box.fill(e.title);
    const opt = app.dialog().getByRole("option").filter({ hasText: e.title }).first();
    await opt.click();
    const ok = await waitFor(async () => (await lit(app).count()) > 0, { timeout: 4000, message: e.title }).catch(() => false);
    if (!ok) missed.push(`${e.kind} › ${e.title}`);
    // Wait the light out so the next entry's is its own.
    await waitFor(async () => (await lit(app).count()) === 0, { timeout: 5000 }).catch(() => {});
  }
  assert.deepEqual(missed, [], `entries that lit nothing:\n${missed.join("\n")}`);
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});

test("search on a phone opens the page and lights the row", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "phone" });
  const dlg = await app.openSettings();
  const box = dlg.getByRole("combobox", { name: "Search settings" });
  step("the box leads the list");
  await box.fill("ringtone");
  await dlg.getByRole("option").filter({ hasText: "Call ringtone" }).first().click();
  step("Notifications opens with a back bar, Call ringtone lit");
  await app.dialog().getByRole("button", { name: "Back", exact: true }).waitFor();
  await lit(app).first().waitFor();
  assert.match(await lit(app).first().textContent(), /Call ringtone/);
  assert.match(await app.dialog().locator("h3").textContent(), /Notifications/);
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});
