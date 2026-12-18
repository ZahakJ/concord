// cleancopy.test.mjs: copying messages gives the words and who said them
// when, never the feed's chrome. Run: node src/lib/cleancopy.test.mjs
import assert from "node:assert/strict";
import { messageText, formatCopy, selectedMessageIds } from "./cleancopy.js";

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
const row = (id, hit) => ({ dataset: { msgId: id }, hit });
const range = { intersectsNode: (el) => el.hit };
assert.deepEqual(selectedMessageIds(range, [row("1", false), row("2", true), row("2", true), row("3", true)]), ["2", "3"]);

console.log("cleancopy: ok");
