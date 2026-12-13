// The settings search index, held in place (`npm test` runs it).
//
// The index is a hand-kept table of row titles, and a hand-kept table drifts:
// a row is renamed, the index still says the old words, and the search offers a
// result that opens a page and then lights nothing. So every title must be
// printed by the page it points at — read straight out of that page's source,
// which App.svelte's MODAL_LOADERS names. And the ranking is checked on the
// queries people actually type.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { SETTINGS_INDEX, searchSettings, norm, requestJump, takeJump } from "./settingsearch.js";
import { SETTINGS_ITEMS } from "./settingsnav.js";

const SRC = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
let failures = 0;
const fail = (msg) => {
  console.error("  FAIL " + msg);
  failures++;
};

const app = fs.readFileSync(path.join(SRC, "App.svelte"), "utf8");
const fileFor = (kind) => {
  const m = new RegExp(`\\b${kind}:\\s*\\(\\)\\s*=>\\s*import\\("\\./([^"]+)"\\)`).exec(app);
  return m ? path.join(SRC, m[1]) : null;
};
// Svelte source writes & as &amp; in attributes and markup.
const unescape = (s) => s.replace(/&amp;/g, "&").replace(/&#39;|&rsquo;/g, "'");

const kinds = new Set(SETTINGS_ITEMS.map((i) => i.kind));
const seen = new Set();
for (const e of SETTINGS_INDEX) {
  if (!kinds.has(e.kind)) fail(`"${e.title}" points at ${e.kind}, which is not a settings page`);
  const key = `${e.kind}:${e.title}`;
  if (seen.has(key)) fail(`"${e.title}" is indexed twice on ${e.kind}`);
  seen.add(key);
  const file = fileFor(e.kind);
  if (!file || !fs.existsSync(file)) {
    fail(`no page source for ${e.kind}`);
    continue;
  }
  const src = unescape(fs.readFileSync(file, "utf8"));
  if (!src.includes(e.title)) fail(`"${e.title}" is not printed by ${path.basename(file)} — the jump would light nothing`);
}
// Every page is reachable by search, not only by the rail.
for (const k of kinds) {
  if (!SETTINGS_INDEX.some((e) => e.kind === k)) fail(`no search entry lands on ${k}`);
}

// ---- normalising ----
if (norm("Stats &amp; diagnostics".replace("&amp;", "&")) !== "stats and diagnostics") fail("& should read as 'and'");
if (norm("Café  Résumé") !== "cafe resume") fail("accents and runs of space should fold");

// ---- ranking ----
const top = (q) => searchSettings(q)[0]?.title;
const expect = [
  ["read", "Read receipts"],
  ["dark mode", "Theme"],
  ["ringtone", "Call ringtone"],
  ["pass", "Passphrase"],
  ["mic", "Microphone"],
  ["push to talk", "Mic activation"],
  ["dnd", "Do Not Disturb"],
  ["wipe", "Delete everything on this device"],
  ["ip", "Hide my IP on calls"],
  ["font", "Typeface"],
];
for (const [q, want] of expect) {
  const got = top(q);
  if (got !== want) fail(`"${q}" should lead with "${want}", got "${got}"`);
}
if (searchSettings("").length) fail("an empty query returns nothing");
// A row only some installs draw is offered only there.
if (searchSettings("stay connected", { has: () => false }).some((r) => r.title === "Stay connected")) fail("a phone-only row is hidden elsewhere");
if (!searchSettings("stay connected", { has: (w) => w === "mobile" }).some((r) => r.title === "Stay connected")) fail("a phone-only row is offered on a phone");
if (searchSettings("zzzqqq").length) fail("nonsense returns nothing");
// Words AND, they do not OR.
for (const r of searchSettings("peek camera")) {
  if (!/camera/i.test(r.title + r.keys)) fail(`"peek camera" matched ${r.title}`);
}
// Results carry their page, for the second line.
const r0 = searchSettings("receipts")[0];
if (r0?.page !== "Privacy & safety") fail(`a result names its page, got ${r0?.page}`);

// ---- the jump slot ----
requestJump({ kind: "privacy", title: "Read receipts" });
if (takeJump("appearance")) fail("a wish for another page is left alone");
const j = takeJump("privacy");
if (j?.title !== "Read receipts") fail("the arriving page collects its wish");
if (takeJump("privacy")) fail("a wish is collected once");

if (failures) {
  console.error(`settingsearch.test: ${failures} failure(s)`);
  process.exit(1);
}
console.log(`settingsearch.test: ${SETTINGS_INDEX.length} entries, all printed by their pages`);
