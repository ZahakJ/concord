// People and the register (docs/MIGRATION-DISCORD.md 2.18, slice 4). On a
// guild with an imported history:
//
//  1. The owner's People page lists every name, says the mode as a
//     sentence, holds bots and deleted accounts by default, and leaves
//     bots out of the list.
//  2. The owner holds a name back on its sheet; a member's request for it is
//     refused by the member's own client, and its card has nothing to press.
//  3. Two members ask for one name; the owner links one on the sheet and the
//     other is declined in the same edition, and is told the name went to
//     someone else. The owner then holds that name back, which does not
//     touch the link, and the name's History shows both acts.
//
// A second test opens People on a history of 4,096 names and measures it.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";
import { PEOPLE, writePeopleExport } from "../fixtures/people-export.mjs";

async function importPeople(world, waitFor, owner, others, g, authors) {
  const dir = path.join(owner.home, "..", `people-export-${authors.length}`);
  fs.mkdirSync(dir, { recursive: true });
  writePeopleExport(dir, authors);
  const job = await owner.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await owner.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 180000, message: "the import to finish" });
  for (const p of others) {
    await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: `${p.name} to have the archive` });
  }
  return dir;
}

async function openPeople(app) {
  await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  // The hub's rail has a group called People too; the page is a button.
  await app.dialog().locator("button.r-item", { hasText: /^\s*People\s*$/ }).first().click();
  await app.page.getByTestId("people-mode").waitFor({ timeout: 30000 });
}

