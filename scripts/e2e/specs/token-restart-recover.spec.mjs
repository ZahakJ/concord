// The core starts again under a new key (no pinned token: every launch makes
// one). A tab still open holds the old key, and the core answers it 401.
//
//   When the launcher's new window has stored the new key, the old tab adopts
//   it and comes back by itself.
//   When nothing has, the tab stops dialling, says what happened, and comes
//   back by itself once a newer key is stored.
//
// It used to redial the dead stream for ever under the reconnecting bar.
import { randomBytes } from "node:crypto";
import { test } from "../harness.mjs";

async function killCore(peer) {
  const child = peer.child;
  child.kill("SIGTERM");
  if (child.exitCode === null && child.signalCode === null) await new Promise((r) => child.once("exit", r));
  peer.child = null;
}

// The core again, under a key the open tab has never seen, and unlocked.
async function restartWithNewKey(peer) {
  await killCore(peer);
  peer.token = randomBytes(32).toString("hex");
  await peer.start();
  await peer.unlock();
}

// What the launcher's window does: open with the key, which stores it.
async function launchTab(app, peer) {
  const p = await app.ctx.newPage();
  await p.goto(`${peer.url}/?t=${peer.token}`, { waitUntil: "domcontentloaded" });
  return p;
}

test("a new key stored by the launcher's window: the open tab adopts it and comes back", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Workshop", members: [alice, bob] });
  const dm = await world.dm(alice, bob);
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);

  step("the core starts again under a new key, and the launcher opens a window");
  await restartWithNewKey(alice);
  const fresh = await launchTab(a, alice);
  await fresh.locator("nav").first().waitFor({ timeout: 30000 });

  step("the old tab comes back on the new key and hears Bob");
  await a.page.bringToFront();
  await bob.sendRaw(dm.channelId, "after the new key, from Bob");
  await waitFor(async () => (await alice.messages(dm.channelId)).some((m) => m.content === "after the new key, from Bob"), {
    timeout: 90000,
    message: "Alice's core never received Bob's message",
  });
  await a.openDM("Bob");
  await a.message("after the new key, from Bob").waitFor({ state: "visible", timeout: 20000 });
  assert.equal(await a.page.getByRole("heading", { name: /new key/ }).count(), 0, "the old tab says its key is gone");
  await shot(a, "old tab back");
});

test("a new key and no window to bring it: the tab says so, stops dialling, and comes back when one is stored", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Workshop", members: [alice, bob] });
  const dm = await world.dm(alice, bob);
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);

  step("the core starts again under a new key; nothing stores it");
  await restartWithNewKey(alice);
  const gone = a.page.getByRole("heading", { name: "Concord restarted with a new key" });
  await gone.waitFor({ timeout: 30000 });
  await shot(a, "key changed");

  step("it stops dialling the stream");
  let dials = 0;
  const count = (r) => {
    if (r.url().includes("/events")) dials++;
  };
  a.page.on("request", count);
  await a.page.waitForTimeout(6000);
  a.page.off("request", count);
  assert.equal(dials, 0, `the tab dialled /events ${dials} times after giving up`);

  step("the launcher stores a new key: the tab comes back by itself");
  await launchTab(a, alice);
  await a.page.bringToFront();
  await gone.waitFor({ state: "detached", timeout: 20000 });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);
  await shot(a, "back after the launch");
});
