// A picture picked on the Android app, then a caption typed after it, goes
// to the desktop peer as one message with the caption under the picture. The
// owner sent a picture this way from the phone's photo picker and only the
// picture arrived. Each way the phone attaches a photo is driven as a person
// would: the "+" panel's embedded photo picker (ANDROID_ENTRY=picker, the
// default), or its Photos and videos button, which opens the system photo
// picker (ANDROID_ENTRY=photos). The caption is typed through the phone's
// own input (adb), not into the page.
//
// Needs an emulator and a debug APK of this tree: it runs only when
// ANDROID_SERIAL and ANDROID_APK are set, and does nothing otherwise. The
// emulator reaches the desktop peer and the rendezvous through `adb
// reverse`. One emulator at a time, never a phone.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import { test } from "../harness.mjs";

const serial = process.env.ANDROID_SERIAL || "";
const apk = process.env.ANDROID_APK || "";
const entry = process.env.ANDROID_ENTRY || "picker";
const PKG = "app.concord.mobile";

const adbBin = () => path.join(process.env.ANDROID_HOME || path.join(process.env.HOME, "Android", "Sdk"), "platform-tools", "adb");
const adb = (...args) => execFileSync(adbBin(), ["-s", serial, ...args], { encoding: "utf8", timeout: 300000 });

// tapNode taps the first on-screen node (any app: the system pickers too)
// whose attribute matches, through uiautomator; true when one was found.
function tapNode(attr, re) {
  adb("shell", "uiautomator", "dump", "/sdcard/ui.xml");
  const xml = adb("shell", "cat", "/sdcard/ui.xml");
  for (const m of xml.matchAll(/<node [^>]*>/g)) {
    const v = new RegExp(`${attr}="([^"]*)"`).exec(m[0])?.[1] ?? "";
    const b = /bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"/.exec(m[0]);
    if (b && re.test(v)) {
      adb("shell", "input", "tap", String((+b[1] + +b[3]) >> 1), String((+b[2] + +b[4]) >> 1));
      return true;
    }
  }
  return false;
}

const freePort = () =>
  new Promise((resolve) => {
    const srv = net.createServer().listen(0, "127.0.0.1", () => {
      const p = srv.address().port;
      srv.close(() => resolve(p));
    });
  });

// A small JPEG: a 16x16 grey square.
const JPEG = Buffer.from(
  "/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAAQABABAREA/8QAFQABAQAAAAAAAAAAAAAAAAAAAAf/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/9oACAEBAAA/AKp//9k=",
  "base64",
);

