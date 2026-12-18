#!/usr/bin/env node
// Release shots: real pictures of each feature for the What's new deck.
//
//   node scripts/release-shots.mjs [version] [--only name,name] [--encode-only]
//
// Each scene in scripts/release-shots/scenes.mjs drives the real app through
// the e2e harness (fresh peers, a private rendezvous, headless Chromium) with
// invented people and conversations, and captures the feature in the light
// and dark themes at twice the pixels. This script runs the scenes, then
// encodes every capture to WebP at quality 80, stepping the quality down (and
// at last the size) until the file is at most 120 KB, and writes it to
// frontend/public/releases/<version>/<name>[-phone]-<theme>.webp.
//
// The app is embedded as frontend/dist is on disk: build the frontend first
// (npm --prefix frontend run build). E2E_BASE_PORT, PLAYWRIGHT_CORE and the
// rest of the e2e runner's variables apply (scripts/e2e/README.md).
import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const RAW = path.join(ROOT, ".dev", "release-shots", "raw");
const PUBLIC = path.join(ROOT, "frontend", "public", "releases");
export const MAX_BYTES = 120 * 1024;

const argv = process.argv.slice(2);
let version = "";
let only = "";
let encodeOnly = false;
for (let i = 0; i < argv.length; i++) {
  if (argv[i] === "--only") only = argv[++i];
  else if (argv[i] === "--encode-only") encodeOnly = true;
  else if (/^v?\d+\.\d+\.\d+$/.test(argv[i])) version = argv[i].replace(/^v/, "");
  else {
    console.error(fs.readFileSync(fileURLToPath(import.meta.url), "utf8").split("\n").slice(1, 16).join("\n"));
    process.exit(2);
  }
}

let failed = false;
if (!encodeOnly) {
  if (!fs.existsSync(path.join(ROOT, "frontend/dist/index.html"))) {
    console.error("frontend/dist is missing: run `npm --prefix frontend run build` first");
    process.exit(2);
  }
  fs.rmSync(RAW, { recursive: true, force: true });
  const r = spawnSync(process.execPath, [path.join(ROOT, "scripts/e2e/run.mjs"), path.join(ROOT, "scripts/release-shots/shots.spec.mjs")], {
    cwd: ROOT,
    stdio: "inherit",
    env: { ...process.env, RELEASE_SHOTS_RAW: RAW, RELEASE_SHOTS_VERSION: version, RELEASE_SHOTS_ONLY: only },
  });
  failed = r.status !== 0;
}

// WebP at q80; then lower quality, then a smaller picture, until it fits.
function encode(src, dst) {
  const tmp = `${dst}.tmp.webp`;
  let scale = 100;
  for (;;) {
    for (const q of [80, 74, 68, 62, 56]) {
      const args = [src];
      if (scale < 100) args.push("-resize", `${scale}%`);
      args.push("-strip", "-define", "webp:method=6", "-quality", String(q), tmp);
      execFileSync("magick", args);
      const n = fs.statSync(tmp).size;
      if (n <= MAX_BYTES) {
        fs.renameSync(tmp, dst);
        return { q, scale, n };
      }
    }
    scale -= 10;
    if (scale < 50) {
      fs.rmSync(tmp, { force: true });
      throw new Error(`${src}: cannot fit ${MAX_BYTES} bytes`);
    }
  }
}

if (fs.existsSync(RAW)) {
  for (const v of fs.readdirSync(RAW).sort()) {
    if (version && v !== version) continue;
    const out = path.join(PUBLIC, v);
    fs.mkdirSync(out, { recursive: true });
    for (const f of fs.readdirSync(path.join(RAW, v)).sort()) {
      if (!f.endsWith(".png")) continue;
      const dst = path.join(out, f.replace(/\.png$/, ".webp"));
      const { q, scale, n } = encode(path.join(RAW, v, f), dst);
      const dims = execFileSync("magick", ["identify", "-format", "%wx%h", dst]).toString();
      console.log(`${path.relative(ROOT, dst).padEnd(64)} ${dims.padStart(10)}  q${q}${scale < 100 ? ` at ${scale}%` : ""}  ${(n / 1024).toFixed(1)} KB`);
    }
  }
}
process.exit(failed ? 1 : 0);
