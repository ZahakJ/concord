import assert from "node:assert/strict";
import { closesIn, meetingLifeLine, closedMeetings } from "./meetinglife.js";

const MIN = 60 * 1000;
const H = 60 * MIN;
const now = Date.UTC(2026, 11, 20, 18, 0, 0);

assert.equal(closesIn(now + 23 * H + 20 * MIN, now), "23 h");
assert.equal(closesIn(now + 45 * MIN - 5000, now), "45 min");
assert.equal(closesIn(now + 20000, now), "under a minute");
assert.equal(closesIn(now + 7 * 24 * H, now), "7 days");
assert.equal(closesIn(now - 1, now), "");

assert.equal(meetingLifeLine(0, now), null, "a guild that is not a meeting says nothing");
assert.deepEqual(meetingLifeLine(now + 5 * H, now), { text: "This meeting closes in 5 h, on every device.", warn: false });
assert.equal(meetingLifeLine(now + 30 * MIN, now).warn, true, "the last hour is a warning");
assert.match(meetingLifeLine(now - MIN, now).text, /expired.*once the call ends/);

const m1 = { id: "m1", kind: "meeting", meetingExpires: now - MIN };
const m2 = { id: "m2", kind: "meeting", meetingExpires: now + H };
const g = { id: "g", kind: "" };
assert.deepEqual(closedMeetings([m1, m2, g], [g], now).map((x) => x.id), ["m1"], "only an expired meeting that went is said to have closed");
assert.deepEqual(closedMeetings([m1], [m1], now), [], "a meeting still listed has not closed");

console.log("meetinglife: ok");
