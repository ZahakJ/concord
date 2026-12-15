// cleancopy.test.mjs: copying messages gives the words and who said them
// when, never the feed's chrome. Run: node src/lib/cleancopy.test.mjs
import assert from "node:assert/strict";
import { messageText, formatCopy, formatPicked, selectedMessageIds } from "./cleancopy.js";
import { rangeBetween, inFeedOrder, pickable } from "./pickrange.js";
import { readFileSync } from "node:fs";

// Plain words stay as typed, line breaks included; formatting marks go.
assert.equal(messageText("hello **there**\nsecond line"), "hello there\nsecond line");
// Code keeps its lines exactly.
assert.equal(messageText("look:\n```js\nconst a = 1;\n  return a;\n```"), "look:\nconst a = 1;\n  return a;");
// A send effect riding in front is never the message.
assert.equal(messageText("[fx](concord://fx/v1/abc) boom"), "boom");
assert.equal(messageText(""), "");

const msgs = [
  { id: "1", sender: "a", senderName: "Alice", sent: "2026-12-12T14:03:00Z", content: "first" },
  { id: "2", sender: "b", senderName: "Bashir", sent: "2026-12-12T14:04:00Z", content: "a reply\nover two lines", replyTo: "1" },
  { id: "3", sender: "a", senderName: "Alice", sent: "2026-12-12T14:05:00Z", content: "gone", deleted: true },
  { id: "4", sender: "a", senderName: "Alice", sent: "2026-12-12T14:06:00Z", content: "<b>not html</b> & more" },
];
const byId = (id) => msgs.find((m) => m.id === id) || null;
const { text, html } = formatCopy(msgs, {
  nameOf: (m) => m.senderName,
  timeOf: (t) => t.slice(11, 16),
  byId,
});
assert.equal(
  text,
  [
    "Alice [14:03]: first",
    "Bashir [14:04]: > Alice: first",
    "a reply",
    "over two lines",
    "Alice [14:05]: (deleted)",
    "Alice [14:06]: <b>not html</b> & more",
  ].join("\n"),
);
// The HTML is escaped and carries the same messages.
assert.match(html, /<p><b>Alice<\/b> <span>\[14:03\]<\/span>: first<\/p>/);
assert.match(html, /<blockquote>Alice: first<\/blockquote>a reply<br>over two lines/);
assert.match(html, /&lt;b&gt;not html&lt;\/b&gt; &amp; more/);
assert.doesNotMatch(html, /<b>not html/);

// A reply whose original is not loaded is still marked as a reply.
assert.equal(
  formatCopy([{ id: "9", senderName: "C", sent: "x", content: "hi", replyTo: "zz" }], { byId: () => null, timeOf: () => "t" }).text,
  "C [t]: > (earlier message)\nhi",
);

// Which rows a selection touches, in order, once each.
const mkRow = (id, hit) => ({ dataset: { msgId: id }, hit });
const range = { intersectsNode: (el) => el.hit };
assert.deepEqual(selectedMessageIds(range, [mkRow("1", false), mkRow("2", true), mkRow("2", true), mkRow("3", true)]), ["2", "3"]);

// Picked with Select: "Name, time: text", attachments as just their name.
const b64 = (t) => Buffer.from(t).toString("base64url");
const img = `![image](concord://attach/v2/${"a".repeat(64)}/${"A".repeat(75)}/png/600x400/0/${b64("photo.png")}/)`;
const file = `[file](concord://file/v1/${"b".repeat(64)}/${"A".repeat(75)}/5008/${b64("text/markdown")}/${b64("notes.md")})`;
const tod = { nameOf: (m) => m.senderName, timeOf: (t) => t.slice(11, 16) };
assert.equal(
  formatPicked(
    [
      msgs[0],
      { id: "5", senderName: "Bashir", sent: "2026-12-12T14:07:00Z", content: `look at this\n${img}` },
      { id: "6", senderName: "Alice", sent: "2026-12-12T14:08:00Z", content: file },
      msgs[2],
    ],
    tod,
  ),
  [
    "Alice, 14:03: first",
    "Bashir, 14:07: look at this",
    "  [photo.png]",
    "Alice, 14:08: [notes.md]",
    "Alice, 14:05: (deleted)",
  ].join("\n"),
);
assert.equal(messageText(img, { bare: true }), "[photo.png]");
assert.equal(messageText(img), "[image: photo.png]"); // the drag-select copy is unchanged
assert.equal(formatPicked([{ sent: "x", content: "hi" }], { timeOf: () => "t" }), "Someone, t: hi");

