// The chat viewer's list (lib/feedwalk.js): order, the seat of the picture on
// screen when the list changes, and which end needs its next page.
import { photosOf, walkList, asNow, placeIn, wants, frameItem, archiveSources, archiveWants, edgeNote, olderThan } from "./feedwalk.js";
import { VIEW_AHEAD } from "./gallery.js";
import { parseAttachTokens } from "./attachments.js";

let failures = 0;
const eq = (a, b, msg) => {
  if (JSON.stringify(a) !== JSON.stringify(b)) {
    console.error(`FAIL: ${msg}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`);
    failures++;
  }
};
const it = (id, day, ord = 0, kind = 1) => ({ messageId: id, ord, kind, sent: `2026-11-0${day}T12:00:00.000000000Z` });
const ids = (l) => l.map((x) => x.messageId + x.ord).join(" ");

const list = walkList([it("c", 3), it("b", 2, 1), it("b", 2, 0), it("a", 1)], it("d", 4), [it("e", 5), it("f", 6)]);
eq(ids(list), "a0 b0 b1 c0 d0 e0 f0", "oldest to newest, a message's pictures in their own order");
eq(ids(photosOf({ items: [it("p", 1), it("v", 1, 0, 2)] })), "p0", "videos are left out");
eq(photosOf(null), [], "no page, no photos");

eq(placeIn(list, it("d", 4)), 4, "a picture is where it is");
eq(placeIn(list.filter((x) => x.messageId !== "d"), it("d", 4)), 3, "deleted: the next older one");
eq(placeIn(list.slice(1), it("a", 1)), 0, "the oldest one deleted: the oldest that is left");
eq(placeIn([], it("a", 1)), -1, "nothing left");
// A live message's time drops trailing zeros, a gallery item's does not.
eq(placeIn(list, { messageId: "x", ord: 0, sent: "2026-11-03T12:00:00Z" }), 3, "times are compared as times");

{
  const A = "a".repeat(64);
  const B = "b".repeat(64);
  const tok = (id, flags, desc = "", name = "") => `![image](concord://attach/v2/${id}/${"k".repeat(75)}/png/4x3/${flags}/${btoa(name)}/${btoa(desc)})`;
  const pics = [{ ...it("m", 1), blobId: A }, { ...it("m", 1, 1), blobId: B, spoiler: true }, { ...it("n", 2), blobId: A }];
  const now = (id, body) => asNow(pics, new Map([[id, body === null ? null : parseAttachTokens(body)]]));
  const same = (l) => l === pics;
  eq(ids(now("m", null)), "n0", "a message that is gone takes all its pictures, and only its own");
  eq(ids(now("m", tok(B, 1))), "m1 n0", "an edit takes the picture it dropped, and only that");
  eq(ids(now("m", "")), "n0", "an edit to no pictures takes them all");
  eq([same(now("m", tok(B, 1) + tok(A, 0))), same(now("zz", null)), same(asNow(pics, new Map()))], [true, true, true], "nothing changed: the same list");
  eq(now("m", tok(A, 1) + tok(B, 0)).map((x) => !!x.spoiler), [true, false, false], "an edit covers a picture or uncovers it");
  eq(now("m", tok(A, 0, "new") + tok(B, 1)).map((x) => x.desc || ""), ["new", "", ""], "an edited description");
  eq(now("m", tok(A, 0, "", "n1.png") + tok(B, 1)).map((x) => x.name || ""), ["n1.png", "", ""], "an edited name");
  eq(ids(now("m", `${A} ${tok(B, 1)}`)), "m1 n0", "its id left as words is no picture");
  eq(now("m", tok(A, 0) + tok(A, 1) + tok(B, 1)).map((x) => !!x.spoiler), [true, true, false], "the same picture twice, once covered: covered");
}

eq(wants(0, 500, "o", "n"), { older: true, newer: false }, "at the oldest end: older");
eq(wants(499, 500, "o", "n"), { older: false, newer: true }, "at the newest end: newer");
eq(wants(250, 500, "o", "n"), { older: false, newer: false }, "in the middle: nothing");
eq(wants(VIEW_AHEAD - 1, 500, "", ""), { older: false, newer: false }, "the ends of the history ask for nothing");
eq(wants(0, 1, "o", "n"), { older: true, newer: true }, "a single picture asks both ways");

const f = frameItem("c", "m", { tok: { blobId: "B", keys: "K", subtype: "png", w: 1, h: 2, spoiler: 1 }, sender: "s", sent: "t" });
eq([f.messageId, f.blobId, f.spoiler, f.kind], ["m", "B", true, 1], "a drawn picture in an item's shape");

// Past the gallery's end: the archive pages this device has not read.
{
  const chron = {
    channels: [
      { id: "src1", mapped: "c", chunks: 9, chunksCached: 2 },
      { id: "src2", mapped: "c", chunks: 3, chunksCached: 3 },
      { id: "src3", mapped: "other", chunks: 4, chunksCached: 0 },
    ],
  };
  eq(archiveSources(chron, "c"), ["src1"], "only this channel's sources with pages not held");
  eq(archiveSources(null, "c"), [], "no archive");
  eq(archiveWants(0, 40, "", ["src1"], ""), true, "at the oldest picture with nothing older in the gallery: fetch");
  eq(archiveWants(0, 40, "cur", ["src1"], ""), false, "the gallery still has older pages: page those first");
  eq(archiveWants(250, 500, "", ["src1"], ""), false, "far from the oldest end: nothing");
  eq(archiveWants(0, 40, "", ["src1"], "loading"), false, "one page at a time");
  eq(archiveWants(0, 40, "", ["src1"], "away"), false, "not asked again and again when nobody holds it");
  eq(archiveWants(0, 40, "", [], ""), false, "every page held");
  eq(edgeNote(0, ["src1"], ""), "More pictures exist, loading…", "the end is not the end");
  eq(edgeNote(0, ["src1"], "away"), "More pictures exist, not loaded on this device", "and says so when it cannot load them");
  eq([edgeNote(1, ["src1"], ""), edgeNote(0, [], ""), edgeNote(0, ["src1"], "done")], ["", "", ""], "nowhere else");
  eq(olderThan("1700000000000000000") < 1700000000000000000 - 500, true, "strictly older, past JSON rounding");
}

if (failures) process.exit(1);
console.log("feedwalk: ok");
