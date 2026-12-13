// A device and an account that never chose a theme follow the system's light
// or dark, on the login screen and in the shell. Settings
// saved before the default changed keep the dark look they always had.
import { test } from "../harness.mjs";

const ground = (page) => page.evaluate(() => document.documentElement.dataset.ground);

test("a fresh device follows the system: light on a light system, dark on a dark one", async ({ world, assert, step }) => {
  const [fresh] = await world.peers(1, { names: ["Fresh"], start: false });
  await fresh.start();
  for (const scheme of ["light", "dark"]) {
    step(`${scheme} system`);
    const app = await fresh.open({ unlock: false, colorScheme: scheme });
    const { page } = app;
    await page.goto(`${fresh.url}/?t=${fresh.token}`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "Create your account" }).waitFor();
    assert.equal(await ground(page), scheme, `the login screen is ${scheme}`);
    await app.close();
  }
});

test("an account that never chose follows the system; a saved choice, and old settings, stay", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  step("no theme chosen: light on a light system");
  let app = await alice.open({ colorScheme: "light" });
  assert.equal(await ground(app.page), "light");
  step("Dark chosen: dark on a light system");
  await app.prefs({ theme: "dark" });
  await app.reload();
  assert.equal(await ground(app.page), "dark");
  step("settings saved before the theme existed: dark, as they always were");
  await app.prefs({ density: "cozy" }, { replace: true });
  await app.reload();
  assert.equal(await ground(app.page), "dark");
  assert.deepEqual(app.errors, [], app.errors.join("\n"));
});
