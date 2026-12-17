// Connect Discord (docs/DISCORD-BRIDGE.md 9.2, as built in S8): the Discord
// row in guild settings, each step of the wizard, the phone's answer and the
// status page. The wizard's questions to the bridge child are answered here
// (page.route), so no test starts a bridge or reaches Discord; the policy
// and status the status page reads are real records. Asserts the owner-only
// row, and saves frames to SHOTS_OUT when it is set. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const SPACE = "1301234567890123456";
const APP = "1101234567890123456";
const servers = [{ id: SPACE, name: "Benzene" }];
const probe = {
  name: "Concord Bridge",
  appId: APP,
  content: true,
  servers,
  invite: `https://discord.com/oauth2/authorize?client_id=${APP}&permissions=66560&scope=bot`,
};
const rooms = [
  { id: "1401234567890000001", name: "general", kind: "text" },
  { id: "1401234567890000002", name: "organic", kind: "text" },
  { id: "1401234567890000003", name: "help-forum", kind: "forum", tags: ["solved"] },
  { id: "1401234567890000004", name: "announcements", kind: "announcement" },
  { id: "1401234567890000005", name: "staff", kind: "text", private: true },
  { id: "1401234567890000006", name: "Lounge", kind: "" },
];

async function answer(page, extra = {}) {
  const fake = {
    DiscordHostBegin: { hosted: true, state: "setup", fpr: "ABCD EFGH" },
    DiscordHostCheck: { ok: true, probe, last4: "…x4Qz" },
    DiscordHostServers: { ok: true, probe },
    DiscordHostRooms: { ok: true, rooms },
    DiscordHostStatus: { hosted: true, state: "running", fpr: "ABCD EFGH", hasToken: true, last4: "…x4Qz" },
    ...extra,
  };
  await page.route("**/rpc", async (route) => {
    let method = "";
    try {
      method = JSON.parse(route.request().postData() || "{}").method;
    } catch {}
    if (method in fake) {
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: fake[method] }) });
    }
    return route.continue();
  });
}

