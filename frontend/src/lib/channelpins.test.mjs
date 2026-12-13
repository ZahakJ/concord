// channelpins.test.mjs — the sidebar's pinned channels: order, cap, moves,
// drag drops, and pins to channels that are gone.
import assert from "node:assert/strict";
import { pinnedChannels, canPinChannel, movePinned, dropPinned, marksGuilds, isChannelPinned, MAX_CHANNEL_PINS } from "./channelpins.js";

const G = (id, chans, extra = {}) => ({ id, name: id, channels: chans.map((c) => (typeof c === "string" ? { id: c, name: c } : c)), ...extra });
const ids = (pins) => pins.map((p) => p.c.id).join(",");
const guilds = [
  G("ga", ["a1", "a2", { id: "a3", name: "post", parent: "a2", type: "thread" }]),
  G("gb", ["b1", "b2"]),
  G("dm1", ["d1"], { kind: "dm" }),
];

// No prefs: nothing pinned.
assert.equal(ids(pinnedChannels(guilds, {})), "");
assert.equal(ids(pinnedChannels(guilds, null)), "");

// Order key across guilds; ties by id.
let prefs = { b2: { p: true, k: 1 }, a1: { p: true, k: 3 }, a2: { p: true, k: 2 } };
assert.equal(ids(pinnedChannels(guilds, prefs)), "b2,a2,a1");
assert.equal(ids(pinnedChannels(guilds, { b1: { p: true, k: 1 }, a1: { p: true, k: 1 } })), "a1,b1");

// Unpinned (tombstone) records do not count.
assert.equal(ids(pinnedChannels(guilds, { a1: { p: false, pa: 5 } })), "");
assert.equal(isChannelPinned({ a1: { p: true } }, "a1"), true);
assert.equal(isChannelPinned({ a1: { p: true } }, "__proto__"), false);

// DMs and threads never show here, even with a pinned record (DM pins live in
// the direct-message list).
assert.equal(ids(pinnedChannels(guilds, { d1: { p: true }, a3: { p: true } })), "");

// Reconcile: a deleted channel or a guild that was left vanishes quietly, and
// the rest keep their order.
const left = [G("ga", ["a2"]), G("dm1", ["d1"], { kind: "dm" })];
assert.equal(ids(pinnedChannels(left, prefs)), "a2");

// Prototype names from the wire are never pins.
assert.equal(ids(pinnedChannels([G("gx", ["constructor", "toString"])], {})), "");

// Cap.
const many = Array.from({ length: MAX_CHANNEL_PINS }, (_, i) => ({ g: { id: "g" }, c: { id: "c" + i } }));
assert.equal(canPinChannel(many.slice(1)).ok, true);
assert.equal(canPinChannel(many).ok, false);
assert.match(canPinChannel(many).message, /up to 12 channels/);

// Move up / down, clamped at the ends.
const p3 = pinnedChannels(guilds, prefs); // b2,a2,a1
assert.deepEqual(movePinned(p3, "a1", -1), ["b2", "a1", "a2"]);
assert.deepEqual(movePinned(p3, "b2", 1), ["a2", "b2", "a1"]);
assert.deepEqual(movePinned(p3, "b2", -1), ["b2", "a2", "a1"]);
assert.deepEqual(movePinned(p3, "a1", 1), ["b2", "a2", "a1"]);
assert.deepEqual(movePinned(p3, "zz", 1), ["b2", "a2", "a1"]);

// Drag: land before another pin, or last; a no-op drop is null.
assert.deepEqual(dropPinned(p3, "a1", "b2"), ["a1", "b2", "a2"]);
assert.deepEqual(dropPinned(p3, "b2", ""), ["a2", "a1", "b2"]);
assert.deepEqual(dropPinned(p3, "b2", "a1"), ["a2", "b2", "a1"]);
assert.equal(dropPinned(p3, "a2", "a1"), null); // already right before a1
assert.equal(dropPinned(p3, "a1", ""), null); // already last
assert.equal(dropPinned(p3, "a1", "a1"), null);
assert.equal(dropPinned(p3, "zz", "a1"), null);
assert.equal(dropPinned(p3, "a1", "zz"), null);

// Guild marks only when a pin is from somewhere other than here.
assert.equal(marksGuilds(pinnedChannels(guilds, { a1: { p: true }, a2: { p: true } }), "ga"), false);
assert.equal(marksGuilds(pinnedChannels(guilds, { a1: { p: true }, a2: { p: true } }), "gb"), true);
assert.equal(marksGuilds(p3, "ga"), true);
assert.equal(marksGuilds([], "ga"), false);

console.log("channelpins: ok");
