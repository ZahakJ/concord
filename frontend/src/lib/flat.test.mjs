// The flat controls, held in place (`npm test` runs it).
//
// Three shapes kept coming back into this app and were sent back each time:
// a segmented control drawn as a raised box sliding inside a track; a text
// field drawn as a bordered box; a settings section drawn as a card inside
// the dialog's own card. The rules are now: a choice among a few is words,
// the chosen one inked and underlined; a field is a fill with no edge and an
// accent ring on focus; a section is a heading and its rows. This file fails
// the build when one of the old shapes is written again.
//
// It reads CSS as text, the way tokens.test.mjs does, and it is deliberately
// narrow: each rule names the selectors it polices, so a legitimate border on
// something that is not a field (a picture, a divider) is never its business.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const SRC = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
let failures = 0;
const fail = (msg) => {
  console.error("  FAIL " + msg);
  failures++;
};

function walk(dir, out = []) {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name);
    if (e.isDirectory()) walk(p, out);
    else if (/\.(svelte|css)$/.test(e.name)) out.push(p);
  }
  return out;
}
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, "");
const styleOf = (file, text) => (file.endsWith(".svelte") ? (/<style[^>]*>([\s\S]*?)<\/style>/.exec(text) || [, ""])[1] : text);
const markupOf = (file, text) => (file.endsWith(".svelte") ? text.replace(/<style[^>]*>[\s\S]*?<\/style>/, "").replace(/<script[^>]*>[\s\S]*?<\/script>/g, "") : "");

// Every rule of a stylesheet as [selector, body]. At-rules are flattened: a
// rule inside @media is policed like one outside it.
export function rulesOf(css) {
  const out = [];
  const re = /([^{}]+)\{([^{}]*)\}/g;
  let m;
  while ((m = re.exec(strip(css)))) {
    const sel = m[1].trim().replace(/\s+/g, " ");
    if (!sel || sel.startsWith("@")) continue;
    out.push([sel, m[2]]);
  }
  return out;
}

// A declaration's value, or null. `prop` is exact ("border", not "border-top").
export function decl(body, prop) {
  const m = new RegExp(`(?:^|;|\\s)${prop}\\s*:\\s*([^;]+)`).exec(body);
  return m ? m[1].trim() : null;
}

// Whether a `border` (or border-width/-style) value draws a line all round.
// Zero, none and a transparent colour draw nothing.
export function drawsBorder(value) {
  if (value == null) return false;
  const v = value.replace(/!important/, "").trim();
  if (/^(0|none|0px|unset|initial|inherit)$/.test(v)) return false;
  if (/\btransparent\b/.test(v)) return false;
  if (/^0(px)?\s/.test(v) || /\bnone\b/.test(v)) return false;
  return true;
}

// Whether a background value paints something. var(--field…) is the one fill
// a field may have, so it is not this function's business; the callers ask
// about tracks and thumbs, where any paint is the fault.
export function paints(value) {
  if (value == null) return false;
  const v = value.replace(/!important/, "").trim();
  return !/^(none|transparent|unset|initial|inherit|0)$/.test(v);
}

const FILES = walk(SRC).map((p) => [path.relative(SRC, p), fs.readFileSync(p, "utf8")]);
const read = (rel) => fs.readFileSync(path.join(SRC, rel), "utf8");

// Files other people are in the middle of, and the two whose fields are a
// picture of something else. Each entry says why; an entry with no reason is
// a hole, so keep the list short and delete entries as the files are done.
const FIELD_EXEMPT = new Map([
  ["Composer.svelte", "the composer has a fix in flight; its attachment caption field follows"],
]);
const SEG_EXEMPT = new Map();

