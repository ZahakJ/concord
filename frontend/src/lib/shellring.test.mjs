// The page's guard on a late native Answer (review R1) and its ring cool-down
// (R2).
import assert from "node:assert/strict";
import { ANSWER_LATE_MS, COOL_MS, COOL_WINDOW_MS, answerVerdict, noteUnanswered, ringCool, ringQuiet } from "./shellring.js";

const now = 1_000_000;

// A ringing call, answered just now: join.
assert.equal(answerVerdict({ phase: "incoming", at: now - 2000, now }), "join");
// The page has not heard the ring yet (cold start): wait, do not join.
assert.equal(answerVerdict({ phase: undefined, at: now - 2000, now }), "wait");
assert.equal(answerVerdict({ phase: "idle", at: now - 2000, now }), "wait");
// The room emptied, or the call ended: never join an ended call.
assert.equal(answerVerdict({ phase: "ended", at: now - 2000, now }), "wait");
// Late: dropped, even if something rings there now.
assert.equal(answerVerdict({ phase: "incoming", at: now - ANSWER_LATE_MS - 1, now }), "drop");
assert.equal(answerVerdict({ phase: "incoming", at: now - ANSWER_LATE_MS, now }), "join");
// No tap time (an older shell), or one from the future: dropped.
assert.equal(answerVerdict({ phase: "incoming", at: undefined, now }), "drop");
assert.equal(answerVerdict({ phase: "incoming", at: "1", now }), "drop");
assert.equal(answerVerdict({ phase: "incoming", at: now + 60000, now }), "drop");

// Cool-down: two unanswered rings close together silence the next.
const cool = ringCool();
assert.equal(ringQuiet(cool, "dm", now), false);
noteUnanswered(cool, "dm", now);
assert.equal(ringQuiet(cool, "dm", now + 1000), false, "one unanswered ring cools nothing");
noteUnanswered(cool, "dm", now + 30000);
assert.equal(ringQuiet(cool, "dm", now + 40000), true);
assert.equal(ringQuiet(cool, "other", now + 40000), false, "another DM is untouched");
assert.equal(ringQuiet(cool, "dm", now + 30000 + COOL_MS + 1), false, "it sounds again after the cool-down");
// Far apart: no cool-down.
const far = ringCool();
noteUnanswered(far, "dm", now);
noteUnanswered(far, "dm", now + COOL_WINDOW_MS + 1);
assert.equal(ringQuiet(far, "dm", now + COOL_WINDOW_MS + 2), false);

console.log("shellring: ok");
