// The band detector catches a band, and nothing else.
//
//   node scripts/e2e/frames.test.mjs
//
// Builds frames with magick (a gradient "window", the same window with a
// brightened full-width strip where the 2026-12-26 fault was, the window
// dithered by a level or two, the window shifted by a row) and checks that
// only the strip is reported, at the right rows. The live check
// (specs/gpu-frames.spec.mjs) also plants a real band in the real app and
// requires the same detector to find it.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { areaDiff, decodePNG, findBands, rowDiff } from "./frames.mjs";

const dir = fs.mkdtempSync(path.join(os.tmpdir(), "frames-test-"));
const W = 640;
const H = 428; // half the owner's window: the band at 235..465 of 855 lands at 117..232
const make = (name, ...ops) => {
  const f = path.join(dir, `${name}.png`);
  execFileSync("magick", ["-size", `${W}x${H}`, "gradient:#1a3a44-#04161d", "-fill", "#7af6d6", "-draw", "rectangle 40,40 300,60", "-draw", "rectangle 40,300 500,320", "-draw", "rectangle 0,170 639,176", ...ops, `PNG24:${f}`]);
  return decodePNG(fs.readFileSync(f));
};

try {
  const ref = make("ref");
  const all = { x: 0, y: 0, w: W, h: H };

  // The same frame: no band, no flicker.
  assert.deepEqual(findBands(rowDiff(make("same"), ref, all)), []);
  assert.equal(areaDiff(make("same2"), ref, all), 0);

  // A brightened full-width strip: one band, at its rows.
  const band = make("band", "-region", `${W}x116+0+117`, "-evaluate", "add", "18%", "+region");
  const bands = findBands(rowDiff(band, ref, all));
  assert.equal(bands.length, 1, `bands: ${JSON.stringify(bands)}`);
  assert.ok(Math.abs(bands[0].y0 - 117) <= 1 && Math.abs(bands[0].y1 - 233) <= 1, `band at ${bands[0].y0}..${bands[0].y1}`);
  assert.ok(areaDiff(band, ref, all) > 0.2);

  // A faint band (a third brighter on a dark ground, about ten levels), at
  // the tolerance the live check uses.
  const faint = make("faint", "-region", `${W}x116+0+117`, "-evaluate", "add", "4%", "+region");
  assert.equal(findBands(rowDiff(faint, ref, all, 4)).length, 1);
  assert.deepEqual(findBands(rowDiff(make("same3"), ref, all, 4)), []);

  // A misregistered strip (the right picture drawn 9px out of place).
  const shifted = make("shift", "(", "+clone", "-crop", `${W}x60+0+150`, "+repage", ")", "-geometry", "+0+159", "-composite");
  assert.equal(findBands(rowDiff(shifted, ref, all)).length, 1);

  // Dithering noise of a level or two everywhere is not a band.
  const noisy = make("noise", "-attenuate", "0.02", "+noise", "Uniform");
  assert.deepEqual(findBands(rowDiff(noisy, ref, all)), []);

  // A narrow change (a cursor blinking, a typing dot) is not a band either.
  const blink = make("blink", "-fill", "white", "-draw", "rectangle 300,200 302,216");
  assert.deepEqual(findBands(rowDiff(blink, ref, all)), []);

  console.log("frames: ok");
} finally {
  fs.rmSync(dir, { recursive: true, force: true });
}
