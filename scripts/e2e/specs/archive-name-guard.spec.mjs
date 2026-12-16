// The name guard (docs/MIGRATION-DISCORD.md 2.16). On a guild with an
// imported Discord archive, a member whose profile name is an archived
// author's that nobody has linked (Grace) is drawn, on every peer, with four
// characters of the account's fingerprint after the name: on the row, in the
// roster, and on the card, which says in words whom the member is not. The
// owner and the other member are drawn plainly, and a nickname that would
// collide is refused with its reason.
//
// Shots go to MIG_SHOTS when it is set, named with MIG_PHASE ("before" or
// "after"); with MIG_PHASE=before the guard's assertions are skipped, so the
// same spec shoots a build that has no guard.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const SHOTS = process.env.MIG_SHOTS || "";
const PHASE = process.env.MIG_PHASE || "after";
const before = PHASE === "before";

async function snap(app, name, { still = false } = {}) {
  if (!SHOTS) return;
  fs.mkdirSync(SHOTS, { recursive: true });
  if (!still) await app.page.mouse.move(5, 5);
  await app.page.waitForTimeout(700);
  await app.page.screenshot({ path: path.join(SHOTS, `${name}-${PHASE}.png`) });
}

test("a newcomer who takes an archive name is drawn with the mark on every peer", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir, grace] = await world.peers(3, { names: ["Alice", "Bashir", "Grace"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir, grace] });
  const general = g.allChannels[0];
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  step("Alice imports the export; every member gets the archive");
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  for (const p of [bashir, grace]) {
    await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: `${p.name} to have the archive` });
  }
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 50);
  const archived = authors.find((a) => a.name === "Grace");
  assert.ok(archived && !archived.link, "Grace is an archived author nobody has linked");

  step("the newcomer called Grace speaks in #general");
  const said = "Hello, I am new here.";
  await grace.rpc("SendMessage", general.id, said, "", "");
  const mark = grace.fingerprint.slice(0, 4);

  if (!before) {
    step("every peer's roster carries the guard for Grace's account, and only hers");
    for (const p of [alice, bashir, grace]) {
      await waitFor(async () => {
        const ms = (await p.rpc("Members", g.id)) || [];
        const gm = ms.find((m) => m.fingerprint === grace.fingerprint);
        return gm?.guard?.mark === mark && gm.guard.kind === "archive" && gm.guard.name === "Grace" && gm.guard.author === archived.index;
      }, { timeout: 60000, message: `${p.name} to draw Grace's account with the mark` });
      const ms = await p.rpc("Members", g.id);
      for (const plain of [alice, bashir]) {
        assert.ok(!ms.find((m) => m.fingerprint === plain.fingerprint)?.guard, `${p.name} draws ${plain.name} plainly`);
      }
    }

    step("a nickname that would collide is refused with its reason");
    let why = "";
    try {
      await bashir.rpc("SetNickname", g.id, "ＡＤＡ");
    } catch (e) {
      why = String(e?.message || e);
    }
    assert.ok(/history/.test(why), `the nickname was refused with the reason: ${why}`);
    const clash = await bashir.rpc("NameClash", g.id, "", "Gr​ace");
    assert.equal(clash?.kind, "archive", "a zero-width variant collides");
  }

  step("each peer draws the mark on the row and in the roster");
  const apps = {};
  for (const p of [alice, bashir, grace]) {
    const app = await p.open({ viewport: "desktop" });
    apps[p.name] = app;
    await app.openChannel("general", "Benzene");
    await app.waitForMessage(said);
    if (before) continue;
    const row = app.page.locator(".msg[data-msg-id]", { has: app.page.locator(".body", { hasText: said }) }).last();
    await waitFor(async () => (await row.locator("[data-testid=name-mark]").count()) === 1, { timeout: 20000, message: `${p.name}'s row to draw the mark` });
    assert.equal((await row.locator("[data-testid=name-mark]").innerText()).trim(), mark, `${p.name} draws the fingerprint characters`);
    const roster = app.page.locator("aside.panel .member", { hasText: "Grace" });
    if (await roster.count()) {
      await waitFor(async () => (await roster.first().locator("[data-testid=name-mark]").count()) === 1, { timeout: 20000, message: `${p.name}'s roster to draw the mark` });
    }
    for (const plain of ["Alice", "Bashir"]) {
      const r = app.page.locator("aside.panel .member", { hasText: plain });
      if (await r.count()) assert.equal(await r.first().locator("[data-testid=name-mark]").count(), 0, `${plain} is drawn plainly in ${p.name}'s roster`);
    }
  }
  const a = apps.Alice;
  await snap(a, "row-and-roster-desktop-dark");

  step("the card says whom the member is not");
  const row = a.page.locator(".msg[data-msg-id]", { has: a.page.locator(".body", { hasText: said }) }).last();
  await row.locator(".sender").click();
  await a.page.waitForTimeout(500);
  if (!before) {
    const line = a.page.getByTestId("guard-line");
    await line.waitFor({ timeout: 10000 });
    assert.equal((await line.innerText()).trim(), "Not the Grace who wrote here before the move.");
  }
  await snap(a, "profile-card-desktop-dark");
  await a.prefs({ theme: "light" });
  await a.page.waitForTimeout(400);
  await snap(a, "profile-card-desktop-light");
  await a.page.keyboard.press("Escape");
  await a.prefs({ theme: "dark" });

  step("Bashir tries Ada as a nickname from his card");
  const b = apps.Bashir;
  await b.page.locator("aside.panel .member", { hasText: "Bashir" }).first().click();
  const pop = b.page.locator(".pop-wrap").first();
  await pop.waitFor({ timeout: 10000 });
  await pop.getByRole("button", { name: "More options" }).click();
  await b.page.getByText(/Set guild nickname|Change guild nickname/).first().click();
  await b.page.getByLabel("Nickname for this guild").fill("Ada");
  if (!before) {
    await b.page.getByTestId("nick-why").waitFor({ timeout: 10000 });
    assert.ok(/history/.test(await b.page.getByTestId("nick-why").innerText()), "the field gives the reason");
    assert.ok(await pop.locator(".nick-save").isDisabled(), "Save waits for a name that is not refused");
  }
  await b.page.waitForTimeout(400);
  await snap(b, "nickname-refused-desktop-dark", { still: true });
  await b.page.keyboard.press("Escape");

  step("with a bridge named, the owner's Mirrored authors section has no auto-confirm switch");
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const generalArc = chron.channels.find((c) => c.name === "general" && c.mapped);
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bashir.fingerprint, net: "discord", space: "1101234567890123456", spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: generalArc.mapped, remote: generalArc.id, mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
  }));
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await a.dialog().getByText("Migration", { exact: true }).first().click();
  const sec = a.page.getByTestId("mirror-authors");
  await sec.waitFor({ timeout: 15000 });
  await sec.scrollIntoViewIfNeeded();
  if (!before) assert.equal(await a.page.getByTestId("auto-confirm").count(), 0, "the switch is gone");
  await snap(a, "migration-mirror-section-desktop-dark");
});
