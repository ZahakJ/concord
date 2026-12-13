// Search finds Arabic however it was spelled, and marks the words it found.
// Writers vary alef forms (أ إ آ ا), alef maqsura and ya (ى ي), ta marbuta and
// ha (ة ه), and tashkeel; a search for احمد used to miss أحمد. The core folds
// both sides (internal/textnorm), the panel marks the word as written
// (lib/arfold.js). SEARCH_SHOTS=<dir> saves the screenshot.
import path from "node:path";
import { test } from "../harness.mjs";

test("a search for Arabic finds every spelling of the word and marks it", async ({ world, assert, step, shot }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Arabic", members: [alice] });
  const ch = g.allChannels[0];
  await alice.send(ch.id, "ذهبنا إلى المدرسة مع أحمد");
  await alice.send(ch.id, "قرأنا القُرْآن يوم الأربعاء");
  await alice.send(ch.id, "شيء آخر تماما");
  const a = await alice.open();
  await a.openChannel(ch.name, "Arabic");
  const { page } = a;

  step("searching احمد (no hamza) finds أحمد");
  let box = page.locator('input[aria-label="Search messages across all conversations"]').first();
  if (!(await box.isVisible().catch(() => false))) {
    await page.getByRole("button", { name: /search/i }).first().click();
    box = page.locator('input[aria-label="Search messages across all conversations"]').first();
  }
  await box.click();
  await box.fill("احمد");
  await page.keyboard.press("Enter");
  const hit = page.locator(".search-panel .sp-hit").filter({ hasText: "المدرسة" }).first();
  await hit.waitFor({ state: "visible" });
  assert.equal(await hit.locator("mark").first().innerText(), "أحمد", "the word as written is marked");

  step("القران (no hamza, no tashkeel) finds القُرْآن");
  await box.fill("القران");
  await page.keyboard.press("Enter");
  const hit2 = page.locator(".search-panel .sp-hit").filter({ hasText: "الأربعاء" }).first();
  await hit2.waitFor({ state: "visible" });
  assert.equal(await hit2.locator("mark").first().innerText(), "القُرْآن");
  assert.equal(await page.locator(".search-panel .sp-hit").filter({ hasText: "تماما" }).count(), 0, "an unrelated message was listed");
  await shot(a, "search");
  if (process.env.SEARCH_SHOTS) await page.screenshot({ path: path.join(process.env.SEARCH_SHOTS, "search.png") });
});
