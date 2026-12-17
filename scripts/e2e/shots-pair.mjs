// Before/after pairs a person can read at a glance.
//
// A full-window shot of a small change is two near-identical pictures. The
// rule for every shot spec: crop each side to the changed region (and take the
// page at 2x, so it reads at that size), outline the change with a 2 px accent
// rectangle drawn on the image, not in the app, and stitch the two sides into
// one image labelled "Before | After". A full-window shot is for a change of
// layout only.
//
// A spec runs once per build (SHOTS_TAG=before, then after). Each run calls
// pairClip for every surface, which writes the cropped side and where its
// change is under <dir>/raw/. The last run calls stitchPairs, which joins
// every name both runs wrote and appends one plain line per image to
// <dir>/captions.txt.
//
//   import { pairClip, stitchPairs } from "../shots-pair.mjs";
//   const a = await peer.open({ viewport: "desktop", scale: 2 });
//   await pairClip(a.page, { dir, name: "header-paused-desktop-light", tag, caption: "...",
//     region: a.page.locator(".chat-head"), mark: a.page.getByTestId("bridge-line") });
//   ...
//   if (tag === "after") await stitchPairs(dir);
//
// ImageMagick (magick) does the drawing when it is installed; otherwise a
// page draws it on a canvas (pass page to stitchPairs). Nothing is downloaded.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";

export const ACCENT = "#ff2e88";

async function boxOf(target) {
  const list = (Array.isArray(target) ? target : [target]).filter(Boolean);
  const boxes = [];
  for (const l of list) {
    const n = await l.count().catch(() => 0);
    for (let i = 0; i < n; i++) {
      const b = await l.nth(i).boundingBox().catch(() => null);
      if (b && b.width > 0 && b.height > 0) boxes.push(b);
    }
  }
  if (!boxes.length) return null;
  const x = Math.min(...boxes.map((b) => b.x));
  const y = Math.min(...boxes.map((b) => b.y));
  const r = Math.max(...boxes.map((b) => b.x + b.width));
  const bt = Math.max(...boxes.map((b) => b.y + b.height));
  return { x, y, width: r - x, height: bt - y };
}

// pairClip takes one side of a pair: the union of the region locators,
// padded and kept inside the window, and, within it, the union of the mark
// locators (the change), recorded for stitchPairs to outline. A mark that is
// not on screen (the side where the thing does not exist) outlines nothing.
//
// stitchPairs gives both sides one size, the larger of the two: each side
// keeps its own crop at the top left and is filled out with its own bottom
// colour, so both halves are cut alike and nothing from outside the region
// (the feed under a dialog, say) leaks into the smaller one.
export async function pairClip(page, { dir, name, tag, region, mark = null, pad = 12, caption = "" }) {
  const raw = path.join(dir, "raw");
  fs.mkdirSync(raw, { recursive: true });
  const vp = page.viewportSize();
  let box = await boxOf(region);
  if (!box) box = { x: 0, y: 0, width: vp.width, height: vp.height };
  const clip = {
    x: Math.max(0, Math.floor(box.x - pad)),
    y: Math.max(0, Math.floor(box.y - pad)),
  };
  clip.width = Math.min(vp.width, Math.ceil(box.x + box.width + pad)) - clip.x;
  clip.height = Math.min(vp.height, Math.ceil(box.y + box.height + pad)) - clip.y;
  const file = path.join(raw, `${name}-${tag}.png`);
  await page.screenshot({ path: file, clip });
  const m = mark ? await boxOf(mark) : null;
  const scale = await page.evaluate(() => window.devicePixelRatio || 1);
  const rect = m
    ? {
        x: Math.max(0, m.x - clip.x - 3),
        y: Math.max(0, m.y - clip.y - 3),
        w: Math.min(clip.width, m.width + 6),
        h: Math.min(clip.height, m.height + 6),
      }
    : null;
  fs.writeFileSync(path.join(raw, `${name}-${tag}.json`), JSON.stringify({ rect, scale, caption }));
  return file;
}

