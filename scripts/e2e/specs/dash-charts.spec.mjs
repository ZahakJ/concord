// A dashboard channel takes panels only, shows every member's panels, and
// draws a table as bars or a share (docs/CHANNEL-PANELS.md §11.1, §11.2,
// §12.3). The owner's panel has a bar and a share; a member adds a panel of
// their own, which lands on the grid; nobody can post a message, and
// neither the grid nor the timeline has a composer.
//
// SHOTS_OUT=<dir> writes Before | After pairs (scripts/e2e/shots-pair.mjs):
// run with SHOTS_TAG=before on a build without the change (E2E_BIN), then
// SHOTS_TAG=after on this one. The before run checks nothing new.
// Synthetic names and numbers only.
import path from "node:path";
import { test, sleep } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

const W = (id, t, title, src, more = {}) => ({ id, t, title, src, ...more });

test("dashboard: panels only, everyone's panels, bars and shares; shots", async ({ world, assert, step, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const after = tag === "after";
  const [maya, atlas, brook] = await world.peers(3, { names: ["Maya", "Atlas", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, atlas, brook], channels: ["dashboard"] });
  const ch = g.channels.dashboard;
  await maya.rpc("SetChannelView", g.id, ch, "dashboard");
  const push = (who, pid, slot, kind, data) => who.rpc("PanelPush", ch, pid, slot, kind, JSON.stringify(data));

  step("the owner's panel: ships per release as bars, how changes landed as a share");
  const rel = await maya.rpc("PanelCreate", ch, "Releases");
  await maya.rpc(
    "PanelConfigure",
    ch,
    rel,
    JSON.stringify({
      title: "Releases",
      writers: [],
      widgets: [
        W("ships", "table", "Ships per release", [0, 20], { viz: "bar", cols: ["Release", "Ships"], span: 6 }),
        W("taste", "table", "How changes landed", [0, 21], { viz: "share", cols: ["Verdict", "Changes"], span: 6 }),
      ],
    }),
  );
  await push(maya, rel, 20, "table", { rows: [["v0.68", 9], ["v0.69", 14], ["v0.70", 6], ["v0.71", 11], ["v0.72", 3]] });
  await push(maya, rel, 21, "table", { rows: [["liked", 14], ["hated", 2], ["redone", 3], ["no word", 5]] });

  step("members' panels: numbers and bars from Atlas, a table and a share from Brook");
  await waitFor(async () => (await atlas.rpc("DashboardPanels", ch)).length >= 1, { message: "the owner's panel never reached Atlas" });
  const mine = await atlas.rpc("PanelCreate", ch, "Atlas builds");
  await atlas.rpc(
    "PanelConfigure",
    ch,
    mine,
    JSON.stringify({
      title: "Atlas builds",
      writers: [],
      widgets: [
        W("green", "num", "Green builds this week", [0, 16], { dec: 0 }),
        W("median", "num", "Median build", [0, 17], { dec: 1 }),
        W("mins", "table", "Build minutes by platform", [0, 18], { viz: "bar", cols: ["Platform", "Minutes"], span: 6 }),
      ],
    }),
  );
  await push(atlas, mine, 16, "num", { v: 42, s: "2 flaky" });
  await push(atlas, mine, 17, "num", { v: 6.4, s: "minutes, down from 7.9" });
  await push(atlas, mine, 18, "table", { rows: [["Linux", 118], ["Windows", 164], ["macOS", 97], ["Android", 141]] });
  await waitFor(async () => (await brook.rpc("DashboardPanels", ch)).length >= 1, { message: "the owner's panel never reached Brook" });
  const hers = await brook.rpc("PanelCreate", ch, "Support");
  await brook.rpc(
    "PanelConfigure",
    ch,
    hers,
    JSON.stringify({
      title: "Support",
      writers: [],
      widgets: [
        W("oncall", "table", "On call", [0, 22], { cols: ["Week", "Who", "Pages"], span: 6 }),
        W("areas", "table", "Tickets by area", [0, 23], { viz: "share", cols: ["Area", "Tickets"], span: 6 }),
      ],
    }),
  );
  await push(brook, hers, 22, "table", { rows: [["14 Dec", "Brook", 3], ["21 Dec", "Atlas", 0], ["28 Dec", "Maya", 1], ["4 Jan", "Brook", 2]] });
  await push(brook, hers, 23, "table", { rows: [["calls", 11], ["sync", 7], ["install", 4], ["other", 2]] });

  if (after) {
    step("nobody posts a message, the owner included; panels still go through");
    for (const who of [maya, atlas]) {
      let refused = "";
      await who.rpc("SendMessage", ch, "a comment", "", "").catch((e) => (refused = String(e?.message || e)));
      assert.ok(/dashboard channel/.test(refused), `a message was taken in a dashboard channel: ${refused}`);
    }
    await waitFor(async () => {
      const ids = (await maya.rpc("DashboardPanels", ch)).map((p) => p.id);
      return ids.includes(mine) && ids.includes(hers);
    }, { message: "the members' panels never reached the owner's grid" });
  }

  const open = async (vp, theme, scale = 2, height = 860) => {
    const b = await maya.open({ viewport: vp === "phone" ? "phone" : { width: 1280, height }, colorScheme: theme, scale });
    await b.prefs({ theme });
    await b.reload();
    if (vp === "phone") await b.phoneHome();
    await b.openChannel("dashboard", "Workshop");
    if (vp !== "phone") {
      const x = b.page.getByRole("button", { name: "Close the inspector" });
      if (await x.count()) await x.click();
    }
    await b.page.getByTestId("widget-panel").first().waitFor();
    await sleep(900);
    return b;
  };

  step("the grid draws bars, a share and the member's panel, with no composer");
  const a = await open("desktop", "dark", 1);
  const tile = (id) => a.page.locator(`[data-widget="${id}"]`);
  if (after) {
    await waitFor(async () => (await tile("ships").locator(".br").count()) === 5, { message: "the bars were not drawn" });
    assert.equal(await tile("taste").locator(".legend li").count(), 4, "the share's legend");
    assert.ok(/58%/.test(await tile("taste").innerText()), "the share's percentage");
    await waitFor(async () => (await tile("green").count()) === 1, { message: "the member's panel is not on the grid" });
    assert.equal(await a.page.locator("form.composer").count(), 0, "a composer under the grid");
    await a.page.getByRole("radio", { name: "Timeline" }).click();
    await a.page.getByTestId("dash-readonly").waitFor();
    assert.equal(await a.page.locator("form.composer").count(), 0, "a composer under the timeline");
    await a.page.getByRole("radio", { name: "Dashboard" }).click();
  }
  await a.close();

  if (!out) return;
  step("shots");
  const dir = path.join(out, "pairs");
  for (const theme of ["dark", "light"]) {
    for (const vp of ["desktop", "phone"]) {
      const b = await open(vp, theme);
      const p = b.page;
      const panel = p.locator('[data-testid="widget-panel"]').first();
      await panel.scrollIntoViewIfNeeded();
      await pairClip(p, {
        dir,
        name: `charts-${vp}-${theme}`,
        tag,
        caption: `Ships per release as bars and how changes landed as a share (${vp}, ${theme}); before, the same cells drawn as tables.`,
        region: panel,
        mark: [p.locator('[data-widget="ships"]'), p.locator('[data-widget="taste"]')],
      });
      if (vp === "desktop") {
        // The foot of the channel: the composer before; after, the panels run
        // on to the bottom of the window, where the composer was.
        // The grid from its top, in a window short enough that the panels
        // run past its foot.
        await p.setViewportSize({ width: 1280, height: 700 });
        await sleep(300);
        await p.getByTestId("dashboard").evaluate((el) => el.scrollTo(0, 0));
        await sleep(300);
        const foot = p.locator(".feedwrap");
        const box = await foot.boundingBox();
        const vh = p.viewportSize().height;
        const fake = (bx) => ({ count: async () => 1, nth: () => ({ boundingBox: async () => bx }) });
        const bottom = fake({ x: box.x, y: Math.max(box.y, vh - 260), width: box.width, height: 260 });
        await pairClip(p, {
          dir,
          name: `foot-grid-${theme}`,
          tag,
          caption: `The foot of the dashboard grid (${theme}): a composer before; after, no composer, and the panels run on to the bottom, since the channel takes panels only.`,
          region: bottom,
          // After: the panel that runs into the window's foot.
          mark: (await p.locator("form.composer").count())
            ? p.locator(".composer-wrap")
            : p.locator('[data-testid="widget-panel"]').filter({ hasText: "Support" }),
        });
        await p.setViewportSize({ width: 1280, height: 860 });
        await p.getByRole("radio", { name: "Timeline" }).click();
        await sleep(700);
        // The last panel in the timeline and what is under it, from the
        // panel's head down, so the panel sits at the same place in both.
        const lastCard = p.locator(".msg[data-msg-id]").last();
        const cb = await lastCard.boundingBox();
        const markT = (await p.getByTestId("dash-readonly").count()) ? p.getByTestId("dash-readonly") : p.locator(".composer-wrap");
        await pairClip(p, {
          dir,
          name: `foot-timeline-${theme}`,
          tag,
          caption: `The dashboard's timeline (${theme}): a composer before; after, read only, said in one line.`,
          region: [fake({ x: box.x, y: cb.y, width: box.width, height: 2 }), markT],
          mark: markT,
        });
        await p.getByRole("radio", { name: "Dashboard" }).click();
        await sleep(400);
      }
      await b.close();
      if (vp === "desktop") {
        // The whole grid, in a window tall enough for it.
        const t = await open("desktop", theme, 2, 1400);
        const q = t.page;
        const dash = q.getByTestId("dashboard");
        await dash.evaluate((el) => el.scrollTo(0, 0));
        await sleep(300);
        const cells = q.locator('[data-testid="widget-panel"]');
        const footLine = q.locator(".dash .foot");
        await pairClip(q, {
          dir,
          name: `grid-${theme}`,
          tag,
          caption: `The grid (${theme}): before, only the owner's panel, and the members' two panels hidden in the timeline ("2 messages in the timeline", with Show timeline); after, Atlas's and Brook's panels on the grid, so nothing is left in the timeline and that line goes.`,
          region: [cells, q.locator(".cell.add"), footLine],
          mark: (await cells.count()) > 1 ? [cells.nth(1), cells.nth(2)] : footLine,
        });
        await t.close();
      }
    }
  }
  if (after) await stitchPairs(dir);
}, { timeout: 15 * 60 * 1000 });
