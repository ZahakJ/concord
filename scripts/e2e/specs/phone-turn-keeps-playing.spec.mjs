// A video started on an upright phone keeps playing when the phone is turned
// on its side, and when it is turned back. The layout used to be chosen by
// width alone: a phone on its side is wider than 768px, so turning it swapped
// the phone shell for the desktop one, and the player was thrown away with it.
import { test } from "../harness.mjs";

const URL = "https://youtu.be/dQw4w9WgXcQ";
const PNG = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==", "base64");
const UPRIGHT = { width: 412, height: 915 };
const SIDEWAYS = { width: 915, height: 412 };

// The window and the screen set apart, which setViewportSize cannot do.
const cdps = new WeakMap();
async function turnTo(page, win, screen) {
  if (!cdps.has(page)) cdps.set(page, await page.context().newCDPSession(page));
  await cdps.get(page).send("Emulation.setDeviceMetricsOverride", {
    ...win,
    screenWidth: screen.width,
    screenHeight: screen.height,
    deviceScaleFactor: 1,
    mobile: true,
  });
}

test("turning a phone on its side leaves a playing video alone", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Player", members: [alice] });
  const ch = g.allChannels.find((c) => c.name === "general") || g.allChannels[0];
  const a = await alice.open({ viewport: UPRIGHT, mobile: true });
  const page = a.page;
  // A machine with no network says so, and the app then asks for no player.
  await page.evaluate(() => Object.defineProperty(navigator, "onLine", { configurable: true, get: () => true }));
  // A stand-in player. Every load is counted: a frame that is moved or rebuilt
  // loads again, and that is a video back at its start.
  let loads = 0;
  await page.route("https://www.youtube-nocookie.com/**", (r) => {
    loads++;
    return r.fulfill({ status: 200, contentType: "text/html", body: "<!doctype html><title>x</title>" });
  });
  await page.route("https://i.ytimg.com/**", (r) => r.fulfill({ status: 200, contentType: "image/png", body: PNG }));

  await a.openChannel(ch.name, "Player");
  await a.composer().fill(URL);
  // On a phone Enter is a new line; the button sends.
  await page.getByRole("button", { name: "Send", exact: true }).click();
  const yt = page.locator(".feed .ytw").last();
  await yt.getByRole("button", { name: /^Play / }).click();
  await yt.locator("iframe.ready").waitFor({ state: "visible" });
  await page.evaluate(() => (document.querySelector(".feed .ytw iframe").dataset.first = "1"));
  assert.equal(loads, 1, "the player loaded once");

  const playing = async (when) => {
    await page.waitForTimeout(800);
    assert.equal(await page.locator('.feed .ytw iframe[data-first="1"]').count(), 1, `${when}: the same player is still there`);
    assert.equal(loads, 1, `${when}: it was not loaded again`);
    assert.equal(await page.locator("html[data-phone]").count(), 1, `${when}: still the phone layout`);
    const box = await page.locator(".feed .ytw iframe").boundingBox();
    const height = await page.evaluate(() => innerHeight);
    assert.ok(box && box.y < height && box.y + box.height > 0, `${when}: the player is on screen (${JSON.stringify(box)})`);
    const over = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
    assert.ok(over <= 0, `${when}: nothing runs off the side (${over}px)`);
  };

  // A turn can pass through the new width with the old height, and an iPhone
  // goes on giving its upright screen size when it is turned.
  step("Halfway round, then on its side, as an iPhone tells it");
  await turnTo(page, { width: 915, height: 800 }, UPRIGHT);
  await playing("halfway round");
  await turnTo(page, SIDEWAYS, UPRIGHT);
  await playing("sideways, iPhone");

  step("On its side");
  await page.setViewportSize(SIDEWAYS);
  await playing("sideways");
  assert.ok(await a.composer().isVisible(), "sideways: the composer is there");
  if (process.env.E2E_SHOTS) await a.screenshot(`${process.env.E2E_SHOTS}/phone-sideways-playing.png`);

  step("And upright again");
  await page.setViewportSize(UPRIGHT);
  await playing("upright again");
});

test("on its side, settings and the sign-in page keep clear of the notch and the system bar", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const SIDE = 48;
  const notch = (page) => page.evaluate((px) => window.__concordInsets({ "--sa-left": `${px}px`, "--sa-right": `${px}px` }), SIDE);
  const clear = (box, what) =>
    assert.ok(box && box.x >= SIDE && box.x + box.width <= SIDEWAYS.width - SIDE, `${what} stays between the insets: ${JSON.stringify(box)}`);

  step("Settings");
  const a = await alice.open({ viewport: UPRIGHT, mobile: true });
  await a.openSettings();
  await a.page.setViewportSize(SIDEWAYS);
  await notch(a.page);
  await a.page.waitForTimeout(500);
  clear(await a.dialog().boundingBox(), "the settings page");
  if (process.env.E2E_SHOTS) await a.screenshot(`${process.env.E2E_SHOTS}/phone-sideways-settings.png`);
  await a.close();

  step("Signing in");
  await alice.rpc("Logout");
  const l = await alice.open({ viewport: SIDEWAYS, mobile: true, unlock: false });
  await l.page.goto(`${alice.url}/?t=${alice.token}`, { waitUntil: "domcontentloaded" });
  const pass = l.page.locator('input[aria-label="Passphrase"]');
  await pass.waitFor();
  await notch(l.page);
  await l.page.waitForTimeout(900);
  clear(await pass.boundingBox(), "the passphrase field");
  assert.equal(await l.page.getByRole("complementary", { name: "About Concord" }).isVisible(), false, "one column, as upright");
  if (process.env.E2E_SHOTS) await l.screenshot(`${process.env.E2E_SHOTS}/phone-sideways-login.png`);
  await l.close();
});