test(
  "a picture picked on the Android app arrives with the caption typed after it",
  async ({ world, assert, step, waitFor, log }) => {
    if (!serial || !apk) {
      step("no emulator (ANDROID_SERIAL, ANDROID_APK unset): nothing to do");
      return;
    }
    const out = process.env.SHOTS_OUT || "";
    const pw = await import(path.join(process.env.PLAYWRIGHT_CORE, "index.mjs"));

    step("a picture in the phone's gallery");
    const pic = `/sdcard/Pictures/caption-${Date.now()}.jpg`;
    const local = path.join(world.dir, "caption.jpg");
    // ANDROID_PHOTO: a camera-sized picture of your own instead.
    if (process.env.ANDROID_PHOTO) fs.copyFileSync(process.env.ANDROID_PHOTO, local);
    else fs.writeFileSync(local, JPEG);
    adb("push", local, pic);
    adb("shell", "am", "broadcast", "-a", "android.intent.action.MEDIA_SCANNER_SCAN_FILE", "-d", `file://${pic}`);

    const [bashir] = await world.peers(1, { names: ["Bashir"] });
    await bashir.stop();
    const port = await freePort();
    fs.writeFileSync(path.join(bashir.home, "netconfig.json"), JSON.stringify({ bootstrap: world.bootstrap.split(","), publicDHT: false, listenPort: port }), { mode: 0o600 });
    await bashir.start();
    await bashir.unlock();
    const g = await bashir.rpc("CreateGuild", "Captions");
    const code = await bashir.rpc("InviteCode", g.id);

    step("the emulator reaches Bashir and the rendezvous on the host's loopback");
    const ports = new Set([port]);
    for (const a of world.bootstrap.split(",")) {
      const m = /\/tcp\/(\d+)/.exec(a);
      if (m) ports.add(Number(m[1]));
    }
    for (const p of ports) adb("reverse", `tcp:${p}`, `tcp:${p}`);

    adb("install", "-r", apk);
    adb("shell", "pm", "clear", PKG);
    adb("shell", "am", "start", "-W", "-n", `${PKG}/.MainActivity`);
    const [dev] = (await pw._android.devices()).filter((d) => d.serial() === serial);
    let page;
    await waitFor(
      async () => {
        page = await (await dev.webView({ pkg: PKG }, { timeout: 5000 })).page();
        return !!page;
      },
      { timeout: 60000, message: "Concord's WebView" },
    );
    const shot = async (name) => out && (await dev.screenshot({ path: path.join(out, `android-caption-${entry}-${name}.png`) }));

    try {
      step("a new account on the phone");
      await page.getByRole("textbox", { name: "Your name" }).fill("Emu", { timeout: 60000 });
      await page.locator('input[aria-label="Choose a passphrase"]').fill("emu-pass-caption-1");
      await page.locator('input[aria-label="Confirm passphrase"]').fill("emu-pass-caption-1");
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

      step("the phone joins Bashir's guild with the invite code");
      await page.getByRole("button", { name: "Create or join a guild" }).first().click({ timeout: 60000 });
      const box = page.locator('textarea[placeholder="Paste invite code here…"]');
      if (!(await box.isVisible().catch(() => false))) await page.getByText(/Join with an invite|Join a guild|invite code/i).first().click();
      await box.fill(code);
      await page.getByRole("button", { name: "Join", exact: true }).click();
      let emuFp = "";
      await waitFor(
        async () => {
          const mem = (await bashir.rpc("Members", g.id)) || [];
          emuFp = mem.find((m) => m.fingerprint !== bashir.fingerprint)?.fingerprint || "";
          return !!emuFp;
        },
        { timeout: 120000, interval: 1000, message: "Bashir to see the phone join" },
      );

      step("Bashir opens a DM with the phone");
      const dm = await bashir.rpc("StartDM", emuFp);
      const dmChannel = dm.channels[0].id;
      await bashir.sendRaw(dmChannel, "Bashir says hi");
      await page.keyboard.press("Escape").catch(() => {});
      // The DM has reached the phone when its Messages tab counts it unread;
      // opening the tab before then lands in Notes. Said again every 20 s in
      // case the first one went out before the two had met.
      let said = Date.now();
      await waitFor(
        async () => {
          if (Date.now() - said > 20000) {
            await bashir.sendRaw(dmChannel, "Bashir says hi");
            said = Date.now();
          }
          return page.evaluate(() => [...document.querySelectorAll("button")].some((x) => /^Messages · \d+ unread/.test(x.getAttribute("aria-label") || "")));
        },
        { timeout: 180000, interval: 1000, message: "the DM to reach the phone" },
      );
      // From the guild's channel: back to its channel list, where the
      // bottom bar has the Messages tab.
      await waitFor(
        async () => {
          const hit = await page.evaluate(() => {
            const b = [...document.querySelectorAll("button")].find((x) => {
              const r = x.getBoundingClientRect();
              return /^Messages/.test(x.getAttribute("aria-label") || "") && r.width > 0 && r.x >= 0;
            });
            b?.click();
            return !!b;
          });
          if (hit) return true;
          const backBtn = page.getByRole("button", { name: /^Back to/ }).locator("visible=true");
          if (await backBtn.count()) await backBtn.first().click();
          return false;
        },
        { timeout: 30000, interval: 700, message: "the Messages tab" },
      );
      await waitFor(
        () =>
          page.evaluate(() => {
            const row = [...document.querySelectorAll("button, a, [role=button], [role=link], [role=option]")].find((x) => {
              const r = x.getBoundingClientRect();
              return /Bashir/.test(x.innerText || x.getAttribute("aria-label") || "") && r.width > 0 && r.x >= 0 && r.y > 0;
            });
            row?.click();
            return !!row;
          }),
        { timeout: 90000, interval: 1000, message: "Bashir's DM in the list" },
      );
      await page.getByText("Bashir says hi").first().waitFor({ timeout: 60000 });
      step(`the phone picks the picture through the ${entry === "photos" ? "system photo picker" : "panel's photo picker"}`);
      const plus = page.getByRole("button", { name: "Add photos and more" });
      await plus.click();
      if (entry === "photos") {
        const b = page.getByRole("button", { name: /^Photos( and videos)?$/ }).locator("visible=true");
        await b.first().waitFor({ timeout: 15000 });
        await b.first().click();
        await waitFor(async () => tapNode("content-desc", /^Photo taken/), { timeout: 30000, interval: 1000, message: "the picture in the photo picker" });
        await waitFor(async () => tapNode("text", /^(Add|Done)/), { timeout: 10000, interval: 700, message: "the picker's Add" }).catch(() => {});
      } else {
        // The picker is the system's, drawn over the panel's slot, and shows
        // nothing to uiautomator: its first tile (the newest photo, the one
        // pushed above) is tapped where the slot puts it.
        const slot = page.getByTestId("picker-slot").first();
        await slot.waitFor({ timeout: 30000 });
        await new Promise((r) => setTimeout(r, 4000));
        await shot("panel");
        const at = await slot.evaluate((el) => {
          const r = el.getBoundingClientRect();
          const d = window.devicePixelRatio;
          return { x: Math.round((r.left + r.width / 6) * d), y: Math.round((r.top + r.width / 6 + 12) * d) };
        });
        adb("shell", "input", "tap", String(at.x), String(at.y));
      }
      await waitFor(async () => (await page.locator(".chip-wrap").count()) > 0, { timeout: 60000, interval: 500, message: "the picture's chip" });
      await shot("chip");

      step("a caption typed on the phone after the picture, then Send");
      const caption = "caption typed after the picture";
      // Touched where a finger would touch it, so Android's keyboard comes up
      // and the words go through it.
      const tapEl = async (loc) => {
        const at = await loc.evaluate((el) => {
          const r = el.getBoundingClientRect();
          const d = window.devicePixelRatio;
          return { x: Math.round((r.left + r.width / 2) * d), y: Math.round((r.top + r.height / 2) * d) };
        });
        adb("shell", "input", "tap", String(at.x), String(at.y));
      };
      const composer = page.locator("textarea").last();
      await tapEl(composer);
      await new Promise((r) => setTimeout(r, 1500));
      if (entry === "picker" || process.env.ANDROID_COMPOSE) {
        // As a keyboard leaves it under a thumb: the words before the last
        // committed, and the last still being composed (underlined) when Send
        // is pressed.
        const cdp = await page.context().newCDPSession(page);
        const words = caption.split(" ");
        const last = words.pop();
        await cdp.send("Input.insertText", { text: `${words.join(" ")} ` });
        await cdp.send("Input.imeSetComposition", { text: last, selectionStart: last.length, selectionEnd: last.length });
      } else adb("shell", "input", "text", caption.replace(/ /g, "%s"));
      await waitFor(async () => (await composer.inputValue()).includes("picture"), { timeout: 15000, message: "the caption in the box" });
      await shot("typed");
      await tapEl(page.getByRole("button", { name: "Send" }));

      const sent = await bashir.waitForMessage(dmChannel, (m) => /concord:\/\/(attach|file)\//.test(m.content) || m.content.includes(caption), { timeout: 120000 });
      // Whatever came first, give the rest a moment to arrive.
      await new Promise((r) => setTimeout(r, 3000));
      const all = await bashir.messages(dmChannel);
      const mine = all.filter((m) => m.sender !== bashir.fingerprint && m.content !== "Bashir says hi");
      log(`the phone sent ${mine.length} message(s): ${mine.map((m) => JSON.stringify(m.content.slice(-80))).join(", ")}`);
      void sent;
      await shot("sent");
      const pictured = mine.find((m) => /concord:\/\/(attach|file)\//.test(m.content));
      assert.ok(pictured, "the picture did not arrive");
      assert.ok(pictured.content.includes(caption), "the caption did not arrive with the picture");
      assert.equal(mine.length, 1, "the picture and its caption arrived as more than one message");
    } finally {
      await dev.close().catch(() => {});
      for (const p of ports) {
        try {
          adb("reverse", "--remove", `tcp:${p}`);
        } catch {
          /* already gone */
        }
      }
      try {
        if (!process.env.ANDROID_KEEP) adb("shell", "rm", "-f", pic);
      } catch {
        /* already gone */
      }
    }
  },
  { timeout: 1800000 },
);
