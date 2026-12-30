// The clean row (docs/MIGRATION-DISCORD.md 2.18, decision D1). A
// brought-over row, archived or mirrored, carries one mark: its time,
// underlined in dots, on every head line, in every state of its name's link
// and under every theme. Behind it, and in the time's accessible label, is
// the old name. A signed row never groups with a brought-over one. Away from
// the channel, a search hit and a pin carry the full byline. No public
// surface draws a link the rows do not draw.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const { PACKS } = await import(path.join(repo, "frontend/src/lib/packs.js"));
const SPACE = "1101234567890123456";

test("every brought-over head line carries the dotted time; groups break on provenance; bylines come back away from the channel", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bridge, bashir, chen] = await world.peers(4, { names: ["Alice", "Bridge", "Bashir", "Chen"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir, chen] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", dir], { cwd: repo, stdio: "ignore" });

  step("Alice imports the export");
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 120000, message: "the import to finish" });
  for (const p of [bridge, bashir, chen]) {
    await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: `${p.name} to have the archive` });
  }
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const general = chron.channels.find((c) => c.name === "general" && c.mapped).mapped;
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 50);
  const by = Object.fromEntries(authors.map((a) => [a.name, a]));
  assert.ok(by.Ada && by.Grace && by.linus && by.Barbara, `authors: ${authors.map((a) => a.name)}`);

  step("four link states: Ada is Alice's own, Grace is Bashir's, linus is asked for, Barbara was unlinked");
  const own = await alice.rpc("ChronicleLinkClaim", g.id, chron.id, by.Ada.index, "");
  await alice.rpc("ChronicleLinkConfirm", g.id, alice.fingerprint, own.claimId, "self", "", "");
  const gr = await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, by.Grace.index, "");
  await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === gr.claimId), { message: "Bashir's request" });
  await alice.rpc("ChronicleLinkConfirm", g.id, bashir.fingerprint, gr.claimId, "word", "", "");
  const br = await chen.rpc("ChronicleLinkClaim", g.id, chron.id, by.Barbara.index, "");
  await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === br.claimId), { message: "Chen's request" });
  await alice.rpc("ChronicleLinkConfirm", g.id, chen.fingerprint, br.claimId, "word", "", "");
  await alice.rpc("ChronicleLinkRemove", g.id, by.Barbara.index);
  await chen.rpc("ChronicleLinkClaim", g.id, chron.id, by.linus.index, "");
  await waitFor(async () => {
    const l = (await chen.rpc("ChronicleLinks", g.id)) || [];
    return l.length === 2 && l.every((x) => x.look);
  }, { timeout: 60000, message: "Chen to hold the two drawn links" });

  step("the mirror: #general is two-way; Grace's old account and Sara, whom nobody holds, write there");
  const now = () => Math.floor(Date.now() / 1000);
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: general, remote: "1100000000000000101", mode: "twoway", local: true, since: now() - 3600 }],
  }));
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the bridge to hold the policy" });
  const gracePid = "9a".repeat(16);
  const saraPid = "b2".repeat(16);
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: gracePid, name: "grace_on_discord" }));
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: saraPid, name: "Sara Haddad" }));
  await bridge.rpc("E2EPublishPersonaMap", g.id, JSON.stringify({ net: "discord", chronicle: chron.id, seq: 1, complete: true, map: [{ author: by.Grace.index, pid: gracePid }] }));
  await waitFor(async () => (await alice.rpc("MirrorAuthors", g.id))?.proposal, { timeout: 60000, message: "Alice to hold the proposal" });
  await alice.rpc("MirrorAuthorsApply", g.id);

  // In a two-way channel a member's signed and mirrored messages alternate:
  // Bashir writes here, his old account writes there, he writes here again,
  // within a minute.
  await bashir.send(general, "signed one: the ketone goes first");
  await new Promise((r) => setTimeout(r, 400));
  let mid = 1201234567890123000n;
  const mirror = async (pid, name, text, dt) => {
    mid += 1n;
    // Written there now, between Bashir's two lines here.
    void dt;
    await bridge.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: String(mid), pid, name, t: Date.now() - 200 }), `discord-${mid}`);
    await new Promise((r) => setTimeout(r, 400));
  };
  await mirror(gracePid, "grace_on_discord", "mirrored one: protect it first", 20_000);
  await mirror(saraPid, "Sara Haddad", "mirrored two: problem set seven this afternoon", 25_000);
  await bashir.send(general, "signed two: thanks");
  for (const p of [chen, bashir]) {
    await waitFor(async () => {
      const ms = await p.messages(general);
      return ms.some((m) => m.content.startsWith("mirrored two") && m.mirror?.name) && ms.some((m) => m.content.startsWith("mirrored one") && m.mirror?.link?.look);
    }, { timeout: 60000, message: `${p.name} to hold the mirrored rows, Grace's drawn as Bashir` });
  }

  const c = await chen.open({ viewport: "desktop" });
  await c.openChannel("general", "Benzene");
  await c.waitForMessage("signed two");
  const rowOf = (text) => c.page.locator(".msg[data-msg-id]", { has: c.page.locator(".body", { hasText: text }) }).last();

  step("a signed row never groups with a brought-over one");
  for (const text of ["signed one", "mirrored one", "mirrored two", "signed two"]) {
    assert.equal(await rowOf(text).locator(".msg-head .sender").count(), 1, `"${text}" wears its own head line`);
  }
  assert.equal((await rowOf("mirrored one").locator(".sender").innerText()).trim(), "Bashir", "Grace's old account is drawn as Bashir");
  assert.equal(await rowOf("signed one").getByTestId("prov-time").count(), 0, "a signed row has a plain time");
  assert.equal(await rowOf("signed two").getByTestId("prov-time").count(), 0);

  step("a brought-over row offers no reaction of its own; Reply stays");
  await rowOf("mirrored one").locator(".body").hover();
  const tools = rowOf("mirrored one").locator(".msg-actions");
  await tools.getByRole("button", { name: "Reply" }).waitFor();
  assert.equal(await tools.locator('[aria-label^="React "], [aria-label="Add reaction"]').count(), 0, "no reaction on a mirrored row");
  await rowOf("signed two").locator(".body").hover();
  assert.ok((await rowOf("signed two").locator('.msg-actions [aria-label="Add reaction"]').count()) === 1, "a signed row keeps them");
  await c.page.mouse.move(2, 2);

  step("the mark is on every head line of every brought-over row, and the old name is in its label");
  const audit = async (label) => {
    const out = await c.page.evaluate(() => {
      const heads = [...document.querySelectorAll(".msg.arc .msg-head"), ...[...document.querySelectorAll(".msg[data-msg-id] .msg-head")].filter((h) => h.querySelector(".mirror-sender"))];
      return heads.map((h) => {
        const t = h.querySelector("[data-testid=prov-time]");
        const cs = t ? getComputedStyle(t) : null;
        return {
          name: h.querySelector(".sender")?.textContent.trim() || "",
          dotted: !!cs && cs.textDecorationStyle === "dotted" && cs.textDecorationLine.includes("underline") && cs.display !== "none" && cs.visibility !== "hidden",
          label: t?.getAttribute("aria-label") || "",
          imported: !!h.querySelector(".imported, .imported-as, .arc-linkmark, .mirror-mark"),
        };
      });
    });
    assert.ok(out.length >= 4, `${label}: brought-over head lines on screen: ${out.length}`);
    for (const h of out) {
      assert.ok(h.dotted, `${label}: ${h.name}'s time is dotted`);
      assert.ok(!h.imported, `${label}: nothing else marks ${h.name}'s row`);
      assert.match(h.label, /^\S.*\. Written (as|in the old guild as) .+ not signed by/, `${label}: ${h.label}`);
    }
    return out;
  };
  // The archive is above the seam: bring some of it on screen.
  await c.page.locator(".msg.arc").first().waitFor({ timeout: 30000 });
  const seen = await audit("dark");
  const labels = seen.map((h) => h.label).join("\n");
  assert.match(labels, /Written in the old guild as Grace, copied by the mirror, linked to Bashir, not signed by Bashir/);
  assert.match(labels, /Written in the old guild as Sara Haddad, copied by the mirror, not signed by a member/);
  assert.match(labels, /Written as \w+ before the guild moved here/);
  assert.equal(await c.page.getByTestId("arc-seam").innerText().then((t) => /^The move began on /.test(t.trim())), true, "the seam");

  step("tapping the time opens its sentence");
  await rowOf("mirrored one").getByTestId("prov-time").click();
  const line = rowOf("mirrored one").getByTestId("prov-line");
  await line.waitFor();
  assert.match(await line.innerText(), /^Written in the old guild as Grace, .*Copied here by the mirror\. Alice links that name to Bashir, who did not sign this message\.$/);
  await shot(c, "the sentence under a mirrored row");
  await rowOf("mirrored one").getByTestId("prov-time").click();

  step("under every theme, light and dark, every pack, and compact density");
  const looks = [{ theme: "light" }, { theme: "dark", density: "compact" }, ...PACKS.map((p) => ({ themePack: p.id }))];
  for (const look of looks) {
    await c.prefs({ theme: "dark", themePack: "", density: "cozy", ...look });
    await c.page.waitForTimeout(250);
    await audit(JSON.stringify(look));
  }
  await c.prefs({ theme: "dark", themePack: "", density: "cozy" });

  step("archived rows in every link state carry the mark: scroll through the archive");
  const states = new Set();
  for (let i = 0; i < 40 && states.size < 4; i++) {
    for (const h of await audit(`scroll ${i}`)) {
      if (/Written as Ada before.*linked to Alice/.test(h.label)) states.add("self");
      if (/Written as Grace before.*linked to Bashir/.test(h.label)) states.add("drawn");
      if (/Written as linus before.*not signed by a member/.test(h.label)) states.add("asked");
      if (/Written as Barbara before.*not signed by a member/.test(h.label)) states.add("unlinked");
    }
    await c.page.locator(".feed").evaluate((f) => (f.scrollTop = Math.max(0, f.scrollTop - 900)));
    await c.page.waitForTimeout(250);
  }
  assert.deepEqual([...states].sort(), ["asked", "drawn", "self", "unlinked"], "every link state was seen with its mark");
  const spot = c.page.getByTestId("archive-spot");
  await spot.waitFor({ timeout: 10000 });
  assert.match(await spot.innerText(), /^From the archive · \w+ \d{4} · Jump to now$/, "the way back says where you are");

  step("no public surface draws a link the rows do not draw");
  // Chen asked for linus and was unlinked from Barbara: Bashir, a bystander,
  // sees neither on the names' cards, nor on Chen's profile card.
  const b = await bashir.open({ viewport: "desktop" });
  await b.openChannel("general", "Benzene");
  await b.page.locator(".msg.arc").first().waitFor({ timeout: 30000 });
  const open = async (app, name) => {
    for (let i = 0; i < 40; i++) {
      const s = app.page.locator(".msg.arc .arc-sender", { hasText: new RegExp(`^${name}$`) });
      if (await s.count()) {
        await s.first().click();
        return app.page.locator(".arc-card").first();
      }
      await app.page.locator(".feed").evaluate((f) => (f.scrollTop = Math.max(0, f.scrollTop - 900)));
      await app.page.waitForTimeout(250);
    }
    throw new Error(`no row of ${name}`);
  };
  let card = await open(b, "Barbara");
  await card.getByTestId("arc-card-line").waitFor();
  assert.equal(await card.getByTestId("arc-link-line").count(), 0, "a bystander is told nothing of Barbara's ended link");
  assert.doesNotMatch(await card.innerText(), /Chen|Unlinked/);
  await card.locator(".arc-card-x").click();
  // Chen's own view of the same card says it, to him.
  card = await open(c, "Barbara");
  await card.getByTestId("arc-unlinked").waitFor();
  await card.locator(".arc-card-x").click();
  await b.page.evaluate(() => window.scrollTo(0, 0));
  await b.close();

  step("away from the channel the byline comes back: a search hit and a pin");
  await alice.rpc("PinMessage", general, (await chen.messages(general)).find((m) => m.content.startsWith("mirrored one")).id);
  const box = c.page.locator(".search-box");
  await box.click();
  await c.page.keyboard.type("afternoon");
  await c.page.keyboard.press("Enter");
  await c.page.locator(".search-panel").waitFor();
  await waitFor(async () => (await c.page.locator(".sp-hit", { hasText: "mirrored two" }).count()) > 0, { timeout: 30000, message: "the live hit" });
  assert.equal((await c.page.locator(".sp-hit", { hasText: "mirrored two" }).first().getByTestId("byline").innerText()).trim(), "· via the mirror");
  await waitFor(async () => (await c.page.locator(".sp-arc-hit").count()) > 0, { timeout: 30000, message: "an archived hit" });
  assert.equal((await c.page.locator(".sp-arc-hit").first().getByTestId("byline").innerText()).trim(), "· from the archive");
  await shot(c, "search bylines");
  // The archived hit opens the archive at itself, not at the channel's end.
  const arcText = (await c.page.locator(".sp-arc-hit .sp-text").first().innerText()).trim().slice(0, 24);
  await c.page.locator(".sp-arc-hit").first().click();
  await c.page.locator(".search-panel").waitFor({ state: "detached" });
  await c.page.locator("[data-arc-id]", { hasText: arcText }).first().waitFor({ timeout: 30000 });
  assert.ok(await c.page.locator("[data-arc-id]", { hasText: arcText }).first().isVisible(), "the archived hit is on screen");
  await c.page.locator(".search-box").click();
  await c.page.keyboard.type("afternoon");
  await c.page.keyboard.press("Enter");
  await c.page.locator(".search-panel").waitFor();
  await c.page.keyboard.press("Escape");
  await c.page.locator(".search-panel").waitFor({ state: "detached" }).catch(() => {});
  if (!(await c.page.locator("aside.insp").count())) await c.page.keyboard.press("Control+u");
  await c.page.getByRole("tab", { name: /^Pins/ }).first().click();
  const pin = c.page.locator(".insp .row", { hasText: "mirrored one" }).first();
  await pin.waitFor({ timeout: 30000 });
  assert.equal((await pin.getByTestId("byline").innerText()).trim(), "· via the mirror", "the pin carries the full byline");
  assert.match(await pin.locator(".row-title").innerText(), /^Bashir/, "under the name the row is drawn as");
});
