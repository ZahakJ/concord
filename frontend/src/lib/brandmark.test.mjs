// The Concord mark has one source (brandmark.js). Every file that carries a
// copy must match it; scripts/brand-assets.mjs writes them.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { MARK, MARKS, markSVG } from "./brandmark.js";

const here = dirname(fileURLToPath(import.meta.url));
const root = join(here, "../../..");

assert.ok(MARKS[MARK], `MARK names no mark: ${MARK}`);
const svg = markSVG({ id: "t", size: 20 });
assert.match(svg, /^<svg viewBox="0 0 64 64" width="20" height="20">/);
assert.ok(svg.includes(MARKS[MARK].tile), "the tile colour is in the mark");
for (const c of MARKS[MARK].ink) assert.ok(svg.includes(c), `ink ${c} missing`);
assert.ok(!markSVG({ tile: false }).includes("<rect"), "tile: false draws no tile");

// Every copy is in step (the generator's own check).
try {
  execFileSync("node", [join(root, "scripts/brand-assets.mjs"), "--check"], { stdio: "pipe" });
} catch (e) {
  assert.fail(String(e.stderr || e));
}

// No screen draws a mark of its own: the old inline copies are gone.
for (const f of ["Login.svelte", "EmptyState.svelte"]) {
  const src = readFileSync(join(here, "..", f), "utf8");
  assert.ok(!src.includes("M32 6C31.1"), `${f} carries its own copy of the jet`);
}
const html = readFileSync(join(here, "../../index.html"), "utf8");
assert.ok(!html.includes("M32 6C31.1"), "index.html carries its own copy of the jet");
assert.ok(html.includes("%CONCORD_FAVICON%") && html.includes("<!--concord-mark:"), "index.html lost its mark placeholders");
console.log("brandmark: ok");
