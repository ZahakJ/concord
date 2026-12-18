// The Discord bridge, slice S6 (docs/DISCORD-BRIDGE.md 3.4, 4.5, 9.3):
// reaction counts from Discord drawn beside members' own under one pill per
// emoji, a pin that follows Discord, a forum offered with its tags, and the
// owner's "Re-check this channel".
//
// The bridge is a peer driven through the e2ehooks test methods. Screenshots
// go to BRIDGE_SHOTS when it is set; BRIDGE_BEFORE=1 runs the same scene on a
// build without S6, for the before half of an A/B pair.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const SPACE = "1101234567890123456";
const REMOTE = "1101234567890999999";
const SHOTS = process.env.BRIDGE_SHOTS || "";
const BEFORE = !!process.env.BRIDGE_BEFORE;

test("Discord's reactions and pins on a mirrored row; a forum offered; Re-check this channel", async ({ world, assert, step, waitFor }) => {
  const [alice, bridge, bashir] = await world.peers(3, { names: ["Alice", "Bridge", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir], channels: ["lounge"] });
  const general = (g.allChannels.find((c) => c.name === "general") || {}).id;
  const now = () => Math.floor(Date.now() / 1000);
  await alice.rpc(
    "SetBridgePolicy",
    g.id,
    JSON.stringify({
      bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
      rooms: [{ channel: general, remote: REMOTE, mode: "mirror", local: false, since: now() - 3600 }],
    }),
  );
  for (const p of [bridge, bashir]) {
    await waitFor(async () => (await p.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, {
      timeout: 60000,
      message: `${p.name} to hold the owner's bridge policy`,
    });
  }

  step("the bridge mirrors two messages; Alice and Bashir react to the first");
  const malik = "a1".repeat(16);
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: malik, name: "Malikovnikov's Rule" }));
  const t0 = Date.now() - 5 * 60 * 1000;
  const texts = [
    "Problem set 7 is up. The Grignard questions are the ones to start early.",
    "Office hours move to Thursday 16:00 this week.",
  ];
  const sent = [];
  for (const [i, text] of texts.entries()) {
    const mid = String(1201234567890123001n + BigInt(i));
    sent.push(
      await bridge.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid, pid: malik, name: "Malikovnikov's Rule", t: t0 + i * 40000 }), `discord-${mid}`),
    );
  }
  for (const p of [alice, bashir]) {
    await waitFor(async () => (await p.messages(general)).filter((m) => m.mirror?.name).length === 2, {
      timeout: 60000,
      message: `${p.name} to hold the mirrored rows`,
    });
  }
  await alice.rpc("ToggleReaction", general, sent[0].id, "🔥");
  await bashir.rpc("ToggleReaction", general, sent[0].id, "🔥");

  if (!BEFORE) {
    step("the bridge sends Discord's counts and the pin");
    await bridge.rpc("E2ESendMirrorTally", general, sent[0].id, JSON.stringify({ counts: { "🔥": 4, "👍": 12, "😂": 3 }, pin: true }), "tally-1");
    for (const p of [alice, bashir]) {
      await waitFor(
        async () => {
          const m = (await p.messages(general)).find((x) => x.id === sent[0].id);
          return m?.mirror?.tally?.["👍"] === 12 && m.pinned && (m.reactions?.["🔥"] || []).length === 2;
        },
        { timeout: 60000, message: `${p.name} to hold the tally and the pin` },
      );
    }
    // A member cannot send one.
    await assert.rejects(bashir.rpc("E2ESendMirrorTally", general, sent[0].id, JSON.stringify({ counts: { "👍": 99 } }), "x"), /bridge/);
  }

  step("Bashir sees one pill per emoji, Discord's count and his own together");
  const b = await bashir.open();
  await b.openChannel("lounge", "Benzene");
  await b.page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first().click();
  await b.waitForMessage(texts[1]);
  const row = b.page.locator(".msg[data-msg-id]", { has: b.page.locator(".body", { hasText: texts[0] }) }).last();
  // Emoji are drawn as pictures; members' come first, then Discord's alone.
  const fire = row.locator(".reaction").first();
  await waitFor(async () => (await fire.count()) === 1 && (await fire.locator(".rcount").innerText()).trim() === (BEFORE ? "2" : "6"), {
    timeout: 30000,
    message: "the 🔥 pill's count",
  });
  if (!BEFORE) {
    assert.equal((await row.locator(".reaction").nth(1).locator(".rcount").innerText()).trim(), "12");
    assert.match(await fire.getAttribute("aria-label"), /4 on Discord, and You and Alice here|4 on Discord, and Alice and You here/);
  }
  await fire.hover();
  await b.page.waitForTimeout(700);
  if (SHOTS) {
    fs.mkdirSync(SHOTS, { recursive: true });
    await b.page.screenshot({ path: path.join(SHOTS, "desktop-dark-tally.png") });
  }

  step("the bridge reports a forum made on Discord; Alice opens the Discord page and re-checks #general");
  await bridge.rpc(
    "E2EPublishBridgeStatus",
    JSON.stringify({
      guild: g.id, instance: "0123456789abcdef", at: now(), state: "live", last: now() - 20,
      rooms: { [general]: { state: "live", last: now() - 20 } },
      // A build without S6 refuses a status that names a forum.
      new: [
        { remote: "1101234567890777771", name: "exam-prep", kind: "text" },
        ...(BEFORE ? [] : [{ remote: "1101234567890777772", name: "help", kind: "forum", tags: ["Bug", "Idea", "Question"] }]),
      ],
    }),
  );
  const a = await alice.open();
  await a.openChannel("lounge", "Benzene");
  await a.page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first().click();
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await a.dialog().getByText("Discord", { exact: true }).first().click();
  const dialog = a.page.locator("[role=dialog]");
  await dialog.locator("h3", { hasText: "Channels" }).waitFor({ timeout: 20000 });
  if (!BEFORE) {
    await waitFor(async () => (await dialog.locator(".rows li", { hasText: "help" }).count()) === 1, {
      timeout: 60000,
      message: "the forum among the new channels",
    });
    assert.match(await dialog.locator(".rows li", { hasText: "help" }).innerText(), /Forum · 3 tags/);
    await dialog.getByRole("button", { name: "Re-check…" }).click();
    await dialog.getByRole("button", { name: "Re-check", exact: true }).waitFor({ timeout: 10000 });
  }
  await a.page.waitForTimeout(500);
  if (SHOTS) await a.page.screenshot({ path: path.join(SHOTS, "desktop-dark-page.png") });
  if (!BEFORE) {
    // The app's own picker, not a native select: every channel by default,
    // and how far back as a menu.
    await dialog.getByRole("button", { name: /^How far back/ }).click();
    await a.page.getByRole("menuitem", { name: "the last 3 months" }).or(a.page.locator(".menu-item", { hasText: "the last 3 months" })).first().click();
    await dialog.getByRole("button", { name: "Re-check", exact: true }).click();
    await waitFor(
      async () => {
        const r = (await bridge.rpc("BridgePolicy", g.id, "discord"))?.rooms?.[0];
        return r?.recheckAt > 0 && r.recheckAt - r.recheck === 90 * 86400;
      },
      { timeout: 60000, message: "the bridge to hold the re-check" },
    );
    await dialog.locator(".rows li", { hasText: "Re-check asked" }).waitFor({ timeout: 20000 });
    await assert.rejects(bashir.rpc("RecheckBridgeRoom", g.id, general, 7), /owner/);
    if (SHOTS) await a.page.screenshot({ path: path.join(SHOTS, "desktop-dark-page-asked.png") });
  }

  if (SHOTS) {
    for (const [label, opts] of [
      ["desktop-light-tally", { prefs: { theme: "light" } }],
      ["phone-light-tally", { viewport: "phone", prefs: { theme: "light" } }],
    ]) {
      const v = await bashir.open(opts);
      await v.openChannel("general", "Benzene", { readOnly: true });
      await v.settled();
      await v.waitForMessage(texts[1]);
      if (!opts.viewport) {
        const r = v.page.locator(".msg[data-msg-id]", { has: v.page.locator(".body", { hasText: texts[0] }) }).last();
        await r.locator(".reaction").first().hover();
      }
      await v.page.waitForTimeout(800);
      await v.page.screenshot({ path: path.join(SHOTS, `${label}.png`) });
      await v.close?.();
    }
  }
});
