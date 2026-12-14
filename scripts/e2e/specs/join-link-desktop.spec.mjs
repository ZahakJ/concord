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

  step("Concord is running and signed in; the OS starts a second copy with the link");
  const [carol] = await world.peers(1, { names: ["Carol"] });
  const app = await carol.open({ viewport: "desktop" });
  execFileSync(world.bin, [LINK], {
    env: {
      ...process.env,
      CONCORD_HOME: carol.home,
      XDG_CONFIG_HOME: path.join(carol.home, "xdg-config"),
      CONCORD_WEB_ADDR: `127.0.0.1:${carol.port}`,
      CONCORD_NO_OPEN: "1",
      XDG_RUNTIME_DIR: carol.runtimeDir(),
    },
    timeout: 15000,
  });
  const box = app.dialog().getByRole("textbox").first();
  await waitFor(async () => (await box.inputValue().catch(() => "")) === CODE, { timeout: 15000, message: "the Join dialog to come up with the invite" });
  await app.dialog().getByText("Benzene").first().waitFor();
  await shots(app, "join-link", "after", "desktop");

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
      await a.close();
      await p.stop();
    }
  }
});
