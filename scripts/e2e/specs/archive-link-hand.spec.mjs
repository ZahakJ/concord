// Archive links by hand (docs/MIGRATION-DISCORD.md 2, slice 1). On a guild
// with an imported Discord archive:
//
//  1. Alice, the owner, locates the export again and links herself to Ada,
//     on her own word as the one who made the export (basis "self"): a claim
//     she made earlier is one tap, This is me, in Link requests.
//  2. Bashir asks for Grace from the archive card and gets a code; Alice
//     confirms it from his Discord post (pasted text and message link).
//  3. Chen was stopped through all of it. He starts, catches up, and sees both
//     links with the basis Alice recorded, on the card and in the popover.
//  4. Bashir leaves the persona. All three see Grace unclaimed, and Alice
//     cannot confirm the spent request again: withdrawal is final.
//
// No profile is written by any of it: every name stays what it was.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

// openCard opens an archived author's card from their name on a row, unless
// it is open already (the name toggles it), and checks that the whole card is
// on screen without the reader scrolling: inside the feed's visible box and
// the window. Grace is the archive's last row, right above the newest
// messages, which is where the feed's own pinning used to push a card's top
// out of view.
async function openCard(app, name, assert) {
  const card = app.page.locator(".arc-card", { has: app.page.locator(".pname", { hasText: name }) });
  if (await card.count()) return card.first();
  await app.page.locator(".arc-sender", { hasText: name }).first().click();
  await card.first().waitFor();
  if (assert) await cardInView(app, card.first(), assert);
  return card.first();
}

// openLookCard opens Grace's card when her rows may be drawn with a member's
// current look: from the row that says "imported as Grace", or from her name.
async function openLookCard(app) {
  const card = app.page.locator(".arc-card", { has: app.page.locator(".pname", { hasText: "Grace" }) });
  if (await card.count()) return card.first();
  await app.page.locator(".msg.arc .arc-sender").first().waitFor({ timeout: 30000 });
  const row = app.page.locator(".msg.arc", { has: app.page.getByTestId("arc-imported-as") }).first();
  if (await row.count()) await row.locator(".arc-sender").click();
  else await app.page.locator(".arc-sender", { hasText: "Grace" }).first().click();
  await card.first().waitFor();
  return card.first();
}

async function cardInView(app, card, assert) {
  let last = null;
  const deadline = Date.now() + 3000;
  while (Date.now() < deadline) {
    last = await card.evaluate((el) => {
      const r = el.getBoundingClientRect();
      const f = el.closest(".feed")?.getBoundingClientRect() || { top: 0, bottom: innerHeight };
      return { top: r.top, bottom: r.bottom, ftop: f.top, fbottom: f.bottom, vh: innerHeight };
    });
    if (last.top >= last.ftop - 0.5 && last.bottom <= last.fbottom + 0.5 && last.top >= 0 && last.bottom <= last.vh) break;
    await app.page.waitForTimeout(100);
  }
  assert.ok(last.top >= last.ftop - 0.5 && last.bottom <= last.fbottom + 0.5 && last.top >= 0 && last.bottom <= last.vh,
    `the whole card is on screen without scrolling: ${JSON.stringify(last)}`);
  // And it stays there: nothing re-pins the feed under it a moment later.
  await app.page.waitForTimeout(600);
  const again = await card.evaluate((el) => el.getBoundingClientRect().top);
  assert.ok(Math.abs(again - last.top) < 1, `the card stays put (${last.top} then ${again})`);
}

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");

