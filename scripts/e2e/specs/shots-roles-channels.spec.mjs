// Before/after shots of guild Roles and Channels at scale: 200 roles and 500
// channels in 10 categories, on a Pixel-width phone and a 1440 desktop, light
// and dark. SHOTS_OUT copies them out under <surface>-<phone|desktop>-<theme>.
// It also holds the lists to the design (docs/SETTINGS-DESIGN.md): nothing
// overflows sideways, no trash icons on rows, a sticky search that filters,
// categories folded in a large guild, and reorder by the handle.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const ROLES = 200;
const CATS = 10;
const PER = 50;

// A studio guild that reads like a real one: five members spread across
// roles, two admin roles, a moderator, and 188 session roles (clay body, day,
// sitting) under twelve named ones. Synthetic names only.
const NAMED = [
  ["Newcomers", "#8a9bb0", 0],
  ["Photographers", "#d6b23a", 0],
  ["Event hosts", "#e05b7a", 0],
  ["Glaze lab", "#3a9ee0", 0],
  ["Wheel throwers", "#5bbf6a", 0],
  ["Kiln crew", "#e0803a", 0],
  ["Studio leads", "#b05be0", 4],
  ["Teachers", "#4fb3a9", 0],
  ["Moderator", "#e0a03a", 35],
  ["Treasurer", "#7a8f3a", 0],
  ["Admin", "#e05b5b", 127],
  ["Founders", "#c0392b", 127],
];
const BODIES = ["Raku", "Stoneware", "Porcelain", "Earthenware", "Celadon", "Shino", "Tenmoku", "Ash glaze", "Salt fire"];
const DAYS = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
const SITTINGS = ["am", "pm", "late"];
const HAS = {
  Bashir: ["Admin", "Kiln crew", "Teachers", "Raku · Tue pm"],
  Cora: ["Moderator", "Kiln crew", "Wheel throwers", "Event hosts"],
  Dalia: ["Kiln crew", "Glaze lab", "Studio leads", "Raku · Tue pm", "Celadon · Sat am"],
  Emre: ["Kiln crew", "Wheel throwers", "Photographers", "Glaze lab", "Newcomers", "Celadon · Sat am"],
};

