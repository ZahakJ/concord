// Personal invites in the running app (docs/PERSONAL-INVITES.md 2.3 to 2.7).
// Alice imports the guild's Discord export, maps its accounts, and mints a
// personal invite for Grace with `concord invites`. Carol, who is in no guild,
// pastes the link into the Join dialog: she is let in with nothing linked and
// asked whether she is Grace. She closes the sheet unanswered; the question
// waits in the channel list and reopens it. She says yes. Every member then
// sees her as Grace, marked unconfirmed on her live messages and in the
// roster, until Alice confirms the link by hand.
//
// With SHOTS_OUT set it writes the before/after pairs for the consent sheet,
// the pending nudge and the unconfirmed mark: Pixel (412x915) and desktop
// (1440), light and dark.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const PIXEL = { width: 412, height: 915 };

test("a personal invite lets one person in, asks, and links them unconfirmed", async ({ world, assert, step, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const pair = async (app, surface, when, form, theme) => {
    if (!out) return;
    await app.prefs({ theme });
    await app.page.waitForTimeout(450);
    await app.screenshot(path.join(out, `${surface}-${when}-${form}-${theme}.png`));
  };
  const both = async (app, surface, when, form) => {
    await pair(app, surface, when, form, "light");
    await pair(app, surface, when, form, "dark");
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
  await waitFor(async () => (await bashir.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "Bashir to have the archive" });
  const loc = await alice.rpc("ChronicleLocateExport", g.id, dir);
  assert.ok(loc.withIds >= 2, `located ${JSON.stringify(loc)}`);

  step("Alice mints Grace's invite with the CLI, her app closed");
  const work = path.join(alice.home, "..", "invites");
  fs.mkdirSync(work, { recursive: true, mode: 0o700 });
  fs.chmodSync(work, 0o700);
  const cli = path.join(work, "concord");
  execFileSync("go", ["build", "-o", cli, "./cmd/concord"], { cwd: repo, stdio: "ignore" });
  await alice.stop();
  // The invite carries the addresses of the process that mints it. Alice's
  // node is set up as an installed one is: her rendezvous saved in its
  // network settings (so the code carries a circuit through it) and one
  // listen port, so the CLI and the app she starts again answer at the same
  // place.
  const port = await new Promise((resolve) => {
    const srv = net.createServer().listen(0, "127.0.0.1", () => {
      const p = srv.address().port;
      srv.close(() => resolve(p));
    });
  });
  fs.writeFileSync(path.join(alice.home, "netconfig.json"), JSON.stringify({ bootstrap: world.bootstrap.split(","), publicDHT: false, listenPort: port }), { mode: 0o600 });
  const env = {
    ...process.env,
    CONCORD_HOME: alice.home,
    XDG_CONFIG_HOME: path.join(alice.home, "xdg-config"),
    XDG_RUNTIME_DIR: alice.runtimeDir(),
    CONCORD_PASSPHRASE: alice.passphrase,
    CONCORD_DISABLE_MDNS: "1",
    CONCORD_BOOTSTRAP: world.bootstrap,
  };
  const plan = execFileSync(cli, ["invites", "plan", "--guild", "Benzene", "--min-messages", "1"], { env }).toString();
  const graceLine = plan.split("\n").find((l) => !l.startsWith("#") && l.split("\t")[2] === "Grace");
  assert.ok(graceLine, `Grace is in the plan:\n${plan}`);
  const cols = graceLine.split("\t");
  cols[5] = "Chemists=#2f9e8f|Night owls=#8b5cf6";
  fs.writeFileSync(path.join(work, "plan.tsv"), cols.join("\t") + "\n");
  execFileSync(cli, ["invites", "mint", "--guild", "Benzene", "--plan", path.join(work, "plan.tsv"), "--out", path.join(work, "outbox.jsonl")], { env });
  const minted = JSON.parse(fs.readFileSync(path.join(work, "outbox.jsonl"), "utf8").trim().split("\n")[0]);
  assert.ok(minted.url.includes("#c=CP1"), `a personal link: ${minted.url}`);
  await alice.start();
  await alice.unlock();

  step("Carol pastes the link into the Join dialog");
  const pasted = `Grace, this is for you: ${minted.url}`;
  const cd = await carol.open({ viewport: "desktop" });
  await cd.switcherAction("Join with an invite code");
  await cd.page.locator('textarea[placeholder="Paste invite code here…"]').fill(pasted);
  await cd.page.getByText("A personal invite, made for one person").waitFor();
  await both(cd, "pinvite-consent", "before", "desktop");
  await cd.closeModals();
  const c = await carol.open({ viewport: PIXEL, mobile: true, scale: 2 });
  await c.switcherAction("Join with an invite code");
  const box = c.page.locator('textarea[placeholder="Paste invite code here…"]');
  await box.fill(pasted);
  await c.page.getByText("A personal invite, made for one person").waitFor();
  await both(c, "pinvite-consent", "before", "phone");
  // Alice has just come back; until she holds her relay reservation again
  // the dialog says her code's owner is not reachable, and Carol tries again.
  const sheet = c.page.getByTestId("pinvite-consent");
  await waitFor(async () => {
    if (await sheet.count()) return true;
    const join = c.dialog().getByRole("button", { name: "Join", exact: true });
    if ((await join.count()) && (await join.isEnabled())) await join.click().catch(() => {});
    await c.page.waitForTimeout(3000);
    return (await sheet.count()) > 0;
  }, { timeout: 120000, interval: 500, message: "Carol's redeem to go through" }).catch(async (e) => {
    const said = await c.page.locator(".modal, [role=dialog]").allInnerTexts().catch(() => []);
    const pend = await carol.rpc("PersonalInvites").catch((x) => String(x));
    throw new Error(`${e.message}; on screen ${JSON.stringify(said).slice(0, 400)}; pending ${JSON.stringify(pend).slice(0, 300)}`);
  });

  step("she is in, nothing is linked, and the sheet asks");
  try {
    await sheet.waitFor({ timeout: 60000 });
  } catch (e) {
    await c.screenshot(path.join(work, "no-sheet.png"));
    const text = await c.page.locator(".modal, [role=dialog]").allInnerTexts().catch(() => []);
    throw new Error(`no consent sheet; on screen: ${JSON.stringify(text).slice(0, 600)}; ${e.message}`);
  }
  assert.equal((await alice.rpc("ChronicleLinks", g.id))?.length || 0, 0, "a redeem links nothing");
  const sas = (await c.page.getByTestId("pinvite-sas").innerText()).trim();
  assert.ok(/^\d{4}$/.test(sas), `four digits: ${sas}`);
  await c.page.waitForTimeout(400);
  await both(c, "pinvite-consent", "after", "phone");

  step("closed unanswered, the question waits in the channel list");
  // Before: the guild as a member with nothing to answer sees it.
  const bp = await bashir.open({ viewport: PIXEL, mobile: true, scale: 2 });
  await bp.openGuild("Benzene");
  await both(bp, "pinvite-nudge", "before", "phone");
  const bd = await bashir.open({ viewport: "desktop" });
  await bd.openChannel("general", "Benzene");
  await both(bd, "pinvite-nudge", "before", "desktop");
  await c.closeModals();
  const nudge = c.page.getByTestId("pinvite-nudge");
  // On the phone the channel list is one step back from the channel.
  if (!(await nudge.isVisible())) await c.back();
  await nudge.waitFor({ timeout: 20000 });
  await both(c, "pinvite-nudge", "after", "phone");
  await nudge.getByRole("button", { name: "Answer" }).click();
  await sheet.waitFor();

  step("desktop: the same sheet");
  await cd.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: "Benzene", exact: true }).first().click();
  await cd.page.getByTestId("pinvite-nudge").waitFor({ timeout: 20000 });
  await both(cd, "pinvite-nudge", "after", "desktop");
  await cd.page.getByTestId("pinvite-nudge").getByRole("button", { name: "Answer" }).click();
  await cd.page.getByTestId("pinvite-consent").waitFor();
  await cd.page.waitForTimeout(400);
  await both(cd, "pinvite-consent", "after", "desktop");
  await cd.closeModals();

  step("Carol says something before she answers: no mark yet");
  await carol.send(g.allChannels[0].id, "hello again, it has been a while");
  const a = await alice.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene");
  await a.waitForMessage("hello again, it has been a while");
  await both(a, "pinvite-mark", "before", "desktop");
  const ap = await alice.open({ viewport: PIXEL, mobile: true, scale: 2 });
  await ap.openChannel("general", "Benzene");
  await ap.waitForMessage("hello again, it has been a while");
  await both(ap, "pinvite-mark", "before", "phone");

  step("she says yes; everyone sees her as Grace, unconfirmed");
  await c.page.getByTestId("pinvite-accept").click();
  await sheet.waitFor({ state: "detached", timeout: 30000 });
  for (const p of [alice, bashir, carol]) {
    await waitFor(async () => (await p.rpc("ChronicleLinks", g.id))?.some((l) => l.member === carol.fingerprint && l.unconfirmed && l.basis === "invite"),
      { timeout: 60000, message: `${p.name} to see Carol as Grace, unconfirmed` });
  }
  await a.page.getByTestId("unconfirmed-mark").first().waitFor({ timeout: 30000 });
  await both(a, "pinvite-mark", "after", "desktop");
  await ap.page.getByTestId("unconfirmed-mark").first().waitFor({ timeout: 30000 });
  await both(ap, "pinvite-mark", "after", "phone");
  assert.equal(await c.page.getByTestId("pinvite-nudge").count(), 0, "the answered question is gone");

  step("Alice confirms by hand; the mark goes for everyone");
  await alice.stop();
  execFileSync(cli, ["invites", "confirm", "--guild", "Benzene", minted.iid], { env });
  await alice.start();
  await alice.unlock();
  for (const p of [bashir, carol]) {
    await waitFor(async () => (await p.rpc("ChronicleLinks", g.id))?.some((l) => l.member === carol.fingerprint && !l.unconfirmed && l.confirmedBy === "owner"),
      { timeout: 90000, message: `${p.name} to see the link confirmed` });
  }
});
