// A guild's own invite (CI1) opened as a link: concord://join?c=<code>, which
// the project's invite page (docs/j) hands to the app. Until 0.69.38 only a
// personal invite (CP1) was taken from a link; a guild code did nothing at all
// on the desktop, and the owner's community moves over by tapping one.
//
//  1. Nothing running and no account (desktop and phone width): the app starts
//     holding the link, the first-run screen names the guild and still asks a
//     name, the link survives account creation and the recovery phrase, and
//     Join stands ready with the code; one press, and the new member is in the
//     guild with its channels and its history on screen. Nothing joins before
//     that press.
//  2. Already running and signed in: the link reaches the open window.
//  3. A code typed by hand stays in its box while the preview appears, which
//     used to fold the box away mid-code.
//
// With SHOTS_OUT set it writes the first-run screen, the ready Join dialog
// and the landed guild, desktop and phone.
import { execFileSync } from "node:child_process";
import path from "node:path";
import { test } from "../harness.mjs";

const PIXEL = { width: 412, height: 915 };

async function ownerWithGuild(world) {
  const [owner] = await world.peers(1, { names: ["Owner"] });
  const g = await owner.rpc("CreateGuild", "Harbor");
  const general = g.channels.find((c) => c.name === "general") || g.channels[0];
  await owner.rpc("CreateChannel", g.id, "notices", "text", "");
  for (let i = 1; i <= 5; i++) await owner.sendRaw(general.id, `welcome line ${i}`);
  const code = await owner.rpc("InviteCode", g.id);
  return { owner, g, general, code };
}

