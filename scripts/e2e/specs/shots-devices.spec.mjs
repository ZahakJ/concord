// Before/after shots for slice 6: Your devices (the list, then the linking
// level with its code) and Join a guild, on a Pixel-width phone and a 1440
// desktop, light and dark, plus phone RTL frames. SHOTS_OUT copies them out;
// SHOTS_BEFORE marks a run on the old build (shots only). Synthetic names.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: devices and join", async ({ world, shot, assert }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  await world.guild({ name: "Pottery", members: [alice] });
  await world.linkDevice(alice, { name: "AlicePhone" });
  const out = process.env.SHOTS_OUT || "";
  const before = !!process.env.SHOTS_BEFORE;
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  const rtl = async (a, name) => {
    await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
    await sleep(300);
    await save(a, name);
    await a.page.evaluate(() => (document.documentElement.dir = ""));
  };
  for (const theme of ["light", "dark"])
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      const dlg = await a.openSettings("Your devices");
      await dlg.getByText("Linux desktop").first().waitFor();
      await sleep(500);
      await save(a, `devices-${vp}-${theme}`);
      if (vp === "phone" && theme === "light") await rtl(a, "devices-phone-rtl");
      if (!before) {
        assert.equal(await dlg.getByRole("button", { name: "Copy code instead" }).count(), 0, "no code before Link a new device");
        await dlg.getByRole("button", { name: /^Link a new device/ }).click();
      }
      await dlg.getByRole("button", { name: "Copy code instead" }).waitFor();
      await sleep(500);
      await save(a, `devlink-${vp}-${theme}`);
      if (!before) {
        await a.page.keyboard.press("Escape");
        await dlg.getByText("Linux desktop").first().waitFor();
        assert.equal(await dlg.getByRole("button", { name: "Copy code instead" }).count(), 0, "Escape left the linking level");
      }
      await a.reload();
      await a.phoneHome();
      await a.switcherAction("Join with an invite code");
      await a.dialog().waitFor();
      await sleep(500);
      await save(a, `join-${vp}-${theme}`);
      if (vp === "phone" && theme === "light") await rtl(a, "join-phone-rtl");
      await a.close();
    }
}, { timeout: 15 * 60 * 1000 });
