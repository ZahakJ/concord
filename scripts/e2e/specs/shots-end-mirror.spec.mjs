// Before/after shots of ending the Discord mirror (docs/DISCORD-BRIDGE.md
// 14.1). Before: the build without the action, where the owner could only
// pause (and the core's "off" edition, signed by hand, still drew a chip, the
// seam and the link's line). After: the owner ends it from the Discord page
// and the guild reads as a plain guild with its history. Each surface is
// cropped at 2x, outlined and stitched Before | After (shots-pair.mjs).
// SHOTS_OUT is where they go; SHOTS_TAG=before runs the old build.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";
import { portraitPNG, FIXTURE_PORTRAITS } from "../fixtures/portrait.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const SPACE = "1101234567890123456";

test("shots: a guild whose mirror has ended", async ({ world, waitFor, step }) => {
  const [alice, bridge, bashir] = await world.peers(3, { names: ["Avicenna", "Bridge", "Malik"] });
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const after = tag === "after";
  const pairs = out ? path.join(out, "pairs") : "";
  const pair = (a, name, caption, region, mark) => pairs && pairClip(a.page, { dir: pairs, name, tag, caption, region, mark });

  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });
  // Faces for the pictured authors, where the fixture has flat test squares.
  for (const [f, c] of Object.entries(FIXTURE_PORTRAITS)) fs.writeFileSync(path.join(dir, "assets", f), portraitPNG(c));
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 120000, message: "the import" });
  for (const p of [bridge, bashir]) await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "the archive" });
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const generalArc = chron.channels.find((c) => c.name === "general" && c.mapped);
  const general = generalArc.mapped;
  const grace = (await alice.rpc("ChronicleAuthors", g.id, "", 50)).find((a) => a.name === "Grace");

  step("Malik is linked to Grace");
  const cl = await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "");
  await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === cl.claimId), { message: "the request" });
  await alice.rpc("ChronicleLinkConfirm", g.id, bashir.fingerprint, cl.claimId, "post", `CONCORD-LINK ${cl.code}`, "https://discord.com/channels/@me/1/2");

  step("the mirror runs in #general, and Sara writes there");
  const now = () => Math.floor(Date.now() / 1000);
  const policy = {
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: general, remote: generalArc.id, mode: "mirror", local: false, since: now() - 3600 }],
  };
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify(policy));
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the policy" });
  const saraPid = "b2".repeat(16);
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: saraPid, name: "Sara Haddad" }));
  const said = "The ketone goes first: it is more electrophilic. Protect it if you want the ester to react instead.";
  await bridge.rpc("E2ESendMirrored", general, said, JSON.stringify({ net: "discord", mid: "1201234567890123001", pid: saraPid, name: "Sara Haddad", t: Date.now() - 100 }), "discord-1");
  await bridge.rpc("E2EPublishBridgeStatus", JSON.stringify({ guild: g.id, instance: "0123456789abcdef", at: now(), state: "live", last: now() - 12, rooms: { [general]: { state: "live", last: now() - 12 } } }));
  await waitFor(async () => (await bashir.messages(general)).some((m) => m.content === said && m.mirror), { timeout: 60000, message: "the mirrored row" });

  const openDiscord = async (a) => {
    await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
    await a.dialog().getByText("Discord", { exact: true }).first().click();
  };

  step("the owner's Discord page: the actions it offers");
  const a = await alice.open({ scale: 2 });
  await a.openChannel("general", "Benzene", { readOnly: true });
  await openDiscord(a);
  const dlg = a.dialog();
  const pause = dlg.getByRole("button", { name: "Pause", exact: true });
  await pause.waitFor();
  // The page from its head to its last row: Pause before; End the mirror
  // under it after. The confirm's text is left out; the row is the change.
  const endRow = dlg.locator(".setting", { hasText: "End the mirror" });
  const lastRow = after ? endRow : dlg.locator(".setting").last();
  await lastRow.scrollIntoViewIfNeeded();
  await a.page.mouse.move(2, 2);
  await a.page.waitForTimeout(500);
  await pair(a, "discord-page-actions", "The owner's Discord page. Before, Pause was the only way to stop the mirror; after, a last row, End the mirror, which asks once.",
    [pause, dlg.locator(".setting")], after ? endRow : pause);
  if (after) {
    await dlg.getByRole("button", { name: "End the mirror…" }).click();
    await dlg.getByRole("button", { name: "End the mirror", exact: true }).waitFor();
  }

  step(after ? "the owner ends the mirror" : "the owner pauses, the only stop the old build offers");
  if (after) {
    await dlg.getByRole("button", { name: "End the mirror", exact: true }).click();
  } else {
    await alice.rpc("SetBridgeState", g.id, "paused");
  }
  await waitFor(async () => {
    const st = (await bashir.rpc("BridgePolicy", g.id, "discord"))?.state;
    return after ? st === "off" : st === "paused";
  }, { timeout: 60000, message: "Malik to hold the new edition" });
  await a.close();

  const b = await bashir.open({ scale: 2 });
  await b.openChannel("general", "Benzene", { readOnly: !after });
  await b.waitForMessage(said);
  await b.page.mouse.move(2, 2);
  await b.page.waitForTimeout(800);
  await pair(b, "channel-header", "A member's header in #general: paused (before) and ended (after).", b.page.locator(".chat-head"), b.page.getByTestId("bridge-line"));
  await pair(b, "channel-composer", "A member's composer: a read-only live copy while paused (before); an ordinary composer once ended (after).",
    [b.page.locator(".locked-strip"), b.page.locator("form.composer")], [b.page.locator(".locked-strip"), b.page.locator("form.composer")]);
  await b.close();

  if (!after) {
    step("the old build: the off edition signed by hand, as the core allowed");
    await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({ ...policy, state: "off" }));
    await waitFor(async () => (await bashir.rpc("BridgePolicy", g.id, "discord"))?.state === "off", { timeout: 60000, message: "the off edition" });
  }

  step("the ended guild: the feed, the owner's channel list and Discord page");
  const c = await bashir.open({ scale: 2 });
  await c.openChannel("general", "Benzene");
  await c.waitForMessage(said);
  const sara = c.page.locator(".msg[data-msg-id]", { has: c.page.locator(".body", { hasText: said }) }).last();
  await c.page.locator(".arc-divider").first().scrollIntoViewIfNeeded().catch(() => {});
  await sara.scrollIntoViewIfNeeded();
  await c.page.mouse.move(2, 2);
  await c.page.waitForTimeout(800);
  const seam = c.page.getByTestId("arc-seam");
  const note = c.page.getByTestId("link-note");
  // From the foot of the last archived row (its picture left out) to Sara's
  // mirrored row: where the archive meets the mirror.
  const arcBox = await c.page.locator(".msg.arc").last().boundingBox();
  const from = { x: arcBox.x, y: arcBox.y + arcBox.height + 14, width: arcBox.width, height: 2 };
  const fromLoc = { count: async () => 1, nth: () => ({ boundingBox: async () => from }) };
  const time = sara.getByTestId("prov-time");
  await pair(c, "feed-ended", "#general once the mirror ended, where the archive meets the mirror. Before: the seam (Moved here on…) and the link's line. After: the rows run on; Sara's mirrored row keeps only its dotted time.",
    [fromLoc, sara], after ? time : [seam, note]);
  await c.close();

  const d = await alice.open({ scale: 2 });
  await d.openChannel("general", "Benzene");
  await d.page.mouse.move(2, 2);
  await d.page.waitForTimeout(800);
  const row = d.page.locator(".bridge-row");
  await pair(d, "owner-channel-list", "The owner's channel list once ended: the Mirror ended line (before) is gone (after).", [d.page.locator(".channel").first(), d.page.locator(".channel").last(), row], row);
  await openDiscord(d);
  await d.page.mouse.move(2, 2);
  await d.page.waitForTimeout(800);
  await pair(d, "discord-page-ended", "The owner's Discord page once ended: before, the dead mirror's state and channels; after, it offers to connect, as for a guild that never mirrored.", d.dialog(), d.dialog());
  await d.close();

  if (pairs && after) await stitchPairs(pairs);
});
