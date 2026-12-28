#!/usr/bin/env node
// brand-assets.mjs — writes the Concord mark from its one source,
// frontend/src/lib/brandmark.js, into every file that carries a copy: the
// web favicon and PWA icons, the desktop app icon, the Android launcher and
// splash drawables, and the site's pages. `npm run build` runs it first, so
// changing MARK in brandmark.js and building is the whole switch.
//
//   node scripts/brand-assets.mjs           write what differs
//   node scripts/brand-assets.mjs --check   exit 1 if anything differs
//
// A file is written only when its content changes, so a build on a clean
// tree leaves it clean. The PNGs (rsvg-convert, ImageMagick) are redrawn only
// when the mark itself changed; brand.stamp records which mark they show.

import { readFileSync, writeFileSync, existsSync } from "node:fs";
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { JET, JET_TRANSFORM, MARK, mark, markSVG } from "../frontend/src/lib/brandmark.js";

const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..");
const check = process.argv.includes("--check");
const drift = [];

function put(rel, content) {
  const path = join(ROOT, rel);
  const old = existsSync(path) ? readFileSync(path, "utf8") : null;
  if (old === content) return false;
  drift.push(rel);
  if (!check) writeFileSync(path, content);
  return true;
}

// Replace the text between two markers that stay in the file.
function patch(rel, re, replacement) {
  const path = join(ROOT, rel);
  if (!existsSync(path)) return;
  const old = readFileSync(path, "utf8");
  if (!re.test(old)) throw new Error(`${rel}: no mark found to replace (${re})`);
  put(rel, old.replace(re, replacement));
}

const m = mark();
const argb = (hex) => "#FF" + hex.slice(1).toUpperCase();
const NOTE = `Concord mark "${MARK}", written by scripts/brand-assets.mjs from frontend/src/lib/brandmark.js; edit that, not this.`;

// ---- web ----
put("frontend/public/favicon.svg", markSVG({ id: "m", xmlns: true }).replace(">", `><!-- ${NOTE} -->`) + "\n");
put("cmd/concord-app/build/appicon.svg", markSVG({ id: "m", xmlns: true, size: 1024 }).replace(">", `><!-- ${NOTE} -->`) + "\n");

// ---- Android ----
// The jet's own box in the 64-unit space, which an SVG objectBoundingBox
// gradient spans; a vector drawable's gradient is given in path units.
const BOX = { x0: 4, y0: 6, x1: 60, y1: 56.4 };
function vdFill(indent) {
  if (m.ink.length === 1) return { attr: ` android:fillColor="${argb(m.ink[0])}"`, child: "" };
  const items = m.ink
    .map((c, i) => `${indent}        <item android:offset="${+(i / (m.ink.length - 1)).toFixed(2)}" android:color="${argb(c)}" />`)
    .join("\n");
  return {
    attr: "",
    child:
      `\n${indent}    <aapt:attr name="android:fillColor">\n` +
      `${indent}      <gradient android:type="linear" android:startX="${BOX.x0}" android:startY="${BOX.y0}" android:endX="${BOX.x1}" android:endY="${BOX.y1}">\n` +
      `${items}\n${indent}      </gradient>\n${indent}    </aapt:attr>\n${indent}`,
  };
}
function vdPath(indent) {
  const f = vdFill(indent);
  return `${indent}<path${f.attr}\n${indent}    android:fillType="evenOdd"\n${indent}    android:pathData="${JET}">${f.child}</path>`;
}
const RES = "apps/mobile/android/app/src/main/res";
// Launcher foreground: the jet on the 108dp adaptive canvas, inside the 72dp
// safe zone; the tile is the launcher's own background layer (colors.xml).
put(
  `${RES}/drawable/ic_launcher_foreground.xml`,
  `<?xml version="1.0" encoding="utf-8"?>
<!-- ${NOTE}
     The adaptive viewport is 108dp and only the central 72dp survives every
     launcher mask; the group scales the 64-unit mark to fill it. -->
<vector xmlns:android="http://schemas.android.com/apk/res/android"
    xmlns:aapt="http://schemas.android.com/aapt"
    android:width="108dp"
    android:height="108dp"
    android:viewportWidth="108"
    android:viewportHeight="108">
    <group
        android:scaleX="1.1056"
        android:scaleY="1.1056"
        android:translateX="18.62"
        android:translateY="19.51">
${vdPath("        ")}
    </group>
</vector>
`,
);
// Launch splash: Android 12+ clips the icon to a circle two thirds across,
// hence the inset scale; the jet alone, the splash ground is the tile.
put(
  `${RES}/drawable/ic_splash_concord.xml`,
  `<?xml version="1.0" encoding="utf-8"?>
<!-- ${NOTE}
     Android 12+ draws windowSplashScreenAnimatedIcon inside a circle and clips
     anything past two thirds of the canvas, hence the 0.58 inset scale. -->
<vector xmlns:android="http://schemas.android.com/apk/res/android"
    xmlns:aapt="http://schemas.android.com/aapt"
    android:width="108dp"
    android:height="108dp"
    android:viewportWidth="64"
    android:viewportHeight="64">
    <group
        android:pivotX="32"
        android:pivotY="32"
        android:scaleX="0.58"
        android:scaleY="0.58">
        <group
            android:translateX="3.97"
            android:translateY="4.67"
            android:scaleX="0.876"
            android:scaleY="0.876">
${vdPath("            ")}
        </group>
    </group>
</vector>
`,
);
patch(
  `${RES}/values/colors.xml`,
  /(<color name="concord_icon_bg">)#[0-9A-Fa-f]{6}(<\/color>)[^\n]*/,
  `$1${m.tile.toUpperCase()}$2 <!-- the mark's tile (frontend/src/lib/brandmark.js) -->`,
);

