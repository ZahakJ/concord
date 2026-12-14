// Before/after shots of Banned members (with bans in it) and the channel
// member panel, on a Pixel-width phone and a 1440 desktop, light and dark,
// plus an RTL frame. SHOTS_OUT copies them out. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: banned members and the channel member panel", async ({ world, shot, waitFor }) => {
  const names = ["Alice", "Bashir", "Cora", "Dalia", "Emre"];
  const peers = await world.peers(5, { names });
  const [alice] = peers;
  const g = await world.guild({ name: "Pottery", members: peers });
  const crew = await alice.rpc("UpsertRole", g.id, "", "Kiln crew", "#e0803a", 0, 1);
  await alice.rpc("AssignRole", g.id, peers[1].fingerprint, crew, true);
  await alice.rpc("BanMember", g.id, peers[3].fingerprint, "Spam in #general, three times");
  await alice.rpc("BanMember", g.id, peers[4].fingerprint, "");
  await waitFor(async () => (await alice.rpc("Bans", g.id)).length === 2, { message: "the bans did not land" });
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
      await a.phoneHome();
      if (vp === "phone") await a.openGuild("Pottery");
      else await a.openChannel("general", "Pottery");
      await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
      await a.dialog().getByRole("button", { name: /^Banned members/ }).first().click();
      await a.dialog().getByText("Spam in #general", { exact: false }).first().waitFor();
      await sleep(600);
      await save(a, `bans-${vp}-${theme}`);
      if (vp === "phone" && theme === "light") {
        await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
        await sleep(300);
        await save(a, "bans-phone-rtl");
        await a.page.evaluate(() => (document.documentElement.dir = ""));
      }
      await a.closeModals().catch(() => {});
      await a.openChannel("general", "Pottery");
      if (vp === "phone") await a.page.getByRole("button", { name: "Members", exact: true }).click();
      else if (!(await a.page.locator('aside[aria-label="Inspector"]').count())) await a.page.getByRole("button", { name: "Members, pins and files" }).click();
      await a.page.getByRole("tab", { name: "Members" }).first().waitFor();
      await sleep(600);
      await save(a, `memberpanel-${vp}-${theme}`);
      await a.close();
    }
}, { timeout: 20 * 60 * 1000 });