test("a guild invite link from a cold start with no account lands in the guild", async ({ world, assert, step, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const { g, code } = await ownerWithGuild(world);
  const link = `concord://join?c=${code}`;

  for (const [form, viewport, mobile] of [["desktop", "desktop", false], ["phone", PIXEL, true]]) {
    step(`${form}: nothing running, no account; the OS starts Concord with the link`);
    const [p] = await world.peers(1, { names: [`New${form}`], start: false });
    p.args = [link];
    await p.start();
    const a = await p.open({ unlock: false, viewport, mobile, scale: mobile ? 2 : 1 });
    await a.page.goto(`${p.url}/?t=${p.token}`, { waitUntil: "domcontentloaded" });
    await a.page.locator('input[aria-label="Choose a passphrase"]').waitFor({ timeout: 20000 });
    const note = a.page.getByTestId("first-run-invite");
    await note.waitFor({ timeout: 15000 });
    assert.ok((await note.textContent()).includes("Harbor"), "first run names the guild");
    // A reload before the account exists keeps the invite (walkthrough 0.69.38).
    await a.page.reload({ waitUntil: "domcontentloaded" });
    await note.waitFor({ timeout: 15000 });
    const name = a.page.getByRole("textbox", { name: "Your name" });
    assert.equal(await name.count(), 1, "a guild invite still asks a name (no persona brings one)");
    if (out) await a.screenshot(path.join(out, `guild-link-first-run-${form}.png`));

    step(`${form}: account, recovery phrase, and Join stands ready with the code`);
    await name.fill(`Newcomer ${form}`);
    await a.page.locator('input[aria-label="Choose a passphrase"]').fill(p.passphrase);
    await a.page.locator('input[aria-label="Confirm passphrase"]').fill(p.passphrase);
    await a.page.getByRole("button", { name: "Create account" }).click();
    await a.page.getByRole("button", { name: "Show the phrase" }).click({ timeout: 30000 });
    const words = (await p.rpc("RevealMnemonic", p.passphrase)).trim().split(/\s+/);
    await a.page.getByRole("button", { name: "I've written it down" }).click();
    for (const input of await a.page.locator('input[aria-label^="Word "]').all()) {
      await input.fill(words[Number(/Word (\d+)/.exec(await input.getAttribute("aria-label"))[1]) - 1]);
    }
    await a.page.getByRole("button", { name: "Confirm" }).click();
    const ready = a.page.getByTestId("join-pasted");
    await ready.waitFor({ timeout: 30000 });
    assert.match(await ready.innerText(), /Invitation to\s+Harbor\s+from your link/);
    await a.page.getByText("You're invited — step in.").waitFor();
    if (out) await a.page.waitForTimeout(2500), await a.screenshot(path.join(out, `guild-link-join-ready-${form}.png`));
    await a.page.waitForTimeout(1500);
    assert.equal((await p.guilds()).filter((x) => x.id === g.id).length, 0, "joined before Join was pressed");

    step(`${form}: one press, and the new member is in Harbor with its history`);
    await a.page.getByRole("button", { name: "Join", exact: true }).click();
    await waitFor(async () => (await p.guilds()).some((x) => x.id === g.id), { timeout: 90000, message: "the join" });
    if (mobile) {
      // A phone lands on the guild's channel list or straight in a channel.
      const general = a.page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first();
      if (await general.isVisible().catch(() => false)) await general.click();
    }
    await a.page.getByText("welcome line 5", { exact: true }).waitFor({ timeout: 60000 });
    if (mobile) await a.back().catch(() => {});
    await a.page.locator(".channel").filter({ hasText: /notices/ }).first().waitFor({ timeout: 30000 });
    if (out) await a.page.waitForTimeout(2500), await a.screenshot(path.join(out, `guild-link-landed-${form}.png`));
    assert.equal((await p.rpc("Identity")).displayName, `Newcomer ${form}`);
    await a.close();
    await p.stop();
  }
});

test("a guild invite link reaches a running app, and a typed code stays in its box", async ({ world, assert, step, waitFor }) => {
  const { code } = await ownerWithGuild(world);
  const [carol] = await world.peers(1, { names: ["Carol"] });
  const app = await carol.open({ viewport: "desktop" });

  step("signed in and running; the OS starts a second copy with the link");
  const env = {
    ...process.env,
    CONCORD_HOME: carol.home,
    XDG_CONFIG_HOME: path.join(carol.home, "xdg-config"),
    CONCORD_WEB_ADDR: `127.0.0.1:${carol.port}`,
    CONCORD_NO_OPEN: "1",
    XDG_RUNTIME_DIR: carol.runtimeDir(),
  };
  execFileSync(world.bin, [`concord://join?c=${code}`], { env, timeout: 15000 });
  await app.dialog().getByTestId("join-pasted").waitFor({ timeout: 15000 });
  await app.dialog().getByText("Harbor").first().waitFor();
  await app.closeModals();

  step("a cut or foreign link opens nothing");
  execFileSync(world.bin, [`concord://join?c=${code.slice(0, 40)}`], { env, timeout: 15000 });
  execFileSync(world.bin, [`concord://join?c=CI1${"A".repeat(5000)}`], { env, timeout: 15000 });
  await app.page.waitForTimeout(1500);
  assert.equal(await app.page.getByTestId("join-pasted").count(), 0, "a broken link opened the Join dialog");

  step("the code typed by hand: the box stays while the preview appears");
  await app.page.getByRole("button", { name: "Join with an invite code" }).first().click();
  const box = app.dialog().getByRole("textbox", { name: "Invite code" });
  await box.click();
  // In chunks, the way a person copies it off another screen. The box must
  // stay, and a code not yet whole must not read as an invitation to step in.
  for (let i = 0; i < code.length; i += 7) {
    await box.pressSequentially(code.slice(i, i + 7), { delay: 1 });
    if (i + 7 < code.length) {
      assert.ok(await box.isVisible(), `the box folded away after ${i + 7} of ${code.length} characters`);
      assert.equal(await app.dialog().getByTestId("join-pasted").count(), 0, "the box gave way to the summary mid-code");
      assert.equal(await app.dialog().getByText("You're invited — step in.").count(), 0, `a code cut at ${i + 7} reads as whole`);
    }
  }
  await app.dialog().getByText("You're invited — step in.").waitFor({ timeout: 5000 });
  assert.ok(await box.isVisible(), "the typed code folded away once whole");
  assert.equal(await box.inputValue(), code, "the typed code was cut");
  await app.dialog().getByRole("button", { name: "Join", exact: true }).click();
  await waitFor(async () => (await carol.guilds()).some((x) => x.name === "Harbor"), { timeout: 90000, message: "the join" });
});
