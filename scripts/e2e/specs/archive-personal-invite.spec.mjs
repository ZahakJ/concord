// Personal invites in the running app (docs/PERSONAL-INVITES.md 2.3 to 2.7).
// Alice imports the guild's Discord export, maps its accounts, and mints a
// personal invite for Grace with `concord invites`. Carol, who is in no guild,
// pastes the link into the Join dialog: she is let in with nothing linked and
// asked whether she is Grace. She closes the sheet unanswered; the question
// waits in the channel list and reopens it. She says yes. Every member then
// sees her as Grace, with the name guard's fingerprint mark on her live
// messages and in the roster (MIGRATION-DISCORD 2.16: an unconfirmed link
// does not exempt its holder), until Alice confirms the link by hand.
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
  // The guild's nudge on the phone. The channel list is one step back from a
  // channel, and the nudge appears once the invites are read for the open
  // guild, a moment after it opens: wait for the nudge or for the way back to
  // it, whichever the screen offers first, rather than look once.
  const toNudge = async (app) => {
    const nudge = app.page.getByTestId("pinvite-nudge");
    const back = app.page.getByRole("button", { name: /^Back to (channels|messages)$/ });
    await waitFor(async () => (await nudge.isVisible()) || (await back.isVisible()), { timeout: 30000, message: "the nudge, or the way back to it" });
    if (!(await nudge.isVisible())) await app.back();
    await nudge.waitFor({ timeout: 20000 });
    return nudge;
  };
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

  step("Alice's host is down: Concord says so and waits for it (4.6)");
  await c.dialog().getByRole("button", { name: "Join", exact: true }).click();
  const waiting = c.page.getByTestId("pinvite-waiting");
  await waiting.waitFor({ timeout: 60000 }).catch(async (e) => {
    const said = await c.page.locator(".modal, [role=dialog]").allInnerTexts().catch(() => []);
    throw new Error(`no waiting nudge; on screen ${JSON.stringify(said).slice(0, 400)}; ${e.message}`);
  });
  assert.ok((await waiting.innerText()).includes("Benzene"), "the waiting nudge names the guild");
  await both(c, "pinvite-waiting", "after", "phone");
  await cd.page.getByTestId("pinvite-waiting").waitFor({ timeout: 20000 });
  await cd.page.mouse.move(900, 300);
  await both(cd, "pinvite-waiting", "after", "desktop");

  step("Alice comes back; Concord finishes joining by itself");
  await alice.start();
  await alice.unlock();
  await waitFor(async () => (await carol.rpc("PersonalInvites"))?.some((v) => v.state === "pending"), {
    timeout: 180000,
    interval: 1000,
    message: "the waiting invite to go through once Alice is back",
  });
  await waiting.waitFor({ state: "detached", timeout: 30000 });
  const sheet = c.page.getByTestId("pinvite-consent");
  await c.openGuild("Benzene");
  const firstNudge = await toNudge(c);
  await firstNudge.getByRole("button", { name: "Answer" }).click({ timeout: 30000 });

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
  const nudge = await toNudge(c);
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
  // In its place, the welcome card (4.4): the count, the first day, and the
  // code Discord is about to show.
  const welcome = c.page.getByTestId("pinvite-welcome");
  await welcome.waitFor({ timeout: 30000 });
  assert.ok((await welcome.innerText()).includes(sas), "the welcome card shows the check code");
  await both(c, "pinvite-welcome", "after", "phone");
  if (out) {
    // The same card at desktop width, in the same window.
    await c.page.setViewportSize({ width: 1440, height: 900 });
    await c.page.waitForTimeout(600);
    await both(c, "pinvite-welcome", "after", "desktop");
    await c.page.setViewportSize(PIXEL);
    await c.page.waitForTimeout(400);
  }
  await c.page.getByTestId("pinvite-enter").click();
  await welcome.waitFor({ state: "detached", timeout: 10000 });
  // The question is answered: its nudge goes with the sheet, not a read of
  // the invites later.
  assert.equal(await c.page.getByTestId("pinvite-nudge").count(), 0, "the answered question outlived its sheet");
  for (const p of [alice, bashir, carol]) {
    await waitFor(async () => (await p.rpc("ChronicleLinks", g.id))?.some((l) => l.member === carol.fingerprint && l.unconfirmed && l.basis === "invite"),
      { timeout: 60000, message: `${p.name} to see Carol as Grace, unconfirmed` });
  }
  // A new account takes the persona's name at the consent; Carol already
  // had one, so she takes Grace's herself. Until the link is confirmed she
  // is not its confirmed holder, and the guard marks her.
  if (!(await carol.rpc("Members", g.id)).find((m) => m.fingerprint === carol.fingerprint && m.name === "Grace")) {
    await carol.rpc("SetProfile", "Grace", "", "", "", "", "", "", "");
  }
  await a.page.getByTestId("name-mark").first().waitFor({ timeout: 30000 });
  await both(a, "pinvite-mark", "after", "desktop");
  await ap.page.getByTestId("name-mark").first().waitFor({ timeout: 30000 });
  await both(ap, "pinvite-mark", "after", "phone");
  assert.equal(await c.page.getByTestId("pinvite-nudge").count(), 0, "the answered question is gone");

  step("someone else opens the spent link: the Discord instruction comes first (2.10)");
  const [dave] = await world.peers(1, { names: ["Dave"] });
  for (const [form, viewport, mobile] of [["phone", PIXEL, true], ["desktop", "desktop", false]]) {
    const d = await dave.open(mobile ? { viewport, mobile: true, scale: 2 } : { viewport });
    await d.switcherAction("Join with an invite code");
    await d.page.locator('textarea[placeholder="Paste invite code here…"]').fill(pasted);
    await d.dialog().getByRole("button", { name: "Join", exact: true }).click();
    const used = d.page.getByTestId("pinvite-used");
    await used.waitFor({ timeout: 60000 });
    const lead = d.page.getByTestId("pinvite-used-lead");
    assert.equal((await lead.innerText()).trim(), "This invite was already used by someone else.");
    // First in the sheet, and the instruction straight after it.
    const order = await used.evaluate((el) => [...el.querySelectorAll("[data-testid]")].map((x) => x.dataset.testid));
    assert.deepEqual(order.slice(0, 2), ["pinvite-used-lead", "pinvite-used-discord"], `the sheet's order: ${order}`);
    assert.ok((await d.page.getByTestId("pinvite-used-discord").innerText()).includes("Not me"));
    await both(d, "pinvite-used", "after", form);
    await d.close();
  }

  step("Alice confirms by hand with her app open; the mark goes for everyone");
  // The app holds the profile; the command goes through its launch socket
  // and runs the step on the app's own state (internal/invitesrpc).
  execFileSync(cli, ["invites", "confirm", "--guild", "Benzene", minted.iid], { env: { ...env, CONCORD_WEB_ADDR: `127.0.0.1:${alice.port}` } });
  for (const p of [bashir, carol]) {
    await waitFor(async () => (await p.rpc("ChronicleLinks", g.id))?.some((l) => l.member === carol.fingerprint && !l.unconfirmed && l.confirmedBy === "owner"),
      { timeout: 90000, message: `${p.name} to see the link confirmed` });
  }
  // The confirmed holder goes by Grace plainly.
  await waitFor(async () => !(await bashir.rpc("Members", g.id))?.find((m) => m.fingerprint === carol.fingerprint)?.guard,
    { timeout: 60000, message: "the mark to go once the link is confirmed" });
});
