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

// A channel's span. The last day carries its year unless it is this year's,
// so the clock is pinned: in 2027 the same span reads "to 2 January".
assert.equal(spanLine({ messages: 0 }), "none on this device");
const ms = (y, m, d) => sec(y, m, d) * 1000;
const realNow = Date.now;
try {
  Date.now = () => ms(2026, 12, 20);
  assert.equal(spanLine({ messages: 3, first: ms(2026, 12, 13), last: ms(2026, 12, 13) }), "13 December");
  assert.match(spanLine({ messages: 3, first: ms(2026, 12, 13), last: ms(2027, 1, 2) }), /^13 December 2026 to 2 January 2027$/);
  Date.now = () => ms(2027, 1, 5);
  assert.equal(spanLine({ messages: 3, first: ms(2026, 12, 13), last: ms(2027, 1, 2) }), "13 December 2026 to 2 January");
  assert.equal(spanLine({ messages: 3, first: ms(2026, 12, 13), last: ms(2026, 12, 13) }), "13 December 2026");
} finally {
  Date.now = realNow;
}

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

// The timeline: started at the left, ended at the right, a pause between.
{
  const { timeline, memberRoles } = await import("./moverecord.js");
  const a = sec(2026, 12, 13);
  const t = timeline({ started: a, paused: a + 86400, ended: a + 4 * 86400 });
  assert.deepEqual(t.pts.map((p) => p.key), ["started", "paused", "ended"]);
  assert.equal(t.pts[1].x, 0.25);
  assert.equal(t.ran, 1, "an ended mirror ran its whole span");
  const live = timeline({ started: a }, a + 100);
  assert.deepEqual(live.pts.map((p) => [p.key, p.x]), [["started", 0], ["now", 1]]);
  const held = timeline({ started: a, paused: a + 50 }, a + 100);
  assert.equal(held.ran, 0.5, "a paused mirror ran up to the pause");
  assert.equal(held.pts[2].word, "Paused");
  assert.equal(timeline({}), null);
  // One day: no strip to draw, one line instead.
  const day1 = timeline({ started: sec(2026, 12, 17) + 3600, ended: sec(2026, 12, 17) + 7200 });
  assert.equal(day1.one, `Started and ended ${day(sec(2026, 12, 17))}`);
  assert.deepEqual(day1.pts, []);
  assert.equal(timeline({ started: sec(2026, 12, 17) + 3600, paused: sec(2026, 12, 17) + 5000, ended: sec(2026, 12, 17) + 7200 }).one.startsWith("Started, paused and ended "), true);
  assert.equal(timeline({ started: sec(2026, 12, 16) + 3600, ended: sec(2026, 12, 17) + 7200 }).one, undefined, "two days keep the strip");
  assert.equal(timeline({ started: sec(2026, 12, 17) + 3600 }, sec(2026, 12, 17) + 7200).one, undefined, "a live mirror keeps the strip");
  assert.deepEqual(memberRoles(["b"], [{ id: "a", name: "Owner", color: "#f00" }, { id: "b", name: "Stewards", color: "" }]), [{ name: "Stewards", color: "" }]);
  assert.deepEqual(memberRoles([], [{ id: "a" }]), []);
  console.log("moverecord timeline: ok");
}

