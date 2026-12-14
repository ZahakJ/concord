// Before/after shots of list states (review section 27, principle 12): a list
// still loading and a list that failed to load, for Roles, Banned members and
// Your devices, on a Pixel-width phone and a 1440 desktop, light and dark,
// plus phone RTL frames. The core's answer is held back or refused at the
// /rpc door for the one method the page loads. SHOTS_OUT copies the shots
// out; SHOTS_BEFORE marks a run on the old build (shots only).
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: list states (loading, failed)", async ({ world, shot, assert }) => {
  const peers = await world.peers(3, { names: ["Alice", "Bashir", "Cora"] });
  const [alice] = peers;
  const g = await world.guild({ name: "Pottery", members: peers });
  await alice.rpc("UpsertRole", g.id, "", "Kiln crew", "#e0803a", 0, 1);
  const out = process.env.SHOTS_OUT || "";
  const before = !!process.env.SHOTS_BEFORE;
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  // mode "hold": the answer waits; "fail": the request is refused.
  let rule = null;
  const gate = async (route) => {
    let m = "";
    try {
      m = route.request().postDataJSON()?.method || "";
    } catch {
      /* not JSON */
    }
    if (rule && m === rule.method) {
      if (rule.mode === "fail") return route.abort("failed");
      await sleep(6000);
    }
    return route.continue().catch(() => {});
  };
  const surfaces = [
    {
      name: "roles",
      method: "Roles",
      open: async (a, vp) => {
        await a.phoneHome();
        if (vp === "phone") await a.openGuild("Pottery");
        else await a.openChannel("general", "Pottery");
        await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
        await a.dialog().getByRole("button", { name: /^Roles/ }).first().click();
      },
    },
    {
      name: "bans",
      method: "Bans",
      open: async (a, vp) => {
        await a.phoneHome();
        if (vp === "phone") await a.openGuild("Pottery");
        else await a.openChannel("general", "Pottery");
        await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
        await a.dialog().getByRole("button", { name: /^Banned members/ }).first().click();
      },
    },
    { name: "devices", method: "LinkedDevices", open: (a) => a.openSettings("Your devices") },
  ];
  for (const theme of ["light", "dark"])
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.page.route("**/rpc", gate);
      for (const s of surfaces)
        for (const mode of ["hold", "fail"]) {
          await a.reload();
          rule = { method: s.method, mode };
          await s.open(a, vp);
          await sleep(mode === "hold" ? 700 : 1500);
          const tag = `${s.name}-${mode === "hold" ? "loading" : "error"}`;
          await save(a, `${tag}-${vp}-${theme}`);
          if (!before) {
            if (mode === "hold") assert.ok(await a.page.getByRole("status", { name: /^Loading/ }).count(), `${tag}: a skeleton`);
            else {
              const err = a.dialog().getByRole("alert").filter({ hasText: "Couldn't load" });
              assert.ok(await err.count(), `${tag}: the failure is said`);
              assert.equal(await a.dialog().getByText("Nobody banned").count(), 0, `${tag}: no empty state after a failure`);
            }
          }
          if (vp === "phone" && theme === "light") {
            await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
            await sleep(300);
            await save(a, `${tag}-phone-rtl`);
            await a.page.evaluate(() => (document.documentElement.dir = ""));
          }
          rule = null;
          if (!before && mode === "fail") {
            await a.dialog().getByRole("button", { name: "Try again" }).first().click();
            await a.dialog().getByRole("alert").filter({ hasText: "Couldn't load" }).waitFor({ state: "detached" });
          }
        }
      await a.close();
    }
}, { timeout: 25 * 60 * 1000 });
