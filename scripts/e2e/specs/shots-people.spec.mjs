// Before/after shots of the owner's People page (docs/MIGRATION-DISCORD.md
// 2.18): the page, a name's sheet with two askers, and a held name's card as
// a member sees it. Desktop and phone, light and dark. SHOTS_OUT copies them
// out; SHOTS_TAG=before runs the same scene on a build without People, where
// the owner's side is Migration › Link requests. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";
import { PEOPLE, writePeopleExport } from "../fixtures/people-export.mjs";

test("shots: People", async ({ world, waitFor, shot }) => {
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  const [amina, bashir, chen, dalia] = await world.peers(4, { names: ["Amina", "Bashir", "Chen", "Dalia"] });
  const g = await world.guild({ name: "Benzene", members: [amina, bashir, chen, dalia] });
  const dir = path.join(amina.home, "..", "people-export");
  fs.mkdirSync(dir, { recursive: true });
  writePeopleExport(dir, PEOPLE);
  const job = await amina.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await amina.rpc("ChronicleImportStatus", job);
    return st && !st.running && st.finished;
  }, { timeout: 120000, message: "the import" });
  for (const p of [bashir, chen, dalia]) await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: "the archive" });
  const chron = await amina.rpc("ChronicleInfo", g.id);
  const authors = await amina.rpc("ChronicleAuthors", g.id, "", 50);
  const ix = (name) => authors.find((a) => a.name === name).index;

  // The same requests in both builds: two for deuterium, one for Kepler's
  // Third, and the owner's own.
  await chen.rpc("ChronicleLinkClaim", g.id, chron.id, ix("deuterium"), "");
  await dalia.rpc("ChronicleLinkClaim", g.id, chron.id, ix("deuterium"), "");
  await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, ix("Kepler's Third"), "");
  await waitFor(async () => ((await amina.rpc("ChronicleLinkQueue", g.id)) || []).length === 3, { timeout: 60000, message: "three requests" });
  if (tag === "after") {
    await amina.rpc("ChronicleCustodyHold", g.id, [ix("Malikovnikov's Rule"), ix("quinoline")]);
    await waitFor(async () => ((await bashir.rpc("ChronicleClosedNames", g.id)) || []).includes(ix("Malikovnikov's Rule")), { timeout: 60000, message: "the hold" });
  }
  const page = tag === "after" ? "People" : "Migration";

  for (const theme of ["dark", "light"]) {
    // ---- desktop ----
    let a = await amina.open({ viewport: { width: 1440, height: 900 }, colorScheme: theme });
    await a.prefs({ theme });
    await a.reload();
    await a.openChannel("general", "Benzene");
    await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
    await a.dialog().locator("button.r-item", { hasText: new RegExp(`^\\s*${page}\\s*$`) }).first().click();
    await sleep(900);
    await save(a, `people-${tag}-desktop-${theme}`);
    if (tag === "after") {
      await a.page.getByTestId("people-wait-row").filter({ hasText: "deuterium" }).click();
      await a.page.getByTestId("people-sheet").waitFor();
    } else {
      await a.page.getByTestId("link-request").filter({ hasText: "Chen" }).getByRole("button", { name: "Confirm…" }).click();
      await a.page.getByTestId("confirm-sheet").waitFor();
    }
    await sleep(500);
    await save(a, `people-sheet-${tag}-desktop-${theme}`);
    await a.close();

    let b = await bashir.open({ viewport: { width: 1440, height: 900 }, colorScheme: theme });
    await b.prefs({ theme });
    await b.reload();
    await b.openChannel("general", "Benzene");
    await b.page.locator(".arc-sender", { hasText: "Malikovnikov's Rule" }).last().click();
    await b.page.locator(".arc-card").first().waitFor();
    await sleep(600);
    await save(b, `held-card-${tag}-desktop-${theme}`);
    await b.close();

    // ---- phone ----
    a = await amina.open({ viewport: "phone", colorScheme: theme });
    await a.prefs({ theme });
    await a.reload();
    await a.phoneHome();
    await a.page.getByRole("button", { name: "Guild settings" }).first().click();
    await a.page.locator(".dialog").last().locator("button.row", { hasText: new RegExp(`^\\s*${page}\\s*$`) }).first().click();
    await sleep(900);
    await save(a, `people-${tag}-phone-${theme}`);
    if (tag === "after") {
      await a.page.getByTestId("people-wait-row").filter({ hasText: "deuterium" }).click();
      await a.page.getByTestId("people-sheet").waitFor();
    } else {
      await a.page.getByTestId("link-request").filter({ hasText: "Chen" }).getByRole("button", { name: "Confirm…" }).click();
      await a.page.getByTestId("confirm-sheet").waitFor();
    }
    await sleep(500);
    await save(a, `people-sheet-${tag}-phone-${theme}`);
    await a.close();

    b = await bashir.open({ viewport: "phone", colorScheme: theme });
    await b.prefs({ theme });
    await b.reload();
    await b.openChannel("general", "Benzene");
    await b.page.locator(".arc-sender", { hasText: "Malikovnikov's Rule" }).last().click();
    await b.page.locator(".arc-card").first().waitFor();
    await sleep(600);
    await save(b, `held-card-${tag}-phone-${theme}`);
    await b.close();
  }
});
