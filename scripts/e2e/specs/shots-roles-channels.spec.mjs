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

test("shots: roles and channels at scale", async ({ world, step, shot, assert, waitFor }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Pottery", members: [alice, bashir] });
  step(`${ROLES} roles`);
  const hues = ["#e0803a", "#3a9ee0", "#5bbf6a", "#b05be0", "#e05b7a", "#d6b23a"];
  for (let i = 0; i < ROLES; i++) await alice.rpc("UpsertRole", g.id, "", `Glaze team ${i + 1}`, hues[i % hues.length], 0, i + 1);
  step(`${CATS * PER} channels`);
  for (let c = 0; c < CATS; c++) {
    const cat = await alice.rpc("CreateCategory", g.id, `Studio ${c + 1}`);
    for (let k = 0; k < PER; k++) {
      const ch = await alice.rpc("CreateChannel", g.id, `wheel-${c + 1}-${k + 1}`, "", "");
      await alice.rpc("SetChannelMeta", g.id, ch.id, "", cat.id, k, "");
    }
  }
  const out = process.env.SHOTS_OUT || "";
  for (const theme of ["light", "dark"])
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      for (const surface of ["Roles", "Channels"]) {
        await a.phoneHome();
        if (vp === "phone") await a.openGuild("Pottery");
        else await a.openChannel("general", "Pottery");
        await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
        await a.dialog().getByRole("button", { name: new RegExp("^" + surface) }).first().click();
        await sleep(1200);
        const d = a.dialog();
        const over = await d.evaluate((el) => [...el.querySelectorAll("*")].filter((n) => n.scrollWidth > n.clientWidth + 1 && getComputedStyle(n).overflowX === "visible" && n.closest(".pane, [role=dialog]") && n.getBoundingClientRect().right > el.getBoundingClientRect().right + 1).map((n) => n.className).slice(0, 3));
        assert.deepEqual(over, [], `${surface} ${vp}: something overflows the dialog`);
        assert.equal(await d.getByRole("button", { name: /^Delete/ }).count(), 0, `${surface}: no delete buttons on the list`);
        const search = d.getByRole("searchbox", { name: `Search ${surface.toLowerCase()}` });
        await search.waitFor();
        const name = `${surface.toLowerCase()}-${vp}-${theme}`;
        await shot(a, name);
        if (out) {
          fs.mkdirSync(out, { recursive: true });
          await a.page.screenshot({ path: path.join(out, name + ".png") });
        }
        if (theme === "light" && vp === "phone") {
          // RTL: the kit mirrors by logical properties alone.
          await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
          await sleep(300);
          const rtl = `${surface.toLowerCase()}-phone-rtl`;
          await shot(a, rtl);
          if (out) await a.page.screenshot({ path: path.join(out, rtl + ".png") });
          await a.page.evaluate(() => (document.documentElement.dir = ""));
        }
        if (theme === "light") {
          const rows = d.locator(".k-row");
          if (surface === "Channels") {
            assert.ok((await rows.count()) < 20, "a 500-channel guild opens with its categories folded");
            await search.fill("wheel-7-3");
            await waitFor(async () => (await rows.count()) === 11, { message: "search did not filter to wheel-7-3 and wheel-7-30..39" });
            await search.fill("");
            await d.getByRole("button", { name: /^Studio 2/ }).click();
            await waitFor(async () => (await rows.count()) > 40, { message: "Studio 2 did not unfold" });
          } else {
            await search.fill("team 17");
            await waitFor(async () => (await rows.count()) === 11, { message: "search did not filter roles" });
            await search.fill("");
          }
          // Scroll the list: the search bar stays in view.
          await d.locator(".k-row").nth(30).scrollIntoViewIfNeeded();
          await sleep(300);
          const sb = await search.boundingBox();
          const db = await d.boundingBox();
          assert.ok(sb && sb.y >= db.y && sb.y < db.y + 200, `${surface}: the search bar scrolled away`);
          if (vp === "desktop") {
            // Reorder: the first item moves down one by the handle's arrow key.
            await d.getByRole("button", { name: `Reorder ${surface.toLowerCase()}` }).click();
            if (surface === "Channels") {
              await d.getByRole("button", { name: "Move #wheel-2-1", exact: true }).focus();
              await a.page.keyboard.press("ArrowDown");
              await waitFor(async () => {
                const gg = (await alice.guilds()).find((x) => x.id === g.id);
                const pos = (n) => gg.channels.find((c) => c.name === n).position;
                return pos("wheel-2-2") < pos("wheel-2-1") && pos("wheel-2-1") < pos("wheel-2-3");
              }, { message: "dragging #wheel-2-1 down one did not reorder" });
            } else {
              await d.getByRole("button", { name: "Move Glaze team 200", exact: true }).focus();
              await a.page.keyboard.press("ArrowDown");
              await waitFor(async () => {
                const rs = await alice.rpc("Roles", g.id);
                const top = rs.sort((x, y) => y.position - x.position).slice(0, 2).map((r) => r.name);
                return top[0] === "Glaze team 199" && top[1] === "Glaze team 200";
              }, { message: "dragging Glaze team 200 down one did not reorder" });
            }
            await d.getByRole("button", { name: "Done" }).click();
          }
        }
        await a.closeModals().catch(() => {});
      }
      await a.close();
    }
}, { timeout: 40 * 60 * 1000 });