test("members link themselves to archived authors by hand, and everyone sees on what basis", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir, chen] = await world.peers(3, { names: ["Alice", "Bashir", "Chen"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir, chen] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });
  const names = async (p) => Object.fromEntries(((await p.rpc("Members", g.id)) || []).map((m) => [m.fingerprint, m.name]));
  const namesBefore = await names(alice);

  step("Alice imports the export; every member gets the archive");
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  for (const p of [bashir, chen]) {
    await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: `${p.name} to have the archive` });
  }
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 50);
  const ada = authors.find((a) => a.name === "Ada");
  const grace = authors.find((a) => a.name === "Grace");
  assert.ok(ada && grace, `Ada and Grace are in the archive: ${authors.map((a) => a.name)}`);

  step("Chen goes away for the rest of it");
  await chen.stop();

  step("Alice locates the export: the Discord accounts are mapped on her device");
  const loc = await alice.rpc("ChronicleLocateExport", g.id, dir);
  assert.ok(loc.authors >= 2 && loc.withIds >= 2, `located ${JSON.stringify(loc)}`);
  const mine = await alice.rpc("ChronicleLinkClaim", g.id, chron.id, ada.index, "");
  assert.ok(mine.claimId, "Alice's own claim");

  step("Bashir claims Grace from her archive card and gets his code");
  const b = await bashir.open({ viewport: "desktop" });
  await b.openChannel("general", "Benzene");
  await b.page.locator(".arc-sender", { hasText: "Grace" }).first().waitFor({ timeout: 30000 });
  const bcard = await openCard(b, "Grace", assert);
  await shot(b, "unclaimed archive card dark");
  // The personal invite is the way in; the code flow is the quiet link.
  assert.ok(/personal invite/.test(await bcard.getByTestId("arc-invite-way").innerText()), "the card names the personal invite first");
  assert.equal(await bcard.getByRole("button", { name: "Joined without an invite?" }).count(), 1, "the code flow is behind its link");
  await bcard.getByTestId("arc-claim").click();
  const consent = b.page.getByTestId("claim-consent");
  await consent.waitFor();
  assert.ok(/Your profile does not change/.test(await consent.innerText()), "the consent says the profile is untouched");
  const published = await b.page.getByTestId("claim-published").innerText();
  assert.ok(/every member/.test(published) && /user id/.test(published), `the sheet says what is published: ${published}`);
  assert.equal(await b.page.locator("#claim-discord").count(), 0, "no Discord username field");
  assert.equal(await b.page.getByPlaceholder("e.g. malik").count(), 0, "no username placeholder");
  assert.ok(/code/.test(await b.page.getByTestId("claim-next").innerText()), "the sheet says what happens next");
  await b.page.waitForTimeout(400); // the dialog's entrance
  await shot(b, "claim sheet dark");
  await b.page.getByTestId("claim-ask").click();
  const codeEl = b.page.locator(".modal [data-testid=arc-code], [data-testid=arc-code]").first();
  await codeEl.waitFor({ timeout: 15000 });
  const line = (await codeEl.innerText()).trim();
  const code = line.replace(/^CONCORD-LINK\s+/, "");
  assert.ok(/^[A-Z2-7]{5}-[A-Z2-7]{5}-[A-Z2-7]{5}-[A-Z2-7]{5}$/.test(code), `a code: ${line}`);
  await shot(b, "pending claim with code dark");
  await b.closeModals();

  step("Alice sees both requests in Migration › Link requests");
  const a = await alice.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene");
  await waitFor(async () => (await alice.rpc("ChronicleLinkQueue", g.id))?.length === 2, { message: "two requests in the queue" });
  const openMigration = async (app) => {
    await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
    await app.dialog().getByText("Migration", { exact: true }).first().click();
    await app.page.getByTestId("link-request").first().waitFor({ timeout: 15000 });
  };
  await openMigration(a);
  const reqs = a.page.getByTestId("link-request");
  await waitFor(async () => (await reqs.count()) === 2, { message: "both rows drawn" });
  const bashirRow = reqs.filter({ hasText: "Bashir" });
  assert.ok((await bashirRow.innerText()).includes("u2"), "the export's account id for Grace is shown");
  assert.ok(!/typed/.test(await bashirRow.innerText()), "no typed username on the request");
  await shot(a, "link requests dark desktop");
  await a.prefs({ theme: "light" });
  await a.page.waitForTimeout(400);
  await shot(a, "link requests light desktop");

  step("a wrong code and another server are refused before and by the core");
  await bashirRow.getByRole("button", { name: "Confirm…" }).click();
  const sheet = a.page.getByTestId("confirm-sheet");
  await sheet.waitFor();
  await sheet.getByRole("textbox", { name: "The text of the Discord message" }).fill("CONCORD-LINK AAAAA-AAAAA-AAAAA-AAAAA");
  await sheet.getByText("A different code").waitFor();
  assert.ok(await a.page.getByTestId("confirm-link").isDisabled(), "Confirm is off for a wrong code");
  let refused = false;
  try {
    const other = (await alice.rpc("ChronicleLinkQueue", g.id)).find((q) => !q.mine);
    await alice.rpc("ChronicleLinkConfirm", g.id, other.member, other.claimId, "post", "CONCORD-LINK AAAAA-AAAAA-AAAAA-AAAAA", "https://discord.com/channels/@me/1/2");
  } catch {
    refused = true;
  }
  assert.ok(refused, "the core refuses a post with another code");

  step("Alice confirms Bashir from his post");
  await sheet.getByRole("textbox", { name: "The text of the Discord message" }).fill(`hey, it's me\n${line}`);
  await sheet.getByText("The code matches.").waitFor();
  await sheet.getByRole("checkbox").check();
  // The fixture's server id is not a Discord snowflake, so the post Bashir
  // made is a direct message to Alice: it records no link.
  await sheet.getByRole("textbox", { name: "The Discord message link" }).fill("https://discord.com/channels/@me/1150000000000000000/1160000000000000000");
  await shot(a, "confirm sheet light desktop");
  await a.page.getByTestId("confirm-link").click();
  await sheet.waitFor({ state: "detached" });

  step("and herself, as the one who made the export");
  await a.page.getByTestId("link-request").filter({ hasText: "your own" }).getByTestId("confirm-self").click();
  await waitFor(async () => (await a.page.getByTestId("link-row").count()) === 2, { message: "two links listed" });
  await shot(a, "migration with links light desktop");

  const links = await waitFor(async () => {
    const l = await bashir.rpc("ChronicleLinks", g.id);
    return l?.length === 2 ? l : null;
  }, { message: "Bashir to receive both links" });
  const byName = Object.fromEntries(links.map((l) => [l.name, l]));
  assert.equal(byName.Ada.basis, "self", "Ada is Alice's own");
  assert.equal(byName.Ada.member, alice.fingerprint, "Ada is Alice");
  assert.equal(byName.Grace.basis, "post", "Grace from a post");
  assert.equal(byName.Grace.member, bashir.fingerprint, "Grace is Bashir");
  assert.equal(byName.Grace.post || "", "", "a direct message records no post");

  step("Chen starts, catches up, and reads the links");
  await chen.start();
  await chen.unlock();
  await waitFor(async () => (await chen.rpc("ChronicleLinks", g.id))?.length === 2, { timeout: 90000, message: "Chen to catch up on both links" });
  const c = await chen.open({ viewport: "desktop", prefs: { theme: "light" } });
  await c.openChannel("general", "Benzene");
  const mark = c.page.locator(".arc-linkmark").first();
  await mark.waitFor({ timeout: 30000 });
  await openCard(c, "Grace", assert);
  const lineEl = c.page.getByTestId("arc-link-line").first();
  await lineEl.waitFor();
  await lineEl.scrollIntoViewIfNeeded();
  const said = await lineEl.innerText();
  assert.ok(/^Linked to Bashir\. Confirmed by Alice from a Discord post on \d{1,2} \w+ \d{4}\.$/.test(said.trim()), `the link line: ${said}`);
  assert.ok(!/verified/i.test(said), "never 'verified'");
  await shot(c, "linked archive card light desktop");
  await c.prefs({ theme: "dark" });
  await c.page.waitForTimeout(400);
  await shot(c, "linked archive card dark desktop");
  await c.page.locator(".arc-card-x").click();
  await openCard(c, "Ada");
  const adaLine = (await c.page.getByTestId("arc-link-line").first().innerText()).trim();
  assert.ok(/^Linked by Alice to themselves on /.test(adaLine), `Ada's line: ${adaLine}`);

  step("phone: the card and the Link requests view");
  const cp = await chen.open({ viewport: "phone", prefs: { theme: "dark" } });
  await cp.openChannel("general", "Benzene");
  await openCard(cp, "Grace", assert);
  await cp.page.getByTestId("arc-link-line").first().waitFor();
  await shot(cp, "linked archive card dark phone");
  await cp.prefs({ theme: "light" });
  await cp.page.waitForTimeout(400);
  await shot(cp, "linked archive card light phone");
  await cp.close();

  step("Bashir leaves Grace; everyone sees her unclaimed");
  await openCard(b, "Grace", assert);
  await b.page.getByRole("button", { name: "Leave this persona" }).click();
  await b.dialog().getByRole("button", { name: "Leave persona" }).click();
  for (const p of [alice, bashir, chen]) {
    await waitFor(async () => {
      const l = (await p.rpc("ChronicleLinks", g.id)) || [];
      return l.length === 1 && l[0].name === "Ada";
    }, { timeout: 60000, message: `${p.name} to see Grace unclaimed` });
  }
  await b.page.getByTestId("arc-claim").waitFor({ timeout: 15000 });
  await shot(b, "unclaimed again dark desktop");

  step("the spent request cannot be confirmed again");
  const spent = (await bashir.rpc("ChronicleLinkMine", g.id)).find((x) => x.author === grace.index);
  assert.ok(spent && spent.state !== "pending" && spent.state !== "linked", `Bashir's claim is over: ${JSON.stringify(spent)}`);
  let again = false;
  try {
    await alice.rpc("ChronicleLinkConfirm", g.id, bashir.fingerprint, spent.claimId, "word", "", "");
  } catch {
    again = true;
  }
  assert.ok(again, "the owner cannot re-confirm a withdrawn claim");
  assert.equal(((await alice.rpc("ChronicleLinks", g.id)) || []).length, 1, "still one link");

  step("no profile was written");
  assert.deepEqual(await names(alice), namesBefore, "every member's name is as it was");

  // Phone shot of the owner's queue, with a fresh request in it.
  await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "grace");
  await waitFor(async () => (await alice.rpc("ChronicleLinkQueue", g.id))?.length === 1, { message: "Bashir's new request" });
  const ap = await alice.open({ viewport: "phone", prefs: { theme: "dark" } });
  await openMigrationPhone(ap);
  await shot(ap, "link requests dark phone");
  await ap.prefs({ theme: "light" });
  await ap.page.waitForTimeout(400);
  await shot(ap, "link requests light phone");
  await ap.close();

  step("the owner's unlink lasts until he restores it; Leave this persona makes it final");
  const reask = (await alice.rpc("ChronicleLinkQueue", g.id)).find((q) => q.member === bashir.fingerprint);
  await alice.rpc("ChronicleLinkConfirm", g.id, reask.member, reask.claimId, "word", "", "");
  await waitFor(async () => ((await bashir.rpc("ChronicleLinks", g.id)) || []).some((l) => l.name === "Grace"), { message: "Bashir linked again" });
  await alice.rpc("ChronicleLinkRemove", g.id, grace.index);
  await waitFor(async () => !((await bashir.rpc("ChronicleLinks", g.id)) || []).some((l) => l.name === "Grace"), { message: "the owner's unlink reaches Bashir" });
  const bc = await openCard(b, "Grace", assert);
  await bc.getByTestId("arc-unlinked").waitFor({ timeout: 15000 });
  await shot(b, "unlinked by the owner dark desktop");
  await bc.getByRole("button", { name: "Leave this persona" }).click();
  await b.dialog().getByRole("button", { name: "Leave persona" }).click();
  await waitFor(async () => (await bashir.rpc("ChronicleLinkMine", g.id)).find((x) => x.claimId === reask.claimId)?.state === "withdrawn", {
    message: "Bashir's claim withdrawn for good",
  });
  await bc.getByTestId("arc-unlinked").waitFor({ state: "detached", timeout: 15000 });

  // ---- slice 2: the current look (2.10) ----
  step("Chen is linked to Grace; the owner's client attached her full-size picture");
  const creq = await chen.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "");
  await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.member === chen.fingerprint), { message: "Chen's request" });
  await alice.rpc("ChronicleLinkConfirm", g.id, chen.fingerprint, creq.claimId, "word", "", "");
  const chenGrace = async (p) => ((await p.rpc("ChronicleLinks", g.id)) || []).find((l) => l.name === "Grace" && l.member === chen.fingerprint);
  const gl = await waitFor(() => chenGrace(chen), { timeout: 60000, message: "Chen linked to Grace" });
  assert.ok(gl.picture, "the located export's portrait is attached to the link");
  assert.ok(!gl.look && !gl.lookChosen, "the current look is off by default");
  const modlog = (await alice.rpc("GovernanceLog", g.id, 0, 50))?.entries || [];
  assert.ok(modlog.some((e) => e.type === "link_add" && e.name === "Grace" && e.target === chen.fingerprint), "the link is in the moderation log");
  assert.ok(modlog.some((e) => e.type === "link_remove" && e.name === "Grace" && e.target === bashir.fingerprint), "the owner's unlink is in the moderation log");

  step("Chen turns on his current look; Bashir's rows follow his name");
  await c.page.reload();
  await c.openChannel("general", "Benzene");
  const cc = await openCard(c, "Grace", assert);
  const sw = cc.getByTestId("arc-look");
  await sw.waitFor({ timeout: 15000 });
  assert.equal(await sw.getAttribute("aria-checked"), "false", "off until he turns it on");
  await sw.click();
  await waitFor(async () => (await sw.getAttribute("aria-checked")) === "true", { message: "the switch on" });
  await shot(c, "current look switch on dark desktop");
  await c.prefs({ theme: "light" });
  await c.page.waitForTimeout(400);
  await shot(c, "current look switch on light desktop");
  await waitFor(async () => (await chenGrace(bashir))?.look, { timeout: 60000, message: "Bashir to draw Chen's look" });
  // The other members' rows: Chen's name, and the archive's name kept.
  await b.page.reload();
  await b.openChannel("general", "Benzene");
  const asOn = b.page.getByTestId("arc-imported-as").first();
  await asOn.waitFor({ timeout: 30000 });
  assert.equal((await asOn.innerText()).trim(), "· imported as Grace", "the archive's name stays on the row");
  const graceRow = b.page.locator(".msg.arc", { has: b.page.getByTestId("arc-imported-as") }).first();
  assert.equal((await graceRow.locator(".arc-sender").innerText()).trim(), "Chen", "the row carries Chen's current name");
  await chen.rpc("SetNickname", g.id, "Chen the Chemist");
  await waitFor(async () => (await graceRow.locator(".arc-sender").innerText()).trim() === "Chen the Chemist", {
    timeout: 60000, message: "Bashir's rows to follow Chen's new name",
  });
  await graceRow.scrollIntoViewIfNeeded();
  await shot(b, "current look on archived rows dark desktop");
  await b.prefs({ theme: "light" });
  await b.page.waitForTimeout(400);
  await shot(b, "current look on archived rows light desktop");
  // The archive card still shows the archive's own name and portrait.
  await graceRow.locator(".arc-sender").click();
  const bcard2 = b.page.locator(".arc-card").first();
  await bcard2.waitFor();
  assert.equal((await bcard2.locator(".pname").innerText()).trim(), "Grace", "the card keeps the archive's name");
  await b.page.locator(".arc-card-x").click();

  step("the owner's switch keeps the archive's names for everyone, and back");
  await a.closeModals();
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await a.dialog().getByText("Migration", { exact: true }).first().click();
  const pol = a.page.getByTestId("look-policy");
  await pol.waitFor({ timeout: 15000 });
  assert.equal(await pol.getAttribute("aria-checked"), "true", "members choose by default");
  await shot(a, "migration look switch light desktop");
  await pol.click();
  await waitFor(async () => (await pol.getAttribute("aria-checked")) === "false", { message: "the switch off" });
  await waitFor(async () => (await b.page.getByTestId("arc-imported-as").count()) === 0, { timeout: 60000, message: "Bashir's rows back to the archive's name" });
  await b.page.locator(".arc-sender", { hasText: "Grace" }).first().waitFor();
  let forced = false;
  try {
    await chen.rpc("ChronicleLinkSetLook", g.id, grace.index, true);
  } catch {
    forced = true;
  }
  assert.ok(forced, "with the switch off, a member cannot turn the look on");
  await pol.click();
  await waitFor(async () => (await b.page.getByTestId("arc-imported-as").count()) > 0, { timeout: 60000, message: "the member's choice back" });
  let ownerForced = false;
  try {
    await alice.rpc("ChronicleLinkSetLook", g.id, grace.index, true);
  } catch {
    ownerForced = true;
  }
  assert.ok(ownerForced, "the owner cannot set a member's look");
  await a.closeModals();

  // ---- slice 3: Use this name and picture (2.9) ----
  step("Chen previews Grace's name and full-size picture, applies them in Benzene only, and undoes it");
  await c.prefs({ theme: "dark" });
  const cc2 = await openLookCard(c);
  await cc2.getByTestId("arc-use-look").click();
  const lsheet = c.page.getByTestId("look-sheet");
  await lsheet.waitFor({ timeout: 30000 });
  assert.ok(/full-size picture Alice attached/.test(await lsheet.innerText()), "the owner's picture is offered");
  assert.ok(/every guild and conversation/.test(await lsheet.innerText()), "the sheet says the picture is account-wide");
  await lsheet.getByTestId("look-where-guild").check();
  await c.page.waitForTimeout(400);
  await shot(c, "use this name and picture dark desktop");
  await c.prefs({ theme: "light" });
  await c.page.waitForTimeout(400);
  await shot(c, "use this name and picture light desktop");
  const avatarOf = async (p, fpr) => ((await p.rpc("Members", g.id)) || []).find((m) => m.fingerprint === fpr)?.avatar || "";
  const avatarBefore = await avatarOf(alice, chen.fingerprint);
  await lsheet.getByTestId("look-apply").click();
  await lsheet.waitFor({ state: "detached" });
  await waitFor(async () => (await names(alice))[chen.fingerprint] === "Grace", { timeout: 60000, message: "Chen's nickname to be Grace for Alice" });
  await waitFor(async () => {
    const av = await avatarOf(alice, chen.fingerprint);
    return av && av !== avatarBefore;
  }, { timeout: 60000, message: "Chen's new picture to reach Alice" });
  const undoBtn = c.page.getByTestId("arc-undo-look");
  await openLookCard(c);
  await undoBtn.waitFor({ timeout: 15000 });
  await shot(c, "linked card with undo light desktop");
  await undoBtn.click();
  await waitFor(async () => (await names(alice))[chen.fingerprint] === "Chen the Chemist", { timeout: 60000, message: "Undo to put Chen's name back" });
  await waitFor(async () => (await avatarOf(alice, chen.fingerprint)) === avatarBefore, { timeout: 60000, message: "Undo to put Chen's picture back" });
  await undoBtn.waitFor({ state: "detached", timeout: 15000 });

  step("phone: the member's card with the switch, and the preview");
  const cp2 = await chen.open({ viewport: "phone", prefs: { theme: "dark" } });
  await cp2.openChannel("general", "Benzene");
  await openLookCard(cp2);
  await cp2.page.getByTestId("arc-look").waitFor();
  await shot(cp2, "linked card with current look dark phone");
  await cp2.page.getByTestId("arc-use-look").click();
  await cp2.page.getByTestId("look-sheet").waitFor({ timeout: 30000 });
  await cp2.page.waitForTimeout(400);
  await shot(cp2, "use this name and picture dark phone");
  await cp2.prefs({ theme: "light" });
  await cp2.page.waitForTimeout(400);
  await shot(cp2, "use this name and picture light phone");
  await cp2.close();

  step("Chen leaves the guild; Bashir's rows go back to the archive's name");
  await chen.rpc("LeaveGuild", g.id);
  await waitFor(async () => !(await chenGrace(bashir))?.look, { timeout: 60000, message: "the look to end with the membership" });
  await waitFor(async () => (await b.page.getByTestId("arc-imported-as").count()) === 0, { timeout: 60000, message: "Bashir's rows to revert" });
  await b.page.locator(".arc-sender", { hasText: "Grace" }).first().waitFor();
});

async function openMigrationPhone(app) {
  // The phone's hub is the drill-down sheet off the guild list.
  await app.phoneHome();
  await app.page.getByRole("button", { name: "Guild settings" }).first().click();
  await app.page.locator(".dialog").last().getByText("Migration", { exact: true }).first().click();
  await app.page.getByTestId("link-request").first().waitFor({ timeout: 15000 });
}
