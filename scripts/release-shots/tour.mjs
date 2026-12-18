#!/usr/bin/env node
// Cuts the README's tour (the readme.spec.mjs "tour" scene) into an animated
// WebP: the take's frames, resampled to a steady rate at full speed, with
// the spans the scene marked as waits left out. The loop dips through the
// app's background colour (a quarter second out, a quarter second in) rather
// than laying one screen of text over another.
//
//   node scripts/release-shots/tour.mjs <take dir> <out.webp> [--width 1600] [--fps 25] [--quality 80]
//
// The encoder is libwebp's, through Pillow (run with uv, so nothing is
// installed), lossy but free to store a frame lossless where that is
// smaller. A lossy animation counts a pixel that moved by a few levels as
// unchanged, so the last steps of a fade can stay behind as a faint outline
// on a dark UI; a key frame every 12 frames (half a second) wipes them.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const [dir, out, ...rest] = process.argv.slice(2);
if (!dir || !out) {
  console.error("usage: tour.mjs <take dir> <out.webp> [--width n] [--fps n] [--quality n]");
  process.exit(2);
}
const opt = { width: 1600, fps: 25, dip: 0.25, quality: 80 };
for (let i = 0; i < rest.length; i += 2) opt[rest[i].replace(/^--/, "")] = Number(rest[i + 1]);

const { slow, frames, marks } = JSON.parse(fs.readFileSync(path.join(dir, "timeline.json"), "utf8"));
const t0 = marks.find((m) => m.name === "start").t;
const t1 = marks.find((m) => m.name === "end").t;
// Spans between "cut" and "uncut" marks are waits on the network, left out.
const cuts = [];
for (const m of marks) {
  if (m.name === "cut") cuts.push([m.t, Infinity]);
  if (m.name === "uncut") cuts.at(-1)[1] = m.t;
}
const cutLen = cuts.reduce((a, [x, y]) => a + (y - x), 0);
// Take time for a moment of the picture, stepping over the cuts.
const takeAt = (sec) => {
  let at = t0 + sec * slow;
  for (const [x, y] of cuts) if (at >= x) at += y - x;
  return at;
};
const length = (t1 - t0 - cutLen) / slow;
const n = Math.round(length * opt.fps);

// The frame nearest each tick of the picture's clock.
const pick = [];
let j = 0;
for (let i = 0; i < n; i++) {
  const at = takeAt(i / opt.fps);
  while (j + 1 < frames.length && Math.abs(frames[j + 1].t - at) <= Math.abs(frames[j].t - at)) j++;
  pick.push(path.join(dir, frames[j].file));
}

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "concord-tour-"));
try {
  const dip = Math.round(opt.dip * opt.fps);
  // The background: the colour most of the first frame is.
  const bg = execFileSync("magick", [pick[0], "-scale", "64x40!", "-format", "%[pixel:p{40,30}]", "info:"]).toString().trim();
  pick.forEach((src, i) => {
    const dst = path.join(tmp, `${String(i).padStart(5, "0")}.png`);
    // How far into the background this frame is: 0 for most, up to 100 at
    // the seam.
    const k = Math.max(dip - i, i - (n - 1 - dip), 0);
    const args = [src, "-filter", "Lanczos", "-resize", `${opt.width}x`];
    if (k > 0) args.push("-fill", bg, "-colorize", String(Math.round((k / dip) * 100)));
    execFileSync("magick", [...args, dst]);
  });
  const py = `
import sys, glob
from PIL import Image
src, out, ms, q = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
ims = [Image.open(f).convert("RGB") for f in sorted(glob.glob(src + "/*.png"))]
ims[0].save(out, save_all=True, append_images=ims[1:], duration=ms, loop=0, lossless=False,
            quality=q, method=6, allow_mixed=True, kmin=11, kmax=12)
`;
  execFileSync("uv", ["run", "-q", "--with", "pillow", "python", "-I", "-c", py, tmp, path.resolve(out), String(Math.round(1000 / opt.fps)), String(opt.quality)], { stdio: "inherit" });
} finally {
  fs.rmSync(tmp, { recursive: true, force: true });
}
const kb = Math.round(fs.statSync(out).size / 1024);
console.log(`${out}: ${n} frames, ${length.toFixed(1)} s at ${opt.fps} fps, ${opt.width} px wide, ${kb} KB`);
