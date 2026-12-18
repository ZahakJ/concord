// The door page as a member sees it, reached from the channel banner once the
// door is open in effect: what it can and cannot tell from a member's device. With SHOTS_OUT set it writes
// door-member-<SHOT_PHASE|after>-<phone|desktop>-<light|dark>.png.
import path from "node:path";
import { test } from "../harness.mjs";

const PIXEL = { width: 412, height: 915 };

test("a member sees the door and what this device can tell", async ({ world, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const when = process.env.SHOT_PHASE || "after";
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir] });
  await alice.rpc("SetGuildDoor", g.id, "invited");
  await waitFor(async () => (await bashir.rpc("GuildDoor", g.id)).door === "invited", { timeout: 30000, message: "Bashir to fold the door" });
  const mods = await alice.rpc("UpsertRole", g.id, "", "Mods", "#3a8ee0", 1, 1);
  await alice.rpc("AssignRole", g.id, bashir.fingerprint, mods, true);
  await waitFor(async () => (await bashir.rpc("GuildDoor", g.id)).openInEffect, { timeout: 30000, message: "the door open in effect" });
  for (const [form, opts] of [["desktop", { viewport: "desktop" }], ["phone", { viewport: PIXEL, mobile: true, scale: 2 }]]) {
    const app = await bashir.open(opts);
    await app.openChannel("general", "Benzene");
    await app.page.getByRole("button", { name: "See why" }).first().click();
    await app.dialog().getByRole("radiogroup", { name: "Who can come in" }).waitFor();
    if (out) {
      for (const theme of ["light", "dark"]) {
        await app.prefs({ theme });
        await app.page.waitForTimeout(450);
        await app.screenshot(path.join(out, `door-member-${when}-${form}-${theme}.png`));
      }
    }
    await app.close();
  }
});
