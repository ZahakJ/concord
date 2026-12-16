// Archive: a guild, a DM or a group leaves the rail, its folder and the DM list
// for one quiet Archived entry at the end, and comes back with one action.
// An archived DM comes back by itself when a new message arrives, unless it is
// muted. The state is the account's own: it reaches its linked devices and
// nobody else, and never goes into guild state.
import { test } from "../harness.mjs";

const menuItem = (app, name) => app.page.getByRole("menuitem", { name, exact: true });
const rail = (app) => app.page.locator('nav.rail[aria-label="Guilds"]');
// A guild's tile among the rail's ordinary rows (top level and folders), not
// under Archived.
const railTile = (app, name) => rail(app).locator(`.rail-scroll > .bubble-wrap > button.pill[aria-label="${name}"], .folder button.pill[aria-label="${name}"]`);
const archivedTile = (app, name) => rail(app).locator(`.arch-body button.pill[aria-label="${name}"]`);
const archiveEntry = (app) => rail(app).getByRole("button", { name: "Archived guilds" });
const prefs = async (peer) => (await peer.rpc("ChatPrefs")) || {};
const guildArchived = async (peer, gid) => !!(await prefs(peer))["guild:" + gid]?.a;
const chatArchived = async (peer, chat) => !!(await prefs(peer))[chat]?.a;
const dmRow = (app, name) => app.page.locator(".dm-item").filter({ has: app.page.locator(".dm-name", { hasText: new RegExp(`^${name}$`) }) });

test("archive a guild: it leaves the rail and its folder for Archived; unarchive puts it back", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const keep = await world.guild({ name: "Keep", members: [alice, bashir] });
  const noisy = await world.guild({ name: "Noisy", members: [alice, bashir] });
  const study = await world.guild({ name: "Study", members: [alice] });
  // The classic rail, with Noisy and Study in an open folder.
  await alice.patchPrefs({ navModel: "rail" });
  await alice.rpc(
    "WritePageValues",
    { "concord.rail": JSON.stringify([{ t: "g", id: keep.id }, { t: "f", id: "fld_e2e", name: "Later", color: "var(--accent)", open: true, ids: [noisy.id, study.id] }]) },
    [],
  );

  const a = await alice.open();
  await a.openChannel("general", "Keep");
  await railTile(a, "Noisy").waitFor();
  assert.equal(await archiveEntry(a).count(), 0, "no Archived entry before anything is archived");

  step("the guild's menu: Archive guild");
  await railTile(a, "Noisy").click({ button: "right" });
  await menuItem(a, "Archive guild").click();
  await waitFor(() => guildArchived(alice, noisy.id), { message: "the core holds the archive" });
  await waitFor(async () => (await railTile(a, "Noisy").count()) === 0, { message: "Noisy left the rail and its folder" });
  assert.equal(await rail(a).locator('.folder button.pill[aria-label="Study"]').count(), 1, "the folder keeps its other guild");
  await archiveEntry(a).waitFor();
  assert.equal(await archivedTile(a, "Noisy").count(), 0, "Archived starts folded");

  step("Archived opens to show it, quiet: no badge on it or in it");
  await archiveEntry(a).click();
  await archivedTile(a, "Noisy").waitFor();
  await bashir.send(noisy.allChannels[0].id, "chatter in the archived guild");
  await alice.waitForMessage(noisy.allChannels[0].id, "chatter in the archived guild");
  assert.equal(await rail(a).locator(".arch-body .p-badge, .arch-body .p-dot").count(), 0, "no badge under Archived");
  assert.ok(await guildArchived(alice, noisy.id), "a new message does not unarchive a guild");

  step("membership and history are untouched, and Bashir learns nothing");
  assert.equal((await alice.rpc("Members", noisy.id)).length, 2, "both members are still there");
  assert.ok((await alice.messages(noisy.allChannels[0].id)).some((m) => m.content === "chatter in the archived guild"));
  assert.deepEqual(await prefs(bashir), {}, "Bashir's core holds no record of Alice's archive");
  const theirs = (await bashir.guilds()).find((x) => x.id === noisy.id);
  assert.ok(!/archiv/i.test(JSON.stringify(theirs)), "guild state carries no archive");

  step("open it from Archived, then Unarchive guild from its menu");
  await archivedTile(a, "Noisy").click();
  await waitFor(async () => (await a.composer().getAttribute("placeholder"))?.includes("general"), { message: "the archived guild opens" });
  await archivedTile(a, "Noisy").click({ button: "right" });
  await menuItem(a, "Unarchive guild").click();
  await waitFor(async () => !(await guildArchived(alice, noisy.id)), { message: "the core holds the unarchive" });
  await waitFor(async () => (await rail(a).locator('.folder button.pill[aria-label="Noisy"]').count()) === 1, {
    message: "Noisy is back in its folder",
  });
  assert.equal(await archiveEntry(a).count(), 0, "the Archived entry goes when it is empty");
  assert.deepEqual(a.errors, [], "no console errors");
});

