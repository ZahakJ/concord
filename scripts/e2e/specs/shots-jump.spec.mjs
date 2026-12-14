// Before/after shots of Jump to (slice 5): empty with its scopes, and with
// results, on a Pixel-width phone and a 1440 desktop, light and dark, plus a
// phone RTL frame. On a phone it is a full-screen page with Back. SHOTS_OUT
// copies the shots out. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: jump to", async ({ world, shot, assert }) => {
  const peers = await world.peers(3, { names: ["Alice", "Bashir", "Cora"] });
  const [alice] = peers;
  await world.guild({ name: "Pottery", members: peers, channels: ["kiln", "glaze", "general-chat"] });
  const out = process.env.SHOTS_OUT || "";
  const before = !!process.env.SHOTS_BEFORE; // the old build: shots only
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  for (const theme of ["light", "dark"])
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      await a.phoneHome();
      await a.page.getByRole("button", { name: /^Jump to/ }).first().click();
      const box = a.page.getByRole("combobox", { name: /Jump to/ });
      await box.waitFor();
      await sleep(500);
      await save(a, `jump-${vp}-${theme}`);
      if (vp === "phone" && theme === "light") {
        const r = before ? null : await a.page.locator(".switcher").boundingBox();
        const vpH = a.page.viewportSize().height;
        if (!before) assert.ok(r && r.height >= vpH - 2, `Jump to fills the phone screen (${r?.height} of ${vpH})`);
        await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
        await sleep(300);
        await save(a, "jump-phone-rtl");
        await a.page.evaluate(() => (document.documentElement.dir = ""));
      }
      await box.fill("gen");
      await sleep(500);
      await save(a, `jump-${vp}-${theme}-results`);
      if (vp === "phone" && !before) {
        await a.page.locator(".switcher").getByRole("button", { name: "Back" }).click();
        await a.page.locator(".switcher").waitFor({ state: "detached" });
      }
      // Settings search: the overview's field, a match, and nothing found.
      await a.page.keyboard.press("Escape").catch(() => {});
      await a.reload();
      await a.openSettings();
      const ss = a.dialog().getByRole("combobox", { name: "Search settings" });
      await ss.waitFor();
      await sleep(400);
      await save(a, `setsearch-${vp}-${theme}`);
      await ss.fill("dark");
      await sleep(400);
      await save(a, `setsearch-${vp}-${theme}-results`);
      await ss.fill("zzqqxx");
      await sleep(400);
      await save(a, `setsearch-${vp}-${theme}-none`);
      if (vp === "phone" && theme === "light") {
        await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
        await ss.fill("dark");
        await sleep(300);
        await save(a, "setsearch-phone-rtl");
        await a.page.evaluate(() => (document.documentElement.dir = ""));
      }
      await a.close();
    }
}, { timeout: 15 * 60 * 1000 });
