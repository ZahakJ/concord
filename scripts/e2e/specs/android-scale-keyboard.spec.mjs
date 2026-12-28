// On Android, at Interface scale 85% and 100%, the real keyboard leaves the
// composer above it and the What's new sheet fills the screen (0.69.38 on the
// owner's Samsung at 85%: the composer under the keyboard, the sheet 85% of
// the screen each way). Needs an emulator and a debug APK of this tree
// (ANDROID_SERIAL, ANDROID_APK); otherwise it does nothing. One emulator at a
// time, never the owner's phone.
import { execFileSync } from "node:child_process";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const serial = process.env.ANDROID_SERIAL || "";
const apk = process.env.ANDROID_APK || "";
const PKG = "app.concord.mobile";
const adbBin = () => path.join(process.env.ANDROID_HOME || path.join(process.env.HOME, "Android", "Sdk"), "platform-tools", "adb");
const adb = (...args) => execFileSync(adbBin(), ["-s", serial, ...args], { encoding: "utf8", timeout: 120000 });

test("android: the keyboard leaves the composer clear and the sheet fills the screen at 80% and 100%", async ({ world, assert, step, waitFor }) => {
  if (!serial || !apk) {
    step("no emulator (ANDROID_SERIAL, ANDROID_APK unset): nothing to do");
    return;
  }
  const out = process.env.SHOTS_OUT || "";
  const pw = await import(path.join(process.env.PLAYWRIGHT_CORE, "index.mjs"));
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Kiln Club", members: [alice] });
  await alice.send(g.channels["general"], "Glaze firing on Saturday, bring your test tiles.");
  const link = await alice.rpc("InviteLink", g.id).catch(() => "");
  const code = /c=([A-Za-z0-9_-]+)/.exec(link || "")?.[1] || (await alice.rpc("InviteCode", g.id));
  const ports = new Set();
  for (const a of world.bootstrap.split(",")) {
    const m = /\/tcp\/(\d+)/.exec(a);
    if (m) ports.add(Number(m[1]));
  }
  for (const p of ports) adb("reverse", `tcp:${p}`, `tcp:${p}`);
  adb("install", "-r", apk);
  adb("shell", "pm", "clear", PKG);
  adb("shell", "am", "start", "-W", "-a", "android.intent.action.VIEW", "-d", `'concord://join?c=${code}'`, PKG);
  const [dev] = (await pw._android.devices()).filter((d) => d.serial() === serial);
  let page;
  await waitFor(async () => {
    page = await (await dev.webView({ pkg: PKG }, { timeout: 5000 })).page();
    return !!page;
  }, { timeout: 60000, message: "Concord's WebView" });
  const shot = async (name) => out && (await dev.screenshot({ path: path.join(out, `${name}.png`) }));
  try {
    step("account, recovery phrase, join");
    const name = page.getByRole("textbox", { name: "Your name" });
    await page.locator('input[aria-label="Choose a passphrase"]').waitFor({ timeout: 60000 });
    if (await name.count()) await name.fill("Emu");
    await page.locator('input[aria-label="Choose a passphrase"]').fill("emu-pass-scale-1");
    await page.locator('input[aria-label="Confirm passphrase"]').fill("emu-pass-scale-1");
    await page.getByRole("button", { name: "Create account" }).click();
    await page.getByRole("button", { name: "Show the phrase" }).click({ timeout: 60000 });
    const words = await page.evaluate(() => {
      const t = document.body.innerText.split(/\n+/).map((s) => s.trim());
      const w = {};
      for (let i = 0; i + 1 < t.length; i++) if (/^\d{1,2}$/.test(t[i]) && /^[a-z]+$/.test(t[i + 1])) w[t[i]] = t[i + 1];
      return w;
    });
    await page.getByRole("button", { name: "I've written it down" }).click();
    for (const input of await page.locator('input[aria-label^="Word "]').all()) {
      const n = /Word (\d+)/.exec(await input.getAttribute("aria-label"))[1];
      await input.fill(words[n]);
    }
    await page.getByRole("button", { name: "Confirm" }).click();
    await page.getByRole("button", { name: "Join", exact: true }).click({ timeout: 60000 });
    await page.getByText("Glaze firing on Saturday", { exact: false }).first().waitFor({ timeout: 120000 });

    for (const scale of [0.8, 1]) {
      step(`scale ${scale}: the real keyboard`);
      // The scale through its own keys (Ctrl+0, Ctrl+-: steps of 10%).
      await page.keyboard.press("Control+0");
      if (scale < 1) for (let i = 0; i < Math.round((1 - scale) * 10); i++) await page.keyboard.press("Control+-");
      await sleep(800);
      const box = page.locator(".composer-wrap textarea, .composer-wrap [contenteditable]").first();
      // A real finger on the field, so the system shows its keyboard.
      const r = await box.evaluate((el) => {
        const b = el.getBoundingClientRect();
        const z = Number(document.documentElement.style.getPropertyValue("--ui-zoom")) || 1;
        return { x: (b.left + b.width / 2) * z * devicePixelRatio, y: (b.top + b.height / 2) * z * devicePixelRatio };
      });
      adb("shell", "input", "tap", String(Math.round(r.x)), String(Math.round(r.y)));
      await sleep(3000);
      const m = await page.evaluate(() => ({
        zoom: Number(document.documentElement.style.getPropertyValue("--ui-zoom")) || 1,
        innerH: window.innerHeight,
        bottom: document.querySelector(".composer-wrap").getBoundingClientRect().bottom,
        pushed: (window.__saLog || []).filter((e) => typeof e.kb === "number").at(-1) || null,
      }));
      await shot(`android-keyboard-${Math.round(scale * 100)}`);
      assert.equal(m.zoom, scale, "the scale took");
      assert.ok(m.pushed && m.pushed.kb > 100, `the keyboard was reported: ${JSON.stringify(m.pushed)}`);
      const bottom = m.bottom * scale;
      assert.ok(bottom <= m.innerH - m.pushed.kb + 2, `at ${scale} the composer's bottom ${bottom.toFixed(1)} is below the keyboard's top ${m.innerH - m.pushed.kb}`);
      await page.keyboard.press("Escape").catch(() => {});
      adb("shell", "input", "keyevent", "KEYCODE_BACK");
      await sleep(800);

      step(`scale ${scale}: the What's new sheet`);
      const pass = page.locator('input[aria-label="Passphrase"]');
      await page.evaluate(() => localStorage.setItem("concord.seenVersion", "0.0.1"));
      await page.reload();
      await pass.waitFor({ timeout: 30000 }).catch(() => {});
      if (await pass.isVisible().catch(() => false)) {
        await pass.fill("emu-pass-scale-1");
        await pass.press("Enter");
      }
      await page.locator(".wn").waitFor({ timeout: 30000 });
      await sleep(1500);
      const s = await page.evaluate(() => {
        const r = document.querySelector(".wn").getBoundingClientRect();
        return { w: r.width, h: r.height, innerW: innerWidth, innerH: innerHeight };
      });
      await shot(`android-whatsnew-${Math.round(scale * 100)}`);
      assert.ok(Math.abs(s.w * scale - s.innerW) < 2 && Math.abs(s.h * scale - s.innerH) < 2, `at ${scale} the sheet is ${s.w * scale}x${s.h * scale} on ${s.innerW}x${s.innerH}`);
      await page.keyboard.press("Escape");
      await page.locator(".wn").waitFor({ state: "detached", timeout: 15000 });
    }
  } finally {
    await dev.close().catch(() => {});
    for (const p of ports) {
      try {
        adb("reverse", "--remove", `tcp:${p}`);
      } catch {
        /* gone */
      }
    }
  }
}, { timeout: 20 * 60000 });
