// node src/lib/moverecord.test.mjs
// The move record's words (docs/DISCORD-BRIDGE.md 14.2).
import assert from "node:assert/strict";
import { moveRecordAdmin, datesLine, spanLine, renameSteps, moreUnclaimed, count, day } from "./moverecord.js";
import { PERM } from "./perms.js";

const sec = (y, m, d) => Math.floor(Date.UTC(y, m - 1, d, 12) / 1000);

// Who is an admin here: the owner, and Manage guild.
assert.equal(moveRecordAdmin({ isOwner: true }), true);
assert.equal(moveRecordAdmin({ myPerms: PERM.MANAGE_GUILD }), true);
assert.equal(moveRecordAdmin({ myPerms: PERM.MANAGE_MESSAGES | PERM.MANAGE_MEMBERS }), false, "other powers are not enough");
assert.equal(moveRecordAdmin({}), false);
assert.equal(moveRecordAdmin(null), false);

// The dates: the start in full, the rest without a year it shares.
assert.equal(datesLine({ started: sec(2026, 12, 13) }), "Started 13 December 2026");
assert.equal(datesLine({ started: sec(2026, 12, 13), paused: sec(2026, 12, 14) }), "Started 13 December 2026 · paused 14 December");
assert.equal(datesLine({ started: sec(2026, 12, 13), ended: sec(2027, 1, 2) }), "Started 13 December 2026 · ended 2 January 2027");
assert.equal(datesLine({}), "");
assert.equal(day(0), "");

// A channel's span.
assert.equal(spanLine({ messages: 0 }), "none on this device");
const ms = (y, m, d) => sec(y, m, d) * 1000;
assert.equal(spanLine({ messages: 3, first: ms(2026, 12, 13), last: ms(2026, 12, 13) }), day(sec(2026, 12, 13)));
assert.match(spanLine({ messages: 3, first: ms(2026, 12, 13), last: ms(2027, 1, 2) }), /^13 December 2026 to 2 January 2027$/);

// Renames: a step after the link says so; the export's name has no date.
const steps = renameSteps({ linked: 100, names: [{ name: "Alice" }, { name: "alice on discord", at: 50 }, { name: "Alice R.", at: 150 }] });
assert.deepEqual(
  steps.map((s) => [s.name, s.first, s.afterLink]),
  [
    ["Alice", true, false],
    ["alice on discord", false, false],
    ["Alice R.", false, true],
  ],
);
assert.equal(renameSteps({ names: [{ name: "a" }, { name: "b", at: 9 }] })[1].afterLink, false, "no link, nothing after it");
assert.deepEqual(renameSteps(null), []);

// The unclaimed list's remainder, and counts.
assert.equal(moreUnclaimed({ unclaimed: 312, unclaimedTop: new Array(20) }), 292);
assert.equal(moreUnclaimed({ unclaimed: 3, unclaimedTop: new Array(3) }), 0);
assert.equal(count(1, "message"), "1 message");
assert.equal(count(12345, "message"), "12,345 messages");
assert.equal(count(2, "name", "names"), "2 names");

console.log("moverecord: ok");
