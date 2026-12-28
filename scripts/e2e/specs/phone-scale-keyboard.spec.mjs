// At an Interface scale other than 100% a phone's keyboard padding is the
// keyboard's whole height, and the What's new sheet fills the screen. The
// scale is CSS zoom on <html>; the bridge reports the keyboard in screen px,
// and lengths under the zoom are multiplied by it. At 85% (the owner's
// Samsung, 0.69.38) the shell padded 85% of the keyboard, the composer sat
// under the rest, and the sheet stopped 15% short of the right and the bottom.
import { test, sleep } from "../harness.mjs";

const KB = 300;

for (const scale of [0.85, 1, 1.25]) {
  test(`phone at ${Math.round(scale * 100)}%: the composer clears the keyboard and the sheet fills the screen`, async ({ world, assert, step, shot }) => {
    const [alice] = await world.peers(1, { names: ["Alice"] });
    await world.guild({ name: "Kiln Club", members: [alice], channels: ["glaze"] });
    const a = await alice.open({ viewport: "phone", prefs: { uiScale: scale } });
    await a.openChannel("general", "Kiln Club");
    await a.settled();
    const { page } = a;
    await a.composer().click();

    step("the bridge reports a keyboard");
    const got = await page.evaluate(async (kb) => {
      window.__concordInsets({ "--sa-top": "24px", "--sa-bottom": "0px", "--sa-left": "0px", "--sa-right": "0px", "--kb": kb + "px" });
      for (let i = 0; i < 10; i++) await new Promise((r) => requestAnimationFrame(r));
      const field = document.querySelector(".composer-wrap");
      const shell = document.querySelector(".mshell");
      return {
        zoom: Number(document.documentElement.style.getPropertyValue("--ui-zoom")) || 1,
        innerH: window.innerHeight,
        composerBottom: field.getBoundingClientRect().bottom,
        shellPad: parseFloat(getComputedStyle(shell).paddingBottom),
      };
    }, KB);
    await shot(a, `keyboard at ${scale}`);
    assert.equal(got.zoom, scale, "the scale is on");
    // Under the zoom, getBoundingClientRect answers in the zoomed root's own
    // (layout) px: times the zoom is the screen.
    const bottomScreen = got.composerBottom * scale;
    assert.ok(bottomScreen <= got.innerH - KB + 2, `the composer's bottom ${bottomScreen.toFixed(1)} is under the keyboard's top ${got.innerH - KB}`);
    assert.ok(Math.abs(got.shellPad * scale - KB) < 2, `the shell pads ${(got.shellPad * scale).toFixed(1)} screen px for a ${KB}px keyboard`);

    step("the What's new sheet");
    await page.evaluate(() => localStorage.setItem("concord.seenVersion", "0.0.1"));
    await page.reload({ waitUntil: "domcontentloaded" });
    const pass = page.locator('input[aria-label="Passphrase"]');
    await pass.waitFor({ timeout: 20000 }).catch(() => {});
    if (await pass.isVisible().catch(() => false)) {
      await pass.fill(alice.passphrase);
      await pass.press("Enter");
    }
    await page.locator(".wn").waitFor({ timeout: 20000 });
    await sleep(1200);
    const sheet = await page.evaluate(() => {
      const r = document.querySelector(".wn").getBoundingClientRect();
      const z = Number(document.documentElement.style.getPropertyValue("--ui-zoom")) || 1;
      return { w: r.width, h: r.height, innerW: window.innerWidth, innerH: window.innerHeight, z };
    });
    await shot(a, `whats new at ${scale}`);
    // Layout px times the zoom is the screen, as above.
    assert.ok(Math.abs(sheet.w * sheet.z - sheet.innerW) < 2, `the sheet is ${sheet.w * sheet.z} wide on a ${sheet.innerW} screen at ${sheet.z}`);
    assert.ok(Math.abs(sheet.h * sheet.z - sheet.innerH) < 2, `the sheet is ${sheet.h * sheet.z} tall on a ${sheet.innerH} screen at ${sheet.z}`);
  });
}
