import assert from "node:assert/strict";
import { test } from "node:test";
import { ALBUM_MAX, albumPart, withoutParts, attsOf, partState, partPct, partLabel, sendingLine, failedLine } from "./album.js";
import { parseAttachTokens, parseFileTokens, stripAttachTokens } from "./attachments.js";

test("the cap is the core's", () => {
  assert.equal(ALBUM_MAX, (64 - 4) / 2);
});

test("a refusal names its part", () => {
  assert.equal(albumPart(new Error("app: the details can't be removed from this video (album part 2)")), 1);
  assert.equal(albumPart("app: no (album part 10)"), 9);
  assert.equal(albumPart(new Error("rpc SendAlbum: HTTP 500")), -1);
  assert.equal(albumPart(null), -1);
});

test("withoutParts leaves the others, in order, with what was readied", () => {
  const atts = [{ n: "a" }, { n: "b" }, { n: "c" }, { n: "d" }];
  const r = withoutParts(atts, [{ prepared: "1" }, null, { staged: "s" }], [1]);
  assert.deepEqual(r.atts.map((a) => a.n), ["a", "c", "d"]);
  assert.deepEqual(r.parts, [{ prepared: "1" }, { staged: "s" }, null]);
  assert.deepEqual(r.dropped.map((a) => a.n), ["b"]);
  assert.deepEqual(r.droppedParts, []);
  assert.deepEqual(withoutParts(atts, [{ prepared: "1" }, null, { prepared: "3" }], [1, 2]).droppedParts, [{ prepared: "3" }], "what the core holds of one left out");
  const two = withoutParts(atts, [{ prepared: "1" }], [1, 3]);
  assert.deepEqual([two.atts.map((a) => a.n), two.parts], [["a", "c"], [{ prepared: "1" }, null]]);
  assert.equal(withoutParts([{ n: "a" }], [], [0]), null, "an album of one has nothing left without it");
  assert.equal(withoutParts(atts, [], [0, 1, 2, 3]), null, "nor has one where everything failed");
  assert.equal(withoutParts(atts, [], [-1]), null);
  assert.equal(withoutParts(atts, [], [4]), null);
  assert.equal(withoutParts(atts, [], undefined), null);
});

test("partState: each file of a row says where it has got to", () => {
  const atts = [1, 2, 3, 4].map((n) => ({ n, isImage: true }));
  const e = { kind: "album", state: "sending", atts, parts: [{ prepared: "1" }], failedParts: [1] };
  const now = { at: 2, pct: 40 };
  assert.deepEqual(atts.map((_, i) => partState(e, i, now)), ["sent", "failed", "sending", "waiting"]);
  assert.equal(partState({ ...e, state: "failed" }, 2, now), "unsent", "nothing is on its way in a row that stopped");
  assert.equal(partLabel({ ...e, state: "failed" }, 3, now), "Picture 4 of 4, not sent");
  assert.equal(partState({ kind: "att", state: "sending", att: atts[0] }, 0), "sending");
  assert.equal(partState({ kind: "att", state: "failed", att: atts[0] }, 0), "failed");
  // A large file uploads from the moment it is picked, before its turn.
  const big = (ls) => partState({ kind: "album", state: "sending", atts: [atts[0], { large: true, ls }] }, 1, { at: 0, pct: 1 });
  assert.equal(big({ pct: 30 }), "sending");
  assert.equal(big({ pct: 100 }), "sent");
  assert.equal(big({ pct: 0 }), "waiting");
  assert.equal(big({ pct: 30, err: "no" }), "waiting");
});

test("partPct, attsOf and partLabel: how much of which, and in words", () => {
  const e = { kind: "album", state: "sending", atts: [{ isImage: true }, { isVideo: true, large: true, ls: { pct: 61.9 } }, { name: "a.pdf" }] };
  const now = { at: 0, pct: 40 };
  assert.deepEqual([0, 1, 2].map((i) => partPct(e, i, now)), [40, 61, 0]);
  assert.equal(partLabel(e, 0, now), "Picture 1 of 3, sending 40%");
  assert.equal(partLabel(e, 1, now), "Video 2 of 3, sending 61%");
  assert.equal(partLabel(e, 2, now), "File 3 of 3, waiting");
  const one = { kind: "att", state: "failed", att: { isImage: true } };
  assert.equal(partLabel(one, 0, undefined), "Picture, not sent");
  assert.equal(attsOf(one).length, 1);
  assert.deepEqual(attsOf({ kind: "text", body: "hi" }), []);
  assert.deepEqual(attsOf(undefined), []);
});

test("sendingLine and failedLine count a row's files", () => {
  const atts = [{}, {}, {}, {}, {}];
  const e = { kind: "album", state: "sending", atts, parts: [{ prepared: "1" }, { prepared: "2" }] };
  assert.equal(sendingLine(e, { at: 2, pct: 0 }), "Sending, 2 of 5 done");
  assert.equal(sendingLine({ ...e, parts: atts.map(() => ({ prepared: "x" })) }), "Sending…");
  assert.equal(sendingLine({ kind: "text" }), "Sending…");
  assert.equal(sendingLine({ kind: "att", att: {} }), "Sending…");
  assert.equal(failedLine({ ...e, failedParts: [1, 4] }), "2 of 5 didn't go.");
  assert.equal(failedLine({ ...e, failedParts: [] }), "", "the whole message was refused, not a file of it");
  assert.equal(failedLine({ kind: "text" }), "");
});

// The receiver lays the album out from the message alone: each picture's size
// is in its token, so its place is held before a byte of it is fetched.
test("an album body carries every picture's size and every file's", () => {
  const key = "A".repeat(75);
  const id = (c) => c.repeat(64);
  const body = [
    `![image](concord://attach/v1/${id("a")}/${key}/png/640x420)`,
    `![image](concord://attach/v1/${id("b")}/${key}/jpeg/1200x1600)`,
    `[file](concord://file/v1/${id("c")}/${key}/30045/YXBwbGljYXRpb24vcGRm/aXRpbmVyYXJ5LnBkZg)`,
    "Three things, one message",
  ].join("\n");
  const pics = parseAttachTokens(body);
  assert.deepEqual(pics.map((p) => [p.w, p.h]), [[640, 420], [1200, 1600]]);
  const files = parseFileTokens(body);
  assert.equal(files.length, 1);
  assert.equal(files[0].size, 30045);
  assert.equal(stripAttachTokens(body).trim(), "Three things, one message");
});