test("shots: roles and channels at scale", async ({ world, step, shot, assert, waitFor }) => {
  const names = ["Alice", "Bashir", "Cora", "Dalia", "Emre"];
  const peers = await world.peers(5, { names });
  const [alice] = peers;
  const g = await world.guild({ name: "Pottery", members: peers });
  step(`${ROLES} roles`);
  const ids = {};
  let pos = 1;
  const hues = ["#e0803a", "#3a9ee0", "#5bbf6a", "#b05be0", "#e05b7a", "#d6b23a"];
  outer: for (const body of BODIES)
    for (const day of DAYS)
      for (const sit of SITTINGS) {
        if (pos > ROLES - NAMED.length) break outer;
        const name = `${body} · ${day} ${sit}`;
        ids[name] = await alice.rpc("UpsertRole", g.id, "", name, hues[pos % hues.length], 0, pos++);
      }
  for (const [name, color, perms] of NAMED) ids[name] = await alice.rpc("UpsertRole", g.id, "", name, color, perms, pos++);
  for (let i = 1; i < peers.length; i++) for (const r of HAS[names[i]] || []) await alice.rpc("AssignRole", g.id, peers[i].fingerprint, ids[r], true);
  step(`${CATS * PER} channels`);
  for (let c = 0; c < CATS; c++) {
    const cat = await alice.rpc("CreateCategory", g.id, `Studio ${c + 1}`);
    for (let k = 0; k < PER; k++) {
      const ch = await alice.rpc("CreateChannel", g.id, `wheel-${c + 1}-${k + 1}`, "", "");
      await alice.rpc("SetChannelMeta", g.id, ch.id, "", cat.id, k, "");
    }
  }
  const out = process.env.SHOTS_OUT || "";
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  const openSurface = async (a, vp, surface) => {
    await a.phoneHome();
    if (vp === "phone") await a.openGuild("Pottery");
    else await a.openChannel("general", "Pottery");
    await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
    await a.dialog().getByRole("button", { name: new RegExp("^" + surface) }).first().click();
    await sleep(1200);
    return a.dialog();
  };
  // The resting state and every mode first, in every frame; the reorder test
  // that writes runs last, so no shot shows an order it made.
  for (const theme of ["light", "dark"])
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      for (const surface of ["Roles", "Channels"]) {
        const lc = surface.toLowerCase();
        const d = await openSurface(a, vp, surface);
        const over = await d.evaluate((el) => [...el.querySelectorAll("*")].filter((n) => n.scrollWidth > n.clientWidth + 1 && getComputedStyle(n).overflowX === "visible" && n.closest(".pane, [role=dialog]") && n.getBoundingClientRect().right > el.getBoundingClientRect().right + 1).map((n) => n.className).slice(0, 3));
        assert.deepEqual(over, [], `${surface} ${vp}: something overflows the dialog`);
        assert.equal(await d.getByRole("button", { name: /^Delete/ }).count(), 0, `${surface}: no delete buttons on the list`);
        const search = d.getByRole("searchbox", { name: `Search ${lc}` });
        await search.waitFor();
        if (vp === "phone") {
          await d.getByRole("button", { name: surface === "Roles" ? "New role" : "New channel" }).waitFor();
          assert.equal(await d.getByRole("button", { name: "Close" }).count(), 0, "a × on a pushed page");
        }
        if (surface === "Roles") {
          const kiln = d.locator('.k-row', { hasText: "Kiln crew" }).locator(".k-meta");
          assert.equal((await kiln.innerText()).trim(), "4", "Kiln crew shows its four members");
          assert.ok((await d.locator(".admin").count()) >= 2, "the admin roles carry a shield");
        }
        await save(a, `${lc}-${vp}-${theme}`);
        if (theme === "light" && vp === "phone") {
          await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
          await sleep(300);
          await save(a, `${lc}-phone-rtl`);
          await a.page.evaluate(() => (document.documentElement.dir = ""));
        }
        if (theme !== "light") {
          await a.closeModals().catch(() => {});
          continue;
        }
        const rows = d.locator(".k-row");
        // Windowed: a long list renders the rows near the viewport, not all.
        if (surface === "Roles") assert.ok((await rows.count()) < 120, `all ${await rows.count()} role rows rendered`);
        if (surface === "Channels") {
          assert.ok((await rows.count()) < 20, "a 500-channel guild opens with its categories folded");
          assert.equal(await d.getByText("No category").count(), 0, "a No category header");
          await search.fill("wheel-7-3");
          await waitFor(async () => (await rows.count()) === 11, { message: "search did not filter to wheel-7-3 and wheel-7-30..39" });
          await save(a, `${lc}-${vp}-search`);
          await search.fill("zzz");
          await d.getByText(/Nothing matches/).waitFor();
          await save(a, `${lc}-${vp}-noresults`);
          await search.fill("");
          await d.getByRole("button", { name: /^Studio 2/ }).click();
          await waitFor(async () => (await d.locator('[data-channel="wheel-2-1"]').count()) === 1, { message: "Studio 2 did not unfold" });
          await sleep(400);
          await save(a, `${lc}-${vp}-open`);
        } else {
          await search.fill("Raku");
          await waitFor(async () => (await rows.count()) === 21, { message: "search did not filter roles to the 21 Raku sessions" });
          await save(a, `${lc}-${vp}-search`);
          await search.fill("");
        }
        // Scroll the list: the search bar stays in view.
        await d.locator(".k-row").nth(12).scrollIntoViewIfNeeded();
        await a.page.mouse.wheel(0, 1500);
        await sleep(400);
        const sb = await search.boundingBox();
        const db = await d.boundingBox();
        assert.ok(sb && sb.y >= db.y && sb.y < db.y + 200, `${surface}: the search bar scrolled away`);
        // Reorder mode, shown without moving anything.
        if (vp === "phone") {
          await d.getByRole("button", { name: "More options" }).click();
          await a.page.getByRole("menuitem", { name: `Reorder ${lc}` }).or(a.page.getByRole("button", { name: `Reorder ${lc}` })).first().click();
        } else await d.getByRole("button", { name: "Reorder", exact: true }).click();
        await d.getByRole("toolbar", { name: "Reorder" }).waitFor();
        await save(a, `${lc}-${vp}-reorder`);
        await d.getByRole("button", { name: "Done" }).click();
        if (surface === "Roles") {
          await search.fill("Admin");
          await d.getByRole("button", { name: "Edit Admin" }).click();
          await d.getByRole("button", { name: /Delete role/ }).waitFor();
          await save(a, `${lc}-${vp}-editor`);
          // The editor is a level of its own: Escape steps back to the list.
          await a.page.keyboard.press("Escape");
          await d.getByRole("button", { name: "Edit Admin" }).waitFor();
          assert.equal(await d.getByRole("button", { name: /Delete role/ }).count(), 0, "Escape left the role editor open");
        }
        await a.reload();
      }
      await a.close();
    }

  step("reorder by the handle's arrow keys, desktop");
  const a = await alice.open({ viewport: { width: 1440, height: 900 } });
  for (const surface of ["Roles", "Channels"]) {
    const d = await openSurface(a, "desktop", surface);
    if (surface === "Channels") await d.getByRole("button", { name: /^Studio 2/ }).click();
    await d.getByRole("button", { name: "Reorder", exact: true }).click();
    if (surface === "Channels") {
      await d.getByRole("button", { name: "Move #wheel-2-1", exact: true }).focus();
      await a.page.keyboard.press("ArrowDown");
      await waitFor(async () => {
        const gg = (await alice.guilds()).find((x) => x.id === g.id);
        const pos = (n) => gg.channels.find((c) => c.name === n).position;
        return pos("wheel-2-2") < pos("wheel-2-1") && pos("wheel-2-1") < pos("wheel-2-3");
      }, { message: "moving #wheel-2-1 down one did not reorder" });
    } else {
      await d.getByRole("button", { name: "Move Founders", exact: true }).focus();
      await a.page.keyboard.press("ArrowDown");
      await waitFor(async () => {
        const rs = await alice.rpc("Roles", g.id);
        const top = rs.sort((x, y) => y.position - x.position).slice(0, 2).map((r) => r.name);
        return top[0] === "Admin" && top[1] === "Founders";
      }, { message: "moving Founders down one did not reorder" });
    }
    await d.getByRole("button", { name: "Done" }).click();
    await a.closeModals().catch(() => {});
  }
}, { timeout: 40 * 60 * 1000 });
