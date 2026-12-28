// Cold start from a guild's own invite link on Android (0.69.38). On a fresh
// emulator install the OS opens Concord with concord://join?c=<CI1 code>:
// the first-run screen names the guild and asks a name; after the recovery
// phrase the Join dialog stands ready with the code; one press, and the new
// member is in the guild with its whole channel list and its history on
// screen, sends a message the owner receives, and the composer and the last
// message stay above the keyboard. Nothing joins before the press.
//
// Needs an emulator and a debug APK of this tree, so it runs only when
// ANDROID_SERIAL and ANDROID_APK are set; otherwise it does nothing. The
// emulator reaches Alice's node and the rendezvous through `adb reverse`.
// One emulator at a time, never the owner's phone.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const serial = process.env.ANDROID_SERIAL || "";
const apk = process.env.ANDROID_APK || "";
const PKG = "app.concord.mobile";
const BUDGET_MS = 120000;

const adbBin = () => path.join(process.env.ANDROID_HOME || path.join(process.env.HOME, "Android", "Sdk"), "platform-tools", "adb");
const adb = (...args) => execFileSync(adbBin(), ["-s", serial, ...args], { encoding: "utf8", timeout: 120000 });

test("a guild invite link opened on Android lands in the guild from a cold start", async ({ world, assert, step, waitFor }) => {
  if (!serial || !apk) {
    step("no emulator (ANDROID_SERIAL, ANDROID_APK unset): nothing to do");
    return;
  }
  const out = process.env.SHOTS_OUT || "";
  const pw = await import(path.join(process.env.PLAYWRIGHT_CORE, "index.mjs"));

  step("Alice's guild: categories, channels, history");
  const [alice] = await world.peers(1, { names: ["Alice"], start: false });
  const port = await new Promise((resolve) => {
    const srv = net.createServer().listen(0, "127.0.0.1", () => {
      const p = srv.address().port;
      srv.close(() => resolve(p));
    });
  });
  fs.mkdirSync(alice.home, { recursive: true });
  fs.writeFileSync(path.join(alice.home, "netconfig.json"), JSON.stringify({ bootstrap: world.bootstrap.split(","), publicDHT: false, listenPort: port }), { mode: 0o600 });
  await alice.start();
  await alice.unlock();
  const g = await alice.rpc("CreateGuild", "Harbor");
  const general = g.channels.find((c) => c.name === "general") || g.channels[0];
  const cat = await alice.rpc("CreateCategory", g.id, "Around town");
  await alice.rpc("CreateChannel", g.id, "notices", "text", cat.id);
  await alice.rpc("CreateChannel", g.id, "pictures", "text", cat.id);
  for (let i = 1; i <= 40; i++) await alice.sendRaw(general.id, `harbor history ${i}`);
  const code = await alice.rpc("InviteCode", g.id);

  step("the emulator reaches Alice and the rendezvous on the host's loopback");
  const ports = new Set([port]);
  for (const a of world.bootstrap.split(",")) {
    const m = /\/tcp\/(\d+)/.exec(a);
    if (m) ports.add(Number(m[1]));
  }
  for (const p of ports) adb("reverse", `tcp:${p}`, `tcp:${p}`);

  step("a fresh install; the OS opens Concord with the link");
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
  const dpr = await page.evaluate(() => devicePixelRatio);
  const tap = async (loc) => {
    const b = await loc.boundingBox();
    adb("shell", "input", "tap", String(Math.round((b.x + b.width / 2) * dpr)), String(Math.round((b.y + b.height / 2) * dpr)));
  };

  try {
    step("first run names the guild and asks a name");
    await page.getByTestId("first-run-invite").waitFor({ timeout: 60000 });
    assert.ok((await page.getByTestId("first-run-invite").innerText()).includes("Harbor"));
    await shot("android-guild-first-run");
    await page.getByRole("textbox", { name: "Your name" }).fill("Pixel Newcomer");
    await page.locator('input[aria-label="Choose a passphrase"]').fill("emu-pass-guild-1");
    await page.locator('input[aria-label="Confirm passphrase"]').fill("emu-pass-guild-1");
    await page.getByRole("button", { name: "Create account" }).click();

    step("the recovery phrase");
    await page.getByRole("button", { name: "Show the phrase" }).click({ timeout: 60000 });
    const words = await page.evaluate(() => {
      const t = document.body.innerText.split(/\n+/).map((s) => s.trim());
      const w = {};
      for (let i = 0; i + 1 < t.length; i++) if (/^\d{1,2}$/.test(t[i]) && /^[a-z]+$/.test(t[i + 1])) w[t[i]] = t[i + 1];
      return w;
    });
    assert.equal(Object.keys(words).length, 24, "24 words on screen");
    await page.getByRole("button", { name: "I've written it down" }).click();
    for (const input of await page.locator('input[aria-label^="Word "]').all()) {
      const n = /Word (\d+)/.exec(await input.getAttribute("aria-label"))[1];
      await input.fill(words[n]);
    }
    await page.getByRole("button", { name: "Confirm" }).click();

    step("Join stands ready with the code; nothing joined yet; one press");
    await page.getByTestId("join-pasted").waitFor({ timeout: 60000 });
    await page.waitForTimeout(1500);
    await shot("android-guild-join-ready");
    const before = await alice.rpc("Members", g.id);
    assert.equal(before.length, 1, "someone joined Alice's guild before Join was pressed");
    await page.getByRole("button", { name: "Join", exact: true }).click();

    step("in Harbor: every channel, the history, a message both ways");
    await page.getByText("harbor history 40", { exact: true }).waitFor({ timeout: 120000 });
    await shot("android-guild-landed");
    // Grow back to the channel list: categories and channels.
    await page.getByRole("button", { name: /^Back to (channels|messages)$/ }).click();
    for (const name of ["notices", "pictures"]) await page.locator(".channel").filter({ hasText: name }).first().waitFor({ timeout: 30000 });
    await page.getByText("Around town", { exact: false }).first().waitFor({ timeout: 10000 });
    await shot("android-guild-channels");
    await page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first().click();
    await page.getByText("harbor history 40", { exact: true }).waitFor({ timeout: 30000 });
    const box = page.locator('textarea[aria-label^="Message #"]').first();
    await tap(box);
    await page.waitForTimeout(2500);
    adb("shell", "input", "text", "hello%sfrom%sthe%spixel");
    await page.waitForTimeout(800);
    await tap(page.getByRole("button", { name: /^Send/ }).last());
    await alice.waitForMessage(general.id, "hello from the pixel", { timeout: 60000 });
    await page.waitForTimeout(1500);

    step("keyboard up: the composer and the last message are above it");
    if (!/mInputShown=true/.test(adb("shell", "dumpsys", "input_method"))) {
      await tap(box);
      await page.waitForTimeout(2500);
    }
    const win = adb("shell", "dumpsys", "window", "windows");
    const blk = win.slice(win.search(/Window\{[^}]*InputMethod\}/));
    const imeTop = Number(/touchable region=SkRegion\(\((\d+),(\d+),/.exec(blk)?.[2]) / dpr;
    const geo = await page.evaluate(() => {
      const ta = document.querySelector('textarea[aria-label^="Message #"]').getBoundingClientRect();
      const rows = [...document.querySelectorAll(".msg")].filter((e) => e.textContent.includes("hello from the pixel"));
      return { taTop: ta.top, taBottom: ta.bottom, last: rows.length ? rows[rows.length - 1].getBoundingClientRect().bottom : null };
    });
    await shot("android-guild-keyboard");
    // Android hands the page the link the app was first opened with on every
    // later start: joined already, that link must not raise Join again.
    adb("shell", "am", "force-stop", PKG);
    adb("shell", "am", "start", "-n", `${PKG}/.MainActivity`);
    // The page may be replaced while it starts (unlock, a reload): look
    // again each time for a while, never counting a page that went away.
    let unlocked = false;
    let looked = 0;
    const until = Date.now() + 25000;
    while (Date.now() < until) {
      try {
        const p2 = await (await dev.webView({ pkg: PKG }, { timeout: 5000 })).page();
        const pass = p2.locator('input[type="password"]').first();
        if (!unlocked && (await pass.isVisible().catch(() => false))) {
          await pass.fill("emu-pass-guild-1");
          await p2.keyboard.press("Enter");
          unlocked = true;
        }
        if ((await p2.locator(".channel, .dm-name").count()) > 0) looked++;
        assert.equal(await p2.getByTestId("join-pasted").count(), 0, "the old link raised Join again after a restart");
      } catch (e) {
        if (e.code === "ERR_ASSERTION") throw e;
      }
      await new Promise((r) => setTimeout(r, 1000));
    }
    assert.ok(looked > 3, "the app never came back after the restart");
    assert.ok(imeTop > 0 && geo.taBottom <= imeTop + 1, `the composer (bottom ${geo.taBottom}) is under the keyboard (top ${imeTop})`);
    assert.ok(geo.last != null && geo.last <= geo.taTop + 1, `the last message (bottom ${geo.last}) is under the composer (top ${geo.taTop})`);
  } finally {
    await dev.close().catch(() => {});
    for (const p of ports) {
      try {
        adb("reverse", "--remove", `tcp:${p}`);
      } catch {
        /* already gone */
      }
    }
  }
});
