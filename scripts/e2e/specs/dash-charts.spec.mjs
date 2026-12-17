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
  const [maya, atlas] = await world.peers(2, { names: ["Maya", "Atlas"] });
  const g = await world.guild({ name: "Workshop", members: [maya, atlas], channels: ["dashboard"] });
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

  step("a member's panel");
  await waitFor(async () => (await atlas.rpc("DashboardPanels", ch)).length >= 1, { message: "the owner's panel never reached Atlas" });
  const mine = await atlas.rpc("PanelCreate", ch, "Atlas builds");
  await atlas.rpc("PanelConfigure", ch, mine, JSON.stringify({ title: "Atlas builds", writers: [], widgets: [W("green", "num", "Green builds this week", [0, 16], { dec: 0 })] }));
  await push(atlas, mine, 16, "num", { v: 42, s: "2 flaky" });

  if (after) {
    step("nobody posts a message, the owner included; panels still go through");
    for (const who of [maya, atlas]) {
      let refused = "";
      await who.rpc("SendMessage", ch, "a comment", "", "").catch((e) => (refused = String(e?.message || e)));
      assert.ok(/dashboard channel/.test(refused), `a message was taken in a dashboard channel: ${refused}`);
    }
    await waitFor(async () => (await maya.rpc("DashboardPanels", ch)).some((p) => p.id === mine), { message: "the member's panel never reached the owner's grid" });
  }

  const open = async (vp, theme, scale = 2) => {
    const b = await maya.open({ viewport: vp === "phone" ? "phone" : { width: 1280, height: 860 }, colorScheme: theme, scale });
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
        // The foot of the channel: the composer before, nothing after.
        const foot = p.locator(".feedwrap");
        const box = await foot.boundingBox();
        const vh = p.viewportSize().height;
        const bottom = { boundingBox: async () => ({ x: box.x, y: Math.max(box.y, vh - 220), width: box.width, height: 220 }), count: async () => 1, nth: () => bottom };
        await pairClip(p, {
          dir,
          name: `foot-grid-${theme}`,
          tag,
          caption: `The foot of the dashboard grid (${theme}): a composer before; none after, since the channel takes panels only.`,
          region: bottom,
          mark: (await p.locator("form.composer").count()) ? p.locator(".composer-wrap") : bottom,
        });
        await p.getByRole("radio", { name: "Timeline" }).click();
        await sleep(700);
        const markT = (await p.getByTestId("dash-readonly").count()) ? p.getByTestId("dash-readonly") : p.locator(".composer-wrap");
        await pairClip(p, {
          dir,
          name: `foot-timeline-${theme}`,
          tag,
          caption: `The dashboard's timeline (${theme}): a composer before; after, read only, said in one line.`,
          region: bottom,
          mark: markT,
        });
        await p.getByRole("radio", { name: "Dashboard" }).click();
        await sleep(400);
        // The whole grid, to show the member's panel on it.
        const dash = p.getByTestId("dashboard");
        await dash.evaluate((el) => el.scrollTo(0, 0));
        await sleep(300);
        await pairClip(p, {
          dir,
          name: `grid-${theme}`,
          tag,
          caption: `The grid (${theme}): before, only the owner's panel; after, the member's panel too.`,
          region: dash,
          mark: p.locator('[data-testid="widget-panel"]').nth(1),
        });
      }
      await b.close();
    }
  }
  if (after) await stitchPairs(dir);
}, { timeout: 15 * 60 * 1000 });
