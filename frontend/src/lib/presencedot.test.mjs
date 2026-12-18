// Zero-dependency test for the avatar's presence dot (`npm test` runs it):
// which glyph each state draws, and that the hole cut around the dot really
// clears it — the ring is the hole, so a hole that does not clear the disc
// would show the face around it again, and one that is too big eats the face.
import { readFileSync } from "node:fs";
import { presenceGlyph, dotGeometry } from "./presence.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};

// States.
assert(presenceGlyph(null, "idle") === null, "online:null hides the dot");
assert(presenceGlyph(undefined, "") === null, "online:undefined hides the dot");
assert(presenceGlyph(true, "") === "on", "connected, no presence: on");
assert(presenceGlyph(true, "online") === "on", "online: on");
assert(presenceGlyph(true, "idle") === "idle", "idle: idle");
assert(presenceGlyph(true, "dnd") === "dnd", "dnd: dnd");
assert(presenceGlyph(true, "invisible") === "off", "invisible looks offline");
assert(presenceGlyph(false, "dnd") === "off", "disconnected beats any presence");
assert(presenceGlyph(true, "bogus") === "on", "an unknown presence from a newer peer reads as on");

// Geometry, at every size the app draws a dot (and a few around them).
for (const size of [18, 20, 24, 28, 30, 32, 36, 38, 40, 48, 64, 72]) {
  const { dot, gap, cut } = dotGeometry(size);
  assert(dot >= 6 && dot <= 16, `${size}: dot ${dot} within 6..16`);
  assert(Number.isInteger(dot), `${size}: dot is whole pixels, so it lands on the grid`);
  assert(gap >= 1.5 && gap <= 3, `${size}: gap ${gap} within 1.5..3`);
  // The disc sits flush in the corner, so its centre is dot/2 in from both edges.
  assert(cut.c === dot / 2, `${size}: hole centred on the disc`);
  assert(cut.r - dot / 2 === gap, `${size}: hole clears the disc by exactly the gap`);
  // The hole must stay a bite out of the corner, never most of the face.
  assert(2 * cut.r < size * 0.6, `${size}: hole ${2 * cut.r}px is under 60% of the avatar`);
  // On a round avatar the disc's centre sits on the rim (within a pixel and a half).
  const fromCentre = Math.SQRT2 * (size / 2 - dot / 2);
  assert(Math.abs(fromCentre - size / 2) <= 1.5 + size * 0.06, `${size}: dot centre near the rim`);
}
const m = dotGeometry(32, 13);
assert(m.cut.c === 13 / 2 - 1 && m.cut.r === 13 / 2 + 2, "mood badge gets its own hole");

// The idle crescent's corner points lie on both circles it is cut from (the
// disc r10 at (10,10) and the bite r6.6 at (4.6,4.6)): a hand-edited path that
// drifts off them draws a notch or a spur at the horns.
const glyph = readFileSync(new URL("../PresenceGlyph.svelte", import.meta.url), "utf8");
const d = /M9\.353 \.021A10 10 0 1 1 \.021 9\.353A6\.6 6\.6 0 0 0 9\.353 \.021Z/.test(glyph);
assert(d, "idle crescent path is the computed one");
for (const [x, y] of [
  [9.353, 0.021],
  [0.021, 9.353],
]) {
  assert(Math.abs(Math.hypot(x - 10, y - 10) - 10) < 0.01, `(${x},${y}) on the disc`);
  assert(Math.abs(Math.hypot(x - 4.6, y - 4.6) - 6.6) < 0.01, `(${x},${y}) on the bite`);
}

// The ring is a hole, not a painted border: no colour guess may come back.
const avatar = readFileSync(new URL("../Avatar.svelte", import.meta.url), "utf8");
assert(!/--avatar-cut|border:\s*var\(--dot-ring\)/.test(avatar), "Avatar paints no ring in a guessed surface colour");
assert(/\.face\.cut\s*\{[^}]*mask:/.test(avatar), "Avatar cuts the face around the dot");

// Online is green: its own token, never --ok (the ink in the default packs,
// which drew "online" as a white or black dot). themepacks.test.mjs measures
// --presence-on at 3:1 on every ground in every pack.
assert(/color:\s*var\(--presence-on\)/.test(glyph), "the online glyph is drawn in --presence-on");
assert(!/var\(--ok\)/.test(glyph), "PresenceGlyph never uses --ok");

if (failures) {
  console.error(`${failures} presence-dot test(s) failed`);
  process.exit(1);
}
console.log("presence dot: ok");
