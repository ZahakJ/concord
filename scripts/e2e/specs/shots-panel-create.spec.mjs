// "New panel" before/after shots: the composer's add menu and the channel
// menu, the title prompt, and the panel it makes with the first item's form
// open, on a 1440 desktop and a phone, light and dark. SHOTS_OUT copies them
// out; SHOTS_TAG (default "after") prefixes the names, so the same spec run
// on a build without the entry gives the "before" set. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("panels: New panel shots", async ({ world, shot }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const views = [];
  for (const theme of ["light", "dark"]) for (const vp of ["desktop", "phone"]) views.push({ theme, vp, chan: `tracker-${vp}-${theme}` });
  const g = await world.guild({ name: "Workshop", members: [maya, brook], channels: views.map((v) => v.chan) });
  for (const v of views) {
    await brook.send(g.channels[v.chan], "What is left before 0.70?");
    await maya.send(g.channels[v.chan], "Let me put it somewhere we can all see.");
  }

  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const save = async (a, name) => {
    await sleep(350);
    await shot(a, `${tag}-${name}`);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, `${tag}-${name}.png`) });
    }
  };

  for (const v of views) {
    const id = `${v.vp}-${v.theme}`;
    const a = await maya.open({ viewport: v.vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: v.theme });
    await a.prefs({ theme: v.theme });
    await a.reload();
    await a.phoneHome();
    await a.openChannel(v.chan, "Workshop");
    await a.settled();
    const { page } = a;
    let has;
    if (v.vp === "phone") {
      await page.getByRole("button", { name: "Add photos and more" }).tap();
      await page.getByRole("button", { name: "More to add" }).tap();
      await page.getByRole("group", { name: "More to add" }).waitFor();
      await save(a, `add-menu-${id}`);
      await page.getByRole("button", { name: "Add photos and more" }).tap();
      await sleep(300);
      await page.getByRole("button", { name: "More options" }).tap();
      await page.getByRole("menuitem", { name: "Mark as read" }).waitFor();
      has = (await page.getByRole("menuitem", { name: "New panel" }).count()) > 0;
      // The sheet's lower half, where the entry is (or would be).
      await page.getByRole("menuitem", { name: has ? "New panel" : "Mark as read" }).scrollIntoViewIfNeeded();
      await page.locator(".as-list").evaluate((el) => (el.scrollTop = el.scrollHeight));
      await save(a, `channel-menu-${id}`);
    } else {
      await page.getByRole("button", { name: "Add to your message" }).click();
      await page.getByRole("menuitem", { name: "Doodle" }).waitFor();
      await save(a, `add-menu-${id}`);
      await page.keyboard.press("Escape");
      await sleep(200);
      await page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
      await page.getByRole("menuitem", { name: "Mark as read" }).waitFor();
      await save(a, `channel-menu-${id}`);
      has = (await page.getByRole("menuitem", { name: "New panel" }).count()) > 0;
    }
    if (has) {
      await page.getByRole("menuitem", { name: "New panel" }).click();
      const dlg = page.getByRole("dialog", { name: "New panel" });
      await dlg.waitFor();
      await dlg.getByPlaceholder("Projects").fill("Release 0.70");
      await save(a, `prompt-${id}`);
      await dlg.getByRole("button", { name: "Create panel" }).click();
      await dlg.waitFor({ state: "detached" });
      await page.getByPlaceholder("What is being built").waitFor();
      await save(a, `created-${id}`);
      await page.keyboard.type("Channel panels from the app");
      await page.keyboard.press("Enter");
      await page.getByRole("button", { name: "Channel panels from the app" }).first().waitFor();
      await save(a, `first-item-${id}`);
    } else {
      await a.closeModals();
    }
    await a.close();
  }
}, { timeout: 15 * 60 * 1000 });
