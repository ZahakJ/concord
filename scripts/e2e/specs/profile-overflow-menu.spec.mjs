// The ⋯ over a profile card's banner always opens a menu with something in it,
// or is not drawn. It used to be drawn for every member but self while the
// menu it opened held only what nickname and moderation rights allowed, and in
// a DM those are none: the tap opened an empty menu, which looks like nothing.
//
// Three places, on a desktop window and a phone: (a) a DM, (b) a guild, from
// its owner and from a member who moderates nothing, (c) an archived row whose
// old name is linked to a member, which opens that member's card. An archived
// name nobody holds opens the archive's own card, which has no ⋯.
//
// SHOTS_OUT=<dir> writes Before | After pairs (scripts/e2e/shots-pair.mjs):
// SHOTS_TAG=before on a build without the fix (E2E_BIN) checks nothing new.
// Synthetic names and faces only.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test, sleep } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";
import { portraitPNG } from "../fixtures/portrait.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const face = (c) => `data:image/png;base64,${portraitPNG(c, 128).toString("base64")}`;
const FACES = {
  Alice: { ground: "#7fb7a4", skin: "#f1c8a5", hair: "#7a4a2a", shirt: "#7d3c6b" },
  Bashir: { ground: "#e9b44c", skin: "#8d5a3b", hair: "#1f1a17", shirt: "#2c5d8a" },
  Cyra: { ground: "#9aa8e0", skin: "#c68a62", hair: "#3b2416", shirt: "#3f7a4a" },
};

