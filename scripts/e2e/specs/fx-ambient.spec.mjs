// The canvas effects behave: they animate while the window is in front, stop
// while the tab is hidden or the window unfocused, stay off under reduced
// motion, and the Appearance preview cards hold still until pointed at.
import { test } from "../harness.mjs";

const withFx = (id, extra = "") =>
  new Function(`const p=JSON.parse(localStorage.getItem('concord.prefs')||'{}');p.themeFx='${id}';${extra}localStorage.setItem('concord.prefs',JSON.stringify(p));`);
const snap = (page, sel = ".fx-overlay canvas") => page.locator(sel).first().evaluate((c) => c.toDataURL());
const moving = async (page, sel) => {
  const a = await snap(page, sel);
  await page.waitForTimeout(400);
  return (await snap(page, sel)) !== a;
};

test("petals animate in front, stop when hidden or unfocused", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "desktop", init: withFx("petals") });
  const { page } = app;
  await page.locator(".fx-overlay.fxo-petals canvas").waitFor({ state: "attached" });
  step("running in front");
  assert.ok(await moving(page), "the petals move");
  const box = await page.locator(".fx-overlay canvas").evaluate((c) => ({ w: c.width, css: c.getBoundingClientRect().width }));
  assert.ok(box.w <= Math.ceil(box.css * 1.5) + 1, `the canvas is not over-resolved: ${box.w} for ${box.css} css px`);

  step("hidden tab: still");
  await page.evaluate(() => {
    Object.defineProperty(document, "hidden", { configurable: true, get: () => true });
    document.dispatchEvent(new Event("visibilitychange"));
  });
  await page.waitForTimeout(150);
  assert.ok(!(await moving(page)), "no frames while hidden");
  await page.evaluate(() => {
    Object.defineProperty(document, "hidden", { configurable: true, get: () => false });
    document.dispatchEvent(new Event("visibilitychange"));
  });
  assert.ok(await moving(page), "moves again when shown");

  step("unfocused window: still, and the sheets pause too");
  await page.evaluate(() => {
    document.hasFocus = () => false;
    window.dispatchEvent(new Event("blur"));
  });
  await page.waitForTimeout(150);
  assert.ok(!(await moving(page)), "no frames while unfocused");
  assert.equal(await page.locator(".fx-overlay.paused").count(), 1, "the overlay is marked paused");
  await page.evaluate(() => {
    document.hasFocus = () => true;
    window.dispatchEvent(new Event("focus"));
  });
  assert.ok(await moving(page), "moves again on focus");
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});

test("reduced motion: no effect at all", async ({ world, assert }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "desktop", reducedMotion: true, init: withFx("leaves") });
  await app.page.waitForTimeout(800);
  const shown = await app.page.locator(".fx-overlay").evaluateAll((els) => els.filter((e) => getComputedStyle(e).display !== "none").length);
  assert.equal(shown, 0, "the effect layer is hidden");
  const blank = await app.page.locator(".fx-overlay canvas").evaluateAll((cs) =>
    cs.every((c) => !c.getContext("2d").getImageData(0, 0, c.width, c.height).data.some((v, i) => i % 4 === 3 && v > 0)),
  );
  assert.ok(blank, "nothing was drawn");
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});

test("effect previews hold still until pointed at", async ({ world, assert }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ viewport: "desktop" });
  const dlg = await app.openSettings("Appearance");
  const card = dlg.getByRole("radiogroup", { name: "Visual effect" }).getByRole("radio", { name: /Petals/ });
  await card.scrollIntoViewIfNeeded();
  await app.page.mouse.move(2, 2);
  const sel = '[role="radio"]:has-text("Petals") canvas';
  await app.page.locator(sel).waitFor({ state: "attached" });
  await app.page.waitForTimeout(300);
  assert.ok(!(await moving(app.page, sel)), "still at rest");
  const lit = await app.page.locator(sel).evaluate((c) => c.getContext("2d").getImageData(0, 0, c.width, c.height).data.some((v, i) => i % 4 === 3 && v > 0));
  assert.ok(lit, "a still frame is drawn at rest, not an empty card");
  await card.hover();
  assert.ok(await moving(app.page, sel), "moves under the pointer");
  await card.click();
  assert.equal(await card.getAttribute("aria-checked"), "true");
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});