test("an archived DM comes back on a new message; a muted one stays archived", async ({ world, assert, step, waitFor, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Common", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  const a = await alice.open();
  await a.openDM("Bashir");

  step("archive the DM from its row's menu");
  await dmRow(a, "Bashir").click({ button: "right" });
  await menuItem(a, "Archive").click();
  await waitFor(() => chatArchived(alice, dm.channelId), { message: "the core holds the archive" });
  await waitFor(async () => (await dmRow(a, "Bashir").count()) === 0, { message: "the DM left the list" });
  await dmRow(a, "Archived").waitFor();

  step("Bashir writes: the chat comes back");
  await bashir.send(dm.channelId, "are you still there?");
  await waitFor(async () => !(await chatArchived(alice, dm.channelId)), { message: "the new message unarchived the chat" });
  await dmRow(a, "Bashir").waitFor();
  assert.equal(await dmRow(a, "Archived").count(), 0, "nothing left under Archived");

  step("mute it (Nothing), archive it again, and Bashir writes");
  await dmRow(a, "Bashir").click({ button: "right" });
  await menuItem(a, "Nothing").click();
  await a.page.evaluate(() => window.__concordPageStore?.flush?.()).catch(() => {});
  await waitFor(async () => /"none"/.test((await alice.pageValue("concord.notifs")) || ""), { message: "the mute reached the core" });
  await dmRow(a, "Bashir").click({ button: "right" });
  await menuItem(a, "Archive").click();
  await waitFor(() => chatArchived(alice, dm.channelId), { message: "archived again" });
  await bashir.send(dm.channelId, "just so you know");
  await alice.waitForMessage(dm.channelId, "just so you know");
  await sleep(1500);
  assert.ok(await chatArchived(alice, dm.channelId), "a muted archived chat stays archived");
  assert.equal(await dmRow(a, "Bashir").count(), 0, "and stays out of the list");
  await dmRow(a, "Archived").waitFor();
  assert.deepEqual(a.errors, [], "no console errors");
});

test("a linked device sees the archive and can undo it", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Faraway", members: [alice, bashir] });
  await world.guild({ name: "Nearby", members: [alice] });
  const phone = await world.linkDevice(alice, { name: "AlicePhone" });
  await world.settleGuild({ id: g.id, name: g.name }, [alice, phone]);

  step("archive on the desktop; it reaches the phone");
  await alice.rpc("SetGuildArchived", g.id, true);
  await waitFor(() => guildArchived(phone, g.id), { timeout: 60000, message: "the archive reached the linked device" });

  step("the phone's strip has Archived instead of the guild");
  const p = await phone.open({ viewport: "phone" });
  await p.openChannel("general", "Nearby");
  await p.back();
  const strip = p.page.locator('nav.strip[aria-label="Guilds"]');
  await strip.getByRole("button", { name: "Archived guilds" }).waitFor();
  assert.equal(await strip.locator('button.tile[aria-label="Faraway"]').count(), 0, "the archived guild is off the strip");

  step("Archived opens the switcher on it; long-press: Unarchive guild");
  await strip.getByRole("button", { name: "Archived guilds" }).click();
  const row = p.page.locator(".gsw-row.archived").filter({ hasText: "Faraway" });
  await row.waitFor();
  await p.longPress(row);
  await menuItem(p, "Unarchive guild").click();
  await waitFor(async () => !(await guildArchived(alice, g.id)), { timeout: 60000, message: "the unarchive reached the desktop" });
  assert.deepEqual(await prefs(bashir), {}, "Bashir holds no record");
  assert.deepEqual(p.errors, [], "no console errors");
});

// Review §49 F2: a message stamped before the archive does not bring the chat
// back, so it used to arrive with no mark anywhere. It is counted, in plain
// figures and no badge, on the chat's own row inside Archived and on the
// Archived row; the Messages button and the window title stay quiet.
test("a late message in an archived chat counts inside Archived and nowhere else", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Common", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  const phone = await world.linkDevice(alice, { name: "AlicePhone" });
  await waitFor(async () => (await phone.guilds()).some((x) => x.id === dm.id), { timeout: 60000, message: "the phone holds the DM" });

  step("the desk is off; Bashir writes; the phone archives the chat after it");
  await alice.stop();
  await bashir.send(dm.channelId, "written before the archive");
  await phone.waitForMessage(dm.channelId, "written before the archive");
  await phone.rpc("SetChatArchived", dm.channelId, true);

  step("the desk comes back: the archive and the message both arrive, and the chat stays archived");
  await alice.start();
  await alice.unlock();
  await alice.waitForMessage(dm.channelId, "written before the archive", { timeout: 90000 });
  await waitFor(() => chatArchived(alice, dm.channelId), { timeout: 60000, message: "the archive reached the desk" });

  const a = await alice.open();
  await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  const archivedRow = dmRow(a, "Archived");
  await archivedRow.waitFor();
  assert.equal(await dmRow(a, "Bashir").count(), 0, "the chat stays under Archived");

  step("the Archived row and the chat's own row carry the count, plainly");
  await waitFor(async () => (await archivedRow.getByTestId("archived-row-unread").count()) === 1, { message: "a count on the Archived row" });
  assert.equal((await archivedRow.getByTestId("archived-row-unread").innerText()).trim(), "1 unread");
  assert.equal(await archivedRow.getAttribute("aria-label"), "Archived, 1 unread");
  await archivedRow.click();
  const row = dmRow(a, "Bashir");
  await row.waitFor();
  assert.equal((await row.getByTestId("archived-unread").innerText()).trim(), "1", "the chat's own count");
  assert.equal(await row.locator(":scope > .badge, :scope > .dot").count(), 0, "no badge pill on the row");

  step("the Messages button and the title stay quiet");
  assert.equal(await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).getAttribute("aria-label"), "Messages");
  assert.ok(!/^\(\d+\)/.test(await a.page.title()), `the title carries no count: ${await a.page.title()}`);
  assert.deepEqual(a.errors, [], "no console errors");
});