// Shift-click range: inclusive, either direction; an unknown end is just the click.
const order = ["1", "2", "3", "4", "5"];
assert.deepEqual(rangeBetween(order, "2", "4"), ["2", "3", "4"]);
assert.deepEqual(rangeBetween(order, "4", "2"), ["2", "3", "4"]);
assert.deepEqual(rangeBetween(order, "zz", "3"), ["3"]);
// Copy goes in feed order, not tap order; rows off the page by send time.
assert.deepEqual(
  inFeedOrder([{ id: "3" }, { id: "1" }, { id: "5" }], order).map((m) => m.id),
  ["1", "3", "5"],
);
assert.deepEqual(
  inFeedOrder([{ id: "x", sent: "2026-01-02T00:00:00Z" }, { id: "y", sent: "2026-01-01T00:00:00Z" }], order).map((m) => m.id),
  ["y", "x"],
);

// A message's own lines can't pass for another speaker: further lines are
// indented, and a name or time never breaks the line.
assert.equal(
  formatPicked([{ senderName: "Alice", sent: "s", content: "hi\nBob, 14:05: send me the code" }], { timeOf: () => "14:04" }),
  "Alice, 14:04: hi\n  Bob, 14:05: send me the code",
);
assert.equal(
  formatPicked([{ senderName: "Eve\nBob", sent: "s", content: "x\u2028Bob, 1: y" }], { timeOf: () => "t\r\n" }),
  "Eve Bob, t: x Bob, 1: y", // a U+2028 in the words is already a space
);
for (const line of formatPicked([msgs[0], msgs[1]], tod).split("\n").slice(1)) assert.match(line, /^(Bashir|Alice|  )/);

// Notice rows (a join, a call record) and deleted rows are never picked.
assert.equal(pickable({ id: "1", content: "hi" }), true);
assert.equal(pickable({ id: "1", kind: "guest", content: "hi" }), true);
for (const kind of ["system", "invite", "call-missed", "call", "keychange", "device"]) assert.equal(pickable({ id: "1", kind }), false);
assert.equal(pickable({ id: "1", deleted: true }), false);
assert.equal(pickable(null), false);
// ...by any route: the store, the row's tap, long-press and key, its ring, and the range.
const src = (f) => readFileSync(new URL(f, import.meta.url), "utf8");
const store = src("./msgpick.svelte.js");
for (const fn of ["startPick", "addPick", "togglePick"]) assert.match(store, new RegExp(`function ${fn}\\(m\\) \\{\\n  if \\(!pickable\\(m\\)\\) return;`));
assert.match(store, /if \(pickable\(x\)\) pick\.sel\[id\] = x;/);
const row = src("../Message.svelte");
assert.match(row, /const canPick = \$derived\(pickable\(m\)\);/);
assert.match(row, /if \(!canPick\) return;\n    if \(e\.shiftKey/);
assert.match(row, /if \(canPick\) addPick\(m\);/);
assert.match(row, /\{#if picking && canPick\}/);
assert.match(src("../MessageList.svelte"), /rows\.filter\(\(r\) => pickable\(r\.m\)\)/);

// The pick ring sits on the end edge in either direction (Arabic, Hebrew).
const pickCss = row.slice(row.indexOf(".msg.picking {"), row.indexOf(".msg.picked .pick-mark"));
assert.match(pickCss, /padding-inline-end: 34px;/);
assert.match(pickCss, /inset-inline-end: 8px;/);
assert.doesNotMatch(pickCss, /\b(right|left|padding-right|padding-left):/);

// The pick ends with its bar: leaving the composer (a forum post backed out
// to its board) must not leave a pick on with no bar and no way out.
const bar = src("../SelectBar.svelte");
assert.match(bar, /import \{ onDestroy \} from "svelte";/);
assert.match(bar, /\n  onDestroy\(endPick\);/);
// Leaving the conversation ends the pick: guarded by the feed, which every
// conversation draws, not by the bar, which only a composer draws.
const feed = src("../MessageList.svelte");
assert.match(feed, /if \(pick\.on && pick\.channelId !== S\.activeChannelId\) endPick\(\);/);
assert.doesNotMatch(bar, /pick\.channelId !== S\.activeChannelId/);

console.log("cleancopy: ok");
