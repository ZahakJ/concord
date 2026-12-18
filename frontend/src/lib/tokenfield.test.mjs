// The Discord token fields (docs/DISCORD-BRIDGE.md 9.2, review 38 N2) must not
// make the browser offer to save a password: no type="password", and
// autocomplete off. They are masked by CSS instead.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";

const here = path.dirname(fileURLToPath(import.meta.url));
const files = ["../modals/BridgeWizard.svelte", "../modals/ModalBridge.svelte"];
let fail = 0;
let seen = 0;
for (const f of files) {
  const src = readFileSync(path.join(here, f), "utf8");
  for (const m of src.matchAll(/<input\b[^>]*>/gs)) {
    const tag = m[0];
    if (!/aria-label="[^"]*[Tt]oken[^"]*"/.test(tag)) continue;
    seen++;
    const bad = [];
    if (/type="password"/.test(tag)) bad.push('type="password"');
    if (!/autocomplete="off"/.test(tag)) bad.push("no autocomplete=\"off\"");
    if (!/class="[^"]*\bmasked\b/.test(tag)) bad.push("not masked");
    if (bad.length) {
      fail++;
      console.error(`${f}: token field ${bad.join(", ")}:\n  ${tag.replace(/\s+/g, " ")}`);
    }
  }
}
if (seen < 2) {
  console.error(`tokenfield: found ${seen} token fields, expected the wizard's and Replace token's`);
  fail++;
}
if (fail) process.exit(1);
console.log("tokenfield.test.mjs: OK");
