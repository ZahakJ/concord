// Tests the page's reading of an Android "shareIn" event: what gets staged,
// what is reported as not attached, and that nothing malformed slips through
// as a file the composer would then try to fetch.
import { parseShare, fileSrc, skippedNote, heldBack, expiredNote, chipHome, endHeldShares, SHARE_MAX_BYTES, SHARE_LARGE_MAX } from "./sharein.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};
const eq = (a, b, msg) => assert(JSON.stringify(a) === JSON.stringify(b), `${msg}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`);

// --- the text-only share keeps working exactly as before ---------------------
eq(parseShare({ text: "  https://example.com  " }), { text: "https://example.com", files: [], skipped: [] }, "text share");
eq(parseShare(null), { text: "", files: [], skipped: [] }, "null event");
eq(parseShare("nope"), { text: "", files: [], skipped: [] }, "non-object event");

// --- pictures and videos are staged -------------------------------------------
{
  const s = parseShare({
    files: [
      { path: "/c/share-in/a", name: "IMG_1.jpg", type: "image/jpeg", size: 1000 },
      { path: "/c/share-in/b", name: "clip.mp4", type: "video/mp4", size: 2000 },
    ],
  });
  eq(s.files.map((f) => f.name), ["IMG_1.jpg", "clip.mp4"], "both media staged");
  eq(s.skipped, [], "nothing skipped");
}

// --- a caption shared alongside a picture still lands in the draft ------------
eq(parseShare({ text: "look", files: [{ path: "/p", name: "x.png", type: "image/png", size: 1 }] }).text, "look", "caption kept");

// --- anything the composer cannot stage is reported, never silently lost ------
{
  const s = parseShare({
    files: [
      { path: "/c/doc", name: "doc.pdf", type: "application/pdf", size: 10 },
      { path: "/c/big", name: "big.mp4", type: "video/mp4", size: SHARE_MAX_BYTES + 1 },
      { name: "nopath.png", type: "image/png", size: 1 }, // malformed: no path — dropped
      null,
    ],
    skipped: [{ name: "far.mov", reason: "size" }, { reason: "count" }, "junk"],
  });
  eq(s.files, [], "nothing stageable");
  eq(
    s.skipped.map((x) => x.reason),
    ["type", "size", "size", "count"],
    "skips carry their reasons",
  );
  // The page-side refusals carry their copy's path, so it can be released.
  eq(s.skipped.filter((x) => x.path).map((x) => x.path), ["/c/doc", "/c/big"], "refused copies are releasable");
}

// --- exactly at the limit is allowed -------------------------------------------
eq(parseShare({ files: [{ path: "/p", name: "a.png", type: "image/png", size: SHARE_MAX_BYTES }] }).files.length, 1, "25 MB exactly fits");

// --- a missing name gets one -------------------------------------------------
eq(parseShare({ files: [{ path: "/p", name: "  ", type: "image/png", size: 1 }] }).files[0].name, "shared", "blank name");

// --- the local file route ----------------------------------------------------
eq(fileSrc("/data/x", { convertFileSrc: (p) => `cap:${p}` }), "cap:/data/x", "uses Capacitor's convertFileSrc");
assert(fileSrc("/data/x", null).endsWith("/_capacitor_file_/data/x"), "falls back to the same route by hand");

// --- the one-line note -------------------------------------------------------
eq(skippedNote([]), "", "no note when nothing skipped");
eq(skippedNote([{ reason: "size" }]), "Not attached: 1 file over 8.0 GB", "one too large: the limit is the large-file one, not 25 MB");
eq(
  skippedNote([{ reason: "size" }, { reason: "size" }, { reason: "type" }, { reason: "count" }, { reason: "weird" }]),
  "Not attached: 2 files over 8.0 GB, 1 file not a picture or video, 1 more past the 10-item limit, 1 file couldn't be read",
  "mixed reasons",
);

