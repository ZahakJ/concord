// What's new: a feature with a shot shows the real picture, in the theme the
// app is wearing, lazily loaded, named by its headline, and never drawn wider
// than half its pixels (shots are taken at 2x). The owner rejected the
// drawings as generic; the drawing is only the fallback when a shot fails.
import { test, sleep } from "../harness.mjs";

async function openDeck(peer, { viewport, theme }) {
  const app = await peer.open({ viewport, colorScheme: theme, prefs: { theme }, unlock: false });
  return showDeck(app, peer);
}

// Loads the page and brings up the deck, as a first start after an update.
async function showDeck(app, peer) {
  const { page } = app;
  await page.goto(`${peer.url}/?t=${peer.token}`, { waitUntil: "domcontentloaded" });
  await page.evaluate(() => localStorage.setItem("concord.seenVersion", "0.0.1"));
  const pass = page.locator('input[aria-label="Passphrase"]');
  await pass.or(page.locator(".wn")).first().waitFor({ timeout: 20000 });
  if (await pass.isVisible().catch(() => false)) {
    await pass.fill(peer.passphrase);
    await pass.press("Enter");
  }
  await page.locator(".wn").waitFor({ timeout: 20000 });
  await sleep(600);
  return app;
}

const shotState = (page) =>
  page.evaluate(() => {
    const img = document.querySelector(".wn .slide.feature img.shot");
    if (!img) return null;
    const r = img.getBoundingClientRect();
    return {
      src: img.currentSrc || img.src,
      alt: img.alt,
      loading: img.loading,
      natural: img.naturalWidth,
      width: r.width,
      opacity: Number(getComputedStyle(img).opacity),
      headline: document.querySelector(".wn .slide.feature .headline")?.textContent.trim(),
      hero: !!document.querySelector(".wn .slide.feature .float"),
    };
  });

for (const [viewport, theme] of [
  [{ width: 1280, height: 800 }, "dark"],
  [{ width: 1280, height: 800 }, "light"],
  ["phone", "light"],
]) {
  const where = typeof viewport === "string" ? viewport : "desktop";
  test(`${where} ${theme}: a feature shows its real picture`, async ({ world, assert, waitFor, shot }) => {
    const [alice] = await world.peers(1, { names: ["Alice"] });
    const app = await openDeck(alice, { viewport, theme });
    await app.page.locator(".wn .dots .dot").nth(1).click();
    let s;
    await waitFor(async () => (s = await shotState(app.page)) && s.natural > 0 && s.opacity > 0.99, { message: "the shot to load and arrive" });
    await shot(app, `deck ${where} ${theme}`);
    assert.match(s.src, new RegExp(`/releases/\\d+\\.\\d+\\.\\d+/[a-z0-9-]+-${theme}\\.webp$`), `the ${theme} shot (${s.src})`);
    assert.equal(s.alt, s.headline, "named by its headline");
    assert.equal(s.loading, "lazy");
    assert.ok(s.width <= s.natural / 2 + 1, `drawn at ${s.width}px from ${s.natural}px: blurred`);
    assert.ok(s.width >= 120, `drawn at ${s.width}px: too small to see`);
    assert.equal(s.hero, false, "the drawing gives way to the shot");

    // The theme changes under the open deck: the picture follows.
    const other = theme === "dark" ? "light" : "dark";
    await app.page.evaluate((t) => (document.documentElement.dataset.ground = t), other);
    await waitFor(async () => (await shotState(app.page))?.src.endsWith(`-${other}.webp`), { message: "the shot to follow the theme" });

    // A shot that cannot load gives the slide back to the drawing. The deck
    // is loaded again for it: a release may have a single feature, and the
    // one on screen has its picture already.
    await app.page.route(/\/releases\/.*\.webp$/, (r) => r.fulfill({ status: 404, body: "" }));
    await showDeck(app, alice);
    await app.page.locator(".wn .dots .dot").nth(1).click();
    await waitFor(async () => (await app.page.locator(".wn .slide.feature .float").count()) === 1, { message: "the drawing to stand in" });
    assert.equal(app.errors.filter((e) => !/404|Failed to load resource/.test(e)).length, 0, `page errors: ${app.errors.join(" | ")}`);
  });
}
