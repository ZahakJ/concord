import assert from "node:assert/strict";
import { test } from "node:test";
import { ALBUM_MAX, albumPart, withoutPart } from "./album.js";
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

test("send without it leaves the others, in order, with what was readied", () => {
  const atts = [{ n: "a" }, { n: "b" }, { n: "c" }];
  const r = withoutPart(atts, [{ prepared: "1" }, null, { staged: "s" }], 1);
  assert.deepEqual(r.atts.map((a) => a.n), ["a", "c"]);
  assert.deepEqual(r.parts, [{ prepared: "1" }, { staged: "s" }]);
  assert.equal(r.dropped.n, "b");
  assert.equal(withoutPart([{ n: "a" }], [], 0), null, "an album of one has nothing left without it");
  assert.equal(withoutPart(atts, [], -1), null);
  assert.equal(withoutPart(atts, [], 3), null);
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