// --- a file over the copy limit arrives staged in the core, not as a copy ------
// (ShareIntake streams it from the content URI into the large-file store; the
// owner's phone videos were refused as "over 25 MB" before this.)
{
  const s = parseShare({
    files: [{ staged: "Zb3kQ9-wX_r7mLp2", route: "clean", name: "PXL_0412.mp4", type: "video/mp4", size: 412 * 1024 * 1024 }],
  });
  eq(s.files, [{ staged: "Zb3kQ9-wX_r7mLp2", route: "clean", name: "PXL_0412.mp4", type: "video/mp4", size: 412 * 1024 * 1024 }], "a staged video is stageable");
  eq(s.skipped, [], "and nothing is skipped");
  eq(SHARE_LARGE_MAX, 8 * 1024 ** 3, "up to the large-file limit");
}
{
  const s = parseShare({
    files: [
      { staged: "../../etc/passwd", name: "x.mp4", type: "video/mp4", size: 30 << 20 }, // not an id: dropped
      { staged: "Zb3kQ9-wX_r7mLp2", name: "x.pdf", type: "application/pdf", size: 30 << 20 },
      { staged: "Ab3kQ9-wX_r7mLp2", name: "y.mp4", type: "video/mp4", size: SHARE_LARGE_MAX + 1 },
      { staged: "Cb3kQ9-wX_r7mLp2", route: "weird", name: "z.mp4", type: "video/mp4", size: 30 << 20 },
    ],
  });
  eq(s.files.map((f) => [f.name, f.route]), [["z.mp4", "held"]], "an unknown route is treated as held, never as cleaned");
  eq(s.skipped.map((x) => [x.reason, x.staged]), [["type", "Zb3kQ9-wX_r7mLp2"], ["size", "Ab3kQ9-wX_r7mLp2"]], "refused staged files carry their id, to be dropped");
}
eq(skippedNote([{ reason: "room" }]), "Not attached: 1 file too big for the space left on this phone", "no room said as such");

// --- a share over what may be sealed with no tap waits for one --------------
{
  const GB = 1024 ** 3;
  const r = parseShare({ files: [{ deferred: "Df8_q2-LmZ01", name: "trip.mp4", type: "video/mp4", size: 3.2 * GB }] });
  eq(r.files, [{ deferred: "Df8_q2-LmZ01", name: "trip.mp4", type: "video/mp4", size: 3.2 * GB }], "a deferred share is held for a tap");
  const unsized = parseShare({ files: [{ deferred: "Df8_q2-LmZ02", name: "clip.mp4", type: "video/mp4", size: -1 }] });
  eq(unsized.files[0]?.size, 0, "a share of unknown size says so as 0");
  const bad = parseShare({ files: [{ deferred: "../x", name: "a.mp4", type: "video/mp4", size: 30 * 1024 * 1024 }] });
  eq(bad.files, [], "a malformed token is dropped");
  const pdf = parseShare({ files: [{ deferred: "Df8_q2-LmZ03", name: "a.pdf", type: "application/pdf", size: GB }] });
  eq([pdf.files.length, pdf.skipped[0]?.reason], [0, "type"], "not media: refused");
}

