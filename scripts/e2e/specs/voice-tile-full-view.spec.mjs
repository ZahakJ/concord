// A call tile's face opens that person's profile (6fa139a8), and the face sits
// in the middle of the tile, which is where a click used to mean "full view".
// Full view keeps an obvious way in: on desktop a Full view control on the
// tile, shown on hover and on keyboard focus; on a phone a tap on the tile's
// body, while a tap on the face opens the profile.
import { test, sleep, waitFor } from "../harness.mjs";
import { joinRoom, open } from "../callkit.mjs";

const card = (app, name) => app.page.locator(`[role="dialog"][aria-label="${name} profile"]`);
const focused = (app) => app.page.locator(".voice-panel .focus-main");
const tileOf = (app, name) => app.page.locator(".voice-panel .tile").filter({ has: app.page.locator(".name", { hasText: name }) }).first();

async function closeCard(app, name) {
  await app.page.keyboard.press("Escape");
  await card(app, name).waitFor({ state: "detached", timeout: 5000 }).catch(() => {});
  await sleep(150);
}

test("desktop: the tile's Full view control focuses, the face opens the profile", async ({ world, assert, step, shot }) => {
  const peers = await world.peers(2);
  const [alice, bashir] = peers;
  await world.guild({ name: "Studio", members: peers, channels: [{ name: "Lounge", type: "voice" }] });
  const a = await open(alice, { viewport: "desktop" });
  const b = await open(bashir, { viewport: "desktop" });
  await joinRoom(a, "Studio", "Lounge");
  await joinRoom(b, "Studio", "Lounge");
  await a.page.getByRole("button", { name: "Return to call" }).first().click();
  const tile = tileOf(a, "Bashir");
  await tile.waitFor({ timeout: 30000 });

  step("the face opens Bashir's profile and leaves the grid as it was");
  await tile.locator(`[data-profile="${bashir.fingerprint}"]`).click();
  await card(a, "Bashir").waitFor({ state: "visible", timeout: 8000 });
  assert.equal(await focused(a).count(), 0, "clicking the face also went to full view");
  await closeCard(a, "Bashir");

  step("hovering the tile shows Full view; it focuses Bashir, and again leaves");
  const btn = tile.getByRole("button", { name: "Full view of Bashir" });
  // Away from the tile, nothing in it focused: the control is hidden.
  await a.page.mouse.move(1, 1);
  await a.page.evaluate(() => document.activeElement?.blur?.());
  await sleep(300);
  assert.equal(await btn.evaluate((el) => getComputedStyle(el).opacity), "0", "the control shows before hover");
  await tile.hover({ position: { x: 12, y: 12 } });
  await waitFor(async () => (await btn.evaluate((el) => getComputedStyle(el).opacity)) === "1", { message: "Full view to show on hover" });
  await shot(a, "full view on hover");
  await btn.click();
  await focused(a).waitFor({ state: "visible", timeout: 5000 });
  assert.equal(await card(a, "Bashir").count(), 0, "Full view opened the profile");
  await shot(a, "focused");
  await a.page.keyboard.press("Escape");
  await focused(a).waitFor({ state: "detached", timeout: 5000 });

  step("from the keyboard: Tab onto the tile shows the control too");
  await tile.focus();
  await waitFor(async () => (await btn.evaluate((el) => getComputedStyle(el).opacity)) === "1", { message: "Full view to show on focus" });

});

test("phone: a tap on the tile's body is full view, a tap on the face the profile", async ({ world, assert, step, shot }) => {
  const peers = await world.peers(2);
  const [alice, bashir] = peers;
  await world.guild({ name: "Studio", members: peers, channels: [{ name: "Lounge", type: "voice" }] });
  const a = await open(alice, { viewport: "phone" });
  const b = await open(bashir, { viewport: "desktop" });
  await joinRoom(b, "Studio", "Lounge");
  await a.openGuild("Studio");
  await a.page.locator(".channel", { hasText: "Lounge" }).first().click();
  const tile = tileOf(a, "Bashir");
  const pill = a.page.locator("[aria-label^='Open the call']:visible").first();
  await waitFor(async () => (await tile.isVisible()) || (await pill.isVisible()), { timeout: 45000, message: "the call or its pill" });
  if (!(await tile.isVisible())) await pill.click();
  await tile.waitFor({ state: "visible", timeout: 30000 });
  assert.equal(await tile.getByRole("button", { name: /Full view of/ }).isVisible(), false, "the hover control shows on a phone");

  step("the face opens the profile, not full view");
  await tile.locator(`[data-profile="${bashir.fingerprint}"]`).tap();
  await card(a, "Bashir").waitFor({ state: "visible", timeout: 8000 });
  assert.equal(await focused(a).count(), 0, "a tap on the face went to full view");
  await closeCard(a, "Bashir");

  step("a tap on the body, away from the face, is full view");
  await tile.tap({ position: { x: 14, y: 14 } });
  await focused(a).waitFor({ state: "visible", timeout: 5000 });
  assert.equal(await card(a, "Bashir").count(), 0, "a tap on the body opened the profile");
  await shot(a, "phone focused");

});
