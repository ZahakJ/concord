// Settings › Voice & video › Speaking ring: a colour and a style for the ring
// round whoever is talking, drawn on this screen only. The preview wears it
// live; the choice lands on the root, where every ring reads it, and it comes
// back after a reload. Pulse stands still under reduced motion.
import { test } from "../harness.mjs";

const OUT = process.env.SPEAK_SHOTS || "";
const root = (page) =>
  page.evaluate(() => ({
    pick: document.documentElement.style.getPropertyValue("--speak-pick"),
    style: document.documentElement.dataset.speakStyle,
  }));
// What a ring outside the settings page would draw with: a probe .speak-ring
// in the page body, read through getComputedStyle.
const ringColour = (page) =>
  page.evaluate(() => {
    const el = document.createElement("span");
    el.className = "speak-ring speaking";
    el.style.cssText = "position:fixed;width:20px;height:20px;left:-50px";
    document.body.append(el);
    const c = getComputedStyle(el, "::after").boxShadow;
    el.remove();
    return c;
  });

for (const vp of ["desktop", "phone"]) {
  test(`the speaking ring: colour, style, kept, and still under reduced motion (${vp})`, async ({ world, assert, step, sleep }) => {
    const [alice] = await world.peers(1, { names: [vp === "phone" ? "Pia" : "Dee"] });
    const app = await alice.open({ viewport: vp, colorScheme: "dark" });
    const { page } = app;
    const dlg = await app.openSettings("Voice & video");
    const card = dlg.locator("section.ring-set");
    await card.scrollIntoViewIfNeeded();
    step("the default: presence green, glow");
    assert.deepEqual(await root(page), { pick: "", style: "glow" });
    assert.equal(await card.getByRole("radio", { name: "Presence green" }).getAttribute("aria-checked"), "true");
    assert.ok(await card.getByTestId("speak-preview").isVisible(), "the live preview is shown");
    const lvls = new Set();
    for (let i = 0; i < 6; i++) {
      lvls.add(await card.locator(".face.speak-ring").evaluate((e) => e.style.getPropertyValue("--lvl")));
      await sleep(120);
    }
    assert.ok(lvls.size > 1, "the preview follows a voice");
    if (OUT) await card.screenshot({ path: `${OUT}/${vp}-dark-glow-green.png` });

    step("Iris and Pulse");
    await card.getByRole("radio", { name: "Iris" }).click();
    await card.getByRole("radio", { name: "Pulse" }).click();
    assert.deepEqual(await root(page), { pick: "#7a6ff0", style: "pulse" });
    assert.match(await ringColour(page), /rgb\(122, 111, 240\)/, "every ring draws in the chosen colour");
    const before = () => card.locator(".face.speak-ring").evaluate((e) => getComputedStyle(e, "::before").animationName);
    assert.equal(await before(), "speak-pulse");
    if (OUT) await card.screenshot({ path: `${OUT}/${vp}-dark-pulse-iris.png` });

    step("any colour, from the picker");
    await card.getByLabel("Any colour").evaluate((el) => {
      el.value = "#e9d23b";
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
    assert.equal((await root(page)).pick, "#e9d23b");
    assert.equal(await card.locator("label.swatch.pick").evaluate((e) => e.classList.contains("sel")), true);

    step("kept after a reload, in light, with Solid");
    await card.getByRole("radio", { name: "Solid" }).click();
    await page.evaluate(() => window.__concordPageStore?.flush?.());
    await app.close();
    const light = await alice.open({ viewport: vp, colorScheme: "light", prefs: { theme: "light" } });
    assert.deepEqual(await root(light.page), { pick: "#e9d23b", style: "solid" });
    const c2 = (await light.openSettings("Voice & video")).locator("section.ring-set");
    await c2.scrollIntoViewIfNeeded();
    assert.equal(await c2.locator(".face.speak-ring").evaluate((e) => getComputedStyle(e, "::before").opacity), "0", "Solid has no glow");
    if (OUT) await c2.screenshot({ path: `${OUT}/${vp}-light-solid-custom.png` });
    await c2.getByRole("radio", { name: "Coral" }).click();
    await c2.getByRole("radio", { name: "Glow" }).click();
    await sleep(400);
    if (OUT) await c2.screenshot({ path: `${OUT}/${vp}-light-glow-coral.png` });

    step("Pulse under reduced motion holds still");
    await c2.getByRole("radio", { name: "Pulse" }).click();
    await light.page.evaluate(() => (document.documentElement.dataset.motion = "reduced"));
    const anim = await c2.locator(".face.speak-ring").evaluate((e) => getComputedStyle(e, "::before").animationName);
    assert.equal(anim, "none");
    assert.deepEqual(light.errors, [], light.errors.join("\n"));
  });
}