// ---- the site ----
const siteMark = (id) => markSVG({ id, attrs: 'aria-hidden="true"' });
patch("docs/j/index.html", /(<div class="mark">\s*)<svg[\s\S]*?<\/svg>/, `$1${siteMark("jm")}`);
patch("docs/index.html", /(<a class="logo" href="[^"]*">)<svg[\s\S]*?<\/svg>/, `$1${siteMark("nm")}`);
patch("docs/privacy.html", /(<span class="mark" aria-hidden="true">)<svg[\s\S]*?<\/svg>/, `$1${markSVG({ id: "pm" })}`);

// ---- pictures ----
const spec = createHash("sha256").update(JSON.stringify({ MARK, m, JET, JET_TRANSFORM })).digest("hex").slice(0, 16);
const STAMP = "frontend/public/brand.stamp";
const stamped = existsSync(join(ROOT, STAMP)) ? readFileSync(join(ROOT, STAMP), "utf8").trim() : "";
if (stamped !== spec) {
  drift.push("PNG icons");
  if (!check) {
    const svg = join(ROOT, "cmd/concord-app/build/appicon.svg");
    const out = (rel) => join(ROOT, rel);
    const png = (w, rel) => execFileSync("rsvg-convert", ["-w", String(w), "-h", String(w), "-o", out(rel), svg]);
    png(192, "frontend/public/icon-192.png");
    png(512, "frontend/public/icon-512.png");
    png(180, "frontend/public/apple-touch-icon.png");
    png(1024, "cmd/concord-app/build/appicon.png");
    const magick = (...a) => execFileSync("magick", a);
    magick(out("cmd/concord-app/build/appicon.png"), "-define", "icon:auto-resize=256,128,64,48,32,16", out("cmd/concord-app/build/windows/icon.ico"));
    magick(out("cmd/concord-app/build/appicon.png"), "-resize", "512x512", out("cmd/concord-app/build/darwin/icon.icns"));
    writeFileSync(out(STAMP), spec + "\n");
  }
}

if (check) {
  if (drift.length) {
    console.error(`brand-assets: out of step with brandmark.js: ${drift.join(", ")}\n  run: node scripts/brand-assets.mjs`);
    process.exit(1);
  }
} else if (drift.length) {
  console.log(`brand-assets: wrote ${drift.join(", ")}`);
}