// ---- 1. the one segmented control has no track and no thumb -----------------
{
  const css = styleOf("Segmented.svelte", read("Segmented.svelte"));
  const rules = rulesOf(css);
  if (!rules.length) fail("Segmented.svelte has no styles to check");
  for (const [sel, body] of rules) {
    const container = /(^|\s|,)\.seg(\.[\w-]+)*$/.test(sel) || sel === ".seg";
    const chosen = /\.on\b/.test(sel) && !/::?(after|before)/.test(sel);
    if (container) {
      if (paints(decl(body, "background")) || paints(decl(body, "background-color"))) fail(`Segmented: ${sel} paints a track`);
      if (drawsBorder(decl(body, "border"))) fail(`Segmented: ${sel} draws a box round the options`);
      if (decl(body, "padding") && !/^0/.test(decl(body, "padding"))) fail(`Segmented: ${sel} pads a track`);
    }
    if (chosen) {
      if (paints(decl(body, "background")) || paints(decl(body, "background-color"))) fail(`Segmented: ${sel} fills the chosen option (a box in a track)`);
      if (paints(decl(body, "box-shadow"))) fail(`Segmented: ${sel} rings the chosen option`);
      if (drawsBorder(decl(body, "border"))) fail(`Segmented: ${sel} borders the chosen option`);
    }
  }
  // The chosen option still has to be told apart by more than colour.
  if (!/\.on::after/.test(css)) fail("Segmented: the chosen option has lost its underline");
  if (!/button\.on\s*\{[^}]*font-weight:\s*600/.test(css)) fail("Segmented: the chosen option has lost its weight");
}

// ---- 2. nobody hand-rolls a track and thumb ---------------------------------
// A radiogroup or tablist whose class says it is a segmented control or a tab
// strip is held to the same rule wherever it lives: no painted or bordered
// container, no sliding thumb with a fill bigger than a rule.
{
  for (const [file, text] of FILES) {
    if (!file.endsWith(".svelte") || file === "Segmented.svelte" || SEG_EXEMPT.has(file)) continue;
    const markup = markupOf(file, text);
    const classes = new Set();
    const tag = /<[a-zA-Z][^>]*role="(?:radiogroup|tablist)"[^>]*>/g;
    let m;
    while ((m = tag.exec(markup))) {
      const c = /class="([^"{]*)/.exec(m[0]);
      for (const name of (c ? c[1] : "").split(/\s+/)) if (/(^|-)x?seg($|-)|(^|-)tabs$/.test(name)) classes.add(name);
    }
    if (!classes.size) continue;
    const rules = rulesOf(styleOf(file, text));
    for (const [sel, body] of rules) {
      for (const name of classes) {
        const isContainer = sel.split(",").some((s) => new RegExp(`(^|[\\s>+~])\\.${name}(\\.[\\w-]+)*$`).test(s.trim()));
        const isBefore = sel.split(",").some((s) => new RegExp(`\\.${name}(\\.[\\w-]+)*::?before$`).test(s.trim()));
        if (isContainer || isBefore) {
          if (paints(decl(body, "background")) || paints(decl(body, "background-color"))) fail(`${file}: ${sel} paints a track; options are words on the page (see Segmented.svelte)`);
          if (drawsBorder(decl(body, "border"))) fail(`${file}: ${sel} boxes its options; see Segmented.svelte`);
        }
      }
      // A thumb is a rule under the chosen word, not a raised box behind it.
      if (/-thumb\b/.test(sel) && !/range|slider|scroll/.test(sel)) {
        const h = decl(body, "height");
        const tall = h ? !/^[0-3](px)?$/.test(h) : decl(body, "top") != null && decl(body, "bottom") != null && decl(body, "height") == null;
        if (tall && paints(decl(body, "background"))) fail(`${file}: ${sel} is a raised thumb in a track; the chosen option takes a rule under it`);
      }
    }
  }
}