function hasMagick() {
  try {
    execFileSync("magick", ["-version"], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

function sideWithMagick(src, meta, label, out, size = null) {
  const s = meta.scale || 1;
  const args = [src];
  // The side's own size: an outline is kept inside it, so all four edges show.
  const [ow, oh] = execFileSync("magick", ["identify", "-format", "%w %h", src]).toString().trim().split(" ").map(Number);
  if (size) {
    const bg = execFileSync("magick", [src, "-format", "%[pixel:p{w/10,h-3}]", "info:"]).toString().trim();
    args.push("-background", bg, "-gravity", "northwest", "-extent", `${size.w}x${size.h}`);
  }
  if (meta.rect) {
    const r = meta.rect;
    const x1 = Math.round(r.x * s);
    const y1 = Math.round(r.y * s);
    args.push("-fill", "none", "-stroke", ACCENT, "-strokewidth", String(2 * s),
      "-draw", `rectangle ${x1},${y1} ${Math.min(Math.round((r.x + r.w) * s), ow - s)},${Math.min(Math.round((r.y + r.h) * s), oh - s)}`);
  }
  args.push("-background", "#2b2f36", "-gravity", "north", "-splice", `0x${Math.round(30 * s)}`,
    "-stroke", "none", "-fill", "#f2f2f2", "-font", "DejaVu-Sans-Bold", "-pointsize", String(Math.round(15 * s)),
    "-annotate", `+0+${Math.round(7 * s)}`, label, out);
  execFileSync("magick", args);
}

async function stitchWithCanvas(page, sides, out) {
  const data = sides.map((x) => ({ src: "data:image/png;base64," + fs.readFileSync(x.file).toString("base64"), meta: x.meta, label: x.label }));
  const b64 = await page.evaluate(async ({ data, accent }) => {
    const imgs = await Promise.all(
      data.map((d) => new Promise((ok, no) => {
        const i = new Image();
        i.onload = () => ok(i);
        i.onerror = no;
        i.src = d.src;
      })),
    );
    const s = data[0].meta.scale || 1;
    const head = 30 * s;
    const gap = 24 * s;
    const c = document.createElement("canvas");
    c.width = imgs.reduce((w, i) => w + i.width, 0) + gap * (imgs.length - 1);
    c.height = head + Math.max(...imgs.map((i) => i.height));
    const g = c.getContext("2d");
    g.fillStyle = "#2b2f36";
    g.fillRect(0, 0, c.width, c.height);
    let x = 0;
    imgs.forEach((img, k) => {
      g.drawImage(img, x, head);
      const r = data[k].meta.rect;
      if (r) {
        g.strokeStyle = accent;
        g.lineWidth = 2 * s;
        g.strokeRect(x + r.x * s, head + r.y * s, r.w * s, r.h * s);
      }
      g.fillStyle = "#f2f2f2";
      g.font = `600 ${15 * s}px sans-serif`;
      g.textAlign = "center";
      g.fillText(data[k].label, x + img.width / 2, 21 * s);
      x += img.width + gap;
    });
    return c.toDataURL("image/png").split(",")[1];
  }, { data, accent: ACCENT });
  fs.writeFileSync(out, Buffer.from(b64, "base64"));
}

// stitchPairs joins every name with both sides under <dir>/raw into
// <dir>/<name>.png, Before on the left, and writes <dir>/captions.txt.
// Returns the files written.
export async function stitchPairs(dir, { page = null } = {}) {
  const raw = path.join(dir, "raw");
  if (!fs.existsSync(raw)) return [];
  const names = [...new Set(fs.readdirSync(raw).filter((f) => f.endsWith("-before.png")).map((f) => f.slice(0, -"-before.png".length)))]
    .filter((n) => fs.existsSync(path.join(raw, `${n}-after.png`)))
    .sort();
  const magick = hasMagick();
  if (!magick && !page) throw new Error("shots-pair: no ImageMagick, and no page to draw on");
  const lines = [];
  const written = [];
  for (const n of names) {
    const sides = ["before", "after"].map((t) => ({
      file: path.join(raw, `${n}-${t}.png`),
      meta: JSON.parse(fs.readFileSync(path.join(raw, `${n}-${t}.json`), "utf8")),
      label: t === "before" ? "Before" : "After",
    }));
    const out = path.join(dir, `${n}.png`);
    if (magick) {
      const dims = sides.map((x) => execFileSync("magick", ["identify", "-format", "%w %h", x.file]).toString().trim().split(" ").map(Number));
      const size = { w: Math.max(...dims.map((d) => d[0])), h: Math.max(...dims.map((d) => d[1])) };
      const tmp = sides.map((x, i) => path.join(raw, `.${n}-${i}.png`));
      sides.forEach((x, i) => sideWithMagick(x.file, x.meta, x.label, tmp[i], size));
      const s = sides[0].meta.scale || 1;
      execFileSync("magick", [tmp[0], "-size", `${Math.round(24 * s)}x1`, "xc:#2b2f36", tmp[1], "-background", "#2b2f36", "-gravity", "north", "+append", out]);
      tmp.forEach((f) => fs.rmSync(f, { force: true }));
    } else {
      await stitchWithCanvas(page, sides, out);
    }
    written.push(out);
    lines.push(`${n}.png  ${sides[1].meta.caption || sides[0].meta.caption || n}`);
  }
  fs.writeFileSync(path.join(dir, "captions.txt"), lines.join("\n") + (lines.length ? "\n" : ""));
  return written;
}
