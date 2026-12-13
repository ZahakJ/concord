// Every screen before the shell, by its layout: the desktop's two halves (the
// form, keyboard first, and the brand beside it), the narrow window and the
// phone with the brand over the form, the starting state's skeleton, and the
// App Lock gate with its action in thumb reach on a phone.
import { test } from "../harness.mjs";

const fail = (status, body) => (r) => r.fulfill({ status, contentType: "application/json", body: JSON.stringify(body ?? {}) });

async function locked(world) {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  await alice.rpc("Logout");
  return alice;
}
async function load(app, peer) {
  await app.page.goto(`${peer.url}/?t=${peer.token}`, { waitUntil: "domcontentloaded" });
  return app.page;
}

test("desktop: the passphrase has focus, Enter unlocks, and the brand is beside the form", async ({ world, assert, step }) => {
  const alice = await locked(world);
  const app = await alice.open({ unlock: false, viewport: { width: 1280, height: 800 } });
  const page = await load(app, alice);
  const pass = page.locator('input[aria-label="Passphrase"]');
  await pass.waitFor();
  step("the field is focused on arrival");
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute("aria-label")), "Passphrase");
  step("the brand half says what Concord is, and is named for a screen reader");
  const hero = page.getByRole("complementary", { name: "About Concord" });
  assert.match(await hero.innerText(), /Nobody in between/);
  assert.equal(await page.locator(".stage .brand").isVisible(), false, "no second brand over the form");
  step("Enter submits");
  await pass.fill(alice.passphrase);
  await pass.press("Enter");
  await page.locator('[data-modal-overlay], .app').first().waitFor({ timeout: 20000 });
  assert.equal(await page.getByRole("heading", { name: "Unlock Concord" }).count(), 0);
});

test("a narrow window and a phone: no brand half, the brand over the form, nothing moves for the keyboard", async ({ world, assert, step, waitFor }) => {
  const [fresh] = await world.peers(1, { names: ["Fresh"], start: false });
  await fresh.start();
  step("820px wide: one column");
  const narrow = await fresh.open({ unlock: false, viewport: { width: 820, height: 900 } });
  let page = await load(narrow, fresh);
  await page.getByRole("heading", { name: "Create your account" }).waitFor();
  assert.equal(await page.getByRole("complementary", { name: "About Concord" }).isVisible(), false);
  assert.ok(await page.locator(".stage .brand").isVisible(), "the brand over the form");
  await narrow.ctx.close();

  step("a phone: the heading holds still when the keyboard opens");
  const phone = await fresh.open({ unlock: false, viewport: "phone" });
  page = await load(phone, fresh);
  const h1 = page.getByRole("heading", { name: "Create your account" });
  await h1.waitFor();
  await page.waitForTimeout(900); // the screen's arrival settles
  const before = (await h1.boundingBox()).y;
  const create = page.getByRole("button", { name: "Create account" });
  await page.evaluate(() => document.documentElement.style.setProperty("--kb", "300px"));
  await page.waitForTimeout(200);
  assert.equal((await h1.boundingBox()).y, before, "the heading did not move");
  // A step taller than what the keyboard leaves scrolls; scrolled to, the
  // action sits above the keyboard rather than under it.
  await page.evaluate(() => (document.querySelector(".login .scroller").scrollTop = 1e6));
  await waitFor(async () => {
    const b = await create.boundingBox();
    return b && b.y + b.height <= 844 - 300 + 1;
  }, { message: "the action above a 300px keyboard" });
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
  assert.ok(wide <= 0, `no sideways scroll (${wide}px)`);
});

test("starting: a skeleton in the shape of the screen to come, never the create screen", async ({ world, assert }) => {
  const alice = await locked(world);
  const app = await alice.open({ unlock: false, viewport: { width: 1280, height: 800 } });
  await app.page.route("**/rpc", (route) => (/"HasIdentity"/.test(route.request().postData() || "") ? undefined : route.continue()));
  const page = await load(app, alice);
  await page.getByRole("heading", { name: "One moment" }).waitFor();
  await page.getByRole("status").filter({ hasText: "Starting Concord" }).waitFor();
  assert.equal(await page.locator(".skel .sk-field").isVisible(), true, "the skeleton holds the field's place");
  assert.equal(await page.getByRole("heading", { name: "Create your account" }).count(), 0);
});

test("phone: the App Lock gate keeps Unlock in thumb reach", async ({ world, assert }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ unlock: false, viewport: "phone" });
  await app.page.route("**/rpc", (route) =>
    /"method"\s*:\s*"(Session|LockedAccount|StrandedData)"/.test(route.request().postData() || "")
      ? fail(200, { error: "bridge: Concord is locked; unlock with your fingerprint", code: "app-locked" })(route)
      : route.continue(),
  );
  const page = await load(app, alice);
  await page.getByRole("heading", { name: "Concord is locked" }).waitFor();
  const b = await page.getByRole("button", { name: "Unlock", exact: true }).boundingBox();
  assert.ok(844 - (b.y + b.height) < 140, `Unlock near the bottom (gap ${844 - (b.y + b.height)})`);
  assert.ok(b.height >= 44, "a thumb-sized target");
});
