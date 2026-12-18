// Ending the Discord mirror (docs/DISCORD-BRIDGE.md 14.1): the owner ends it
// from the Discord page with one confirm; every member's channel then reads
// as a plain channel, with no state line and an ordinary composer, and the
// owner's page leads with the move record and offers to connect again. A
// mirrored row keeps its author and its dotted time.
//
// The bridge is a peer driven through the e2ehooks test methods
// (internal/bridge/mirror_e2e.go), not a bridge process.
import { test } from "../harness.mjs";

const SPACE = "1101234567890123456";
const REMOTE = "1101234567890999999";

test("the owner ends the mirror and the guild reads as a plain guild", async ({ world, assert, step, waitFor }) => {
  const [alice, bridge, bashir] = await world.peers(3, { names: ["Alice", "Bridge", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir], channels: ["lounge"] });
  const general = (g.allChannels.find((c) => c.name === "general") || {}).id;
  assert.ok(general, "no #general");

  step("Alice mirrors #general; the bridge copies one message");
  const now = () => Math.floor(Date.now() / 1000);
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: general, remote: REMOTE, mode: "mirror", local: false, since: now() - 3600 }], // past "Connecting…": the header speaks
  }));
  for (const p of [bridge, bashir]) {
    await waitFor(async () => (await p.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, { timeout: 60000, message: `${p.name} to hold the policy` });
  }
  const said = "Office hours move to Thursday this week.";
  await bridge.rpc("E2ESendMirrored", general, said, JSON.stringify({ net: "discord", mid: "1201234567890123001", pid: "b2".repeat(16), name: "Sara Haddad", t: Date.now() - 1000 }), "discord-1");

  const b = await bashir.open();
  await b.openChannel("general", "Benzene", { readOnly: true });
  await b.waitForMessage(said);
  const line = b.page.getByTestId("bridge-line");
  await waitFor(async () => (await line.count()) === 1, { timeout: 20000, message: "Bashir's header to speak of the copy" });

  step("pausing cannot reach the end");
  await assert.rejects(alice.rpc("SetBridgeState", g.id, "off"), /paused or on/);

  step("Alice ends it from the Discord page, after one confirm");
  const a = await alice.open();
  await a.openChannel("lounge", "Benzene");
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await a.dialog().getByText("Discord", { exact: true }).first().click();
  const dlg = a.dialog();
  await dlg.getByRole("button", { name: "End the mirror…" }).click();
  await dlg.getByRole("button", { name: "Cancel", exact: true }).click();
  assert.equal(await dlg.locator("[data-end-mirror]").count(), 0, "Cancel closes the confirm");
  assert.equal((await alice.rpc("BridgePolicy", g.id, "discord")).state, "on", "Cancel ends nothing");
  await dlg.getByRole("button", { name: "End the mirror…" }).click();
  await dlg.getByRole("button", { name: "End the mirror", exact: true }).click();
  await waitFor(async () => (await alice.rpc("BridgePolicy", g.id, "discord"))?.state === "off", { timeout: 30000, message: "the off edition" });
  // The page leads with the move record; connecting again is a quiet link.
  await dlg.locator("[data-move-record].lead").waitFor({ timeout: 15000 });
  assert.equal(await dlg.getByRole("button", { name: "Get started" }).count(), 0, "the wizard led the ended page");
  await dlg.getByRole("button", { name: "Connect Discord again…" }).waitFor();
  assert.equal(await dlg.getByRole("button", { name: "Pause", exact: true }).count(), 0, "the dead mirror's controls are gone");

  step("Bashir's #general is a plain channel: no line, an ordinary composer, the copied row kept");
  for (const p of [bridge, bashir]) {
    await waitFor(async () => (await p.rpc("BridgePolicy", g.id, "discord"))?.state === "off", { timeout: 60000, message: `${p.name} to hold the end` });
  }
  await b.reload();
  await b.openChannel("general", "Benzene");
  await b.waitForMessage(said);
  await waitFor(async () => (await line.count()) === 0, { timeout: 20000, message: "Bashir's header to say nothing" });
  assert.equal(await b.page.locator(".locked-strip").count(), 0, "the read-only strip is gone");
  const row = (await bashir.messages(general)).find((m) => m.content === said);
  assert.equal(row?.mirror?.name, "Sara Haddad", "the copied row lost its author");
  assert.ok((await b.page.locator(".prov-time").count()) > 0, "the copied row lost its dotted time");
  await b.send("Thanks, see you Thursday.");
  await b.waitForMessage("Thanks, see you Thursday.");

  step("the owner's channel list has no mirror line");
  await a.page.keyboard.press("Escape");
  assert.equal(await a.page.locator(".bridge-row, .ph-bridge").count(), 0, "the owner's mirror line outlived the mirror");
});
