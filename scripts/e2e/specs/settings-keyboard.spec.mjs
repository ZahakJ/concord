// Settings by keyboard: "/" and Ctrl+F put the caret in the search box, ↑/↓
// pick a result and Enter takes it, Escape clears the box before it closes
// anything, and ↑/↓ walk the sections in the rail. Every rail entry and the
// search box carry an accessible name.
import { test } from "../harness.mjs";

test("settings can be driven from the keyboard", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "desktop" });
  const { page } = app;
  const dlg = await app.openSettings();
  const box = dlg.getByRole("combobox", { name: "Search settings" });
  const focused = () => page.evaluate(() => document.activeElement?.getAttribute("aria-label") || document.activeElement?.textContent?.trim());

  step('"/" focuses search');
  await page.evaluate(() => document.activeElement?.blur());
  await page.keyboard.press("/");
  assert.equal(await focused(), "Search settings");

  step("↓ moves the highlight, Enter takes it");
  await page.keyboard.type("sound");
  const opts = dlg.getByRole("option");
  await opts.first().waitFor();
  const second = (await opts.nth(1).locator(".rt").textContent()).trim();
  await page.keyboard.press("ArrowDown");
  assert.equal(await opts.nth(1).getAttribute("aria-selected"), "true");
  assert.equal(await box.getAttribute("aria-activedescendant"), await opts.nth(1).getAttribute("id"));
  await page.keyboard.press("Enter");
  await app.dialog().locator(".set-jump").first().waitFor();
  assert.ok((await app.dialog().locator(".set-jump").first().textContent()).includes(second), `landed on ${second}`);

  step("Escape clears a query and leaves the dialog open");
  const box2 = app.dialog().getByRole("combobox", { name: "Search settings" });
  await page.keyboard.press("Control+f");
  assert.equal(await focused(), "Search settings");
  await page.keyboard.type("theme");
  await page.keyboard.press("Escape");
  assert.equal(await box2.inputValue(), "");
  assert.equal(await app.dialog().isVisible(), true, "still open");

  step("↓/↑/End/Home walk the rail");
  const items = page.locator('nav[aria-label="Settings sections"] button.r-item');
  const n = await items.count();
  await items.first().focus();
  await page.keyboard.press("ArrowDown");
  assert.equal(await focused(), (await items.nth(1).textContent()).trim());
  await page.keyboard.press("ArrowUp");
  await page.keyboard.press("ArrowUp");
  assert.equal(await focused(), (await items.nth(n - 1).textContent()).trim(), "↑ from the top wraps");
  await page.keyboard.press("Home");
  assert.equal(await focused(), (await items.first().textContent()).trim());
  await page.keyboard.press("End");
  await page.keyboard.press("Enter");
  await waitFor(async () => (await items.nth(n - 1).getAttribute("aria-current")) === "page", { message: "the last section to open" });

  step("every rail entry has a name; the current one says so");
  const names = await items.evaluateAll((els) => els.map((e) => e.textContent.trim()));
  assert.ok(names.every(Boolean), names.join(","));
  assert.equal(await page.locator('nav[aria-label="Settings sections"] [aria-current="page"]').count(), 1);
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});

test("reduced motion: the jump still lights the row", async ({ world, assert }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "desktop", reducedMotion: true });
  const dlg = await app.openSettings();
  assert.equal(await app.page.evaluate(() => document.documentElement.dataset.motion), "reduced");
  const box = dlg.getByRole("combobox", { name: "Search settings" });
  await box.fill("typeface");
  await box.press("Enter");
  const lit = app.dialog().locator(".set-jump");
  await lit.first().waitFor();
  const dur = await lit.first().evaluate((el) => getComputedStyle(el).transitionDuration);
  assert.ok(dur.split(",").every((d) => parseFloat(d) <= 0.01), `no fade under reduced motion: ${dur}`);
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});
