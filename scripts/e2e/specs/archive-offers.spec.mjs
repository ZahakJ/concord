// Blind offers (docs/MIGRATION-DISCORD.md 2.19, slice 5). Three peers on a
// guild with an imported history:
//
//  1. The owner gives deuterium to Bashir from its sheet in People. The
//     offer reaches every device; only Bashir's opens it, and only Bashir
//     is shown the one quiet line. Chen sees nothing.
//  2. Bashir accepts on the offer's sheet. The owner's device links the name
//     by itself, and every peer draws the link.
//  3. The owner gives Malikovnikov's Rule to Chen; Chen turns it down. The
//     owner's sheet says it was turned down, and nothing about it is visible
//     to Bashir.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";
import { PEOPLE, writePeopleExport } from "../fixtures/people-export.mjs";

async function importPeople(waitFor, owner, others, g) {
  const dir = path.join(owner.home, "..", "offers-export");
  fs.mkdirSync(dir, { recursive: true });
  writePeopleExport(dir, PEOPLE);
  const job = await owner.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await owner.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 180000, message: "the import to finish" });
  for (const p of others) {
    await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: `${p.name} to have the archive` });
  }
}

async function openPeople(app) {
  await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await app.dialog().locator("button.r-item", { hasText: /^\s*People\s*$/ }).first().click();
  await app.page.getByTestId("people-mode").waitFor({ timeout: 30000 });
}

test("an offer reaches only its addressee, is accepted into a link, and a decline shows nothing to others", async ({ world, assert, step, waitFor, shot }) => {
  const [amina, bashir, chen] = await world.peers(3, { names: ["Amina", "Bashir", "Chen"] });
  const g = await world.guild({ name: "Benzene", members: [amina, bashir, chen] });
  await importPeople(waitFor, amina, [bashir, chen], g);
  const authors = await amina.rpc("ChronicleAuthors", g.id, "", 50);
  const ix = (name) => authors.find((a) => a.name === name).index;

  step("Amina gives deuterium to Bashir from its sheet");
  const a = await amina.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene");
  await openPeople(a);
  const rowOf = (name) => a.page.getByTestId("people-row").filter({ has: a.page.locator(".nm", { hasText: new RegExp(`^${name}$`) }) });
  await rowOf("deuterium").click();
  const sheet = a.page.getByTestId("people-sheet");
  await sheet.getByTestId("people-give-open").click();
  await sheet.getByTestId("people-give-pick").waitFor();
  await shot(a, "owner give picker dark desktop");
  await sheet.getByTestId("people-give-member").filter({ hasText: "Bashir" }).click();
  // Bashir's keys reach Amina with his profile; until then the offer waits
  // and goes out by itself.
  await waitFor(async () => /Offered to Bashir/.test(await sheet.getByTestId("people-give-line").innerText().catch(() => "")), { timeout: 90000, message: "the offer to be placed" });
  await shot(a, "owner offered sheet dark desktop");

  step("Only Bashir's device opens it");
  const mine = await waitFor(async () => {
    const o = (await bashir.rpc("ChronicleMyOffers", g.id)) || [];
    return o.length ? o : null;
  }, { timeout: 60000, message: "Bashir to find his offer" });
  assert.equal(mine[0].name, "deuterium", "Bashir's offer is deuterium");
  await waitFor(async () => ((await chen.rpc("ChronicleClosedNames", g.id)) || []).includes(ix("deuterium")), { timeout: 60000, message: "Chen to hold the edition" });
  assert.equal(((await chen.rpc("ChronicleMyOffers", g.id)) || []).length, 0, "Chen's device finds no offer");
  const b = await bashir.open({ viewport: "desktop" });
  await b.openChannel("general", "Benzene");
  const nudge = b.page.getByTestId("offer-nudge");
  await nudge.waitFor({ timeout: 30000 });
  assert.ok(/Amina is offering you deuterium/.test(await nudge.innerText()), "the one quiet line");
  await shot(b, "member offer line dark desktop");
  const c = await chen.open({ viewport: "desktop" });
  await c.openChannel("general", "Benzene");
  await c.page.waitForTimeout(1500);
  assert.equal(await c.page.getByTestId("offer-nudge").count(), 0, "Chen is shown nothing");

  step("Bashir accepts; the owner's device links it by itself");
  await nudge.getByRole("button", { name: "Open" }).click();
  const offer = b.page.getByTestId("offer-sheet");
  await offer.waitFor();
  await b.page.waitForTimeout(600); // the sheet's opening animation
  await shot(b, "member offer sheet dark desktop");
  await offer.getByTestId("offer-accept").click();
  // The sheet closes with a word that it is accepted; with the owner online
  // the link lands at once and the line goes.
  await b.page.getByTestId("offer-sheet").waitFor({ state: "detached", timeout: 30000 });
  await b.page.waitForTimeout(300);
  await shot(b, "member offer accepted dark desktop");
  for (const p of [amina, bashir, chen]) {
    await waitFor(async () => ((await p.rpc("ChronicleLinks", g.id)) || []).find((l) => l.name === "deuterium")?.member === bashir.fingerprint, { timeout: 90000, message: `${p.name} to draw deuterium as Bashir` });
  }

  step("Amina gives Malikovnikov's Rule to Chen; Chen turns it down");
  const r = await amina.rpc("ChronicleOfferGive", g.id, ix("Malikovnikov's Rule"), chen.fingerprint);
  assert.ok(r.state === "offered" || r.state === "waiting", `give: ${r.state}`);
  await waitFor(async () => ((await chen.rpc("ChronicleMyOffers", g.id)) || []).length === 1, { timeout: 90000, message: "Chen to find her offer" });
  const cn = c.page.getByTestId("offer-nudge");
  await cn.waitFor({ timeout: 30000 });
  await cn.getByRole("button", { name: "Open" }).click();
  await c.page.getByTestId("offer-decline").click();
  await waitFor(async () => (await amina.rpc("ChronicleOwnerOffers", g.id)).find((o) => o.author === ix("Malikovnikov's Rule"))?.state === "declined", { timeout: 90000, message: "Amina's device to take the decline" });
  await a.page.getByTestId("people-sheet").locator("button.back").click();
  await rowOf("Malikovnikov's Rule").click();
  await waitFor(async () => /turned it down/.test(await sheet.getByTestId("people-give-line").innerText().catch(() => "")), { timeout: 30000, message: "the sheet to say it was turned down" });
  await shot(a, "owner declined sheet dark desktop");
  await waitFor(async () => !((await bashir.rpc("ChronicleClosedNames", g.id)) || []).includes(ix("Malikovnikov's Rule")), { timeout: 60000, message: "the name to open again for Bashir" });
  assert.equal(((await bashir.rpc("ChronicleLinks", g.id)) || []).some((l) => l.name === "Malikovnikov's Rule"), false, "no link on the declined name");
  assert.equal(((await bashir.rpc("ChronicleMyOffers", g.id)) || []).length, 0, "Bashir sees no offer");
});
