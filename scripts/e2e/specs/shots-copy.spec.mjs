// Before/after shots of the long-copy sweep (review section 27): Appearance's
// pack note and the Backup page's intro, now one line each with the rest
// behind an (i). Pixel-width phone and 1440 desktop, light and dark, plus a
// phone RTL frame. SHOTS_OUT copies them out.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: long copy, cut", async ({ world, shot }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const out = process.env.SHOTS_OUT || "";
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
      await a.openSettings("Appearance");
      await sleep(600);
      await save(a, `appearance-${vp}-${theme}`);
      await a.reload();
      const acc = await a.openSettings("Account");
      await acc.getByRole("button", { name: /Back ?up/i }).first().click();
      await a.dialog().getByText("Make a backup").first().waitFor();
      await sleep(600);
      await save(a, `backup-${vp}-${theme}`);
      if (vp === "phone" && theme === "light") {
        await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
        await sleep(300);
        await save(a, "backup-phone-rtl");
        await a.page.evaluate(() => (document.documentElement.dir = ""));
      }
      await a.close();
    }
}, { timeout: 15 * 60 * 1000 });
