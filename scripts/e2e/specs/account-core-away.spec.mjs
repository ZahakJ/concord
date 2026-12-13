// Concord showed "Create your account" on a phone whose account was there all
// along. The login screen asked the core whether this device has an account
// and read ANY failure as "no": a core the phone had frozen, a page reloaded
// after its renderer crashed, the App Lock gate refusing the question. An
// error must never be "no account": the screen waits, says so, and retries.
import { test } from "../harness.mjs";

const failWith = (status, body) => (route) =>
  route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body ?? {}) });

test("a HasIdentity that fails is retried, never shown as the create screen", async ({ world, assert, waitFor, step, sleep }) => {
  const [alice] = await world.peers(1);
  await alice.stop();
  await alice.start(); // locked, with its keystore on disk
  const app = await alice.open({ unlock: false });
  const { page } = app;

  let refuse = true;
  let asked = 0;
  await page.route("**/rpc", async (route) => {
    const body = route.request().postData() || "";
    if (/"method"\s*:\s*"HasIdentity"/.test(body)) {
      asked++;
      if (refuse) return failWith(502)(route);
    }
    return route.continue();
  });
  let sawCreate = false;
  const watchCreate = setInterval(async () => {
    try {
      if (await page.getByRole("heading", { name: "Create your account" }).count()) sawCreate = true;
    } catch {}
  }, 100);
  try {
    await page.goto(`${alice.url}/?t=${alice.token}`, { waitUntil: "domcontentloaded" });

    step("the core can't be reached: the screen says so, with Retry");
    const away = page.getByTestId("core-away");
    await away.waitFor();
    assert.match(await away.innerText(), /Can't reach Concord's core/);
    await away.getByRole("button", { name: "Retry" }).waitFor();
    assert.equal(await page.getByRole("button", { name: "Restart Concord" }).count(), 0, "a restart offered where there is no shell to do it");
    await waitFor(() => asked >= 3, { message: "HasIdentity was not asked again" });
    assert.equal(sawCreate, false, "the create screen went up over an existing account");

    step("the core answers again: Retry goes straight to unlock");
    refuse = false;
    await sleep(200);
    await away.getByRole("button", { name: "Retry" }).click();
    await page.getByRole("heading", { name: "Unlock Concord" }).waitFor();
    assert.equal(sawCreate, false, "the create screen went up over an existing account");
  } finally {
    clearInterval(watchCreate);
  }
});

test("a page loaded behind the App Lock gate shows the gate, not the create screen", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const app = await alice.open({ unlock: false });
  const { page } = app;
  // What a phone's core answers a page behind the gate (internal/bridge,
  // gateAllows): everything but a few methods refused with the app-locked code.
  await page.route("**/rpc", async (route) => {
    const body = route.request().postData() || "";
    if (/"method"\s*:\s*"(Session|LockedAccount|StrandedData)"/.test(body)) {
      return failWith(200, { error: "bridge: Concord is locked; unlock with your fingerprint", code: "app-locked" })(route);
    }
    return route.continue();
  });
  await page.goto(`${alice.url}/?t=${alice.token}`, { waitUntil: "domcontentloaded" });
  step("the gate is up, and no login screen behind it");
  await page.getByRole("heading", { name: "Concord is locked" }).waitFor();
  assert.equal(await page.getByRole("heading", { name: "Create your account" }).count(), 0);
  assert.equal(await page.getByRole("heading", { name: "Unlock Concord" }).count(), 0);
});

test("an unlock refused by the App Lock gate raises the gate, not a wrong-passphrase error", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  await alice.stop();
  await alice.start();
  const app = await alice.open({ unlock: false });
  const { page } = app;
  // The session probe failed for another reason (a timeout), so the login
  // screen is up; the core, behind its gate, refuses the unlock.
  await page.route("**/rpc", async (route) => {
    const body = route.request().postData() || "";
    if (/"method"\s*:\s*"Login"/.test(body)) {
      return failWith(200, { error: "bridge: Concord is locked; unlock with your fingerprint", code: "app-locked" })(route);
    }
    return route.continue();
  });
  await page.goto(`${alice.url}/?t=${alice.token}`, { waitUntil: "domcontentloaded" });
  await page.getByRole("heading", { name: "Unlock Concord" }).waitFor();
  step("the right passphrase, refused by the gate");
  await page.locator('input[type="password"]').first().fill(alice.passphrase);
  await page.getByRole("button", { name: /^Unlock/ }).first().click();
  await page.getByRole("heading", { name: "Concord is locked" }).waitFor();
  assert.equal(await page.getByText(/Concord is locked; unlock with your fingerprint/).count(), 0, "the refusal was printed as an error");
});