test("a keyboard over a tablet does not change its layout", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Typing", members: [alice] });
  const ch = g.allChannels.find((c) => c.name === "general") || g.allChannels[0];
  for (const screen of [{ width: 1180, height: 820 }, { width: 1024, height: 768 }, { width: 960, height: 600 }]) {
    step(`${screen.width}x${screen.height}`);
    const a = await alice.open({ viewport: screen, mobile: true });
    await a.openChannel(ch.name, "Typing");
    await a.composer().click();
    await a.composer().pressSequentially("half a ");
    // The window loses the keyboard's height; the screen does not.
    await turnTo(a.page, { width: screen.width, height: 330 }, screen);
    await a.page.waitForTimeout(300);
    await a.page.keyboard.type("sentence");
    assert.equal(await a.page.locator("html[data-phone]").count(), 0, "still the desktop layout");
    assert.match(await a.composer().inputValue(), /half a sentence/, "the typing went on in the same field");
    await a.close();
  }
});

test("a tablet on its side and a short desktop window keep the desktop layout", async ({ world, assert }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  await world.guild({ name: "Wide", members: [alice] });
  for (const [what, opts] of [
    ["tablet", { viewport: { width: 1180, height: 820 }, mobile: true }],
    ["short window", { viewport: { width: 915, height: 412 } }],
  ]) {
    const a = await alice.open(opts);
    assert.equal(await a.page.locator("html[data-phone]").count(), 0, `${what}: desktop layout`);
    await a.close();
  }
});

test("a desktop window made narrow and wide again changes layout both ways", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Resize", members: [alice] });
  const ch = g.allChannels.find((c) => c.name === "general") || g.allChannels[0];
  const a = await alice.open({ viewport: { width: 1280, height: 800 } });
  await a.openChannel(ch.name, "Resize");
  await a.send("still here");
  const phone = () => a.page.locator("html[data-phone]").count();
  const desktop = () => a.page.locator(".app[data-nav-model]").count();

  step("Narrow: the phone layout, same channel");
  await a.page.setViewportSize({ width: 700, height: 800 });
  await waitFor(async () => (await phone()) === 1 && (await desktop()) === 0, { message: "the phone layout at 700px" });
  await a.message("still here").first().waitFor({ state: "visible" });

  step("Wide again: the desktop layout, same channel");
  await a.page.setViewportSize({ width: 1280, height: 800 });
  await waitFor(async () => (await phone()) === 0 && (await desktop()) === 1, { message: "the desktop layout at 1280px" });
  await a.message("still here").first().waitFor({ state: "visible" });

  step("Short and between the two widths: a mouse keeps the desktop layout");
  await a.page.setViewportSize({ width: 900, height: 420 });
  await a.page.waitForTimeout(400);
  assert.equal(await phone(), 0, "a short window with a mouse is not a phone");
});

test("a call and a shared screen on a phone survive the turn", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: UPRIGHT, mobile: true, watchMedia: true });
  const b = await bashir.open({ viewport: "desktop", watchMedia: true });
  await b.openChannel("general", "Studio");
  await b.page.locator(".channel", { hasText: "Lounge" }).first().click();
  await a.openChannel("general", "Studio");
  await a.settled();
  await a.back();
  await a.page.locator(".channel", { hasText: "Lounge" }).first().click();
  await waitFor(async () => (await a.page.locator(".phone-call").count()) > 0, { timeout: 45000, message: "Alice's call" });
  await a.openChannel("general", "Studio");
  await a.settled();
  await b.page.getByRole("button", { name: "Share screen" }).first().click();

  // The picture that is up: marked, so a rebuilt one is told from the first.
  const mark = async (sel) => {
    await waitFor(async () => (await a.page.locator(`${sel} video`).first().evaluate((v) => v.videoWidth).catch(() => 0)) > 0, { timeout: 60000, message: `a live picture in ${sel}` });
    await a.page.evaluate((q) => (document.querySelector(`${q} video`).dataset.first = "1"), sel);
  };
  const lives = async (sel, when) => {
    await a.page.waitForTimeout(800);
    const v = a.page.locator(`${sel} video[data-first="1"]`);
    assert.equal(await v.count(), 1, `${when}: the same picture is still up`);
    const t0 = await v.evaluate((e) => e.currentTime);
    await waitFor(async () => (await v.evaluate((e) => (e.paused ? -1 : e.currentTime))) > t0, { message: `${when}: the picture moves` });
    await a.waitForMedia("audio");
    assert.equal(await a.page.locator("html[data-phone]").count(), 1, `${when}: still the phone layout`);
  };

  step("The call strip over a conversation");
  await mark(".phone-call .share");
  await a.page.setViewportSize(SIDEWAYS);
  await lives(".phone-call .share", "strip, sideways");
  if (process.env.E2E_SHOTS) await a.screenshot(`${process.env.E2E_SHOTS}/call-strip-sideways.png`);
  await a.page.setViewportSize(UPRIGHT);
  await lives(".phone-call .share", "strip, upright again");

  step("The call on the whole screen");
  await a.page.locator(".phone-call .pill-row button").first().tap();
  await a.page.locator(".voice-panel").waitFor({ state: "visible" });
  await mark(".voice-panel");
  await a.page.setViewportSize(SIDEWAYS);
  await lives(".voice-panel", "stage, sideways");
  if (process.env.E2E_SHOTS) await a.screenshot(`${process.env.E2E_SHOTS}/call-stage-sideways.png`);
  await a.page.setViewportSize(UPRIGHT);
  await lives(".voice-panel", "stage, upright again");
});
