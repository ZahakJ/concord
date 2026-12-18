// Dashboard channel shots (docs/CHANNEL-PANELS.md §12.3): a channel with three
// panels (Projects, Release 0.70, Incidents) drawn as the grid, the grid's
// empty state, the Layout setting and a phone row's sheet, on a 1440 desktop
// and a phone, light and dark. SHOTS_TAG=before runs the same set on a build
// without dashboards: the same panels in the timeline, the settings without
// a Layout. SHOTS_OUT copies them out. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const day = (offset) => (offset ? new Date(Date.now() + offset * 86400000).toISOString().slice(0, 10) : "");

const PANELS = {
  Projects: [
    ["Channel panels", "building", "0.70", 3],
    ["Dashboard channels", "building", "0.70", 2],
    ["Voice rejoin after sleep", "review", "0.70", -1],
    ["Game shelf on phones", "asked", "0.71", 12],
    ["Feeds for CI status", "asked", "", 0],
    ["Members panel search", "shipped", "0.69.6", -9],
  ],
  "Release 0.70": [
    ["Signed Android builds", "review", "0.70", 1],
    ["Release notes", "asked", "0.70", 4],
    ["Store screenshots", "asked", "0.70", 5],
    ["Call sounds, second pass", "shipped", "0.70", -3],
    ["Connect Discord wizard", "shipped", "0.70", -6],
  ],
  Incidents: [
    ["Voice drops after 40 min on a flaky link", "building", "", 1],
    ["Push late on a dozing phone", "review", "", 0],
    ["Mirror stalls on a large export", "shipped", "", -2],
  ],
};

test("dashboard: shots", async ({ world, shot, waitFor }) => {
  const tag = process.env.SHOTS_TAG || "after";
  const before = tag === "before";
  const out = process.env.SHOTS_OUT || "";
  const names = ["Maya", "Atlas", "Brook"];
  const peers = await world.peers(3, { names });
  const [maya, atlas, brook] = peers;
  const g = await world.guild({ name: "Workshop", members: peers, channels: ["status", "planning"] });
  const ch = g.channels.status;
  const empty = g.channels.planning;
  await brook.send(ch, "Where do we see what is left for 0.70?");
  await maya.send(ch, "Here. One panel per thing we track.");

  const owners = [brook.fingerprint, atlas.fingerprint, "Maya"];
  for (const [title, items] of Object.entries(PANELS)) {
    const pid = await maya.rpc("PanelCreate", ch, title);
    for (const [i, [t, st, rel, eta]] of items.entries()) {
      await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t, st, rel, eta: day(eta), o: owners[i % 3], ord: i * 10 }));
    }
    await waitFor(async () => (await brook.rpc("Panel", ch, pid)).items.length === items.length, { message: `${title} never landed` });
  }
  if (!before) {
    await maya.rpc("SetChannelView", g.id, ch, "dashboard");
    await maya.rpc("SetChannelView", g.id, empty, "dashboard");
    await waitFor(async () => (await maya.rpc("DashboardPanels", ch)).length === 3, { message: "the grid never held the three panels" });
  }

  const save = async (a, name) => {
    await sleep(500);
    await shot(a, `${tag}-${name}`);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, `${tag}-${name}.png`) });
    }
  };

  for (const theme of ["light", "dark"])
    for (const vp of ["desktop", "phone"]) {
      const id = `${vp}-${theme}`;
      const a = await maya.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      await a.phoneHome();
      await a.openChannel("status", "Workshop");
      await sleep(900);
      const { page } = a;
      // The desktop set is taken with the inspector put away, as a wall is read.
      if (vp === "desktop") {
        const x = page.getByRole("button", { name: "Close the inspector" });
        if (await x.count()) await x.click();
        await sleep(400);
      }
      if (before && vp === "desktop") {
        // The timeline's own cards drawn open, as the owner would look.
        const heads = page.getByRole("region", { name: /Panel / }).locator(".h-main[aria-expanded=false]");
        for (let i = await heads.count(); i > 0; i--) await heads.first().click();
      }
      await save(a, `status-${id}`);
      if (vp === "phone" && !before) {
        await page.getByTestId("dashboard").getByRole("region", { name: "Panel Release 0.70" }).locator(".h-main").tap();
        await page.getByRole("dialog", { name: "Release 0.70" }).waitFor();
        await save(a, `status-sheet-${id}`);
        await page.touchscreen.tap(195, 120);
        await page.getByRole("dialog", { name: "Release 0.70" }).waitFor({ state: "detached" });
        await sleep(300);
      }
      if (!before) {
        await page.getByRole(vp === "phone" ? "button" : "radio", { name: vp === "phone" ? "Show timeline" : "Timeline", exact: true }).click();
        await sleep(500);
        await save(a, `status-timeline-${id}`);
        await page.getByRole(vp === "phone" ? "button" : "radio", { name: vp === "phone" ? "Show dashboard" : "Dashboard", exact: true }).click();

        await a.phoneHome();
        await a.openChannel("planning", "Workshop");
        await sleep(700);
        await save(a, `empty-${id}`);
      }

      // Channel settings: where the layout is chosen.
      if (vp === "phone") {
        await page.getByRole("button", { name: "More options" }).tap();
        await page.getByRole("menuitem", { name: /Channel settings/ }).tap();
      } else {
        await page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
        await page.getByRole("menuitem", { name: /Channel settings/ }).click();
      }
      const dlg = a.dialog();
      await dlg.waitFor();
      if (!before) {
        await dlg.getByRole("radiogroup", { name: "Layout" }).evaluate((el) => el.scrollIntoView({ block: "center" }));
      }
      await save(a, `settings-${id}`);
      await a.close();
    }
}, { timeout: 20 * 60 * 1000 });
