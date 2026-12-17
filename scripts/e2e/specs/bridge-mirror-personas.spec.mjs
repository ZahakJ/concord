// Mirrored authors are archive authors (docs/DISCORD-BRIDGE.md 15). On a
// guild with an imported Discord archive and a bridge:
//
//  1. Before the owner's table maps anything, a message the bridge mirrors
//     from Grace's Discord account is drawn as a persona of its own.
//  2. The bridge proposes which persona each archive author is; the owner
//     applies it. The same mirrored row is now drawn as the archive's Grace,
//     by her name and portrait, with her archive card.
//  3. Alice links herself to Grace. Grace's archived and mirrored rows now
//     draw Alice's live profile, resolved when the row is drawn: a later
//     change of her profile name, and then of her nickname in the guild,
//     shows on both at once. The name and the picture open her own profile
//     card, with its quiet "Imported as Grace" section.
//  4. A Discord forum the import already made (under its category) is added
//     to the mirror: the owner's device continues the imported forum, found
//     by the Discord id of one of its posts, and makes no second one. A reply
//     mirrored into an imported post is drawn by its Discord author, never
//     by the bridge's account.
//
// The bridge is a peer driven through the e2ehooks test methods. Shots go
// to BRIDGE_SHOTS when it is set: the archived and the mirrored row of one
// author before and after the map, the channel list and the forum.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const SPACE = "1101234567890123456";
const FORUM_REMOTE = "1101234567890888888";
const SHOTS = process.env.BRIDGE_SHOTS || "";