test("shots: connect Discord", async ({ world, assert, step, shot, waitFor }) => {
  const [alice, bridge, bashir] = await world.peers(3, { names: ["Avicenna", "Concord Bridge", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir], channels: ["organic"] });
  const out = process.env.SHOTS_OUT || "";
  const save = async (a, name, caption) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, `connect-discord-${name}.png`) });
      fs.writeFileSync(path.join(out, `connect-discord-${name}.txt`), caption + "\n");
    }
  };

  step("a member is not offered the Discord row while there is no mirror");
  const b = await bashir.open({ viewport: { width: 1440, height: 900 } });
  await b.openChannel("general", "Benzene");
  // A member's gear opens Guild options, not the settings hub the wizard lives in.
  await b.page.locator("[data-place-head]").getByRole("button", { name: "Guild options" }).first().waitFor();
  assert.equal(await b.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).count(), 0, "a member was offered guild settings");

  step("the owner finds Discord under Data");
  const a = await alice.open({ viewport: { width: 1440, height: 900 } });
  await answer(a.page, {
    DiscordConnectLine: { bridge: bridge.fingerprint, bot: "Concord Bridge", space: SPACE, spaceName: "Benzene", rooms },
  });
  await a.openChannel("general", "Benzene");
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
  const dlg = a.dialog();
  await dlg.waitFor();
  const row = dlg.getByRole("button", { name: /^Discord(?! history)/ }).first();
  await row.waitFor();
  await save(a, "data-group-after", "After: guild settings, Data group, with the new Discord row (owner).");

  step("the wizard, step by step");
  await row.click();
  await dlg.getByText("Mirror your Discord server").waitFor();
  await save(a, "wizard-1-intro", "Wizard opening: what the mirror does, and where it runs.");
  await dlg.getByRole("button", { name: "Get started" }).click();
  await dlg.getByText("Make a bot").waitFor();
  // Masked, but not a password field: no save-password prompt (review 38 N2).
  const field = dlg.getByLabel("Bot token");
  assert.equal(await field.getAttribute("type"), "text", "the token field is a password field");
  assert.equal(await field.getAttribute("autocomplete"), "off", "the token field allows autocomplete");
  await dlg.getByLabel("Bot token").fill("MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.not-a-real-token-only-its-shape-xxxxxx");
  await dlg.getByText("Connected as").waitFor();
  await save(a, "wizard-2-bot", "Step 1: make a bot; the pasted token is checked by the bridge and kept there.");
  await dlg.getByRole("button", { name: "Continue" }).click();
  await dlg.getByText("Add it to your server").waitFor();
  await save(a, "wizard-3-server", "Step 2: add the bot to the server with Concord's invite link, then pick the server.");
  await dlg.getByRole("button", { name: "Continue" }).click();
  await dlg.getByText("Choose channels").waitFor();
  await dlg.locator(".chan").first().waitFor();
  await save(a, "wizard-4-channels", "Step 3: the server's channels, public ones on, private ones off.");
  await dlg.getByRole("button", { name: /^Mirror \d+ channel/ }).click();
  await dlg.getByText("Tell people on Discord").waitFor();
  await dlg.getByText("I've told my members").click();
  await save(a, "wizard-5-start", "Step 4: the notice for Discord, and Start, unlocked once members were told.");

  step("another machine: two commands and one pasted line");
  await a.reload();
  await a.openChannel("general", "Benzene");
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
  await dlg.getByRole("button", { name: /^Discord(?! history)/ }).first().click();
  await dlg.getByRole("radio", { name: /A machine that stays on/ }).click();
  await dlg.getByRole("button", { name: "Get started" }).click();
  await dlg.getByText("Set it up on that machine").waitFor();
  await save(a, "wizard-remote", "The secondary path: set the bridge up on a machine that stays on.");
  await dlg.getByLabel("The line the bridge printed").fill("concord-bridge:eyJ9");
  await dlg.getByRole("button", { name: "Continue" }).click();
  await dlg.getByText("Choose channels").waitFor();
  await dlg.locator(".chan").first().waitFor();
  await dlg.getByRole("button", { name: /^Mirror \d+ channel/ }).click();
  await dlg.getByText("Tell people on Discord").waitFor();
  // The member the pasted line names (review 38 N1).
  await dlg.getByText("becomes this guild's bridge").waitFor();
  assert.match(await dlg.locator(".becomes").innerText(), /Concord Bridge[\s\S]*becomes this guild's bridge/);
  await save(a, "wizard-remote-start", "Another machine, Start step: the notice, and which member becomes the bridge.");

  step("on a phone the wizard says it needs a computer");
  const p = await alice.open({ viewport: "phone" });
  await p.phoneHome();
  await p.openGuild("Benzene");
  await p.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
  await p.dialog().waitFor();
  await p.dialog().getByRole("button", { name: /^Discord(?! history)/ }).first().click();
  await p.page.getByText("This needs a computer").waitFor();
  await save(p, "wizard-phone", "On a phone: the mirror needs a computer; watch and pause from here afterwards.");

  step("the status page, live");
  const general = (g.allChannels.find((c) => c.name === "general") || {}).id;
  const organic = (g.allChannels.find((c) => c.name === "organic") || {}).id;
  const now = Math.floor(Date.now() / 1000);
  await alice.rpc(
    "SetBridgePolicy",
    g.id,
    JSON.stringify({
      bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
      rooms: [
        { channel: general, remote: rooms[0].id, mode: "mirror", local: false, since: now },
        { channel: organic, remote: rooms[1].id, mode: "mirror", local: false, since: now },
      ],
    }),
  );
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, { timeout: 60000, message: "the bridge to hold the policy" });
  await bridge.rpc(
    "E2EPublishBridgeStatus",
    JSON.stringify({
      guild: g.id, instance: "0123456789abcdef", at: now + 1, state: "live", last: now - 12,
      rooms: { [general]: { state: "live", last: now - 12 }, [organic]: { state: "live", last: now - 300 } },
      new: [{ remote: "1401234567890000007", name: "exam-prep", kind: "text" }],
    }),
  );
  await a.reload();
  await a.openChannel("organic", "Benzene", { readOnly: true });
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
  await dlg.getByRole("button", { name: /^Discord(?! history)/ }).first().click();
  await dlg.getByText("Runs on this computer").waitFor({ timeout: 30000 });
  await waitFor(async () => /Mirrored from Discord/.test(await dlg.locator(".titleline").innerText()), { timeout: 30000, message: "the page to read live (Mirrored from Discord)" });
  await save(a, "status", "Status page: live state, where it runs, Pause, channels, new Discord channels, token.");

  step("a member is not shown the mirror once it runs live");
  // Since MIGRATION-DISCORD 2.18 (D1, D8) the mirror's page is the owner's: a
  // member's channel list has no mirror line, and the member's gear opens
  // Guild options, not the settings hub the page lives in.
  await b.reload();
  await b.openChannel("organic", "Benzene", { readOnly: true });
  await b.page.locator("[data-place-head]").getByRole("button", { name: "Guild options" }).first().waitFor();
  assert.equal(await b.page.locator(".bridge-row").count(), 0, "a member was shown the mirror's line");
  assert.equal(await b.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).count(), 0, "a member was offered guild settings");
});