// The strip's labels never overlap or run past the edge.
{
  const { timeline, placeTimeline, labelWidth, LABEL_GAP } = await import("./moverecord.js");
  const a = sec(2026, 12, 17);
  const clear = (pl, W) => {
    const boxes = pl.pts.map((p) => {
      const w = labelWidth(p);
      if (p.align === "start") return [0, w];
      if (p.align === "end") return [W - w, W];
      return [p.left, p.left + p.width];
    });
    for (const [l, r] of boxes) assert.ok(l >= 0 && r <= W, `a label runs past the edge: ${l} ${r} of ${W}`);
    for (let i = 1; i < boxes.length; i++) assert.ok(boxes[i][0] >= boxes[i - 1][1], `labels overlap: ${JSON.stringify(boxes)}`);
  };
  // Three points with room: each under its dot.
  const three = timeline({ started: a, paused: a + 5 * 86400 }, a + 10 * 86400);
  let pl = placeTimeline(three, 640);
  assert.deepEqual(pl.pts.map((p) => p.key), ["started", "paused", "now"]);
  clear(pl, 640);
  // Paused a moment ago: the pause folds into the end, which says since when.
  const justPaused = timeline({ started: a - 86400, paused: a - 60 }, a);
  pl = placeTimeline(justPaused, 640);
  assert.deepEqual(pl.pts.map((p) => [p.key, p.word, p.date]), [
    ["started", "Started", day(a - 86400, 1)],
    ["paused", "Paused", `since ${day(a - 60, a - 86400)}`],
  ]);
  clear(pl, 640);
  // Paused just after the start, long ago, and still paused: the end says it.
  pl = placeTimeline(timeline({ started: a, paused: a + 600 }, a + 40 * 86400), 640);
  assert.equal(pl.pts.length, 2);
  assert.equal(pl.pts[1].word, "Paused");
  // After the end: the pause folds into the nearer end.
  pl = placeTimeline(timeline({ started: a, paused: a + 9.9 * 86400, ended: a + 10 * 86400 }), 640);
  assert.deepEqual(pl.pts.map((p) => p.word), ["Started", "Paused, then ended"]);
  pl = placeTimeline(timeline({ started: a, paused: a + 0.05 * 86400, ended: a + 10 * 86400 }), 640);
  assert.deepEqual(pl.pts.map((p) => p.word), ["Started, then paused", "Ended"]);
  // A long date, on a phone and on a desktop.
  const long = timeline({ started: sec(2025, 9, 30), paused: sec(2026, 11, 28) }, sec(2027, 1, 2));
  for (const W of [300, 340, 640]) {
    pl = placeTimeline(long, W);
    if (pl.one) assert.match(pl.one, /^Started 30 September 2025/);
    else clear(pl, W);
  }
  // Too narrow for both ends: one line.
  pl = placeTimeline(timeline({ started: sec(2025, 9, 30), ended: sec(2026, 11, 28) }), 150);
  assert.equal(pl.one, `Started 30 September 2025 · ended ${day(sec(2026, 11, 28), sec(2025, 9, 30))}`);
  assert.equal(pl.pts.length, 0);
  assert.ok(LABEL_GAP > 0);
  // Every width from a phone up, every pause: never an overlap.
  for (let W = 240; W <= 720; W += 40) {
    for (const f of [0, 0.02, 0.1, 0.3, 0.5, 0.7, 0.9, 0.98, 1]) {
      for (const ended of [false, true]) {
        const r = { started: a, paused: a + f * 30 * 86400 };
        if (ended) r.ended = a + 30 * 86400;
        const p = placeTimeline(timeline(r, a + 30 * 86400), W);
        if (!p.one) clear(p, W);
      }
    }
  }
}

// Brought over: the archive counts, and the line says what it counts.
{
  const { broughtLine } = await import("./moverecord.js");
  assert.equal(broughtLine([{ messages: 4, archived: 160 }]), "164 messages: 160 from the archive, 4 mirrored");
  assert.equal(broughtLine([{ messages: 0, archived: 160 }]), "160 messages from the archive");
  assert.equal(broughtLine([{ messages: 1 }]), "1 message mirrored");
  assert.equal(broughtLine([{ messages: 3, archived: 1000 }, { messages: 2 }]), "1,005 messages: 1,000 from the archive, 5 mirrored");
  assert.equal(broughtLine([]), "None on this device yet");
}

// One entry per unlinked name: its rename rides on it.
{
  const { foldRenames } = await import("./moverecord.js");
  const rec = {
    unclaimedTop: [{ author: 1, name: "Amina", messages: 1 }, { author: -1, name: "Sara Haddad", messages: 2 }],
    renames: [
      { author: 1, names: [{ name: "Amina" }, { name: "amina.k" }] },
      { author: 0, member: "m", names: [{ name: "deuterium" }, { name: "deut" }] },
    ],
  };
  const f = foldRenames(rec);
  assert.equal(f.faces[0].now, "amina.k");
  assert.equal(f.faces[1].now, undefined);
  assert.deepEqual(f.renames.map((r) => r.author), [0], "a linked name's rename stays in Name changes");
  console.log("moverecord fold: ok");
}
