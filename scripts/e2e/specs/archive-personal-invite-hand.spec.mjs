// Personal links the owner hands out himself (docs/PERSONAL-INVITES.md 13).
// Alice imports the guild's Discord export and, in People, makes Ada a
// personal link. Carol opens it: she joins, says yes, and her welcome card
// tells her to read four digits back to Alice, not that Discord messaged
// her. Alice types a wrong code first, which confirms nothing, then the
// right one: the link is confirmed by hand for every member, Carol is given
// Ada's old role that opens nothing (Member), and the one Alice gave a power
// (Admin) waits on Ada's sheet until Alice gives it.
//
// SHOTS_OUT writes the screens; SHOTS_WHEN=before stops after the People
// screens, for a binary without this change (E2E_BIN).
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");

async function openPeople(app) {
  await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await app.dialog().locator("button.r-item", { hasText: /^\s*People\s*$/ }).first().click();
  await app.page.getByTestId("people-mode").waitFor({ timeout: 30000 });
}

test("the owner hands out a personal link, checks the code, and the old roles follow", async ({ world, assert, step, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const when = process.env.SHOTS_WHEN || "after";
  const shoot = async (app, name, theme = "dark") => {
    if (!out) return;
    await app.prefs({ theme });
    await app.page.waitForTimeout(450);
    await app.screenshot(path.join(out, `${name}-${when}-${theme}.png`));
  };

  const [alice, bashir, carol] = await world.peers(3, { names: ["Alice", "Bashir", "Carol"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  step("Alice imports the export and maps its Discord accounts");
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  const loc = await alice.rpc("ChronicleLocateExport", g.id, dir);
  assert.ok(loc.withIds >= 2, `located ${JSON.stringify(loc)}`);

  step("Alice gives the imported Admin role a power; Member stays a label");
  const roles = await alice.rpc("Roles", g.id);
  const admin = roles.find((r) => r.name === "Admin");
  const member = roles.find((r) => r.name === "Member");
  assert.ok(admin && member, `imported roles: ${JSON.stringify(roles)}`);
  await alice.rpc("UpsertRole", g.id, admin.id, admin.name, admin.color, 2 /* manage messages */, admin.position);

  const a = await alice.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene");
  await openPeople(a);
  const adaRow = a.page.getByTestId("people-row").filter({ has: a.page.locator(".nm", { hasText: /^ada$/i }) });
  await adaRow.first().waitFor({ timeout: 30000 });
  await shoot(a, "people-list");
  await adaRow.first().click();
  const sheet = a.page.getByTestId("people-sheet");
  await sheet.waitFor();
  await shoot(a, "people-sheet");
  if (when === "before") return;

  step("Ada's sheet offers Invite; the link shows once, to copy");
  await sheet.getByTestId("people-invite-mint").click();
  const linkBox = sheet.getByTestId("people-invite-link");
  await linkBox.waitFor({ timeout: 30000 });
  const url = (await linkBox.locator(".url").innerText()).trim();
  assert.ok(url.includes("#c=CP1"), `a personal link: ${url}`);
  await shoot(a, "people-invite-link");

  step("Carol opens it and says yes; her card says to read the code to Alice");
  const c = await carol.open({ viewport: "desktop" });
  await c.switcherAction("Join with an invite code");
  await c.page.locator('textarea[placeholder="Paste invite code here…"]').fill(url);
  await c.page.getByText("A personal invite, made for one person").waitFor();
  await c.dialog().getByRole("button", { name: "Join", exact: true }).click();
  await waitFor(async () => (await carol.rpc("PersonalInvites"))?.some((v) => v.state === "pending" && v.confirm === "owner"), {
    timeout: 120000,
    interval: 1000,
    message: "Carol's invite to go through, marked as checked by the owner",
  });
  const consent = c.page.getByTestId("pinvite-consent");
  const nudge = c.page.getByTestId("pinvite-nudge");
  // The sheet may open by itself; otherwise the guild's nudge opens it.
  await waitFor(async () => (await consent.isVisible()) || (await c.page.locator("[data-modal-overlay]").count()) === 0, { timeout: 15000 });
  if (!(await consent.isVisible())) {
    await c.openGuild("Benzene");
    await nudge.waitFor({ timeout: 30000 });
    await nudge.getByRole("button", { name: "Answer" }).click();
  }
  await consent.waitFor({ timeout: 30000 });
  assert.ok((await consent.innerText()).includes("will ask you for these four digits"), "the consent sheet says the owner asks");
  const code = (await c.page.getByTestId("pinvite-sas").innerText()).trim();
  await shoot(c, "pinvite-consent");
  await c.page.getByTestId("pinvite-accept").click();
  const welcome = c.page.getByTestId("pinvite-welcome");
  await welcome.waitFor({ timeout: 30000 });
  const hint = await c.page.getByTestId("pinvite-sas-hint").innerText();
  assert.ok(hint.includes("in the chat where you got the link") && !hint.includes("Discord account has been sent"), `the card's line: ${hint}`);
  await shoot(c, "pinvite-welcome");

  step("Alice's sheet asks for the code; a wrong one confirms nothing");
  await a.closeModals();
  await openPeople(a);
  await adaRow.first().click();
  const box = sheet.getByTestId("people-invite-code");
  await box.waitFor({ timeout: 60000 }).catch(async (e) => {
    throw new Error(`no code box; sheet says ${await sheet.innerText().catch(() => "?")}; ${e.message}`);
  });
  assert.ok(!(await sheet.innerText()).includes(code), "the owner's sheet never shows the code");
  await shoot(a, "people-code");
  const wrong = String((Number(code) + 1) % 10000).padStart(4, "0");
  await box.fill(wrong);
  await sheet.getByTestId("people-invite-check").click();
  await sheet.getByTestId("people-invite-tries").waitFor({ timeout: 20000 });
  await shoot(a, "people-code-wrong");
  const links0 = await alice.rpc("ChronicleLinks", g.id);
  assert.ok(links0.some((l) => l.member === carol.fingerprint && l.unconfirmed), "a wrong code leaves the link unconfirmed");

  step("the right code confirms it by hand; Member is given, Admin waits");
  await box.fill(code);
  await sheet.getByTestId("people-invite-check").click();
  for (const p of [bashir, carol]) {
    await waitFor(async () => (await p.rpc("ChronicleLinks", g.id))?.some((l) => l.member === carol.fingerprint && !l.unconfirmed && l.confirmedBy === "owner"), {
      timeout: 90000,
      message: `${p.name} to see the link confirmed by hand`,
    });
  }
  await waitFor(async () => (await bashir.rpc("Members", g.id))?.find((m) => m.fingerprint === carol.fingerprint)?.roleIds?.includes(member.id), {
    timeout: 60000,
    message: "Carol to hold Member everywhere",
  });
  const held = (await alice.rpc("Members", g.id)).find((m) => m.fingerprint === carol.fingerprint).roleIds || [];
  assert.ok(!held.includes(admin.id), "a role with a power is never given without the owner's tap");
  const give = sheet.getByTestId("people-invite-give");
  await give.waitFor({ timeout: 30000 });
  await shoot(a, "people-roles");
  await give.click();
  await waitFor(async () => (await alice.rpc("Members", g.id)).find((m) => m.fingerprint === carol.fingerprint)?.roleIds?.includes(admin.id), {
    timeout: 30000,
    message: "Admin given on the tap",
  });

  step("Invite all lists a ready message per name left");
  await sheet.getByRole("button", { name: "All names" }).click();
  const all = a.page.getByTestId("people-invite-all");
  if (await all.isVisible()) {
    await all.click();
    const list = a.page.getByTestId("people-invite-all-list");
    await list.waitFor({ timeout: 30000 });
    assert.ok((await list.innerText()).includes("to send by hand") || (await list.innerText()).includes("No new links"), "the list explains itself");
    await shoot(a, "people-invite-all");
  }
});
