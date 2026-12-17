// The move record (docs/DISCORD-BRIDGE.md 14.2), end to end, with
// before/after shots. A guild with an archive mirrors #general; Grace's
// Discord account is mapped to her archive name and renamed there, Malik is
// linked to Grace, Sara writes only on Discord. Malik holds Manage guild.
// After the end the owner's Discord page carries the record under the
// wizard, and Malik keeps the page, with the record alone; a plain member
// is refused by the core. SHOTS_OUT is where shots go; SHOTS_TAG=before runs
// the old build, which has neither.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";
import { portraitPNG, FIXTURE_PORTRAITS } from "../fixtures/portrait.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const SPACE = "1101234567890123456";
const MANAGE_GUILD = 1 << 3;

test("move record: what the mirror brought over, for the guild's admins", async ({ world, waitFor, step }) => {
  const [alice, bridge, bashir, nour] = await world.peers(4, { names: ["Avicenna", "Bridge", "Malik", "Nour"] });
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const after = tag === "after";
  const pairs = out ? path.join(out, "pairs") : "";
  const pair = (a, name, caption, region, mark) => pairs && pairClip(a.page, { dir: pairs, name, tag, caption, region, mark });

  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir, nour] });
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

  step("Malik holds Manage guild");
  const role = await alice.rpc("UpsertRole", g.id, "", "Stewards", "#3a8ee0", MANAGE_GUILD, 1);
  await alice.rpc("AssignRole", g.id, bashir.fingerprint, role, true);
  await waitFor(async () => ((await bashir.rpc("Guilds")).find((x) => x.id === g.id)?.myPerms & MANAGE_GUILD) !== 0, { timeout: 60000, message: "Malik's role" });

  step("the mirror runs in #general: Grace (mapped) and Sara write there");
  const now = () => Math.floor(Date.now() / 1000);
  const policy = {
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: general, remote: generalArc.id, mode: "mirror", local: false, since: now() - 5 * 86400 }],
  };
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify(policy));
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the policy" });
  const gracePid = "a1".repeat(16);
  const saraPid = "b2".repeat(16);
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: gracePid, name: "grace_on_discord" }));
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: saraPid, name: "Sara Haddad" }));
  const lines = [
    [gracePid, "grace_on_discord", "Has anyone got the 2019 past paper for organic?"],
    [saraPid, "Sara Haddad", "The ketone goes first: it is more electrophilic."],
    [saraPid, "Sara Haddad", "Protect it if you want the ester to react instead."],
  ];
  // The mirror ran five days: the rows came over across them.
  const ago = [4.5, 2.2, 1.1];
  for (const [i, [pid, name, said]] of lines.entries()) {
    await bridge.rpc("E2ESendMirrored", general, said, JSON.stringify({ net: "discord", mid: `120123456789012300${i}`, pid, name, t: Date.now() - ago[i] * 86400000 }), `discord-${i}`);
  }
  await bridge.rpc("E2EPublishPersonaMap", g.id, JSON.stringify({ net: "discord", chronicle: chron.id, seq: 1, complete: true, map: [{ author: grace.index, pid: gracePid }] }));
  await waitFor(async () => (await alice.rpc("MirrorAuthors", g.id))?.proposal, { timeout: 60000, message: "the proposal" });
  await alice.rpc("MirrorAuthorsApply", g.id);

  step("Malik is linked to Grace");
  const cl = await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "");
  await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === cl.claimId), { message: "the request" });
  await alice.rpc("ChronicleLinkConfirm", g.id, bashir.fingerprint, cl.claimId, "post", `CONCORD-LINK ${cl.code}`, "https://discord.com/channels/@me/1/2");
  for (const p of [alice, bashir]) {
    await waitFor(async () => (await p.messages(general)).filter((m) => m.mirror).length >= 3, { timeout: 60000, message: "the mirrored rows" });
  }

  step("the owner ends the mirror");
  await alice.rpc("EndBridgeMirror", g.id);
  await waitFor(async () => (await bashir.rpc("BridgePolicy", g.id, "discord"))?.state === "off", { timeout: 60000, message: "Malik to hold the end" });

  if (after) {
    step("the core: admins read it, a plain member is refused");
    for (const p of [alice, bashir]) {
      const r = await p.rpc("MoveRecord", g.id);
      assert.equal(r.mirror, true);
      assert.ok(r.ended > 0, "the end is dated");
      const ch = r.channels.find((c) => c.channel === general);
      assert.equal(ch?.messages, 3, `the count on ${p === alice ? "the owner's" : "Malik's"} device`);
      assert.ok(r.claims.some((c) => c.author === grace.index && c.member === bashir.fingerprint), "Grace is Malik");
      const gc = r.claims.find((c) => c.author === grace.index);
      assert.ok(!gc.avatar || gc.avatar.startsWith("data:image/"), "a picture is a data URI or none");
      assert.ok(r.unclaimedTop.some((n) => n.name === "Sara Haddad" && n.messages === 2), "Sara is not linked");
      const rn = r.renames.find((x) => x.author === grace.index);
      assert.deepEqual(rn?.names.map((n) => n.name), ["Grace", "grace_on_discord"], "Grace's names");
      const raw = JSON.stringify(r);
      for (const pid of [gracePid, saraPid]) assert.ok(!raw.includes(pid), "a persona id left the core");
    }
    await assert.rejects(nour.rpc("MoveRecord", g.id), /Manage guild/, "a plain member read the record");
  }

  const openSettings = async (a) => {
    await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  };

  step("the owner's Discord page once ended: the record, desktop and phone, dark and light");
  const views = [
    ["desktop", { viewport: { width: 1280, height: 1500 } }],
    ["phone", { viewport: { width: 390, height: 1700 }, mobile: true }],
  ];
  for (const theme of ["dark", "light"]) {
    for (const [kind, o] of views) {
      const a = await alice.open({ scale: 2, colorScheme: theme, prefs: { theme }, ...o });
      if (kind === "phone") await a.openGuild("Benzene");
      else await a.openChannel("general", "Benzene");
      await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
      await a.dialog().getByText("Discord", { exact: true }).first().click();
      const rec = a.dialog().locator("[data-move-record]");
      await rec.locator("[data-rename]").first().waitFor();
      if (after && theme === "dark" && kind === "desktop") {
        await rec.locator("[data-timeline]").waitFor();
        await rec.locator("[data-claim] .rdot").first().waitFor(); // Malik's Stewards role
      }
      await rec.scrollIntoViewIfNeeded();
      await a.page.mouse.move(2, 2);
      await a.page.waitForTimeout(800);
      await pair(a, `record-${kind}-${theme}`, `The move record on the owner's Discord page, ${kind}, ${theme}. A mirror that ran five days. Before: plain lines. After: a timeline of the five days, a bar per channel, portraits and roles.`, rec, rec);
      await a.close();
    }
  }

  step("Malik, with Manage guild: the guild menu, and the page");
  const b = await bashir.open({ scale: 2 });
  await b.openChannel("general", "Benzene");
  await openSettings(b);
  const dlg = b.dialog();
  const entry = dlg.getByText("Discord", { exact: true });
  const history = dlg.getByText("Imported history", { exact: true });
  await history.scrollIntoViewIfNeeded();
  await b.page.mouse.move(2, 2);
  await b.page.waitForTimeout(600);
  if (after) {
    await entry.click();
    await b.dialog().locator("[data-move-record] [data-unclaimed]").waitFor();
    await b.page.mouse.move(2, 2);
    await b.page.waitForTimeout(600);
    if (out) await b.dialog().screenshot({ path: path.join(out, "admin-discord-page-after.png") });
  }
  await b.close();

  if (pairs && after) await stitchPairs(pairs);
});
