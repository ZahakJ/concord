// Frames: decode a browser screenshot and find what a broken compositor draws.
//
// Used by the GPU release check (specs/gpu-frames.spec.mjs, run through
// scripts/gpu-check.mjs). Plain Node, no dependencies: Chromium's screenshots
// are 8-bit, non-interlaced RGB or RGBA PNGs, which is all decodePNG reads.
//
// What it looks for, in a frame compared with a reference of the same scene:
//
//   band     a run of whole rows, at least minRows tall, in which most pixels
//            differ from the reference while the rows just above and below
//            it match. That is a compositor tile drawn stale, misplaced or
//            from the wrong layer: the fault the owner saw on 2026-12-26, a
//            full-width strip of the window brighter and misregistered while
//            the rest of it was right.
//   flicker  any difference at all in a region that does not move (the
//            guild rail, the channel list, the header, the composer).
//
// Differences are counted per pixel against a threshold on the largest of
// the three channel deltas, so a gradient's dithering (one or two levels)
// is not a difference and a misdrawn tile (tens of levels) is.
import zlib from "node:zlib";

export function decodePNG(buf) {
  if (buf.readUInt32BE(0) !== 0x89504e47) throw new Error("not a PNG");
  let p = 8;
  let w = 0;
  let h = 0;
  let ch = 0;
  const idat = [];
  while (p < buf.length) {
    const len = buf.readUInt32BE(p);
    const type = buf.toString("latin1", p + 4, p + 8);
    const data = buf.subarray(p + 8, p + 8 + len);
    if (type === "IHDR") {
      w = data.readUInt32BE(0);
      h = data.readUInt32BE(4);
      const depth = data[8];
      const color = data[9];
      if (depth !== 8 || data[12] !== 0) throw new Error(`PNG depth ${depth} interlace ${data[12]}: unsupported`);
      ch = color === 6 ? 4 : color === 2 ? 3 : 0;
      if (!ch) throw new Error(`PNG colour type ${color}: unsupported`);
    } else if (type === "IDAT") idat.push(data);
    else if (type === "IEND") break;
    p += 12 + len;
  }
  const raw = zlib.inflateSync(Buffer.concat(idat));
  const stride = w * ch;
  const out = new Uint8Array(w * h * 4);
  let prev = new Uint8Array(stride);
  let cur = new Uint8Array(stride);
  for (let y = 0; y < h; y++) {
    const f = raw[y * (stride + 1)];
    const line = raw.subarray(y * (stride + 1) + 1, (y + 1) * (stride + 1));
    for (let i = 0; i < stride; i++) {
      const a = i >= ch ? cur[i - ch] : 0;
      const b = prev[i];
      const c = i >= ch ? prev[i - ch] : 0;
      let v = line[i];
      if (f === 1) v += a;
      else if (f === 2) v += b;
      else if (f === 3) v += (a + b) >> 1;
      else if (f === 4) {
        const pp = a + b - c;
        const pa = Math.abs(pp - a);
        const pb = Math.abs(pp - b);
        const pc = Math.abs(pp - c);
        v += pa <= pb && pa <= pc ? a : pb <= pc ? b : c;
      }
      cur[i] = v & 255;
    }
    for (let x = 0; x < w; x++) {
      const o = (y * w + x) * 4;
      out[o] = cur[x * ch];
      out[o + 1] = cur[x * ch + 1];
      out[o + 2] = cur[x * ch + 2];
      out[o + 3] = ch === 4 ? cur[x * ch + 3] : 255;
    }
    [prev, cur] = [cur, prev];
  }
  return { w, h, data: out };
}

// For each row of `rect` ({x, y, w, h}), the fraction of its pixels that
// differ from the reference by more than `tol` levels in some channel.
export function rowDiff(img, ref, rect, tol = 24) {
  if (img.w !== ref.w || img.h !== ref.h) throw new Error(`frame ${img.w}x${img.h} against reference ${ref.w}x${ref.h}`);
  const rows = new Float64Array(rect.h);
  for (let y = 0; y < rect.h; y++) {
    let n = 0;
    const base = ((rect.y + y) * img.w + rect.x) * 4;
    for (let x = 0; x < rect.w; x++) {
      const o = base + x * 4;
      const d = Math.max(Math.abs(img.data[o] - ref.data[o]), Math.abs(img.data[o + 1] - ref.data[o + 1]), Math.abs(img.data[o + 2] - ref.data[o + 2]));
      if (d > tol) n++;
    }
    rows[y] = n / rect.w;
  }
  return rows;
}

// Bands in a row-difference profile: runs of rows where more than `hot` of
// the row differs (runs closer than `margin` rows merge into one: a strip
// drawn a few rows out of place differs at both of its edges), at least
// `minRows` tall, bounded above and below (where there is an above and
// below) by `margin` rows of which none differs by more than `cold`.
// Returns [{y0, y1, mean}] in the rect's own coordinates.
export function findBands(rows, { minRows = 6, hot = 0.5, cold = 0.02, margin = 4 } = {}) {
  const runs = [];
  for (let y = 0; y < rows.length; ) {
    if (rows[y] <= hot) {
      y++;
      continue;
    }
    let e = y;
    while (e < rows.length && rows[e] > hot) e++;
    const last = runs[runs.length - 1];
    if (last && y - last[1] < margin) last[1] = e;
    else runs.push([y, e]);
    y = e;
  }
  const quiet = (a, b) => {
    for (let k = Math.max(0, a); k < Math.min(rows.length, b); k++) if (rows[k] > cold) return false;
    return true;
  };
  const bands = [];
  for (const [y0, y1] of runs) {
    if (y1 - y0 < minRows || !quiet(y0 - margin, y0) || !quiet(y1, y1 + margin)) continue;
    let sum = 0;
    for (let k = y0; k < y1; k++) sum += rows[k];
    bands.push({ y0, y1, mean: sum / (y1 - y0) });
  }
  return bands;
}

// The share of a rect's pixels that differ: flicker in a still region.
export function areaDiff(img, ref, rect, tol = 24) {
  const rows = rowDiff(img, ref, rect, tol);
  let s = 0;
  for (const r of rows) s += r;
  return s / rows.length;
}
