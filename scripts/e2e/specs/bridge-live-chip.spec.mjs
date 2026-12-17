// The Discord bridge, slice S5 (docs/DISCORD-BRIDGE.md 9.3, 9.4), as
// MIGRATION-DISCORD 2.18 draws it: a mirrored channel's header says nothing
// while the copy is healthy and one plain sentence when it is not, read from
// the bridge's signed status and its age; its composer is read only; the
// owner pauses and resumes from the Discord page, and every member's header
// follows.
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

  step("Bashir opens #general: just started, no status yet, the header is calm and the composer is read only");
  const b = await bashir.open();
  await b.openChannel("lounge", "Benzene");
  assert.equal(await b.page.getByTestId("bridge-line").count(), 0, "#lounge is not mirrored and says nothing");
  await b.page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first().click();
  // MIGRATION-DISCORD 2.18: no chip; one plain sentence, only when something
  // is wrong, naming no other service.
  const chip = b.page.getByTestId("bridge-line");
  const said = async () => ((await chip.count()) ? (await chip.innerText()).trim() : "");
  // Connecting: until the bridge's first report the copy is not "offline"
  // or "not started"; the header says nothing at all.
  await b.page.locator(".locked-strip").waitFor({ timeout: 20000 });
  assert.equal(await said(), "", "a mirror that just started reads as offline");
  assert.equal(await b.page.locator(".bridge-chip").count(), 0, "no chip");
  const strip = b.page.locator(".locked-strip");
  assert.match(await strip.innerText(), /The conversation is still on Discord\. This is a live copy\./);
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
  step("the bridge reports a catch-up in progress; the header says so");
  await bridge.rpc("E2EPublishBridgeStatus", status("catching-up", { caught: 3200, behind: 14 }));
  await waitFor(async () => (await said()) === "The copy is catching up.", {
    timeout: 60000,
    message: "the header to say the copy is catching up",
  });
  assert.equal(await b.page.locator(".bridge-row, .ph-bridge").count(), 0, "the channel list's mirror row is the owner's");

  step("then live, with a channel made on Discord since");
  await bridge.rpc(
    "E2EPublishBridgeStatus",
    status("live", {}, { new: [{ remote: "1101234567890777771", name: "exam-prep", kind: "text" }] }),
  );
  await waitFor(async () => (await chip.count()) === 0, {
    timeout: 60000,
    message: "the header to say nothing while the copy is healthy",
  });

  step("Alice pauses from the Discord page; Bashir's header says paused, then nothing again on resume");
  const a = await alice.open();
  await a.openChannel("lounge", "Benzene");
  await a.page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first().click();
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await a.dialog().getByText("Discord", { exact: true }).first().click();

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
  await waitFor(async () => /^Paused by Alice( on \d{1,2} \w+)?\.$/.test(await said()), {
    timeout: 60000,
    message: "Bashir's header to say Alice paused it",
  });
  assert.equal((await bashir.rpc("BridgePolicy", g.id, "discord")).state, "paused");
  assert.match(await b.page.locator(".locked-strip").innerText(), /This copy is paused\./, "the paused strip still said live");
  // The owner keeps his composer while paused, and is told it stays here.
  for (let i = 0; i < 3 && (await a.page.locator("[role=dialog]").count()); i++) await a.page.keyboard.press("Escape");
  const ownerBox = a.page.locator("form.composer textarea.draft");
  await ownerBox.waitFor({ timeout: 15000 });
  assert.equal(await a.page.locator(".locked-strip").count(), 0, "the owner's composer was taken while paused");
  assert.match((await ownerBox.getAttribute("placeholder")) || "", /not sent to Discord/);
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await a.dialog().getByText("Discord", { exact: true }).first().click();
  await a.page.getByRole("button", { name: "Resume", exact: true }).click();
  await waitFor(async () => (await chip.count()) === 0, {
    timeout: 60000,
    message: "Bashir's header to say nothing after the resume",
  });
});