// --- a share held for a tap, after the app restarted ---
{
  const GB = 1024 ** 3;
  const r = heldBack({
    files: [
      { deferred: "Df8_q2-LmZ01", name: "trip.mp4", type: "video/mp4", size: 3.2 * GB },
      { deferred: "Df8_q2-LmZ02", name: "dup.mp4", type: "video/mp4", size: 2 * GB },
      { deferred: "../evil", name: "x.mp4", type: "video/mp4", size: GB },
      { path: "/data/x.jpg", name: "x.jpg", type: "image/jpeg", size: 10 },
    ],
    expired: [{ name: "clip.mp4" }, { name: 7 }, null],
  }, new Set(["Df8_q2-LmZ02"]));
  eq(r.files, [{ deferred: "Df8_q2-LmZ01", name: "trip.mp4", type: "video/mp4", size: 3.2 * GB }], "still readable comes back as its chip, once, and nothing else does");
  eq(r.expired, ["clip.mp4", ""], "expired names, an unnamed one kept as unnamed");
  eq(heldBack(null), { files: [], expired: [] }, "an old native side answers nothing");
  eq(expiredNote([]), "", "nothing expired: nothing said");
  eq(expiredNote(["clip.mp4"]), "clip.mp4 was not attached before Concord closed, and can no longer be read. Share it again to attach it.", "one named");
  eq(expiredNote(["clip.mp4", ""]), "2 shared files were not attached before Concord closed, and can no longer be read. Share again to attach.", "several");
  eq(expiredNote([""]), "A shared file was not attached before Concord closed, and can no longer be read. Share again to attach.", "one unnamed");
}

// --- a held share comes back to the conversation it was attached in ----------
// Its chip was in one conversation's tray when the app went; the native side
// kept which one. A restart that opened another conversation put the chip
// there instead, where a tap would have sent the file to the wrong people.
{
  const GB = 1024 ** 3;
  const r = heldBack({
    files: [
      { deferred: "Df8_q2-LmZ01", name: "trip.mp4", type: "video/mp4", size: 3 * GB, channel: "c-family" },
      { deferred: "Df8_q2-LmZ02", name: "new.mp4", type: "video/mp4", size: 2 * GB },
      { deferred: "Df8_q2-LmZ03", name: "odd.mp4", type: "video/mp4", size: GB, channel: "../x y" },
    ],
  });
  eq(r.files.map((f) => f.channel), ["c-family", undefined, undefined], "the conversation a chip was in comes back with it; a malformed one does not");
  const guilds = [
    { id: "g1", name: "Tavern", kind: "", channels: [{ id: "c-general", name: "general" }, { id: "c-dice", name: "dice" }] },
    { id: "g2", name: "Family", kind: "dm", channels: [{ id: "c-family", name: "dm" }] },
  ];
  eq(chipHome(r.files[0], "c-general", guilds), { channel: "c-family", away: true, where: "Family" }, "its own conversation, not the open one");
  eq(chipHome(r.files[0], "c-family", guilds), { channel: "c-family", away: false, where: "Family" }, "already open: nothing to say");
  eq(chipHome(r.files[1], "c-dice", guilds), { channel: "c-dice", away: false, where: "Tavern › #dice" }, "never placed: the open conversation, as a fresh share");
  eq(chipHome({ ...r.files[0], channel: "c-gone" }, "c-dice", guilds), { channel: "c-dice", away: false, where: "Tavern › #dice" }, "a conversation no longer here: the open one");
}

// --- an unlinked or erased device forgets what it held ------------------------
// The held-share file names files and points at them. A device unlinked from
// elsewhere (its node erases itself) reloaded onto the lock screen with that
// file intact, and the next account on the phone was offered the last one's
// shares.
{
  const ended = async (reason) => {
    let cleared = 0;
    await endHeldShares(reason, { clearHeldShares: async () => { cleared++; } });
    return cleared;
  };
  for (const reason of ["unlinked", "unlinked-not-erased", "unlinked-replaced", "wiped", "signed-out", "1"]) {
    eq(await ended(reason), 1, `session ended (${reason}): held shares cleared`);
  }
  for (const reason of ["restarted", "updated:123", "", undefined]) {
    eq(await ended(reason), 0, `session ended (${reason}): held shares kept`);
  }
  // No native side (desktop, browser), or one that fails: never throws.
  await endHeldShares("unlinked", undefined);
  await endHeldShares("unlinked", { clearHeldShares: async () => { throw new Error("gone"); } });
}

if (failures) {
  console.error(`${failures} sharein test(s) failed`);
  process.exit(1);
}
console.log("sharein: ok");
