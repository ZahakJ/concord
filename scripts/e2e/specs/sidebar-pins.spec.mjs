// Pinned channels: a "Pinned" section at the top of the channel sidebar. Pin
// and unpin from a channel's menu (right-click; long-press on a phone),
// reorder by drag, Alt+arrows or the pin's menu, open a pin in another guild,
// keep them across a reload. Pins are the account's own: they reach its
// linked devices and nobody else, and a pin to a channel that is gone vanishes.
import { test } from "../harness.mjs";

const pinRows = (app) => app.page.locator('section[aria-label="Pinned channels"] .channel');
const pinNames = (app) => pinRows(app).locator(".ch-name").allTextContents();
const listRow = (app, name) =>
  app.page.locator(".channel-row:not(.pin-row) .channel").filter({ has: app.page.locator(".ch-name", { hasText: new RegExp(`^${name}$`) }) }).first();
const pinRow = (app, name) =>
  pinRows(app).filter({ has: app.page.locator(".ch-name", { hasText: new RegExp(`^${name}$`) }) }).first();
const menuItem = (app, name) => app.page.getByRole("menuitem", { name, exact: true });
const pinnedIds = async (peer) =>
  Object.entries((await peer.rpc("ChatPrefs")) || {})
    .filter(([, r]) => r.p)
    .sort((a, b) => (a[1].k || 0) - (b[1].k || 0))
    .map(([id]) => id);

test("pin, reorder, open across guilds, reload, unpin, and gone channels vanish", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Pins", members: [alice, bashir], channels: ["design", "ops"] });
  const other = await world.guild({ name: "Elsewhere", members: [alice], channels: ["lobby"] });

  const a = await alice.open();
  await a.openChannel("general", "Pins");
  assert.equal(await pinRows(a).count(), 0, "no Pinned section before a pin");

  step("right-click a channel: Pin to top");
  await listRow(a, "design").click({ button: "right" });
  await menuItem(a, "Pin to top").click();
  await waitFor(async () => (await pinNames(a)).join() === "design", { message: "design pinned" });
  assert.equal(await a.page.locator(".pin-guild").count(), 0, "pins from the guild in view carry no guild tile");

  await listRow(a, "ops").click({ button: "right" });
  await menuItem(a, "Pin to top").click();
  await a.openChannel("lobby", "Elsewhere");
  await listRow(a, "lobby").click({ button: "right" });
  await menuItem(a, "Pin to top").click();
  await waitFor(async () => (await pinNames(a)).join() === "design,ops,lobby", { message: "three pins in pin order" });
  assert.equal(await a.page.locator(".pin-guild").count(), 3, "pins spanning guilds each show their guild");

  step("the channel's menu now says Unpin");
  await listRow(a, "lobby").click({ button: "right" });
  await menuItem(a, "Unpin").waitFor();
  await a.page.keyboard.press("Escape");

  step("drag lobby above design");
  await pinRow(a, "lobby").dragTo(pinRow(a, "design"), { targetPosition: { x: 30, y: 4 } });
  await waitFor(async () => (await pinNames(a)).join() === "lobby,design,ops", { message: "drag reordered the pins" });
  await waitFor(async () => (await pinnedIds(alice)).join() === [other.channels.lobby, g.channels.design, g.channels.ops].join(), {
    message: "the core holds the dragged order",
  });

  step("Alt+Up moves a focused pin");
  await pinRow(a, "ops").focus();
  await a.page.keyboard.press("Alt+ArrowUp");
  await waitFor(async () => (await pinNames(a)).join() === "lobby,ops,design", { message: "Alt+Up moved ops" });
  assert.equal(await a.page.evaluate(() => document.activeElement?.closest("[data-pin-id]")?.querySelector(".ch-name")?.textContent.trim()), "ops", "focus stays on the moved pin");

  step("a pin in another guild opens there");
  await a.openGuild("Pins");
  await pinRow(a, "lobby").click();
  await waitFor(async () => (await a.composer().getAttribute("placeholder"))?.includes("lobby"), { message: "lobby opened from its pin" });
  await waitFor(async () => (await pinRow(a, "lobby").getAttribute("aria-current")) === "page", { message: "the open pin is marked current" });

  step("pins survive a reload");
  await a.reload();
  await waitFor(async () => (await pinNames(a)).join() === "lobby,ops,design", { message: "pins after reload" });

  step("Bashir, in the same guild, sees no pin of Alice's, anywhere");
  const b = await bashir.open();
  await b.openChannel("general", "Pins");
  assert.equal(await pinRows(b).count(), 0, "Bashir's sidebar has no Pinned section");
  assert.deepEqual(await pinnedIds(bashir), [], "Bashir's core holds no pin record");
  const theirGuild = (await bashir.guilds()).find((x) => x.id === g.id);
  assert.ok(!JSON.stringify(theirGuild).includes('"pinned"'), "guild state carries no pins");

  step("unpin from the pin's own menu");
  await pinRow(a, "design").click({ button: "right" });
  await menuItem(a, "Unpin").click();
  await waitFor(async () => (await pinNames(a)).join() === "lobby,ops", { message: "design unpinned" });

  step("a deleted channel's pin and a left guild's pin vanish quietly");
  await alice.rpc("DeleteChannel", g.id, g.channels.ops);
  await waitFor(async () => (await pinNames(a)).join() === "lobby", { message: "the deleted channel's pin is gone" });
  await alice.rpc("LeaveGuild", other.id);
  await waitFor(async () => (await pinRows(a).count()) === 0, { message: "the left guild's pin is gone" });
  assert.deepEqual(a.errors, [], "no console errors");
});

