// The new-guild setup card: one compact card at the top of the channel list,
// a ring and "n of 4 done", each step one click from its panel. It ticks from
// live state (a template's channels, a role, an icon, a second member), folds
// and stays folded, says "All set" once when the last step ticks in front of
// the owner and then leaves for good. It is the only setup surface: no toast,
// and the new room keeps its welcome hero.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const SHOTS = process.env.SETUP_SHOTS || "";
const ICON =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

async function save(app, shot, name) {
  await shot(app, name);
  if (SHOTS) {
    fs.mkdirSync(SHOTS, { recursive: true });
    await app.page.screenshot({ path: path.join(SHOTS, `${name.replace(/\s+/g, "-")}.png`) });
  }
}

const arm = (peer, gid) => peer.rpc("WritePageValues", { [`setup:${gid}`]: JSON.stringify({ welcome: false, invite: false }) }, []);

test("the setup card: progress ring, steps, template, fold, finish once, then gone", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice] });
  await arm(alice, g.id);

  const app = await alice.open({ viewport: "desktop" });
  await app.openChannel("general", "Benzene");
  const card = app.page.getByRole("region", { name: "Set up this guild" });

  step("a fresh guild: 0 of 4, the steps open, the room keeps its hero");
  await card.waitFor();
  assert.match(await card.innerText(), /0 of 4 done/);
  for (const s of ["Icon and name", "Channels", "Roles", "Invite people", "Import from Discord"]) {
    await card.getByText(s, { exact: true }).waitFor();
  }
  await app.page.getByText("This is the start of #general").waitFor();
  assert.equal(await app.page.locator(".toast", { hasText: /set up/i }).count(), 0, "no setup toast");
  await save(app, shot, "setup card desktop dark");

  step("a template fills the channels step");
  await card.getByRole("button", { name: "Template" }).click();
  await card.getByRole("button", { name: /Community/ }).click();
  await waitFor(async () => /1 of 4 done/.test(await card.innerText()), { message: "channels ticked" });

  step("folding sticks across a reload");
  await card.getByRole("button", { expanded: true }).first().click();
  await waitFor(async () => (await card.getByText("Invite people").count()) === 0, { message: "folded" });
  await save(app, shot, "setup card folded desktop dark");
  await app.reload();
  await card.waitFor();
  assert.equal(await card.getByText("Invite people").count(), 0, "still folded after a reload");
  await card.getByRole("button", { expanded: false }).first().click();
  await card.getByText("Invite people").waitFor();

  step("a role and an icon tick their steps");
  await alice.rpc("UpsertRole", g.id, "", "Moderators", "#e91e63", 0, 1);
  await alice.rpc("SetGuildProfile", g.id, "Benzene", ICON, "", "");
  await waitFor(async () => /3 of 4 done/.test(await card.innerText()), { timeout: 30000, message: "role and icon ticked" });
  await save(app, shot, "setup card three of four desktop dark");

  step("the last step, watched: All set, then the card leaves for good");
  const code = await alice.rpc("InviteCode", g.id);
  // Retried as the harness's own joins are: one refused dial to the owner
  // on a busy runner is not what this spec is about.
  await waitFor(async () => (await bashir.rpc("JoinViaInvite", code), true), { timeout: 90000, interval: 2000, message: "Bashir to join" });
  await card.getByText("All set").waitFor({ timeout: 90000 });
  await app.page.waitForTimeout(500); // the steps fold away and the check settles
  await save(app, shot, "setup card all set desktop dark");
  await card.waitFor({ state: "detached", timeout: 10000 });
  // The page flushes its store to the core a moment after the change.
  await waitFor(async () => (await alice.pageValue(`setup:${g.id}`)) === null, { message: "the record is gone" });
  await app.close();

  step("both themes, desktop and phone");
  const g2 = await world.guild({ name: "Hydrogen", members: [alice] });
  await arm(alice, g2.id);
  for (const t of ["light", "dark"]) {
    for (const viewport of ["desktop", "phone"]) {
      const a = await alice.open({ viewport, colorScheme: t, prefs: { theme: t } });
      if (viewport === "phone") await a.openGuild("Hydrogen");
      else await a.openChannel("general", "Hydrogen");
      const c = a.page.getByRole("region", { name: "Set up this guild" });
      await c.waitFor();
      await c.getByText("Invite people").waitFor();
      assert.match(await c.innerText(), /0 of 4 done/, "the last guild's members do not tick this one");
      if (viewport === "desktop") {
        // The room keeps its whole welcome beside the card, not just the tile.
        const hero = a.page.getByText("This is the start of #general");
        await hero.waitFor();
        await a.page.getByRole("button", { name: "Set a topic" }).waitFor();
        await waitFor(async () => (await hero.evaluate((el) => getComputedStyle(el).opacity)) === "1", { message: "the welcome to finish rising" });
      }
      await save(a, shot, `setup card ${viewport} ${t}`);
      await a.close();
    }
  }
}, { timeout: 600_000 });
