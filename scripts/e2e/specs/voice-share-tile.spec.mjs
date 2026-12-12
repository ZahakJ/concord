// A screen share in the floating call arrives as a thumbnail, not as a
// picture the width of the window parked over the conversation. A tap makes it
// large, a tap on the large picture takes it back, and Hide folds it to a chip that brings it
// back. On a phone the large view is capped to a quarter of the screen's
// height, so the conversation under the call strip stays readable.
import { test } from "../harness.mjs";

const box = (loc) => loc.evaluate((e) => {
  const r = e.getBoundingClientRect();
  return { x: r.x, y: r.y, w: r.width, h: r.height, vw: innerWidth, vh: innerHeight };
});

async function livePicture(waitFor, loc) {
  await waitFor(async () => (await loc.locator("video").first().evaluate((v) => v.videoWidth).catch(() => 0)) > 0, {
    timeout: 45000,
    message: "a live picture in the share tile",
  });
}

test("the floating call's share: thumbnail, large, hidden; capped on a phone", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir, carys] = await world.peers(3);
  await world.guild({ name: "Studio", members: [alice, bashir, carys], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "desktop", watchMedia: true });
  const b = await bashir.open({ viewport: "desktop", watchMedia: true });
  const c = await carys.open({ viewport: { width: 412, height: 915 }, mobile: true, watchMedia: true });

  step("Alice and Bashir join Lounge on desktops; Carys on her phone");
  for (const app of [a, b]) {
    await app.openChannel("general", "Studio");
    await app.page.locator(".channel", { hasText: "Lounge" }).first().click();
  }
  await c.openChannel("general", "Studio");
  await c.settled();
  await c.back();
  await c.page.locator(".channel", { hasText: "Lounge" }).first().click();
  await waitFor(async () => (await c.page.locator(".phone-call").count()) > 0, { timeout: 45000, message: "Carys's call" });
  await c.openChannel("general", "Studio");
  await c.settled();
  await a.page.locator(".dock").waitFor({ state: "visible", timeout: 15000 });

  step("Bashir shares: on Alice's desktop it is a thumbnail in the dock");
  await b.page.getByRole("button", { name: "Share screen" }).first().click();
  const dock = a.page.locator(".dock");
  const tile = dock.locator(".share");
  await tile.waitFor({ timeout: 60000 });
  await livePicture(waitFor, tile);
  let pic = await box(tile.locator(".share-pic"));
  const d0 = await box(dock);
  assert.ok(pic.w <= 100 && pic.h <= 66, `the thumbnail is ${pic.w}x${pic.h}`);
  assert.ok(d0.w <= 290, `the dock is ${d0.w} wide with a thumbnail`);
  assert.match(await tile.locator(".share-name").innerText(), /Bashir's screen/);
  await shot(a, "desktop thumbnail");

  step("a click expands it; a click on the large picture shrinks it");
  await tile.getByRole("button", { name: /^Expand Bashir's screen/ }).click();
  await waitFor(async () => (await tile.getAttribute("class")).includes("large"), { message: "the large view" });
  await a.page.waitForTimeout(300);
  pic = await box(tile.locator(".share-pic"));
  const d1 = await box(dock);
  assert.ok(pic.w >= 300, `the large view is only ${pic.w} wide`);
  assert.ok(d1.x >= 0 && d1.x + d1.w <= d1.vw && d1.y + d1.h <= d1.vh, `the wide dock leaves the window ${JSON.stringify(d1)}`);
  await shot(a, "desktop large");
  await tile.getByRole("button", { name: "Shrink Bashir's screen" }).click();
  await waitFor(async () => !(await tile.getAttribute("class")).includes("large"), { message: "back to a thumbnail" });

  step("Hide folds it to a chip, which brings it back");
  await tile.getByRole("button", { name: /^Hide/ }).click();
  const chip = dock.getByRole("button", { name: "Show Bashir's screen" });
  await chip.waitFor();
  assert.equal(await dock.locator(".share").count(), 0, "the picture is gone when hidden");
  assert.equal(await dock.locator("video").count(), 0, "no video playing while hidden");
  await shot(a, "desktop hidden");
  await chip.click();
  await tile.waitFor();
  assert.ok(!(await tile.getAttribute("class")).includes("large"), "it comes back as a thumbnail");

  step("on the phone: a thumbnail row under the strip, large capped to a quarter of the screen");
  const strip = c.page.locator(".phone-call");
  const ptile = strip.locator(".share");
  await ptile.waitFor({ timeout: 60000 });
  await livePicture(waitFor, ptile);
  const all = await box(strip);
  assert.ok(all.h <= 0.2 * all.vh, `the strip with a thumbnail is ${all.h}px of ${all.vh}`);
  assert.ok(all.x >= 0 && all.x + all.w <= all.vw + 0.5, "the strip runs off the screen");
  await shot(c, "phone thumbnail");
  await ptile.getByRole("button", { name: /^Expand/ }).tap();
  await waitFor(async () => (await ptile.getAttribute("class")).includes("large"), { message: "the phone's large view" });
  await c.page.waitForTimeout(300);
  const ppic = await box(ptile.locator(".share-pic"));
  const big = await box(strip);
  assert.ok(ppic.h <= 0.25 * ppic.vh + 1, `the phone's large share is ${ppic.h}px of ${ppic.vh}`);
  assert.ok(big.y + big.h <= 0.5 * big.vh, `the call strip reaches ${big.y + big.h} of ${big.vh}: the middle is covered`);
  await shot(c, "phone large");
  await ptile.getByRole("button", { name: /^Hide/ }).tap();
  await strip.getByRole("button", { name: "Show Bashir's screen" }).waitFor();
  const folded = await box(strip);
  assert.ok(folded.h <= 0.15 * folded.vh, `the folded strip is ${folded.h}px`);
  await shot(c, "phone hidden");
});
