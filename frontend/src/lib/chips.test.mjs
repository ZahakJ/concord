// The phone composer's chips and the grid's badges (lib/chips.js).
import { chipKind, fileExt, fmtDuration, chipLabel, removeLabel, countLabel, gridBadges, cellLabel, atLimit } from "./chips.js";

let failures = 0;
const eq = (got, want, msg) => {
  if (got !== want) {
    console.error(`FAIL: ${msg}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    failures++;
  }
};

eq(chipKind({ isImage: true }), "image", "image");
eq(chipKind({ isImage: false, isVideo: true }), "video", "video");
eq(chipKind({ isImage: false }), "file", "file");
eq(chipKind(null), "file", "nothing is a file");

eq(fileExt("report.pdf"), "PDF", "pdf");
eq(fileExt("notes.final.docx"), "DOCX", "last extension");
eq(fileExt("archive.tar.gz"), "GZ", "gz");
eq(fileExt("README"), "", "no extension");
eq(fileExt("weird.toolongext"), "", "too long");
eq(fileExt(""), "", "empty");

eq(fmtDuration(42_000), "0:42", "42 s");
eq(fmtDuration(272_400), "4:32", "4:32");
eq(fmtDuration(3_729_000), "1:02:09", "an hour");
eq(fmtDuration(0), "", "zero");
eq(fmtDuration(undefined), "", "unknown");
eq(fmtDuration(400), "", "under half a second");

eq(chipLabel({ isImage: true }, 1, 3), "Photo 2 of 3, attached. Double-tap for options.", "photo chip");
eq(chipLabel({ isVideo: true }, 0, 1), "Video 1 of 1, attached. Double-tap for options.", "video chip");
eq(chipLabel({ name: "a.pdf" }, 0, 2), "File 1 of 2, a.pdf, attached. Double-tap for options.", "file chip names the file");
eq(removeLabel({ isImage: true }, 1), "Remove photo 2", "remove");
eq(removeLabel({ isVideo: true }, 0), "Remove video 1", "remove video");

eq(countLabel(1, 10), "", "no count for one");
eq(countLabel(3, 10), "3 / 10", "count");

// Badges number the grid's picks in staged order, skipping everything else.
const items = [{ id: "a", h: "H1" }, { id: "paste" }, { id: "b", h: "H2" }, { id: "gif" }, { id: "c", h: "H3" }];
const b = gridBadges(items, (x) => x.h);
eq(b.get("H1"), 1, "first grid pick");
eq(b.get("H2"), 2, "second grid pick skips the paste");
eq(b.get("H3"), 3, "third");
eq(b.size, 3, "only grid picks");
// Removing one renumbers the rest.
const b2 = gridBadges(items.filter((x) => x.h !== "H1"), (x) => x.h);
eq(b2.get("H2"), 1, "renumbered after removal");
eq(b2.get("H3"), 2, "renumbered after removal");
// A handle appears once even if listed twice (a pick still staging and its result).
eq(gridBadges([{ h: "X" }, { h: "X" }, { h: "Y" }], (x) => x.h).get("Y"), 2, "a duplicate counts once");
eq(gridBadges(null, (x) => x).size, 0, "nothing staged");

const now = new Date(2026, 10, 29).getTime();
eq(cellLabel({ kind: "image", taken: new Date(2026, 2, 14).getTime() }, 2, 3, now), "Photo, 14 March, 2 of 3 selected", "photo cell");
eq(cellLabel({ kind: "video", durMs: 42_000, taken: 0 }, 0, 0, now), "Video, 0:42, not selected", "video cell");
eq(cellLabel({ kind: "image", taken: new Date(2024, 0, 2).getTime() }, 0, 1, now), "Photo, 2 January 2024, not selected", "another year");

eq(atLimit(9, 10), false, "under");
eq(atLimit(10, 10), true, "at");

if (failures) {
  console.error(`chips: ${failures} failure(s)`);
  process.exit(1);
}
console.log("chips: ok");