// ---- 3. a field is a fill, not a bordered box -------------------------------
{
  // The base rule first: it is what every bare input and textarea wears.
  const app = rulesOf(read("app.css"));
  const base = app.find(([sel]) => sel === "input, textarea");
  if (!base) fail("app.css has lost the `input, textarea` base rule");
  else {
    if (drawsBorder(decl(base[1], "border"))) fail("app.css: input, textarea draws a full border; a field is a fill (--field)");
    if (!/var\(--field\)/.test(decl(base[1], "background") || "")) fail("app.css: input, textarea no longer wears the --field fill");
  }
  const focus = app.find(([sel]) => sel === "input:focus, textarea:focus");
  if (!focus || !paints(decl(focus[1], "box-shadow"))) fail("app.css: a focused field has lost its ring (input:focus, textarea:focus box-shadow)");
  if (!/^\s*--field:\s*[^;]+;/m.test(read("app.css"))) fail("app.css :root does not define --field");
  if (!/^\s*--field-ring:\s*[^;]+;/m.test(read("app.css"))) fail("app.css :root does not define --field-ring");

  // The shared field-shaped parts.
  const PARTS = [
    ["Select.svelte", ".pick"],
    ["lib/kit/SearchField.svelte", ".k-search"],
    ["modals/SettingsSearch.svelte", ".box"],
  ];
  for (const [file, cls] of PARTS) {
    for (const [sel, body] of rulesOf(styleOf(file, read(file)))) {
      if (!sel.split(",").some((s) => s.trim().endsWith(cls) || new RegExp(`\\${cls}(\\.[\\w-]+|:[\\w-]+)*$`).test(s.trim()))) continue;
      if (drawsBorder(decl(body, "border"))) fail(`${file}: ${sel} draws a full border; a field is a fill`);
    }
  }

  // Then every rule, anywhere, that dresses an input or textarea: by tag, or
  // by a class that the file's own markup puts on one.
  const SKIP_TYPES = /checkbox|radio|range|color|file/;
  for (const [file, text] of FILES) {
    if (FIELD_EXEMPT.has(file)) continue;
    const markup = markupOf(file, text);
    const classes = new Set();
    const tag = /<(?:input|textarea)\b[^>]*>/g;
    let m;
    while ((m = tag.exec(markup))) {
      if (SKIP_TYPES.test((/type="([^"]*)"/.exec(m[0]) || [, ""])[1])) continue;
      const c = /class="([^"{]*)/.exec(m[0]);
      for (const name of (c ? c[1] : "").split(/\s+/)) if (name) classes.add(name);
    }
    for (const [sel, body] of rulesOf(styleOf(file, text))) {
      const hit = sel.split(",").some((part) => {
        const last = part.trim().split(/[\s>+~]+/).pop() || "";
        if (SKIP_TYPES.test(last) || /::/.test(last)) return false;
        if (/(^|[^-\w.#])(input|textarea)(?![-\w])/.test(" " + last)) return true;
        return [...classes].some((c) => new RegExp(`\\.${c}(?![-\\w])`).test(last));
      });
      if (!hit) continue;
      if (drawsBorder(decl(body, "border"))) fail(`${file}: \`${sel}\` puts a full border on a field; use the --field fill and the focus ring`);
    }
  }
}

// ---- 4. a settings section is a heading and rows, not a card ----------------
{
  const rules = rulesOf(styleOf("x.svelte", read("modals/SettingsSection.svelte")));
  for (const [sel, body] of rules) {
    if (!/\.card$/.test(sel) && sel !== ".grp") continue;
    if (paints(decl(body, "background"))) fail(`SettingsSection: ${sel} is filled; a section is flat on the page`);
    if (drawsBorder(decl(body, "border"))) fail(`SettingsSection: ${sel} is bordered; a section is flat on the page`);
    if (decl(body, "border-radius")) fail(`SettingsSection: ${sel} has a corner, so it is a card again`);
  }
}

// ---- self-checks: the helpers mean what the rules above assume --------------
{
  const eq = (name, got, want) => {
    if (got !== want) fail(`self-check ${name}: got ${got}, want ${want}`);
  };
  eq("a solid border draws", drawsBorder("1px solid var(--border)"), true);
  eq("zero draws nothing", drawsBorder("0"), false);
  eq("none draws nothing", drawsBorder("none"), false);
  eq("a transparent border draws nothing", drawsBorder("1px solid transparent"), false);
  eq("unset is not a border", drawsBorder(null), false);
  eq("transparent paints nothing", paints("transparent"), false);
  eq("a colour paints", paints("var(--bg-3)"), true);
  eq("decl reads the exact property", decl("border-top: 1px solid red; border: 0;", "border"), "0");
  eq("decl does not read a longer name", decl("border-top: 1px solid red;", "border"), null);
  const old = rulesOf(".seg{background:var(--bg-3);padding:2px} button.on{background:#fff;box-shadow:inset 0 0 0 1px red}");
  eq("the old segmented would be caught (track)", paints(decl(old[0][1], "background")), true);
  eq("the old segmented would be caught (thumb)", paints(decl(old[1][1], "box-shadow")), true);
}

console.log(failures === 0 ? "flat.test.mjs: OK" : `flat.test.mjs: ${failures} failure(s)`);
process.exit(failures ? 1 : 0);