test("the owner holds a name and links one of two askers; the register refuses what it closes", async ({ world, assert, step, waitFor, shot }) => {
  const [amina, bashir, chen, dalia] = await world.peers(4, { names: ["Amina", "Bashir", "Chen", "Dalia"] });
  const g = await world.guild({ name: "Benzene", members: [amina, bashir, chen, dalia] });
  await importPeople(world, waitFor, amina, [bashir, chen, dalia], g, PEOPLE);
  const chron = await amina.rpc("ChronicleInfo", g.id);
  const authors = await amina.rpc("ChronicleAuthors", g.id, "", 50);
  const ix = (name) => authors.find((a) => a.name === name).index;

  step("People lists every person, no bots; deleted accounts are held");
  const a = await amina.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene");
  await openPeople(a);
  assert.equal((await a.page.getByTestId("people-mode").innerText()).trim(), "Members may ask for their old messages. Change", "the mode as a sentence, and the word that changes it");
  const rowOf = (name) => a.page.getByTestId("people-row").filter({ has: a.page.locator(".nm", { hasText: new RegExp(`^${name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}$`) }) });
  // Bots are left out of People (0.69.33): Binary is not a row.
  await rowOf("Deleted User").first().waitFor({ timeout: 30000 });
  assert.equal(await rowOf("Binary").count(), 0, "a bot is not listed among people");
  assert.equal((await rowOf("Deleted User").first().locator(".st").innerText()).trim(), "", "a deleted account is not called held");
  assert.match(await rowOf("Deleted User").first().locator(".st").getAttribute("title"), /deleted account/, "it says why nobody can have it");
  await shot(a, "people dark desktop");

  step("Amina holds Malikovnikov's Rule back on its sheet");
  await rowOf("Malikovnikov's Rule").click();
  const sheet = a.page.getByTestId("people-sheet");
  await sheet.waitFor();
  assert.equal((await sheet.getByTestId("people-state").innerText()).trim(), "Nobody has this. Members may ask.", "an open name's sentence");
  await sheet.getByTestId("people-hold").click();
  await waitFor(async () => (await sheet.getByTestId("people-state").innerText()).trim() === "You are holding this back.", { message: "the held sentence" });
  await sheet.getByTestId("people-history").waitFor({ timeout: 15000 });
  assert.ok(/held it back on/.test(await sheet.getByTestId("people-history").innerText()), "History has the hold");
  await shot(a, "held name sheet dark desktop");

  step("Bashir's request for it is refused, and its card has nothing to press");
  await waitFor(async () => ((await bashir.rpc("ChronicleClosedNames", g.id)) || []).includes(ix("Malikovnikov's Rule")), { timeout: 60000, message: "Bashir to hold the register" });
  let refused = "";
  try {
    await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, ix("Malikovnikov's Rule"), "");
  } catch (e) {
    refused = String(e?.message || e);
  }
  assert.ok(/holding this name back/.test(refused), `the member's client refuses: ${refused}`);
  const b = await bashir.open({ viewport: "desktop" });
  await b.openChannel("general", "Benzene");
  await b.page.locator(".arc-sender", { hasText: "Malikovnikov's Rule" }).first().click();
  const card = b.page.locator(".arc-card").first();
  await card.waitFor();
  assert.equal(await card.getByTestId("arc-claim").count(), 0, "no way to ask on a held name");
  await card.getByTestId("arc-history").click();
  await card.locator(".history li").first().waitFor({ timeout: 15000 });
  assert.ok(/held it back/.test(await card.locator(".history").innerText()), "a member reads the name's History too");
  await shot(b, "held name card dark desktop");

  step("Chen and Dalia both ask for deuterium");
  const rc = await chen.rpc("ChronicleLinkClaim", g.id, chron.id, ix("deuterium"), "");
  const rd = await dalia.rpc("ChronicleLinkClaim", g.id, chron.id, ix("deuterium"), "");
  assert.ok(rc.claimId && rd.claimId, "two requests");
  await waitFor(async () => {
    const pv = await amina.rpc("ChroniclePeople", g.id);
    return pv.names.find((r) => r.name === "deuterium")?.asks?.length === 2;
  }, { timeout: 60000, message: "both requests to reach Amina" });
  await a.page.getByTestId("people-sheet").locator("button.back").click();
  const waitRow = a.page.getByTestId("people-wait-row").filter({ hasText: "deuterium" });
  await waitFor(async () => /Chen and Dalia both ask|Dalia and Chen both ask/.test(await waitRow.innerText().catch(() => "")), { timeout: 30000, message: "the Waiting row" });
  await shot(a, "people waiting dark desktop");

  step("Amina links Chen; Dalia is declined in the same edition");
  await waitRow.click();
  await sheet.waitFor();
  assert.ok(/both ask\. Linking one declines the other\./.test(await sheet.getByTestId("people-state").innerText()), "the two-asker sentence");
  await shot(a, "two askers sheet dark desktop");
  await sheet.getByTestId("people-ask").filter({ hasText: "Chen" }).getByTestId("people-link").click();
  await waitFor(async () => /is Chen since/.test(await sheet.getByTestId("people-state").innerText()), { timeout: 30000, message: "the linked sentence" });
  const mineD = await waitFor(async () => {
    const m = ((await dalia.rpc("ChronicleLinkMine", g.id)) || []).find((x) => x.claimId === rd.claimId);
    return m && m.state !== "pending" ? m : null;
  }, { timeout: 60000, message: "Dalia to hear" });
  assert.equal(mineD.state, "other", "Dalia's request: the name went to someone else");
  const links = await waitFor(async () => {
    const l = ((await dalia.rpc("ChronicleLinks", g.id)) || []).find((x) => x.name === "deuterium");
    return l || null;
  }, { timeout: 60000, message: "Dalia to see the link" });
  assert.equal(links.member, chen.fingerprint, "deuterium is Chen's");
  const d = await dalia.open({ viewport: "desktop" });
  await d.openChannel("general", "Benzene");
  // deuterium's rows now open Chen's card; the declined request is on her list.
  const declinedOnMine = ((await dalia.rpc("ChronicleLinkMine", g.id)) || []).some((x) => x.state === "other");
  assert.ok(declinedOnMine, "the decline is the member's to read");

  step("Holding deuterium does not touch Chen's link; History shows both acts");
  await sheet.getByTestId("people-unlink").waitFor();
  await amina.rpc("ChronicleCustodyHold", g.id, [ix("deuterium")]);
  await a.page.getByTestId("people-sheet").locator("button.back").click();
  await rowOf("deuterium").click();
  await sheet.waitFor();
  // Three: Dalia's request declined by the link, the link, the hold.
  await waitFor(async () => (await sheet.getByTestId("people-history").locator("li").count()) === 3, { timeout: 30000, message: "three lines of History" });
  const hist = await sheet.getByTestId("people-history").innerText();
  assert.ok(/linked it to Chen/.test(hist) && /held it back/.test(hist) && /declined Dalia's request/.test(hist), `History: ${hist}`);
  assert.ok(/is Chen since/.test(await sheet.getByTestId("people-state").innerText()), "still linked");
  assert.equal((await chen.rpc("ChronicleLinks", g.id)).find((x) => x.name === "deuterium")?.member, chen.fingerprint, "Chen keeps the link");
  await shot(a, "linked and held sheet dark desktop");
  await a.prefs({ theme: "light" });
  await a.page.waitForTimeout(400);
  await shot(a, "linked and held sheet light desktop");

  step("the moderation log has the lines, and agrees with the register");
  const log = (await amina.rpc("GovernanceLog", g.id, 0, 100)) || [];
  const entries = log.entries || log;
  assert.ok(entries.some((e) => e.type === "persona_hold" && e.name === "Malikovnikov's Rule"), "the hold of Malikovnikov's Rule is in the log");
  assert.ok(entries.some((e) => e.type === "link_add" && e.name === "deuterium" && e.roleId), "the link carries the name's id");
  assert.deepEqual(await amina.rpc("ChronicleRegisterCheck", g.id), [], "no disagreement");
  await d.close();
});

