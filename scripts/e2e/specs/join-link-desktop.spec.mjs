// A concord://join link on the desktop (PERSONAL-INVITES 4.3, 4.4). The OS
// starts the app with the link as its argument. With Concord already
// running, that second process hands the link to the running one over the
// launch socket and exits, and the open window's Join dialog comes up with
// the invite filled in. With nothing running, the app starts holding it, and
// the first-run screen says there is an invite and asks no name.
//
// With SHOTS_OUT set it writes the first-run screen before (no invite) and
// after (an invite), and the filled-in Join dialog: Pixel and 1440, light and
// dark.
import { execFileSync } from "node:child_process";
import path from "node:path";
import { test } from "../harness.mjs";

const PIXEL = { width: 412, height: 915 };
// Minted by this build (internal/app/pinvite_landing_test.go).
const CODE =
  "CP1AQEGah8AwP_uB0JlbnplbmUBJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AQEIBH8AAAEGuiwBATEEfwAAAQa6LaUDJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fgMOl2gY";
const LINK = `concord://join?c=${CODE}`;

test("a join link reaches the running app, or the first-run screen", async ({ world, assert, step, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const shots = async (app, surface, when, form) => {
    if (!out) return;
    for (const theme of ["light", "dark"]) {
      await app.page.emulateMedia({ colorScheme: theme });
      await app.prefs({ theme }).catch(() => {});
      await app.page.waitForTimeout(450);
      await app.screenshot(path.join(out, `${surface}-${when}-${form}-${theme}.png`));
    }
  };

  // The invited phone first run, carried on: the person closes the Join
  // dialog, and the app asks for the name the persona would have brought.
  const nameFlow = async (n, na, form) => {
    step("first run from an invite, Join closed: the app asks for a name (review 31)");
    await na.page.locator('input[aria-label="Choose a passphrase"]').fill(n.passphrase);
    await na.page.locator('input[aria-label="Confirm passphrase"]').fill(n.passphrase);
    await na.page.getByRole("button", { name: "Create account" }).click();
    await na.page.getByRole("button", { name: "Show the phrase" }).click({ timeout: 30000 });
    const words = (await n.rpc("RevealMnemonic", n.passphrase)).trim().split(/\s+/);
    await na.page.getByRole("button", { name: "I've written it down" }).click();
    for (const input of await na.page.locator('input[aria-label^="Word "]').all()) {
      await input.fill(words[Number(/Word (\d+)/.exec(await input.getAttribute("aria-label"))[1]) - 1]);
    }
    await na.page.getByRole("button", { name: "Confirm" }).click();
    await na.page.getByText("A personal invite, made for one person").waitFor({ timeout: 30000 });
    // On a phone the Join sheet draws no Cancel (its × and grip close it).
    const joinSheet = na.page.locator('[role="dialog"]').filter({ hasText: "A personal invite, made for one person" });
    if (form === "phone") await joinSheet.getByRole("button", { name: "Close" }).first().click();
    else await na.page.getByRole("button", { name: "Cancel" }).click();
    const ask = na.page.getByTestId("name-ask");
    await ask.waitFor({ timeout: 20000 });
    const sheet = na.page.locator('[role="dialog"]').filter({ has: ask });
    assert.equal(await sheet.getByRole("button", { name: "Close" }).count(), 0, "the name sheet has a close button");
    await na.page.keyboard.press("Escape");
    await na.page.waitForTimeout(600);
    assert.ok(await ask.isVisible(), "Escape put the name sheet away without a name");
    await shots(na, "name-ask", "after", form);
    await ask.getByRole("textbox", { name: "Your name" }).fill("Noor");
    await ask.getByRole("button", { name: "Continue" }).click();
    await ask.waitFor({ state: "detached", timeout: 10000 });
    assert.equal((await n.rpc("Identity")).displayName, "Noor");
  };

  step("Concord is running and signed in; the OS starts a second copy with the link");
  const [carol] = await world.peers(1, { names: ["Carol"] });
  const app = await carol.open({ viewport: "desktop" });
  const handEnv = (p) => ({
    ...process.env,
    CONCORD_HOME: p.home,
    XDG_CONFIG_HOME: path.join(p.home, "xdg-config"),
    CONCORD_WEB_ADDR: `127.0.0.1:${p.port}`,
    CONCORD_NO_OPEN: "1",
    XDG_RUNTIME_DIR: p.runtimeDir(),
  });
  execFileSync(world.bin, [LINK], { env: handEnv(carol), timeout: 15000 });
  // A filled-in dialog shows "Invitation to … pasted." in place of the code;
  // Change brings the code's box back, and it must hold the link's code.
  const box = app.dialog().getByRole("textbox").first();
  const filled = async (message) => {
    await app.dialog().getByTestId("join-pasted").waitFor({ timeout: 15000 });
    await app.dialog().getByTestId("join-pasted").getByRole("button", { name: "Change" }).click();
    await waitFor(async () => (await box.inputValue().catch(() => "")) === CODE, { timeout: 15000, message });
  };
  await filled("the Join dialog to come up with the invite");
  await app.dialog().getByText("Benzene").first().waitFor();
  await shots(app, "join-link", "after", "desktop");

  step("a link that arrives over an open dialog waits behind it (review 31 L5)");
  await app.closeModals();
  const settings = await app.openSettings();
  execFileSync(world.bin, [LINK], { env: handEnv(carol), timeout: 15000 });
  await app.page.waitForTimeout(1500);
  assert.ok(await settings.isVisible(), "the open dialog was replaced by the link");
  assert.equal(await app.page.getByText("A personal invite, made for one person").count(), 0, "the Join dialog jumped over the open one");
  // One Escape: the queued Join dialog opens the moment Settings closes, and
  // closeModals would close that too.
  await app.page.keyboard.press("Escape");
  await filled("the queued invite to open once the dialog closed");
  await app.closeModals();

  step("a link with anything beside it is refused, and nothing reaches the app (review 31 L1)");
  let refused = 0;
  try {
    execFileSync(world.bin, [LINK, "--uninstall"], { env: handEnv(carol), timeout: 15000, stdio: "pipe" });
  } catch (e) {
    refused = e.status;
  }
  assert.equal(refused, 2, "a link with another argument exits refused");
  await app.page.waitForTimeout(1500);
  assert.equal(await app.page.getByText("A personal invite, made for one person").count(), 0);

  step("nothing running: the app starts with the link, and first run says so");
  for (const [form, viewport, mobile] of [["desktop", "desktop", false], ["phone", PIXEL, true]]) {
    for (const invited of [false, true]) {
      const [p] = await world.peers(1, { names: [`${form}${invited ? "Inv" : "Plain"}`], start: false });
      if (invited) p.args = [LINK];
      await p.start();
      const a = await p.open({ unlock: false, viewport, mobile, scale: mobile ? 2 : 1 });
      await a.page.goto(`${p.url}/?t=${p.token}`, { waitUntil: "domcontentloaded" });
      const pass = a.page.locator('input[aria-label="Choose a passphrase"]');
      await pass.waitFor({ timeout: 20000 });
      if (invited) {
        await a.page.getByTestId("first-run-invite").waitFor({ timeout: 15000 });
        assert.ok((await a.page.getByTestId("first-run-invite").textContent()).includes("Benzene"));
        assert.equal(await a.page.getByRole("textbox", { name: "Your name" }).count(), 0, "first run from an invite asks no name");
      } else {
        assert.equal(await a.page.getByTestId("first-run-invite").count(), 0);
      }
      await shots(a, "first-run-invite", invited ? "after" : "before", form);
      if (invited) await nameFlow(p, a, form);
      await a.close();
      await p.stop();
    }
  }
});
