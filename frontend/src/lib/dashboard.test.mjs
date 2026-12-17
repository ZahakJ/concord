// dashboard.test.mjs — the dashboard channel's pure half.
import assert from "node:assert/strict";
import { isDashboard, showsGrid, showsComposer, timelineKey, managesChannels, mayAddToGrid, hiddenCount, glance, LAYOUTS, DASHBOARD } from "./dashboard.js";

// Only a text channel draws as a dashboard.
assert.equal(isDashboard({ id: "c", view: "dashboard" }), true);
assert.equal(isDashboard({ id: "c", type: "text", view: "dashboard" }), true);
for (const ch of [
  null,
  { id: "c" },
  { id: "c", view: "kanban" },
  { id: "c", type: "voice", view: "dashboard" },
  { id: "c", type: "forum", view: "dashboard" },
  { id: "c", type: "announcement", view: "dashboard" },
  { id: "c", type: "thread", parent: "f", view: "dashboard" },
  { id: "c", parent: "x", view: "dashboard" },
]) {
  assert.equal(isDashboard(ch), false, JSON.stringify(ch));
}

// The toggle is this device's: the grid unless the timeline was chosen.
assert.equal(showsGrid({ view: "dashboard" }, false), true);
assert.equal(showsGrid({ view: "dashboard" }, true), false);
assert.equal(showsGrid({ view: "" }, false), false);
// A dashboard channel has no composer, grid or timeline; others do.
assert.equal(showsComposer({ view: "dashboard" }), false);
assert.equal(showsComposer({ type: "text", view: "dashboard" }), false);
assert.equal(showsComposer({ view: "" }), true);
assert.equal(showsComposer(null), true);
assert.equal(showsComposer({ type: "voice", view: "dashboard" }), true);
assert.equal(showsComposer({ type: "thread", parent: "f", view: "dashboard" }), true);
assert.equal(timelineKey("abc"), "dash-timeline:abc");

// Who is offered a panel from the grid: those whose panels the grid shows.
const ch = { id: "c", view: "dashboard" };
assert.equal(managesChannels({ isOwner: true }), true);
assert.equal(managesChannels({ myPerms: 1 << 2 }), true);
assert.equal(managesChannels({ myPerms: 1 << 1 }), false);
assert.equal(mayAddToGrid({ guild: { isOwner: true }, channel: ch }), true);
assert.equal(mayAddToGrid({ guild: { myPerms: 1 << 2 }, channel: ch }), true);
assert.equal(mayAddToGrid({ guild: { myPerms: 0 }, channel: ch }), true);
assert.equal(mayAddToGrid({ guild: { isOwner: true }, channel: ch, bot: true }), false);
assert.equal(mayAddToGrid({ guild: { isOwner: true, evicted: true }, channel: ch }), false);
assert.equal(mayAddToGrid({ guild: { isOwner: true }, channel: { ...ch, readOnly: true } }), false);

// What the grid leaves to the timeline.
const msgs = [
  { id: "p1", channelId: "c" },
  { id: "m1", channelId: "c" },
  { id: "m2", channelId: "c", deleted: true },
  { id: "s1", channelId: "c", kind: "system" },
  { id: "p2", channelId: "c" },
  { id: "o1", channelId: "other" },
];
assert.equal(hiddenCount(msgs, "c", ["p1", "p2"]), 1);
assert.equal(hiddenCount(msgs, "c", []), 3);
assert.equal(hiddenCount([], "c", ["p1"]), 0);

assert.deepEqual(LAYOUTS.map((l) => l.id), ["", DASHBOARD]);
// A phone tile's glance: in motion only, late first, then by status and ord.
const now = new Date(2026, 11, 15);
const row = (t, st, extra = {}, slot = 16) => ({ author: "A", slot, item: { t, st, ...extra } });
const items = [
  row("shipped", "shipped", {}, 16),
  row("asked late", "asked", { eta: "2026-12-10" }, 17),
  row("review", "review", {}, 18),
  row("building b", "building", { ord: 20 }, 19),
  row("building a", "building", { ord: 10 }, 20),
  row("archived", "building", { x: true }, 21),
  row("", "building", {}, 22),
];
assert.deepEqual(glance(items, 3, now).map((r) => r.t), ["asked late", "building a", "building b"]);
assert.deepEqual(glance(items, 9, now).map((r) => r.t), ["asked late", "building a", "building b", "review"]);
assert.equal(glance(items, 3, now)[0].eta.late, true);
assert.deepEqual(glance([], 3, now), []);
assert.deepEqual(glance([row("odd", "blocked")], 3, now).map((r) => r.st), ["other"]);

console.log("dashboard.test.mjs: ok");
