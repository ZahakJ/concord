// The phone composer's chips (lib/chips.js).
import { chipKind, fileExt, fmtDuration, chipLabel, removeLabel, countLabel, atLimit, deferredLine, deferredSize, nameParts } from "./chips.js";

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
eq(chipLabel({ isImage: true, loading: true }, 0, 5), "Photo 1 of 5, being read.", "a photo still being read");
eq(
  chipLabel({ isImage: true, loading: true, loadErr: "gone" }, 2, 5),
  "Photo 3 of 5, couldn't be read. Double-tap to try again.",
  "one that could not be read says what a tap does",
);
eq(
  chipLabel({ isVideo: true, name: "trip.mp4", bytes: 3.2 * 1024 ** 3, ls: { deferred: "tok12345" } }, 0, 1),
  "trip.mp4, 3.2 GB: tap to attach",
  "a share waiting for a tap says so",
);
eq(deferredLine({ name: "clip.mp4", bytes: 0 }), "clip.mp4: tap to attach", "size unknown");
// What the chip shows, not only what it reads out: the size on its own line,
// and a name cut in the middle that keeps its extension.
eq(deferredSize({ bytes: 3.2 * 1024 ** 3 }), "3.2 GB", "size in GB");
eq(deferredSize({ bytes: 740 * 1024 ** 2 }), "740 MB", "size in MB");
eq(deferredSize({ bytes: -1 }), "", "unsized");
eq(JSON.stringify(nameParts("trip.mp4")), JSON.stringify({ head: "trip.mp4", tail: "" }), "a short name is whole");
eq(JSON.stringify(nameParts("PXL_20261219_183102344.TS.mp4")), JSON.stringify({ head: "PXL_20261219_18310234", tail: "4.TS.mp4" }), "the extension and four before it stay");
eq(JSON.stringify(nameParts("a-very-long-name-without-ext")), JSON.stringify({ head: "a-very-long-name-without", tail: "-ext" }), "no extension: the last four stay");
{
  const p = nameParts("família-viagem-2026-final.mov");
  eq(p.head + p.tail, "família-viagem-2026-final.mov", "the parts are the whole name");
  eq(p.tail, "inal.mov", "tail keeps .mov");
}
eq(removeLabel({ isImage: true }, 1), "Remove photo 2", "remove");
eq(removeLabel({ isVideo: true }, 0), "Remove video 1", "remove video");

eq(countLabel(1, 10), "", "no count for one");
eq(countLabel(3, 10), "3 / 10", "count");

eq(atLimit(9, 10), false, "under");
eq(atLimit(10, 10), true, "at");

if (failures) {
  console.error(`chips: ${failures} failure(s)`);
  process.exit(1);
}
console.log("chips: ok");