test("pins reach the account's linked device and nobody else", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Synced", members: [alice, bashir], channels: ["design"] });
  const phone = await world.linkDevice(alice, { name: "AlicePhone" });
  await world.settleGuild({ id: g.id, name: g.name }, [alice, phone]);

  step("pin on the desktop; it shows on the phone");
  await alice.rpc("SetChatPinned", g.channels.design, true);
  await waitFor(async () => (await pinnedIds(phone)).includes(g.channels.design), { timeout: 60000, message: "the pin reached the linked device" });
  const p = await phone.open({ viewport: "phone" });
  await p.openChannel("general", "Synced");
  await p.back();
  await waitFor(async () => (await pinNames(p)).join() === "design", { message: "the phone's sidebar shows the pin" });
  assert.deepEqual(await pinnedIds(bashir), [], "Bashir holds no record of Alice's pin");
});

test("phone: long-press pins, moves and unpins", async ({ world, assert, step, waitFor, sleep }) => {
  const [alice] = await world.peers(1);
  await world.guild({ name: "Pocket", members: [alice], channels: ["design", "ops"] });
  const a = await alice.open({ viewport: "phone" });
  await a.openChannel("general", "Pocket");
  await a.settled();
  await a.back();
  await sleep(800); // the conversation page slides away; a press during the slide is lost

  step("long-press a channel: Pin to top");
  await a.longPress(listRow(a, "design"));
  await menuItem(a, "Pin to top").click();
  await waitFor(async () => (await pinNames(a)).join() === "design", { message: "design pinned on the phone" });
  await a.longPress(listRow(a, "ops"));
  await menuItem(a, "Pin to top").click();
  await waitFor(async () => (await pinNames(a)).join() === "design,ops", { message: "ops pinned" });

  step("long-press a pin: Move up");
  await a.longPress(pinRow(a, "ops"));
  assert.equal(await menuItem(a, "Move down").count(), 0, "the last pin offers no Move down");
  await menuItem(a, "Move up").click();
  await waitFor(async () => (await pinNames(a)).join() === "ops,design", { message: "ops moved up" });

  step("tap a pin to open it, then unpin from its menu");
  await pinRow(a, "design").click();
  await waitFor(async () => (await a.composer().getAttribute("placeholder"))?.includes("design"), { message: "design opened" });
  await a.settled();
  await a.back();
  await sleep(800);
  await a.longPress(pinRow(a, "design"));
  await menuItem(a, "Unpin").click();
  await waitFor(async () => (await pinNames(a)).join() === "ops", { message: "design unpinned" });
  assert.deepEqual(a.errors, [], "no console errors");
});
