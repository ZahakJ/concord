// node src/lib/bridgechip.test.mjs
// TestChipStatesFromStatusAge and TestMirrorOnlyComposerReadOnly
// (docs/DISCORD-BRIDGE.md 13, S5).
import assert from "node:assert/strict";
import { chipFor, mirrorOnlyNote, stateLine, OFFLINE_AFTER_MS } from "./bridgechip.js";

const now = Date.UTC(2026, 11, 14, 12, 0, 0);
const sec = (ms) => Math.floor(ms / 1000);
const policy = (over = {}) => ({
  state: "on",
  rooms: [
    { channel: "c1", remote: "1", mode: "mirror", since: 1 },
    { channel: "c2", remote: "2", mode: "twoway", since: 1 },
    { channel: "c3", remote: "3", mode: "ended", since: 1, until: sec(Date.UTC(2027, 0, 2)) },
    { channel: "c4", remote: "4", mode: "mirror", local: true, since: 1 },
  ],
  ...over,
});
const status = (ageMs, over = {}) => ({ at: sec(now - ageMs), state: "live", last: sec(now - 12_000), ...over });

// TestChipStatesFromStatusAge
assert.equal(chipFor(policy(), status(0), "other", now), null, "an unmirrored channel has no chip");
let c = chipFor(policy(), status(60_000), "c1", now);
assert.equal(c.kind, "live");
assert.equal(c.label, "Mirrored from Discord");
assert.match(c.tip, /Last one 12 s ago/);
// Just inside and just past twelve minutes.
assert.equal(chipFor(policy(), status(OFFLINE_AFTER_MS - 1000), "c1", now).kind, "live");
c = chipFor(policy(), status(2 * 3600_000), "c1", now);
assert.equal(c.kind, "offline");
assert.equal(c.label, "Mirror offline · 2 h");
assert.equal(chipFor(policy(), null, "c1", now).kind, "offline", "no status yet");
// Catching up counts what is left in the room.
c = chipFor(policy(), status(0, { state: "catching-up", rooms: { c1: { state: "catching-up", caught: 590, behind: 10 } } }), "c1", now);
assert.equal(c.label, "Catching up: 600 messages");
// Another room catching up leaves this one live.
assert.equal(chipFor(policy(), status(0, { state: "catching-up", rooms: { c1: { state: "live" } } }), "c1", now).kind, "live");
assert.equal(chipFor(policy(), status(0, { rooms: { c1: { state: "waiting" } } }), "c1", now).kind, "waiting");
assert.equal(chipFor(policy(), status(0, { state: "problem" }), "c1", now).kind, "problem");
// Paused shows from the policy at once, whatever the status says, even an
// old one.
c = chipFor(policy({ state: "paused", pausedAt: sec(Date.UTC(2026, 11, 14, 9, 12)) }), status(OFFLINE_AFTER_MS * 3), "c1", now, "Avicenna");
assert.equal(c.kind, "paused");
assert.equal(c.label, "Mirror paused");
assert.match(c.tip, /^Avicenna paused the mirror on /);
assert.equal(chipFor(policy(), status(0), "c2", now).kind, "bridged");
c = chipFor(policy(), status(0), "c3", now);
assert.equal(c.kind, "ended");
assert.match(c.label, /^Mirror ended /);
assert.equal(chipFor(policy({ state: "off", offAt: sec(now) }), status(0), "c1", now).kind, "ended");

// TestMirrorOnlyComposerReadOnly
assert.match(mirrorOnlyNote(policy(), "c1"), /mirrored from Discord/);
assert.match(mirrorOnlyNote(policy({ state: "paused" }), "c1"), /mirrored from Discord/, "paused is still read-only");
assert.equal(mirrorOnlyNote(policy(), "c2"), "", "two-way channels take posts");
assert.equal(mirrorOnlyNote(policy(), "c3"), "", "an ended mirror is an ordinary channel");
assert.equal(mirrorOnlyNote(policy(), "c4"), "", "the owner opened it to posting here");
assert.equal(mirrorOnlyNote(policy({ state: "off" }), "c1"), "");
assert.equal(mirrorOnlyNote(null, "c1"), "");
assert.equal(mirrorOnlyNote(policy(), "other"), "");


// The status page's line is the chip without a channel.
assert.equal(stateLine(policy(), status(0, { state: "catching-up" }), now).kind, "catching");
// The guild's line: what is caught up so far, in how many channels, and
// when the bridge last reported.
const rooms = {};
for (let i = 0; i < 41; i++) rooms[`r${i}`] = { state: "catching-up", caught: i === 0 ? 3214 - 40 : 1 };
rooms.done = { state: "live", caught: 0 };
let l = stateLine(policy(), status(120_000, { state: "catching-up", rooms }), now);
assert.equal(l.label, "Catching up: 3,214 messages in 41 channels");
assert.equal(l.synced, "synced 2 min ago");
l = stateLine(policy(), status(12_000), now);
assert.equal(l.label, "Mirrored from Discord");
assert.equal(l.synced, "synced 12 s ago");
assert.equal(stateLine(policy({ state: "paused" }), status(0), now).synced, undefined);
assert.equal(stateLine(policy({ state: "paused" }), status(0), now).kind, "paused");
assert.equal(stateLine(policy(), status(OFFLINE_AFTER_MS + 1000), now).kind, "offline");
assert.equal(stateLine(null, null, now), null);

console.log("bridgechip: chip states and the read-only composer agree");
