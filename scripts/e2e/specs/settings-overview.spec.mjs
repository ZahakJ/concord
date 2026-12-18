// Settings opens on the overview: a search box, the account line and a row
// per page under its group's heading, the groups side by side. On a desktop
// the rows are walked with the arrow keys (down a column, across to the next)
// and opened with Enter, the page opens beside the rail in a box with the same
// width and top edge (the overview is only as tall as its list), and the rail's
// "All settings" goes back. Searching from the overview lands on the row.
import { test } from "../harness.mjs";

test("desktop: the overview's rows are walked with arrows and open beside the rail", async ({ world, assert, step, waitFor, sleep }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: { width: 1280, height: 800 } });
  const { page } = app;
  const dlg = await app.openSettings();
  const doors = dlg.locator("[data-settings-door]");
  await doors.first().waitFor();
  assert.equal(await page.locator('nav[aria-label="Settings sections"]').count(), 0, "no rail on the overview");
  const titles = await app.settingsSections();
  assert.equal(titles[0], "Account", "the account card leads");
  for (const t of ["Appearance", "Privacy & safety", "Notifications & sounds", "Voice & video", "Your devices"]) {
    assert.ok(titles.includes(t), `a tile for ${t}`);
  }
  await sleep(600); // the entrance settles
  const box0 = await dlg.boundingBox();

  step("no page is left alone: every column of pages sits under a heading, and none is a single stray row");
  const layout = await dlg.locator("[data-settings-home] section").evaluateAll((els) =>
    els.map((el) => ({
      label: el.querySelector("h3")?.textContent?.trim() || "",
      x: Math.round(el.getBoundingClientRect().left),
      doors: [...el.querySelectorAll("[data-settings-door]")].map((d) => Math.round(d.getBoundingClientRect().left)),
    })),
  );
  assert.ok(layout.length >= 3, "the pages are grouped");
  for (const g of layout) {
    assert.ok(g.label, "every group has a heading");
    assert.ok(g.doors.length >= 2, `${g.label} holds one page only: a lonely row under a heading`);
    assert.equal(new Set(g.doors).size, 1, `${g.label}'s pages share one leading edge`);
  }
  assert.equal(await dlg.locator("[data-settings-home] [data-settings-door]").count(), titles.length, "every door is the account line or a row in a group");

  step("/ focuses the search box, ↓ walks into the rows");
  await page.evaluate(() => document.activeElement?.blur());
  await page.keyboard.press("/");
  const focused = () => page.evaluate(() => document.activeElement?.getAttribute("data-settings-door") || document.activeElement?.getAttribute("aria-label"));
  assert.equal(await focused(), "Search settings");
  await page.keyboard.press("ArrowDown");
  assert.equal(await focused(), "Account");
  await page.keyboard.press("ArrowDown");
  assert.equal(await focused(), titles[1], "down from the account line is the first row");
  await page.keyboard.press("ArrowDown");
  assert.equal(await focused(), titles[2], "down again is the next page in the same column");
  await page.keyboard.press("ArrowRight");
  const across = await focused();
  assert.ok(titles.indexOf(across) > 2, `right moves to the next column (${across})`);
  await page.keyboard.press("ArrowLeft");
  assert.equal(await focused(), titles[2], "and left comes back");

  step("Enter opens the page beside the rail: same width and top edge, no taller overview than its list");
  const lowest = Math.max(...(await doors.evaluateAll((els) => els.map((e) => e.getBoundingClientRect().bottom))));
  assert.ok(box0.y + box0.height - lowest < 64, "no empty band under the list");
  await page.keyboard.press("Enter");
  const rail = page.locator('nav[aria-label="Settings sections"]');
  await rail.waitFor();
  await waitFor(async () => (await rail.locator('[aria-current="page"]').textContent())?.includes(titles[2]), {
    message: `${titles[2]} lit in the rail`,
  });
  await waitFor(
    async () => {
      const b = await app.dialog().boundingBox();
      return Math.abs(b.width - box0.width) < 2 && Math.abs(b.y - box0.y) < 2 && b.height >= box0.height - 2;
    },
    { timeout: 3000, message: "the page's box: the overview's width and top edge" },
  );

  step("All settings goes back to the overview");
  await app.dialog().getByRole("button", { name: "All settings" }).click();
  await app.dialog().locator("[data-settings-door]").first().waitFor();
  assert.equal(await rail.count(), 0);

  step("search from the overview jumps to the row and lights it");
  const search = app.dialog().getByRole("combobox", { name: "Search settings" });
  await search.fill("dark mode");
  const opt = app.dialog().getByRole("option").first();
  assert.match(await opt.textContent(), /Theme.*Appearance/);
  assert.equal(await app.dialog().locator("[data-settings-door]").count(), 0, "results stand in for the tiles");
  await search.press("Enter");
  const lit = app.dialog().locator(".set-jump");
  await lit.first().waitFor();
  // A hit on a section heading lights the section's card, not the heading
  // with it (lib/settingsearch.js targetFor), so the word is on the heading.
  const litSection = await lit.first().evaluate((el) => ({
    card: el.classList.contains("card"),
    heading: el.closest("section")?.querySelector(".sec-label")?.textContent?.trim(),
  }));
  assert.ok(litSection.card, "the card is lit, not the heading with it");
  assert.match(litSection.heading || "", /^Theme/, "under the Theme heading");
  await rail.waitFor();
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});

test("phone: a tile drills into its page, Back returns, and the account card opens Account", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "phone" });
  const dlg = await app.openSettings();
  await dlg.locator("[data-settings-door]").first().waitFor();

  step("the account card opens Account");
  await dlg.locator('[data-settings-door="Account"]').click();
  await app.page.getByRole("heading", { name: "Account", exact: true }).waitFor();
  await app.dialog().getByRole("button", { name: "Backup & restore" }).or(app.dialog().getByText("Backup & restore")).first().waitFor();

  step("Back, then a tile");
  await app.dialog().getByRole("button", { name: "Back", exact: true }).click();
  await app.dialog().locator('[data-settings-door="Privacy & safety"]').click();
  await app.page.getByRole("heading", { name: "Privacy & safety", exact: true }).waitFor();
  await app.dialog().locator("figure.pd").waitFor();
  await app.dialog().getByRole("button", { name: "Back", exact: true }).click();
  await app.dialog().locator("[data-settings-door]").first().waitFor();
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});