test("People opens fast on a history of 4,096 names", async ({ world, assert, step, waitFor, shot }) => {
  const [amina, bashir] = await world.peers(2, { names: ["Amina", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [amina, bashir] });
  const many = Array.from({ length: 4096 }, (_, i) => ({ name: `name ${String(i).padStart(4, "0")}`, messages: 1, portrait: i % 16 === 0 }));
  await importPeople(world, waitFor, amina, [bashir], g, many);

  step("the core answers People for 4,096 names");
  const t0 = Date.now();
  const pv = await amina.rpc("ChroniclePeople", g.id);
  const coreMs = Date.now() - t0;
  assert.equal(pv.names.length, 4096, "every name");
  const t1 = Date.now();
  await amina.rpc("ChroniclePeople", g.id);
  const coreWarm = Date.now() - t1;

  step("the page draws its first rows");
  const a = await amina.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene");
  const runs = [];
  for (let i = 0; i < 3; i++) {
    await a.page.evaluate(() => (globalThis.__peopleOpenMs = undefined));
    const t = Date.now();
    await openPeople(a);
    await a.page.getByTestId("people-row").first().waitFor();
    const wall = Date.now() - t;
    const page = await waitFor(() => a.page.evaluate(() => globalThis.__peopleOpenMs), { message: "the page's own measure" });
    const drawn = await a.page.getByTestId("people-row").count();
    runs.push({ wall, page, drawn });
    await a.closeModals();
  }
  console.log(`PERF people 4096: core cold ${coreMs} ms, warm ${coreWarm} ms; page ${JSON.stringify(runs)}`);
  for (const r of runs) assert.ok(r.drawn < 120, `only a window of rows is drawn (${r.drawn})`);
  assert.ok(Math.min(...runs.map((r) => r.page)) < 1500, `People opens in well under two seconds: ${JSON.stringify(runs)}`);

  step("scrolling to the end draws the last names");
  await openPeople(a);
  await a.page.getByTestId("people-row").first().waitFor();
  await a.page.getByTestId("people-list").evaluate((el) => {
    for (let p = el.parentElement; p; p = p.parentElement) {
      const o = getComputedStyle(p).overflowY;
      if (o === "auto" || o === "scroll") {
        p.scrollTop = p.scrollHeight;
        return;
      }
    }
  });
  await a.page.getByTestId("people-row").filter({ hasText: "name 0000" }).first().waitFor({ state: "detached", timeout: 10000 });
  await a.page.getByTestId("people-row").filter({ hasText: /name 40\d\d/ }).first().waitFor({ timeout: 10000 });
  await shot(a, "people 4096 end dark desktop");
});
