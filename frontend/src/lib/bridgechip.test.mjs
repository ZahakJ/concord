// node src/lib/bridgechip.test.mjs
// TestChipStatesFromStatusAge and TestMirrorOnlyComposerReadOnly
// (docs/DISCORD-BRIDGE.md 13, S5).
import assert from "node:assert/strict";
import { chipFor, headerLine, mirrorEnded, mirrorOnlyNote, stateLine, twoWayNote, OFFLINE_AFTER_MS, rowStateText, mirrorSummary } from "./bridgechip.js";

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
// One message is one message.
// A stuck room: the bridge is live, the room says since when it has got nowhere.
{
  const st = status(0, { state: "live", rooms: { c1: { state: "catching-up", stuck: sec(now) - 3600 }, c2: { state: "live" } } });
  const s1 = chipFor(policy(), st, "c1", now);
  assert.equal(s1.kind, "catching");
  assert.match(s1.tip, /fetched nothing from Discord since/);
  assert.notEqual(chipFor(policy(), st, "c2", now).kind, "catching");
}
c = chipFor(policy(), status(0, { state: "catching-up", rooms: { c1: { state: "catching-up", caught: 0, behind: 1 } } }), "c1", now);
assert.equal(c.label, "Catching up: 1 message");
assert.equal(
  stateLine(policy(), status(0, { state: "catching-up", rooms: { c1: { state: "catching-up", behind: 1 } } }), now).label,
  "Catching up: 1 message in 1 channel",
);
// The status page: a live row says nothing after its dot, any other keeps its words.
assert.equal(rowStateText(chipFor(policy(), status(0), "c1", now)), "");
assert.equal(rowStateText(chipFor(policy(), status(0), "c2", now)), "Two-way");
assert.equal(rowStateText(c), "Catching up: 1 message");
assert.equal(rowStateText(null), "");
// And its first line counts the channels by state.
assert.equal(mirrorSummary([]), "No channels");
assert.equal(mirrorSummary(["live"]), "1 channel · 1 live");
assert.equal(mirrorSummary([...Array(36).fill("live"), "bridged", "catching", "catching"]), "39 channels · 37 live · 2 catching up");
assert.equal(mirrorSummary(["offline", "offline", "ended"]), "3 channels · 2 offline · 1 ended");
assert.equal(mirrorSummary(["problem", "paused"]), "2 channels · 1 paused · 1 needs attention");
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
// Ended (DISCORD-BRIDGE 14.1): an ended room, or a mirror the owner
// ended, is an ordinary channel and says nothing at all.
assert.equal(chipFor(policy(), status(0), "c3", now), null, "an ended room has no chip");
for (const ch of ["c1", "c2", "c3", "c4"]) {
  assert.equal(chipFor(policy({ state: "off", offAt: sec(now) }), status(0), ch, now), null, `${ch} after the end`);
  assert.equal(chipFor(policy({ state: "off", offAt: sec(now) }), null, ch, now), null, `${ch} after the end, no status`);
}
assert.equal(mirrorEnded(policy({ state: "off", offAt: 1 })), true);
assert.equal(mirrorEnded(policy({ state: "paused" })), false);
assert.equal(mirrorEnded(null), false);

// TestMirrorOnlyComposerReadOnly
assert.equal(mirrorOnlyNote(policy(), "c1"), "The conversation is still on Discord. This is a live copy.");
assert.equal(mirrorOnlyNote(policy({ state: "paused" }), "c1"), "The conversation is still on Discord. This copy is paused.", "paused is still read-only, and says paused");
assert.equal(mirrorOnlyNote(policy({ state: "paused" }), "c1", true), "", "the owner keeps his composer while paused");
assert.equal(mirrorOnlyNote(policy(), "c1", true), "", "and while it runs: the core lets the owner post");
assert.equal(twoWayNote(policy(), "c2", "general"), "Message #general · also sent to Discord, outside encryption");
assert.equal(twoWayNote(policy(), "c1", "general"), "", "a read-only copy takes no posts");
assert.equal(twoWayNote(policy({ state: "off" }), "c2", "general"), "");

