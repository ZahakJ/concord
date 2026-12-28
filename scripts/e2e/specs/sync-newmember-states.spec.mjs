// What a new member sees before a guild's history reaches it (app/histsync.go).
//
//  1. A channel filed under a category is in the sidebar the moment the join
//     returns, with no catch-up at all: the invite answer carries the
//     categories. Before, a new member of Benzene saw only the seven channels
//     with no category until its first catch-up landed.
//  2. While no catch-up has run to the end, an empty channel says its history
//     is loading, not "nothing has been said here"; once one has, the text
//     shows, and a channel that really is empty says so.
//  3. A guild whose sync answers need a newer reader says "update Concord"
//     in its empty channels rather than showing nothing.
import { test } from "../harness.mjs";

async function joiner(world, name, env) {
  const [m] = await world.peers(1, { names: [name], start: false });
  m.env = env;
  await m.start();
  await m.unlock();
  return m;
}

async function join(m, code, waitFor) {
  await waitFor(async () => {
    await m.rpc("JoinViaInvite", code);
    return true;
  }, { timeout: 90000, interval: 2000, message: `${m.name} to join` });
}

test("a new member sees every channel at once, and loading rather than empty until history arrives", async ({ world, assert, step, waitFor, shot }) => {
  const [owner] = await world.peers(1, { names: ["Owner"] });
  const g = await owner.rpc("CreateGuild", "Benzene");
  const cat = await owner.rpc("CreateCategory", g.id, "Entertainment");
  const media = await owner.rpc("CreateChannel", g.id, "media_of_the_day", "text", cat.id);
  await owner.rpc("CreateChannel", g.id, "quiet", "text", cat.id);
  await owner.sendRaw(media.id, "the newest thing said in media");
  const code = await owner.rpc("InviteCode", g.id);

  step("the member joins with its catch-up held: the categorized channels are there");
  const m = await joiner(world, "Fresh", { CONCORD_E2E_HOLD_SYNC: "1" });
  await join(m, code, waitFor);
  const view = (await m.guilds()).find((x) => x.id === g.id);
  assert.ok(view.historyPending, "the guild reads as history-pending");
  assert.ok((view.categories || []).some((c) => c.id === cat.id), "the category came with the join");
  const app = await m.open({ viewport: "phone" });
  await app.openChannel("media_of_the_day", "Benzene");
  const state = app.page.locator("[data-history-state]");
  await waitFor(async () => (await state.getAttribute("data-history-state").catch(() => "")) === "loading", { message: "the loading state" });
  assert.match(await state.innerText(), /Loading this guild's history/, "it says the history is loading");
  await shot(app, "loading history phone");
  await app.close();

  step("with the catch-up let through, the text arrives and an empty channel is empty");
  await m.stop();
  m.env = {};
  await m.start();
  await m.unlock();
  await m.waitForMessage(media.id, "the newest thing said in media", { timeout: 60000 });
  await waitFor(async () => !(await m.guilds()).find((x) => x.id === g.id)?.historyPending, { timeout: 60000, message: "the pending mark to clear" });
  const app2 = await m.open({ viewport: "phone" });
  await app2.openChannel("quiet", "Benzene");
  await app2.page.getByText("This is the start of #quiet").waitFor({ timeout: 15000 });
  assert.equal(await app2.page.locator("[data-history-state]").count(), 0, "a caught-up empty channel says nothing about loading");
  await app2.close();
});

test("a guild whose history needs a newer build says to update instead of showing empty channels", async ({ world, assert, step, waitFor, shot }) => {
  const [owner] = await world.peers(1, { names: ["Owner"], start: false });
  owner.env = { CONCORD_E2E_MIN_READER: "99" };
  await owner.start();
  await owner.unlock();
  const g = await owner.rpc("CreateGuild", "Newer");
  await owner.rpc("CreateChannel", g.id, "quiet", "text", "");
  const code = await owner.rpc("InviteCode", g.id);
  const m = await joiner(world, "Fresh", {});
  await join(m, code, waitFor);
  step("the member's empty channel names the update");
  await waitFor(async () => (await m.guilds()).find((x) => x.id === g.id)?.needsUpdate === "history", { timeout: 60000, message: "needsUpdate" });
  const app = await m.open({ viewport: "desktop" });
  await app.openChannel("quiet", "Newer");
  const state = app.page.locator("[data-history-state]");
  await waitFor(async () => (await state.getAttribute("data-history-state").catch(() => "")) === "update", { message: "the update state" });
  assert.match(await state.innerText(), /Update Concord to see this guild's history/, "it says to update");
  await shot(app, "update needed desktop");
});
