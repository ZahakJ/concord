// Before/after shots of two form sheets (review section 27, modals): Create a
// guild and Create a channel, on a Pixel-width phone and a 1440 desktop,
// light and dark, plus phone RTL frames. On a phone a sheet's Cancel is its
// ×, grip and the system back, so it draws one full-width action.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: form sheets", async ({ world, shot, assert }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  await world.guild({ name: "Pottery", members: [alice] });
  const out = process.env.SHOTS_OUT || "";
  const before = !!process.env.SHOTS_BEFORE;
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
      const sheets = {
        "create-guild": async () => {
          await a.phoneHome();
          await a.switcherAction("Create a guild");
        },
        "create-channel": async () => {
          await a.phoneHome();
          if (vp === "phone") await a.openGuild("Pottery");
          else await a.openChannel("general", "Pottery");
          await a.page.getByRole("button", { name: "Add channel or category" }).first().click();
          await a.page.getByRole("menuitem", { name: /New channel/ }).or(a.page.getByText("New channel", { exact: true })).first().click();
        },
      };
      for (const [name, open] of Object.entries(sheets)) {
        await open();
        await a.dialog().waitFor();
        await sleep(600);
        await save(a, `${name}-${vp}-${theme}`);
        if (!before && vp === "phone") {
          const cancel = a.dialog().getByRole("button", { name: "Cancel", exact: true });
          assert.ok(!(await cancel.isVisible().catch(() => false)), `${name}: no Cancel on a phone sheet`);
        }
        if (vp === "phone" && theme === "light") {
          await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
          await sleep(300);
          await save(a, `${name}-phone-rtl`);
          await a.page.evaluate(() => (document.documentElement.dir = ""));
        }
        await a.reload();
      }
      await a.close();
    }
}, { timeout: 15 * 60 * 1000 });