test("the profile card's ⋯ opens a menu with something in it: a DM, a guild, an archived author", async ({ world, assert, step, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const after = tag === "after";
  const [alice, bashir, cyra] = await world.peers(3, { names: ["Alice", "Bashir", "Cyra"] });
  for (const p of [alice, bashir, cyra]) {
    await p.rpc("SetProfile", p.name, "", "", "", face(FACES[p.name]), "", "online", "", "", "", "", "", "");
  }
  const g = await world.guild({ name: "Harbor", members: [alice, bashir, cyra] });
  const dm = await world.dm(alice, bashir);
  await bashir.send(dm.channelId, "Morning. The tide tables are up.");

  step("an archive in the guild; Grace's old name is Bashir's");
  const dir = path.join(alice.home, "..", "harbor-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", dir], { cwd: repo, stdio: "ignore" });
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 120000, message: "the import to finish" });
  for (const p of [bashir, cyra]) {
    await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: `${p.name} to have the archive` });
  }
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 50);
  const by = Object.fromEntries(authors.map((a) => [a.name, a]));
  const claim = await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, by.Grace.index, "");
  await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === claim.claimId), { message: "Bashir's request" });
  await alice.rpc("ChronicleLinkConfirm", g.id, bashir.fingerprint, claim.claimId, "word", "", "");
  await waitFor(async () => ((await cyra.rpc("ChronicleLinks", g.id)) || []).some((l) => l.member === bashir.fingerprint && l.look), { timeout: 60000, message: "Cyra to draw Grace as Bashir" });

  const card = (app, name) => app.page.locator(`[role="dialog"][aria-label="${name} profile"]`);
  // Opens ⋯ on the card that is up and returns the menu's item labels, or
  // null when the card has no ⋯.
  async function overflow(app, name, shot) {
    const { page } = app;
    await card(app, name).waitFor({ state: "visible", timeout: 10000 });
    await sleep(300);
    const more = page.locator(".pop-wrap").getByRole("button", { name: "More options" });
    if (!(await more.count())) {
      await page.keyboard.press("Escape");
      await card(app, name).waitFor({ state: "detached", timeout: 5000 }).catch(() => {});
      return null;
    }
    if (app.isPhone) await more.tap();
    else await more.click();
    await sleep(500);
    const labels = (await page.getByRole("menuitem").allInnerTexts()).map((t) => t.trim().split("\n")[0]);
    if (out && shot) {
      const menu = page.locator(app.isPhone ? ".bs-sheet" : ".cm");
      await pairClip(page, { dir: out, name: shot, tag, region: [card(app, name), menu], caption: shot.replace(/-/g, " ") });
    }
    console.log(`  ⋯ ${shot || name}: ${labels === null ? "(no ⋯)" : JSON.stringify(labels)}`);
    await page.keyboard.press("Escape");
    await sleep(200);
    await page.keyboard.press("Escape");
    await card(app, name).waitFor({ state: "detached", timeout: 5000 }).catch(() => {});
    return labels;
  }
  const expectMenu = (labels, want, where) => {
    if (!after) return;
    assert.ok(labels && labels.length, `${where}: ⋯ opens a menu with items (got ${JSON.stringify(labels)})`);
    for (const w of want) assert.ok(labels.includes(w), `${where}: the menu offers ${w} (got ${labels.join(", ")})`);
  };

  for (const viewport of ["desktop", "phone"]) {
    const phone = viewport === "phone";
    step(`${viewport}: (a) in the DM, Bashir's card from his message`);
    const a = await alice.open({ viewport, scale: out ? 2 : 1 });
    if (phone) {
      await a.phoneHome();
      await a.page.locator('nav[aria-label="Sections"]').getByRole("button", { name: /^Messages/ }).first().tap();
      await a.page.locator(".dm-item").filter({ has: a.page.locator(".dm-name", { hasText: "Bashir" }) }).first().tap();
      await a.settled();
    } else await a.openDM("Bashir");
    await a.waitForMessage("Morning. The tide tables are up.");
    const head = a.page.locator(".msg .sender", { hasText: "Bashir" }).first();
    if (phone) await head.tap();
    else await head.click();
    const inDM = await overflow(a, "Bashir", `dm-${viewport}`);
    expectMenu(inDM, ["Block", "Copy user ID"], `${viewport} DM`);
    if (after) assert.ok(!inDM.includes("Message"), "no Message item inside the DM it would open");

    step(`${viewport}: (a) her own card in the DM has nothing to offer, so no ⋯`);
    const self = a.page.locator(".msg .sender", { hasText: "Alice" }).first();
    if (phone) await self.tap();
    else await self.click();
    const own = await overflow(a, "Alice", null);
    if (after) assert.equal(own, null, `no ⋯ on her own card in a DM (got ${JSON.stringify(own)})`);

    step(`${viewport}: (b) the owner opens Bashir's card in the guild`);
    await a.openChannel("general", "Harbor");
    await a.settled();
    const openMember = async (app, name) => {
      if (phone) {
        await app.page.getByRole("button", { name: "Members", exact: true }).first().tap();
        await app.page.locator(".drawer .mname", { hasText: name }).first().tap();
      } else {
        await app.page.locator("aside.panel .member", { hasText: name }).first().click();
      }
    };
    await openMember(a, "Bashir");
    const owner = await overflow(a, "Bashir", null);
    expectMenu(owner, ["Kick", "Ban", "Block", "Message", "Copy user ID"], `${viewport} owner in guild`);
    await a.close();

    step(`${viewport}: (b) Cyra, who moderates nothing, opens Bashir's card`);
    const c = await cyra.open({ viewport, scale: out ? 2 : 1 });
    await c.openChannel("general", "Harbor");
    await c.settled();
    await openMember(c, "Bashir");
    const plain = await overflow(c, "Bashir", null);
    expectMenu(plain, ["Block", "Message", "Copy user ID"], `${viewport} member in guild`);
    if (after) assert.ok(!plain.includes("Kick") && !plain.includes("Ban"), "no moderation for a plain member");
    if (phone) await c.page.keyboard.press("Escape");

    step(`${viewport}: (c) an archived row drawn as Bashir opens his card, with a menu`);
    const arcRow = c.page.locator(".arc-sender", { hasText: "Bashir" }).first();
    await arcRow.waitFor({ timeout: 30000 });
    if (phone) await arcRow.tap();
    else await arcRow.click();
    const archived = await overflow(c, "Bashir", null);
    expectMenu(archived, ["Block", "Message", "Copy user ID"], `${viewport} archived author`);

    step(`${viewport}: (c) a name nobody holds opens the archive's card, which has no ⋯`);
    const ada = c.page.locator(".arc-sender", { hasText: "Ada" }).first();
    if (phone) await ada.tap();
    else await ada.click();
    const arcCard = c.page.locator(".arc-card").first();
    await arcCard.waitFor({ timeout: 10000 });
    assert.equal(await arcCard.getByRole("button", { name: "More options" }).count(), 0, "the archive card has no ⋯");
    await c.close();
  }

  if (out && after) await stitchPairs(out);
});
