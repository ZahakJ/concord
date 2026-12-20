// The phone's line for a call another device of the account is in ("Switch
// here"), Before | After, plus frames of the handoff. SHOTS_OUT=<dir>,
// SHOTS_TAG=before on a build without OwnDeviceLine (E2E_BIN), then after.
// Synthetic names only; checks nothing (voice-own-devices covers behaviour).
import fs from "node:fs";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

const LONG_DEVICE = "Alice's workstation in the upstairs studio";
const ROOM = "Late-night design review";

async function longDeviceNames(page) {
  await page.route("**/rpc", async (route) => {
    let body = {};
    try {
      body = JSON.parse(route.request().postData() || "{}");
    } catch {}
    if (body.method !== "LinkedDevices") return route.continue();
    const res = await route.fetch();
    const json = await res.json().catch(() => null);
    const patch = (v) => (Array.isArray(v) ? v.map((d) => (d?.peerId ? { ...d, name: d.name?.includes("Phone") ? d.name : LONG_DEVICE } : d)) : v);
    if (json && Array.isArray(json.result)) json.result = patch(json.result);
    else if (Array.isArray(json)) return route.fulfill({ response: res, json: patch(json) });
    return route.fulfill({ response: res, json });
  });
}

test("switch line: shots", async ({ world, step, waitFor, sleep }) => {
  const dir = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  if (!dir) return;
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Calls", members: [alice, bashir], channels: [{ name: ROOM, type: "voice" }] });
  const phone = await world.linkDevice(alice, { name: "AlicePhone" });
  await world.settleGuild({ id: g.id, name: g.name }, [alice, phone]);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  for (const app of [b, a]) {
    await app.openGuild("Calls");
    await app.page.locator(".channel", { hasText: ROOM }).first().click();
    await app.page.locator(".voice-bar:visible, .voice-line:visible").first().waitFor({ timeout: 45000 });
  }

  const card = (p) => p.page.locator(".ring-card.own-device-call, .odl").first();
  const variants = [
    // Prefs are the home's, so each case says all of its own.
    ["dark", { theme: "dark", uiScale: 1 }],
    ["light", { theme: "light", uiScale: 1 }],
    ["large-text", { theme: "dark", uiScale: 1.3 }],
    ["home", { theme: "light", uiScale: 1 }],
  ];
  {
    for (const [name, prefs] of variants) {
      step(`${tag} ${name}`);
      const p = await phone.open({ viewport: "phone", watchMedia: true, scale: 2, prefs });
      await longDeviceNames(p.page);
      await p.page.reload();
      // The old card sits over the guild strip (the complaint): set it aside
      // while getting to the page, then show it again for the shot.
      const aside = await p.page.addStyleTag({ content: ".own-device-call { visibility: hidden !important; }" });
      if (name === "home") await p.openGuild("Calls");
      else await p.openChannel("general", "Calls");
      await aside.evaluate((n) => n.remove());
      await p.page.addStyleTag({ content: ".toasts { display: none !important; }" });
      await card(p).waitFor({ timeout: 30000 });
      await sleep(1200);
      const vp = p.page.viewportSize();
      const box = await card(p).boundingBox();
      // From the top of the screen down past the line (or, on Home, the
      // bottom half), so where it sits shows along with how it looks.
      const y0 = name === "home" ? Math.max(0, box.y - 260) : 0;
      const region = { boundingBox: async () => ({ x: 0, y: y0, width: vp.width, height: Math.min(vp.height, name === "home" ? vp.height : box.y + box.height + 60) - y0 }), count: async () => 1, nth: () => region };
      const sideTag = tag === "before" ? "before" : "after";
      const nm = `switch-line-${name}`;
      await pairClip(p.page, {
        dir, name: nm, tag: sideTag, region, mark: card(p),
        caption:
          name === "home"
            ? `Phone, Home: the line sits above the tab bar, clear of the guild strip the old card covered.`
            : `Phone, ${name}: "In call on <device>" is one line under the top bar with Switch and ×, not a ring card over it (long device and room names).`,
      });
      await p.ctx.close();
    }
  }

  if (tag === "after") {
    step("the handoff, frame by frame");
    const p = await phone.open({ viewport: "phone", watchMedia: true, scale: 2, prefs: { theme: "dark", uiScale: 1 } });
    await p.openChannel("general", "Calls");
    await p.page.addStyleTag({ content: ".toasts { display: none !important; }" });
    await card(p).waitFor({ timeout: 30000 });
    await sleep(1200);
    const frames = path.join(dir, "raw", "handoff");
    fs.mkdirSync(frames, { recursive: true });
    let n = 0;
    const clip = { x: 0, y: 0, width: p.page.viewportSize().width, height: 200 };
    const grab = async () => p.page.screenshot({ path: path.join(frames, `f${String(n++).padStart(3, "0")}.png`), clip });
    for (let i = 0; i < 8; i++) await grab();
    await p.page.locator(".odl").getByRole("button", { name: "Switch here" }).click();
    const t0 = Date.now();
    while (Date.now() - t0 < 6000) await grab();
    await stitchPairs(dir, { page: p.page });
    try {
      execFileSync("ffmpeg", ["-y", "-loglevel", "error", "-framerate", "12", "-i", path.join(frames, "f%03d.png"), "-vf", "scale=720:-2", "-pix_fmt", "yuv420p", path.join(dir, "switch-handoff.mp4")]);
      fs.appendFileSync(path.join(dir, "captions.txt"), "switch-handoff.mp4  Phone: tapping Switch; you stay in the chat you were reading, the line leaves, and the call's own pill drops into its place as this phone takes the call.\n");
    } catch (err) {
      console.log(`no clip: ${err.message}`);
    }
  }
}, { timeout: 600000 });
