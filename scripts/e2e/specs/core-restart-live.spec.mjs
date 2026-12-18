// The core restarts under an open page (concord-web restarted, a crash and a
// relaunch): the page must come back to life on its own. Messages from others
// and from the page itself render where they can be seen, and a conversation
// opens at its newest message, with no reload by hand.
//
// The second case is the 0.69.7 report: while the core was down something
// answered the page's event stream with an HTTP error (a proxy's 502) rather
// than refusing the connection. An EventSource closes for good on an error
// answer, so the page went on sending into a core it never heard from again:
// a sent message did not appear until the conversation was opened again.
import { test } from "../harness.mjs";

// Is the message's row inside the feed's visible box, not merely in the DOM?
const inView = (app, text) =>
  app.message(text).evaluate((row) => {
    const feed = row.closest('[role="log"]');
    const r = row.getBoundingClientRect();
    const f = feed.getBoundingClientRect();
    return r.bottom > f.top && r.top < f.bottom && r.height > 0;
  });
const atBottom = (app) =>
  app.page.locator('[role="log"][aria-label="Messages"]').evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight < 4);

async function killCore(peer) {
  const child = peer.child;
  child.kill("SIGTERM");
  if (child.exitCode === null && child.signalCode === null) await new Promise((r) => child.once("exit", r));
  peer.child = null;
}

for (const how of ["the connection is refused", "something answers the stream with an HTTP error"]) {
  test(`the core restarts while ${how}: the open page comes back by itself`, async ({ world, assert, step, waitFor, shot }) => {
    const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
    await world.guild({ name: "Workshop", members: [alice, bob] });
    const dm = await world.dm(alice, bob);
    for (let i = 0; i < 40; i++) await bob.sendRaw(dm.channelId, `history ${i}`);
    const a = await alice.open({ viewport: "desktop" });
    await a.openDM("Bob");
    await a.waitForMessage("history 39");
    // Forty unread open at the first of them, by design; read to the end.
    await a.page.getByRole("button", { name: /jump to latest/ }).click();
    await waitFor(() => atBottom(a), { message: "Jump to latest did not reach the newest message" });

    step(`restart Alice's core; meanwhile ${how}`);
    await killCore(alice);
    if (how.includes("HTTP error")) {
      await a.page.route("**/events?**", (r) => r.fulfill({ status: 502, body: "bad gateway" }));
      await a.page.waitForTimeout(4000);
      await a.page.unroute("**/events?**");
    } else {
      await a.page.waitForTimeout(1500);
    }
    await alice.start();
    await alice.unlock();

    step("Bob's next message reaches the open conversation");
    await bob.sendRaw(dm.channelId, "after the restart, from Bob");
    // First the network: a restarted core finds Bob again in its own time,
    // and that is not what this test is about. Then the page, promptly.
    await waitFor(async () => (await alice.messages(dm.channelId)).some((m) => m.content === "after the restart, from Bob"), {
      timeout: 90000,
      message: "Alice's restarted core never received Bob's message",
    });
    await a.message("after the restart, from Bob").waitFor({ state: "visible", timeout: 10000 });
    await waitFor(() => inView(a, "after the restart, from Bob"), { timeout: 5000, message: "Bob's message is below the fold" });

    step("Alice's own message renders within a second, in view");
    const c = a.composer();
    await c.click();
    await c.fill("mine, after the restart");
    const t0 = Date.now();
    await c.press("Enter");
    await a.message("mine, after the restart").waitFor({ state: "visible", timeout: 5000 });
    await waitFor(() => inView(a, "mine, after the restart"), { timeout: 1000, interval: 50, message: "her message is below the fold" });
    const dt = Date.now() - t0;
    assert.ok(dt <= 1000, `her own message took ${dt}ms to show`);

    step("the DM opens at its newest message after a trip away");
    await a.openChannel("general", "Workshop");
    await a.openDM("Bob");
    await a.waitForMessage("mine, after the restart");
    await waitFor(() => atBottom(a), { timeout: 5000, message: "the DM did not open at its newest message" });
    assert.ok(await inView(a, "mine, after the restart"), "the newest message is not in view");
    await shot(a, "after restart");
  });
}

// The core comes back locked, so the page lands on "Unlock Concord", and the
// account is then unlocked from somewhere else (another tab, the CLI). The
// page must notice the open session and go on into the app by itself: it
// used to sit on the passphrase box over an unlocked core until reloaded.
test("the core restarts locked and is unlocked elsewhere: the page goes on into the app", async ({ world, step, waitFor, shot }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Workshop", members: [alice, bob] });
  const dm = await world.dm(alice, bob);
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);

  step("restart Alice's core and leave it locked: the page asks to unlock");
  await killCore(alice);
  await alice.start();
  const unlock = a.page.getByRole("heading", { name: "Unlock Concord" });
  await unlock.waitFor({ state: "visible", timeout: 30000 });

  step("unlock it elsewhere: the page leaves the unlock screen by itself");
  await alice.unlock();
  await unlock.waitFor({ state: "detached", timeout: 8000 });
  await a.openDM("Bob");
  await bob.sendRaw(dm.channelId, "after the unlock, from Bob");
  await waitFor(async () => (await alice.messages(dm.channelId)).some((m) => m.content === "after the unlock, from Bob"), {
    timeout: 90000,
    message: "Alice's restarted core never received Bob's message",
  });
  await a.message("after the unlock, from Bob").waitFor({ state: "visible", timeout: 10000 });
  await waitFor(() => inView(a, "after the unlock, from Bob"), { timeout: 5000, message: "Bob's message is below the fold" });
  await shot(a, "after unlock elsewhere");
});