test("a mirrored author is drawn as the archive's, and the import's forum is continued", async ({ world, assert, step, waitFor }) => {
  const [alice, bridge] = await world.peers(2, { names: ["Alice", "Bridge"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  step("Alice imports the export");
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  await waitFor(async () => (await bridge.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "the bridge to have the archive" });
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const generalArc = chron.channels.find((c) => c.name === "general" && c.mapped);
  const postArc = chron.channels.find((c) => c.name === "Crash on start" && c.mapped);
  assert.ok(generalArc && postArc, `the archive holds #general and the help post: ${chron.channels.map((c) => c.name)}`);
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 50);
  const grace = authors.find((a) => a.name === "Grace");
  assert.ok(grace, "Grace is an archive author");

  step("Alice names the bridge for #general");
  const now = () => Math.floor(Date.now() / 1000);
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: generalArc.mapped, remote: generalArc.id, mode: "mirror", local: false, since: now() - 3600 }],
  }));
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the bridge to hold the policy" });

  step("the bridge mirrors a message from Grace's Discord account");
  const pid = "9a".repeat(16);
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid, name: "grace_on_discord" }));
  const said = "Still here, now from Discord.";
  await bridge.rpc("E2ESendMirrored", generalArc.mapped, said,
    JSON.stringify({ net: "discord", mid: "1201234567890123999", pid, name: "grace_on_discord", t: Date.now() - 60000 }), "discord-live-1");
  const row = async () => (await alice.messages(generalArc.mapped)).find((m) => m.content === said);
  await waitFor(async () => (await row())?.mirror?.name, { timeout: 60000, message: "Alice to hold the mirrored row" });
  assert.equal((await row()).mirror.name, "grace_on_discord");
  assert.ok((await row()).mirror.author === undefined, "a persona the table does not map is no archive author");

  const a = await alice.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene", { readOnly: true });
  await a.waitForMessage(said);
  if (SHOTS) {
    fs.mkdirSync(SHOTS, { recursive: true });
    await a.page.mouse.move(5, 5);
    await a.page.waitForTimeout(900);
    await a.page.screenshot({ path: path.join(SHOTS, "rows-before-desktop-dark.png") });
  }

  step("the bridge proposes the map; Alice applies it");
  await bridge.rpc("E2EPublishPersonaMap", g.id, JSON.stringify({
    net: "discord", chronicle: chron.id, seq: 1, complete: true, map: [{ author: grace.index, pid }],
  }));
  await waitFor(async () => (await alice.rpc("MirrorAuthors", g.id))?.proposal, { timeout: 60000, message: "Alice to hold the proposal" });
  const applied = await alice.rpc("MirrorAuthorsApply", g.id);
  assert.ok(applied >= 1, `applied ${applied}`);
  await waitFor(async () => (await row())?.mirror?.author === grace.index, { timeout: 30000, message: "the row to be Grace's" });
  const v = (await row()).mirror;
  assert.equal(v.name, "Grace", "drawn by the archive's name");
  assert.equal(v.remote, "grace_on_discord", "the Discord name kept beside it");
  if (grace.avatar) assert.equal(v.avatar, grace.avatar, "drawn by the archive's portrait");
  const live = a.page.locator(".msg[data-msg-id]", { has: a.page.locator(".body", { hasText: said }) }).last();
  await waitFor(async () => /Grace/.test(await live.locator(".sender").innerText()), { timeout: 20000, message: "the feed to draw Grace" });
  assert.equal(await live.locator(".mirror-mark").count(), 0, "no logo on the row (D1, D8)");
  assert.match(await live.getByTestId("prov-time").getAttribute("aria-label"), /Written in the old guild as Grace, copied by the mirror, not signed by a member/, "the dotted time is the cue");
  await live.locator(".sender").click();
  await a.page.locator(".arc-card").first().waitFor({ timeout: 10000 });
  assert.ok(/Grace/.test(await a.page.locator(".arc-card").first().innerText()), "the archive card opens from the mirrored row");
  await a.page.keyboard.press("Escape");
  if (SHOTS) {
    await a.page.mouse.move(5, 5);
    await a.page.waitForTimeout(900);
    await a.page.screenshot({ path: path.join(SHOTS, "rows-after-desktop-dark.png") });
  }

  step("Alice links herself to Grace: the archived and the mirrored rows draw her live profile");
  const claim = await alice.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "");
  await alice.rpc("ChronicleLinkConfirm", g.id, alice.fingerprint, claim.claimId, "self", "", "");
  await waitFor(async () => (await row())?.mirror?.link?.look, { timeout: 30000, message: "the mirrored row to be linked, with no record of Alice's" });
  const arcRow = a.page.locator(".msg.arc", { has: a.page.locator('[data-testid=prov-time][aria-label*="Written as Grace before"][aria-label*="linked to"]') }).first();
  const liveName = async () => (await live.locator(".sender").innerText()).trim();
  const arcName = async () => ((await arcRow.count()) ? (await arcRow.locator(".arc-sender").innerText()).trim() : "");
  const me0 = (await alice.rpc("Identity"))?.displayName || "Alice";
  await waitFor(async () => (await liveName()) === me0, { timeout: 30000, message: `the mirrored row to read ${me0}` });
  assert.ok(!/· as Grace/.test(await live.innerText()), "the old name is not on the row (D1)");
  assert.match(await live.getByTestId("prov-time").getAttribute("aria-label"), new RegExp(`Written in the old guild as Grace, copied by the mirror, linked to ${me0}`), "it is in the time's label");
  if (await a.page.locator(".arc-card").count()) await a.page.locator(".arc-card-x").first().click();
  await waitFor(async () => (await a.page.locator(".arc-card").count()) === 0, { message: "the earlier archive card closed" });
  await live.locator(".sender").click();
  const section = a.page.getByTestId("persona-section");
  await section.waitFor({ timeout: 10000 });
  assert.equal((await section.getByTestId("persona-open").innerText()).trim(), "Also wrote as Grace", "the profile card carries one line");
  await section.getByTestId("persona-open").click();
  assert.equal(await a.page.locator(".arc-card").count(), 0, "no old-name card for a linked name");
  assert.equal(await section.getByTestId("persona-unlink").count(), 1, "the owner's Unlink is there");
  assert.equal(await section.getByTestId("persona-leave").count(), 1, "her own Leave is there");
  await a.page.keyboard.press("Escape");

  step("Alice renames herself, then takes a nickname: both rows follow at once");
  await alice.rpc("SetProfile", "Alice Prime", "", "", "#e8743b", "", "", "online", "");
  await waitFor(async () => (await liveName()) === "Alice Prime", { timeout: 30000, message: "the mirrored row to follow the profile name" });
  await alice.rpc("SetNickname", g.id, "Al the Chemist");
  await waitFor(async () => (await liveName()) === "Al the Chemist", { timeout: 30000, message: "the mirrored row to follow the nickname" });
  const fresh = (await row()).mirror;
  assert.equal(fresh.name, "Grace", "the core's row still carries the archive's name, never a snapshot of Alice's");
  // The archived rows of Grace, above the live ones.
  await a.page.reload();
  await a.openChannel("general", "Benzene", { readOnly: true });
  await waitFor(async () => (await arcName()) === "Al the Chemist", { timeout: 30000, message: "the archived rows to show the nickname" });
  await alice.rpc("SetNickname", g.id, "");
  await waitFor(async () => (await arcName()) === "Alice Prime", { timeout: 30000, message: "the archived rows to follow the profile name" });
  if (SHOTS) {
    await a.page.mouse.move(5, 5);
    await a.page.waitForTimeout(900);
    await a.page.screenshot({ path: path.join(SHOTS, "rows-linked-live-profile-desktop-dark.png") });
  }

  step("a Discord forum the import made is added to the mirror: the import's forum continues");
  const helpForum = (await alice.rpc("Guilds")).find((x) => x.id === g.id).channels.find((c) => c.name === "help" && c.type === "forum");
  assert.ok(helpForum, "the import made the help forum");
  let at = now();
  await bridge.rpc("E2EPublishBridgeStatus", JSON.stringify({
    guild: g.id, instance: "0123456789abcdef", at, state: "live", last: at - 5,
    rooms: { [generalArc.mapped]: { state: "live", last: at - 5 } },
    new: [{ remote: FORUM_REMOTE, name: "help", kind: "forum", threads: [postArc.id] }],
  }));
  await waitFor(async () => (await alice.rpc("BridgeStatus", g.id))?.new?.length, { timeout: 60000, message: "Alice to hold the new forum" });
  const pol = await alice.rpc("AdoptBridgeRoom", g.id, FORUM_REMOTE, true);
  const room = pol.rooms.find((r) => r.remote === FORUM_REMOTE);
  assert.equal(room?.channel, helpForum.id, "the import's forum is continued, not made again");
  const forums = (await alice.rpc("Guilds")).find((x) => x.id === g.id).channels.filter((c) => c.name === "help");
  assert.equal(forums.length, 1, "one help forum");

  step("a reply mirrored into the imported post is Grace's on the board");
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.rooms?.some((r) => r.remote === FORUM_REMOTE),
    { timeout: 60000, message: "the bridge to hold the forum room" });
  const reply = "A reply from Discord, months later.";
  await bridge.rpc("E2ESendMirrored", postArc.mapped, reply,
    JSON.stringify({ net: "discord", mid: "1201234567890124999", pid, name: "grace_on_discord", t: Date.now() - 30000 }), "discord-live-2");
  await waitFor(async () => (await alice.messages(postArc.mapped)).some((m) => m.content === reply && m.mirror?.name === "Grace"),
    { timeout: 60000, message: "the reply drawn as Grace's" });
  if (SHOTS) {
    await a.page.getByText("help", { exact: true }).first().click();
    await a.page.getByText("Crash on start").first().waitFor({ timeout: 30000 });
    await a.page.mouse.move(5, 5);
    await a.page.waitForTimeout(1200);
    await a.page.screenshot({ path: path.join(SHOTS, "forum-after-desktop-dark.png") });
  }
});
