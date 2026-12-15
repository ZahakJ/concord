// Before/after shots of bot access (docs/BOT-ACCESS.md §5): guild settings,
// a channel's Access tab, and the channel header, on a 412x915 phone and a
// 1440 desktop, light and dark. SHOTS_PHASE=before|after names them;
// SHOTS_OUT copies them out as botaccess-<phase>-<surface>-<vp>-<theme>.png.
// The after phase adds the Bots page and the rule's own surfaces.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const PHASE = process.env.SHOTS_PHASE || "after";
const PHONE = { width: 412, height: 915 };
const DESK = { width: 1440, height: 900 };

test("shots: bot access", async ({ world, step, shot, waitFor }) => {
  const peers = await world.peers(3, { names: ["Alice", "Bob", "Robo"], start: false });
  for (const p of peers) Object.assign(p.env, { CONCORD_BOT_ACCESS: "1" });
  await Promise.all(peers.map((p) => p.start()));
  await Promise.all(peers.map((p) => p.unlock()));
  const [alice, bob, robo] = peers;
  const g = await world.guild({ name: "Workshop", members: peers, channels: ["requests", "staff"] });
  const general = g.allChannels.find((c) => c.name === "general");
  const requests = g.channel("requests");
  await alice.rpc("MarkBot", g.id, robo.fingerprint, true);
  await waitFor(async () => (await alice.rpc("Members", g.id)).find((m) => m.fingerprint === robo.fingerprint)?.bot === true, {
    message: "Robo marked",
  });
  await robo.send(requests, "Deploy finished: 14 services, 0 failures.");
  await alice.send(general.id, "Morning. The kiln is booked from ten.");
  if (PHASE === "after") {
    step("the rule: Robo reads #requests only");
    const v = await alice.rpc("BotAccess", g.id);
    const rec = { deny: true, bots: [{ bot: robo.fingerprint, ch: [{ id: requests }] }] };
    await alice.rpc("SetBotAccess", g.id, JSON.stringify(rec), v.version, true);
    await waitFor(async () => (await bob.rpc("ChannelAccess", g.id, general.id, "")).sealed === true, { message: "the rule never folded" });
  }
  const out = process.env.SHOTS_OUT || "";
  const save = async (a, surface, vp, theme) => {
    const name = `botaccess-${PHASE}-${surface}-${vp}-${theme}`;
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  for (const theme of ["light", "dark"])
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? PHONE : DESK, mobile: vp === "phone", colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      step(`${theme} ${vp}: header`);
      await a.openChannel("requests", "Workshop");
      await a.settled();
      await sleep(600);
      await save(a, "header", vp, theme);
      step(`${theme} ${vp}: guild settings`);
      if (vp === "phone") {
        await a.phoneHome();
        await a.openGuild("Workshop");
      }
      await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
      await sleep(900);
      await save(a, "guild-settings", vp, theme);
      if (PHASE === "after") {
        await a.dialog().getByRole("button", { name: /^Bots/ }).first().click();
        await sleep(900);
        await save(a, "bots", vp, theme);
        await a.dialog().getByRole("button", { name: /Robo/ }).first().click();
        await sleep(700);
        await save(a, "bot-detail", vp, theme);
      }
      await a.closeModals().catch(() => {});
      step(`${theme} ${vp}: channel access`);
      await a.reload();
      if (vp === "phone") {
        await a.phoneHome().catch(() => {});
        await a.openGuild("Workshop");
      }
      await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
      const d = a.dialog();
      await d.getByRole("button", { name: /^Channels/ }).first().click();
      await d.locator('[data-channel="general"]').first().click();
      const tab = d.getByRole("tab", { name: /Access/ }).first();
      await tab.waitFor();
      await tab.click();
      await sleep(900);
      await save(a, "channel-access", vp, theme);
      await a.closeModals().catch(() => {});
      await a.close?.();
    }
});
