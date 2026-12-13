// Tests the one rule that keeps new image posts readable on older peers: an
// image the user has not touched must send options that produce a v1 attachment
// token, because a client predating v2 renders a v2 token as ~190 characters of
// raw text instead of the picture.
//
// This is a regression test with a real history: seeding the staged record's
// `name` from the OS file name looked harmless and silently opted EVERY
// picked/dropped/pasted image into v2.
import { stagedImage, emitsLegacyToken, sentAsIs, fileHead, FILE_HEAD_CHARS, AS_IS_NOTE, AS_IS_WAIT_MS, sentSize, canSendOriginal, sendsOriginal } from "./attachopts.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};

// --- the contract ------------------------------------------------------------

const plain = stagedImage({ id: "a", dataUrl: "data:image/png;base64,AA", w: 4, h: 4 });
assert(emitsLegacyToken(plain), "an image staged with no file name must emit v1");

// The regression itself: a file name is always present in practice (the file
// picker, drag-and-drop and Chromium's clipboard all supply one), so this is the
// ordinary case, not an edge case.
const fromDisk = stagedImage({
  id: "b",
  dataUrl: "data:image/png;base64,AA",
  w: 4,
  h: 4,
  fileName: "Screenshot 2026-07-30.png",
});
assert(
  emitsLegacyToken(fromDisk),
  "an unedited image picked from disk must still emit v1 — a prefilled name forces v2",
);
assert(fromDisk.name === "", "the OS file name must not land in `name`");
assert(
  fromDisk.origName === "Screenshot 2026-07-30.png",
  "the OS file name must be kept as `origName` for the rename placeholder",
);
assert(fromDisk.spoiler === false && fromDisk.desc === "", "no option may default to set");
assert(fromDisk.isImage === true, "staged images must be marked as images");

// --- and the other direction: opting in must still reach v2 ------------------

for (const [label, patch] of [
  ["spoiler", { spoiler: true }],
  ["a user-typed name", { name: "cat.png" }],
  ["a description", { desc: "my cat" }],
]) {
  assert(
    !emitsLegacyToken({ ...plain, ...patch }),
    `${label} must opt into v2 — otherwise the option is silently dropped`,
  );
}

// Mirrors internal/app/attach.go: all three together is still just v2.
assert(
  !emitsLegacyToken({ ...plain, spoiler: true, name: "x", desc: "y" }),
  "every option set at once must still be v2",
);

// --- sent as they are: the line shown before the send -----------------------

// The core decides from the bytes (app.FileGoesAsIs); the page sends it the
// start of the file and shows the line only when the answer is yes.
{
  const big = "data:video/mp4;base64," + "A".repeat(FILE_HEAD_CHARS + 400);
  assert(FILE_HEAD_CHARS % 4 === 0, "the head is whole base64 groups");
  assert(fileHead(big).length === FILE_HEAD_CHARS, "only the start of a big file is asked about");
  assert(fileHead("data:application/pdf;base64,JVBERi0=") === "JVBERi0=", "a small file is asked about whole");
  assert(fileHead("data:text/plain,hello") === null, "a data URL that is not base64 has no head");

  const asked = [];
  const core = (answer) => async (head) => {
    asked.push(head);
    return answer;
  };
  assert((await sentAsIs("data:application/pdf;base64,JVBERi0=", core(true))) === true, "the core says a document goes as it is");
  assert(asked.at(-1) === "JVBERi0=", "the core is asked with the file's head");
  assert((await sentAsIs("data:video/mp4;base64,AAAAGGZ0eXA=", core(false))) === false, "a video the core cleans gets no line");
  assert((await sentAsIs("data:image/heic;base64,AAAAGGZ0eXA=", core(false))) === false, "nor a HEIC photo");
  const failing = async () => {
    throw new Error("no core");
  };
  assert((await sentAsIs("data:application/pdf;base64,JVBERi0=", failing)) === true, "when the core cannot answer, the line shows");
  assert((await sentAsIs("data:text/plain,hello", core(false))) === true, "and when there is nothing to ask with");

  // A core that never answers must not hold the staging: past the wait, the
  // line shows.
  assert(AS_IS_WAIT_MS > 0 && AS_IS_WAIT_MS <= 3000, "the wait is a few seconds at most");
  const hung = () => new Promise(() => {});
  const started = Date.now();
  const late = await Promise.race([
    sentAsIs("data:application/pdf;base64,JVBERi0=", hung, { waitMs: 50 }),
    new Promise((r) => setTimeout(() => r("still waiting"), 1000)),
  ]);
  assert(late === true, `a core that does not answer shows the line (got ${late})`);
  assert(Date.now() - started < 900, "and it does so once the wait is over");
  const slowNo = (ms) => () => new Promise((r) => setTimeout(() => r(false), ms));
  assert((await sentAsIs("data:video/mp4;base64,AAAAGGZ0eXA=", slowNo(10), { waitMs: 500 })) === false, "an answer inside the wait counts");
}
assert(
  AS_IS_NOTE ===
    "Files other than pictures, videos and M4A audio are sent as they are, including any details stored in them, such as a location or an author's name.",
  "the wording",
);

// --- scaling and "Send original" -------------------------------------------------

{
  const big = stagedImage({ id: "s", dataUrl: "data:image/jpeg;base64,AA", w: 4000, h: 3000 });
  const s1 = sentSize(big);
  assert(s1.scaled && s1.w === 2048 && s1.h === 1536, `a 4000x3000 photo is sent at 2048x1536, got ${JSON.stringify(s1)}`);
  assert(!big.original, "a staged picture is scaled unless asked");
  assert(canSendOriginal(big), "a scalable picture under 5 MB can go as an original");
  const orig = { ...big, original: true };
  const s2 = sentSize(orig);
  assert(!s2.scaled && s2.w === 4000 && s2.h === 3000, "an original keeps its size");
  assert(sendsOriginal(orig), "the toggle is honoured");
  const heavy = { ...orig, bytes: 6 * 1024 * 1024 };
  assert(!canSendOriginal(heavy) && !sendsOriginal(heavy), "an original over 5 MB is not offered or honoured");
  const portrait = sentSize(stagedImage({ id: "p", dataUrl: "data:image/png;base64,AA", w: 3000, h: 4500 }));
  assert(portrait.scaled && portrait.h === 2048 && portrait.w === 1365, `portrait ${JSON.stringify(portrait)}`);
  const gif = stagedImage({ id: "g", dataUrl: "data:image/gif;base64,AA", w: 4000, h: 3000 });
  assert(!sentSize(gif).scaled && !canSendOriginal(gif), "a GIF goes as it is, so there is no original to choose");
  const small = stagedImage({ id: "m", dataUrl: "data:image/jpeg;base64,AA", w: 1200, h: 800 });
  assert(!sentSize(small).scaled && !canSendOriginal(small), "a picture within the limit has nothing to choose");
}

if (failures) {
  console.error(`attachopts.test.mjs: ${failures} failure(s)`);
  process.exit(1);
}
console.log("attachopts.test.mjs: ok");
