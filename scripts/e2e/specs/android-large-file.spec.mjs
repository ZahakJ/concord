// A video well over the one-piece limit goes from the Android app to a
// desktop peer in a DM, and from that peer back to the phone. Each entry the
// phone has for picking a file is driven as a person would use it: the system
// Files picker behind the composer's File button (ANDROID_ENTRY=file, the
// default), or the "+" panel's Photos and videos button, which opens the
// system photo picker (ANDROID_ENTRY=photos). The receiver pulls the file
// through the card and the bytes are checked against the sender's on both
// sides; the phone then saves what it received through the card's Save.
//
// Needs an emulator and a debug APK of this tree: it runs only when
// ANDROID_SERIAL and ANDROID_APK are set, and does nothing otherwise. The
// video must already be on the emulator's shared storage (ANDROID_VIDEO, a
// path under /sdcard, scanned into the media store), with its SHA-256 in
// ANDROID_VIDEO_SHA256. The emulator reaches the desktop peer and the
// rendezvous through `adb reverse`. One emulator at a time, never a phone.
import { execFileSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import { test } from "../harness.mjs";

const serial = process.env.ANDROID_SERIAL || "";
const apk = process.env.ANDROID_APK || "";
const video = process.env.ANDROID_VIDEO || "";
const videoSum = process.env.ANDROID_VIDEO_SHA256 || "";
const entry = process.env.ANDROID_ENTRY || "file";
const back = Number(process.env.ANDROID_BACK_MIB) || 64;
// ANDROID_AWAY=lock turns the screen off, =home sends the app to the
// background, two seconds into the receiver's download, and comes back after.
const away = process.env.ANDROID_AWAY || "";
const PKG = "app.concord.mobile";
const MIB = 1024 * 1024;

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

async function sha256OfRead(peer, channelId, token) {
  const ticket = await peer.rpc("FileReadTicket", channelId, token);
  const res = await fetch(`http://127.0.0.1:${peer.port}/files/read?t=${ticket}`);
  if (res.status !== 200) throw new Error(`read ${res.status}`);
  const h = crypto.createHash("sha256");
  let n = 0;
  for await (const piece of res.body) {
    h.update(piece);
    n += piece.length;
  }
  return { sum: h.digest("hex"), n };
}

test(
  "a large video goes from the Android app to a desktop peer and back",
  async ({ world, assert, step, waitFor, log }) => {
    if (!serial || !apk || !video || !videoSum) {
      step("no emulator (ANDROID_SERIAL, ANDROID_APK, ANDROID_VIDEO, ANDROID_VIDEO_SHA256 unset): nothing to do");
      return;
    }
    const out = process.env.SHOTS_OUT || "";
    const pw = await import(path.join(process.env.PLAYWRIGHT_CORE, "index.mjs"));
    const videoName = path.basename(video);

    const [bashir] = await world.peers(1, { names: ["Bashir"] });
    await bashir.stop();
    const port = await freePort();
    fs.writeFileSync(path.join(bashir.home, "netconfig.json"), JSON.stringify({ bootstrap: world.bootstrap.split(","), publicDHT: false, listenPort: port }), { mode: 0o600 });
    await bashir.start();
    await bashir.unlock();
    const g = await bashir.rpc("CreateGuild", "Big files");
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
    const shot = async (name) => out && (await dev.screenshot({ path: path.join(out, `android-large-${entry}-${name}.png`) }));

    try {
      step("a new account on the phone");
      await page.getByRole("textbox", { name: "Your name" }).fill("Emu", { timeout: 60000 });
      await page.locator('input[aria-label="Choose a passphrase"]').fill("emu-pass-large-1");
      await page.locator('input[aria-label="Confirm passphrase"]').fill("emu-pass-large-1");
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

      // A file the card saved, found where saveStream puts it (a Concord
      // folder under Movies, Pictures or Download, by type), whole, hashed on
      // the phone, then deleted.
      const savedOnPhone = async (stem, size) => {
        let at = "";
        await waitFor(
          async () => {
            for (const dir of ["/sdcard/Download/Concord", "/sdcard/Movies/Concord", "/sdcard/Pictures/Concord", "/sdcard/Download"]) {
              let names = [];
              try {
                names = adb("shell", "ls", dir).split(/\s+/);
              } catch {
                continue;
              }
              const f = names.find((x) => x.startsWith(stem));
              if (f && Number(adb("shell", "stat", "-c", "%s", `${dir}/${f}`).trim()) === size) at = `${dir}/${f}`;
            }
            return !!at;
          },
          { timeout: 300000, interval: 1000, message: `${stem} saved whole on the phone` },
        );
        const sum = adb("shell", "sha256sum", at).split(/\s+/)[0];
        adb("shell", "rm", "-f", at);
        return sum;
      };
      // The "+" panel's row; the panel may already be open.
      const rowButton = async (name) => {
        const b = page.getByRole("button", { name }).locator("visible=true");
        if (!(await b.count())) await page.getByRole("button", { name: "Add photos and more" }).click();
        await b.first().waitFor({ timeout: 15000 });
        return b.first();
      };
      step(`the phone attaches ${videoName} through the ${entry === "photos" ? "photo picker" : "Files picker"}`);
      const t0 = Date.now();
      if (entry === "photos") {
        await rowButton(/^Photos( and videos)?$/).then((b) => b.click());
        // The photo picker labels a tile by its kind and date, not its name:
        // the newest video is the one this run pushed.
        await waitFor(async () => tapNode("content-desc", /^Video taken/), { timeout: 30000, interval: 1000, message: "the video in the photo picker" });
        await waitFor(async () => tapNode("text", /^(Add|Done)/), { timeout: 10000, interval: 700, message: "the picker's Add" }).catch(() => {});
      } else {
        await rowButton(/^Files?$/).then((b) => b.click());
        const esc = videoName.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
        // The picker opens where it was last (Downloads, after a save): its
        // drawer's Videos root finds the file from anywhere. Once only.
        let nav = false;
        const toVideos = () => {
          if (!tapNode("content-desc", /^Show roots$/)) return false;
          nav = true;
          execFileSync("sleep", ["1"]);
          return tapNode("text", /^Videos$/) && false;
        };
        const folder = new RegExp(`^${path.basename(path.dirname(video))}$`);
        await waitFor(async () => tapNode("text", new RegExp(`^${esc}$`)) || (nav ? tapNode("text", folder) && false : toVideos()), {
          timeout: 30000,
          interval: 1500,
          message: `${videoName} in the Files picker`,
        });
      }
      // The phone's tray (ChipStrip): a large file's ring fills while the
      // core prepares it and turns to a tick when it is ready.
      const prep = page.locator(".chip-wrap .prep");
      await waitFor(
        async () => {
          const refused = page.getByText(/^Not attached:/);
          if (await refused.count()) await shot("refused");
          if (await refused.count()) throw new Error(`the phone refused the video: "${await refused.first().innerText()}"`);
          return (await prep.count()) > 0;
        },
        { timeout: 120000, interval: 500, message: "the video's chip", fatal: (e) => /refused/.test(String(e?.message)) },
      );
      await waitFor(async () => (await page.locator(".chip-wrap .prep.ready").count()) > 0, { timeout: 600000, interval: 500, message: "the video to be prepared" });
      const prepared = Date.now() - t0;
      await shot("ready");
      await page.getByRole("button", { name: "Send" }).click();
      const sent = await bashir.waitForMessage(dmChannel, (m) => m.content.includes("concord://file/v2/"), { timeout: 120000 });
      const token = sent.content.match(/\[file\]\(concord:\/\/file\/v2\/[^)\s]+\)/)[0];

      step("Bashir pulls it through the card");
      const b = await bashir.open();
      await b.openDM("Emu");
      // The photo picker hands over the media store's name for it
      // ("1000000030.mp4"), the Files picker the file's own.
      const card = b.page.locator(".lf").first();
      await card.waitFor({ timeout: 60000 });
      const sentName = await card.getAttribute("title");
      const t1 = Date.now();
      await card.getByRole("button", { name: "Download" }).click();
      if (away) {
        await new Promise((r) => setTimeout(r, 2000));
        adb("shell", "input", "keyevent", away === "lock" ? "KEYCODE_SLEEP" : "KEYCODE_HOME");
        log(`the phone ${away === "lock" ? "locked its screen" : "went to the home screen"} mid-transfer`);
      }
      await waitFor(async () => (await card.getAttribute("data-phase")) === "ready", { timeout: 900000, interval: 250, message: "Bashir's download to finish" });
      const pulled = Date.now() - t1;
      if (away) {
        // Still away when the download finished: it did not wait for the app.
        const wake = /mWakefulness=(\w+)/.exec(adb("shell", "dumpsys", "power"))?.[1];
        const top = /topResumedActivity=.*? (\S+)\//.exec(adb("shell", "dumpsys", "activity", "activities"))?.[1];
        log(`download finished while away: screen ${wake}, top app ${top}`);
        adb("shell", "input", "keyevent", "KEYCODE_WAKEUP");
        adb("shell", "wm", "dismiss-keyguard");
        adb("shell", "am", "start", "-n", "app.concord.mobile/.MainActivity");
        await new Promise((r) => setTimeout(r, 3000));
      }
      const got = await sha256OfRead(bashir, dmChannel, token);
      log(`phone→desktop ${sentName}: ${got.n} bytes; prepare ${prepared} ms; download ${pulled} ms (${(got.n / MIB / (pulled / 1000)).toFixed(1)} MiB/s)`);
      await shot("sent");
      // A video goes cleaned: the core removes the location and device
      // details its index stores (internal/bmffmeta), so the bytes that
      // travel are the phone's sealed copy, not the file on its storage.
      // That copy, saved back out of the phone's own card, is the sender's
      // end of the comparison.
      const own = page.locator(".lf").filter({ hasText: sentName });
      await own.getByRole("button", { name: "Save" }).click();
      const mine = await savedOnPhone(sentName.replace(/\.[^.]+$/, ""), got.n);
      log(`sha256 original on the phone ${videoSum}`);
      log(`sha256 phone's sent copy ${mine}  Bashir's received copy ${got.sum}`);
      assert.equal(got.sum, mine, "Bashir's copy differs from the phone's sent copy");

      step(`Bashir sends ${back} MiB back; the phone downloads and saves it`);
      const file = path.join(world.dir, "back.bin");
      const h = crypto.createHash("sha256");
      const fd = fs.openSync(file, "w");
      const piece = Buffer.alloc(4 * MIB);
      for (let done = 0; done < back * MIB; done += piece.length) {
        crypto.randomFillSync(piece);
        fs.writeSync(fd, piece);
        h.update(piece);
      }
      fs.closeSync(fd);
      const backSum = h.digest("hex");
      await b.attach(file);
      const bchip = b.page.locator(".att-large");
      await waitFor(async () => /Ready to send/.test(await bchip.innerText()), { timeout: 300000, message: "Bashir's file to be prepared" });
      await b.composer().press("Enter");
      const bsent = await bashir.waitForMessage(dmChannel, (m) => m.content.includes("concord://file/v2/") && !m.content.includes(token), { timeout: 60000 });
      const btoken = bsent.content.match(/\[file\]\(concord:\/\/file\/v2\/[^)\s]+\)/)[0];
      const pcard = page.locator(".lf").filter({ hasText: "back.bin" });
      await pcard.waitFor({ timeout: 120000 });
      const t2 = Date.now();
      await pcard.getByRole("button", { name: "Download" }).click();
      await waitFor(async () => (await pcard.getAttribute("data-phase")) === "ready", { timeout: 900000, interval: 250, message: "the phone's download to finish" });
      const pulled2 = Date.now() - t2;
      void btoken;
      log(`desktop→phone back.bin: ${back * MIB} bytes in ${pulled2} ms (${(back / (pulled2 / 1000)).toFixed(1)} MiB/s)`);
      await shot("received");
      await pcard.getByRole("button", { name: "Save" }).click();
      // Not a picture or video: Android's own "save as" sheet asks where.
      await waitFor(async () => tapNode("text", /^SAVE$/i), { timeout: 20000, interval: 1000, message: "the system Save sheet" });
      const phoneSum = await savedOnPhone("back", back * MIB);
      log(`sha256 sent ${backSum}  saved on phone ${phoneSum}`);
      assert.equal(phoneSum, backSum, "the phone's saved copy differs from Bashir's file");
      fs.rmSync(file, { force: true });
      await shot("saved");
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
  },
  { timeout: 3600000 },
);
