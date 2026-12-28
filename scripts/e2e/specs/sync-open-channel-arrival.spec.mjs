// A new member's open channel fills in as its history lands, without a reload.
//
// The member joins, opens #general at phone width while the catch-up is
// held (the loading line shows), and then the history is let through: a few
// hundred rows land in one burst while the channel is on screen. Every row
// reaches the page as an event, and the event stream used to drop what did
// not fit its small buffer, without a word: the open channel kept whatever
// few rows got through, or none, and said "Nothing has been said here yet"
// until a reload, although every row was stored. Now a stream that had to
// drop says so, and the page reads the open channel again.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const N = 240;

test("history landing in a burst fills the open channel without a reload", async ({ world, assert, step, waitFor, shot }) => {
  const [owner] = await world.peers(1, { names: ["Owner"] });
  const g = await owner.rpc("CreateGuild", "Burst");
  const general = g.channels.find((c) => c.name === "general") || g.channels[0];
  await owner.rpc("CreateChannel", g.id, "other", "text", "");
  step(`the owner has ${N} messages in #general`);
  for (let i = 1; i <= N; i++) await owner.rpc("SendMessage", general.id, `history row ${i} of ${N}`, "", "");
  const code = await owner.rpc("InviteCode", g.id);

  step("the member joins with its catch-up held, at phone width");
  const [m] = await world.peers(1, { names: ["Fresh"], start: false });
  const hold = path.join(m.home, "..", `hold-${m.index}`);
  fs.mkdirSync(path.dirname(hold), { recursive: true });
  fs.writeFileSync(hold, "");
  // Each first page answers 3 s after its rows were read: the window in
  // which a phone's slower fetch and the catch-up landing overlap.
  m.env = { CONCORD_E2E_HOLD_SYNC: `file:${hold}`, CONCORD_E2E_SLOW_FEED: "3000" };
  await m.start();
  await m.unlock();
  await waitFor(async () => {
    await m.rpc("JoinViaInvite", code);
    return true;
  }, { timeout: 90000, interval: 2000, message: "the member to join" });
  const app = await m.open({ viewport: "phone" });
  await app.openChannel("other", "Burst");
  await waitFor(async () => (await app.page.locator("[data-history-state]").getAttribute("data-history-state").catch(() => "")) === "loading", {
    message: "the loading state",
  });

  step("#general opens, and its history lands while the first page is on its way");
  await app.back().catch(() => {});
  await app.openChannel("general");
  fs.rmSync(hold);
  await m.rpc("Nudge");
  const newest = `history row ${N} of ${N}`;
  await waitFor(async () => (await m.messages(general.id)).some((x) => x.content === newest), {
    timeout: 90000,
    interval: 1000,
    message: "every row to be stored on the member's device",
  });

  step("the open channel shows the newest row, with no reload");
  await waitFor(async () => await app.page.getByText(newest, { exact: true }).isVisible().catch(() => false), {
    timeout: 15000,
    message: "the newest row on screen",
  });
  assert.equal(await app.page.getByText("Nothing has been said here yet.").count(), 0, "the channel says nothing has been said");
  assert.equal(await app.page.locator("[data-history-state]").count(), 0, "the channel still says its history is loading");
  // Not just the few rows that squeezed through: the last screenful is
  // whole, with no row missing from it.
  const missing = [];
  for (let k = N - 12; k <= N; k++) {
    if (!(await app.page.getByText(`history row ${k} of ${N}`, { exact: true }).count())) missing.push(k);
  }
  assert.deepEqual(missing, [], `rows missing from the last screenful: ${missing.join(", ")}`);
  await shot(app, "burst arrived phone");
});