// The header: nothing while the copy is healthy, else one plain sentence
// that names no other service (MIGRATION-DISCORD 2.18).
assert.equal(headerLine(policy(), status(60_000), "c1", now), "", "a live copy says nothing");
assert.equal(headerLine(policy(), status(2 * 3600_000), "c1", now), "The copy is 2 hours behind.");
// A mirror that started and has not reported is not one that never started.
assert.equal(headerLine(policy(), null, "c1", now), "The copy has not reported since it started.");
assert.equal(headerLine(policy({ rooms: [{ channel: "c1", remote: "1", mode: "mirror", since: 0 }] }), null, "c1", now), "The copy has not started yet.");
assert.equal(headerLine(policy({ state: "paused", pausedAt: sec(Date.UTC(2026, 11, 14, 9)) }), status(0), "c1", now, "Avicenna"), "Paused by Avicenna on 14 December.");
assert.equal(headerLine(policy({ state: "off", offAt: sec(Date.UTC(2027, 0, 2, 9)) }), status(0), "c1", now), "", "an ended mirror's header says nothing");
assert.equal(headerLine(policy(), status(0), "c3", now), "", "nor does an ended room's");
assert.equal(headerLine(policy(), status(0), "other", now), "", "an unmirrored channel");
for (const st of [null, status(0, { state: "problem" }), status(0, { state: "waiting" }), status(9 * 3600_000)]) {
  assert.doesNotMatch(headerLine(policy(), st, "c1", now), /discord|mirror/i);
}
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
assert.equal(stateLine(policy({ state: "off", offAt: 1 }), status(0), now), null, "the owner's line goes with the mirror");

// Just started: one calm "Connecting…" until the bridge's first report,
// everywhere the state is drawn; offline only once it had time to be on.
{
  const fresh = (over = {}) => policy({ rooms: [{ channel: "c1", remote: "1", mode: "mirror", since: sec(now - 20_000) }], ...over });
  const k = chipFor(fresh(), null, "c1", now);
  assert.equal(k.kind, "connecting");
  assert.equal(k.label, "Connecting…");
  assert.equal(stateLine(fresh(), null, now).label, "Connecting…");
  assert.equal(rowStateText(k), "", "a row says nothing while connecting");
  assert.equal(headerLine(fresh(), null, "c1", now), "", "nor does the channel's header");
  assert.equal(mirrorSummary(["connecting"]), "1 channel");
  assert.equal(chipFor(fresh(), null, "c1", now + OFFLINE_AFTER_MS).kind, "offline", "no report for twelve minutes is offline");
  assert.equal(chipFor(fresh(), status(0), "c1", now).kind, "live", "the first report ends it");
  assert.equal(chipFor(fresh({ state: "paused" }), null, "c1", now).kind, "paused", "a pause is the owner's word, at once");
  assert.equal(chipFor(fresh(), status(3 * 3600_000), "c1", now).kind, "connecting", "an ended mirror's old report is no report on a reconnect");
  const adopted = policy({ rooms: [{ channel: "c1", remote: "1", mode: "mirror", since: sec(now - 86400_000) }, { channel: "c5", remote: "5", mode: "mirror", since: sec(now - 5000) }] });
  assert.equal(chipFor(adopted, status(60_000), "c1", now).kind, "live", "a channel adopted later is not a new start");
}

// The owner's placeholder while paused.
{
  const { pausedOwnerNote, ownerMirrorNotes } = await import("./bridgechip.js");
  const forms = ownerMirrorNotes(policy(), "c1", "general", true);
  assert.equal(forms[0], "Message #general · not sent to Discord");
  assert.ok(forms.every((f, i) => i === 0 || f.length <= forms[i - 1].length), "longest first");
  assert.ok(forms.every((f) => /not (sent to|on) Discord$/i.test(f)), "every form says it");
  assert.deepEqual(ownerMirrorNotes(policy(), "c1", "general", false), []);
  assert.equal(pausedOwnerNote(policy({ state: "paused" }), "c1", "general", true), "Message #general · not sent to Discord");
  assert.equal(pausedOwnerNote(policy({ state: "paused" }), "c1", "general", false), "");
  assert.equal(pausedOwnerNote(policy(), "c1", "general", true), "Message #general · not sent to Discord", "live too: the same composer, the same words");
  assert.equal(pausedOwnerNote(policy(), "c1", "general", true, { short: true }), "Not sent to Discord", "a phone's short form fits");
  assert.equal(pausedOwnerNote(policy({ state: "off" }), "c1", "general", true), "", "an ended mirror is an ordinary channel");
  assert.equal(pausedOwnerNote(policy({ state: "paused" }), "c2", "general", true), "", "two-way says its own");
}

console.log("bridgechip: chip states and the read-only composer agree");
