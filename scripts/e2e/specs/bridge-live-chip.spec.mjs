// The Discord bridge, slice S5 (docs/DISCORD-BRIDGE.md 9.3, 9.4): a mirrored
// channel's header carries the live chip, read from the bridge's signed
// status and its age; its composer is read only; the owner pauses and
// resumes from the Discord page, and every member's chip follows.
//
// The bridge is a peer driven through the e2ehooks test methods
// (internal/bridge/mirror_e2e.go), not a bridge process.
import { test } from "../harness.mjs";

const SPACE = "1101234567890123456";
const REMOTE = "1101234567890999999";

test("the live chip follows the bridge's status and the owner's pause", async ({ world, assert, step, waitFor }) => {
  const [alice, bridge, bashir] = await world.peers(3, { names: ["Alice", "Bridge", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir], channels: ["lounge"] });
  const general = (g.allChannels.find((c) => c.name === "general") || {}).id;
  assert.ok(general, "no #general");

  step("Alice names Bridge for #general");
  const now = () => Math.floor(Date.now() / 1000);
  await alice.rpc(
    "SetBridgePolicy",
    g.id,
    JSON.stringify({
      bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
      rooms: [{ channel: general, remote: REMOTE, mode: "mirror", local: false, since: now() }],
    }),
  );
  for (const p of [bridge, bashir]) {
    await waitFor(async () => (await p.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, {
      timeout: 60000,
      message: `${p.name} to hold the owner's bridge policy`,
    });
  }

  step("Bashir opens #general: no status yet reads as offline, and the composer is read only");
  const b = await bashir.open();
  await b.openChannel("lounge", "Benzene");
  assert.equal(await b.page.locator(".bridge-chip").count(), 0, "#lounge is not mirrored and has a chip");
  await b.page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first().click();
  const chip = b.page.locator(".bridge-chip");
  await waitFor(async () => (await chip.count()) === 1 && /Mirror offline/.test(await chip.innerText()), {
    timeout: 20000,
    message: "the chip to read Mirror offline",
  });
  const strip = b.page.locator(".locked-strip");
  assert.match(await strip.innerText(), /mirrored from Discord/);
  assert.equal(await b.page.locator("form.composer").count(), 0, "a mirror-only channel offered a composer");
  await assert.rejects(bashir.rpc("SendMessage", general, "a modified client writes anyway", "", ""), /mirrored from Discord/);

  step("the bridge publishes a live status; the chip turns live");
  // Each status must be dated after the one before: a second apart.
  let at = now();
  const status = (state, room = {}, extra = {}) => {
    at = Math.max(at + 1, now());
    return JSON.stringify({
      guild: g.id, instance: "0123456789abcdef", at, state, last: at - 12,
      rooms: { [general]: { state, last: at - 12, ...room } },
      ...extra,
    });
  };
  const row = b.page.locator(".bridge-row");
  step("the bridge reports a catch-up in progress; the guild's line counts it");
  await bridge.rpc("E2EPublishBridgeStatus", status("catching-up", { caught: 3200, behind: 14 }));
  await waitFor(async () => /Catching up: 3,214 messages in 1 channel/.test(await row.innerText()), {
    timeout: 60000,
    message: "the guild's line to count the catch-up",
  });
  assert.match(await chip.innerText(), /Catching up: 3,214 messages/);

  step("then live, with a channel made on Discord since");
  await bridge.rpc(
    "E2EPublishBridgeStatus",
    status("live", {}, { new: [{ remote: "1101234567890777771", name: "exam-prep", kind: "text" }] }),
  );
  await waitFor(async () => /Mirrored from Discord/.test(await chip.innerText()), {
    timeout: 60000,
    message: "the chip to read Mirrored from Discord",
  });
  await waitFor(async () => /Mirrored from Discord\s*synced/.test(await row.innerText()), {
    timeout: 20000,
    message: "the guild's line to read live, with when it synced",
  });

  step("Alice pauses from the Discord page; Bashir's chip says paused, then live again on resume");
  const a = await alice.open();
  await a.openChannel("lounge", "Benzene");
  await a.page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first().click();
  await a.page.locator(".bridge-chip").click();

  step("Alice mirrors the new Discord channel; Bashir gets it, read only");
  await a.page.getByRole("button", { name: "Mirror", exact: true }).click();
  await waitFor(async () => (await a.page.locator("[role=dialog] .rows li", { hasText: "exam-prep" }).count()) === 1, {
    timeout: 30000,
    message: "#exam-prep among the mirrored channels",
  });
  await waitFor(async () => (await b.page.locator(".channel", { hasText: "exam-prep" }).count()) === 1, {
    timeout: 60000,
    message: "#exam-prep on Bashir's list",
  });

  const pause = a.page.getByRole("button", { name: "Pause", exact: true });
  await pause.click();
  await a.page.getByRole("button", { name: "Resume", exact: true }).waitFor({ timeout: 15000 });
  await waitFor(async () => /Mirror paused/.test(await chip.innerText()), {
    timeout: 60000,
    message: "Bashir's chip to read Mirror paused",
  });
  assert.equal((await bashir.rpc("BridgePolicy", g.id, "discord")).state, "paused");
  await a.page.getByRole("button", { name: "Resume", exact: true }).click();
  await waitFor(async () => /Mirrored from Discord/.test(await chip.innerText()), {
    timeout: 60000,
    message: "Bashir's chip to read live after the resume",
  });
});
