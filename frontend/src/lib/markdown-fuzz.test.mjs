// Run: node src/lib/markdown-fuzz.test.mjs
//
// Property tests for the message renderer: whatever a member sends, what
// renderMarkdown makes is (1) never a throw, (2) bounded in size and time, and
// (3) only this file's own tags and attributes, with no control character and
// no attribute a name or a colour could add. Seeded, so a failure repeats.
import { renderMarkdown, resetScreenEmoji, MAX_MARKDOWN_CHARS, MAX_HTML_CHARS } from "./markdown.js";
import { plainSnippet } from "./snippet.js";
import { stripFallback } from "./largefile.js";
import { markInHtml } from "./alertwords.js";
import { HOSTILE, markBomb } from "../../../scripts/e2e/fixtures/hostile-markdown.mjs";

let failures = 0;
const fail = (msg) => {
  failures++;
  console.error("FAIL:", msg);
};

let seed = 0x5eed1234;
const rnd = () => {
  seed ^= seed << 13;
  seed ^= seed >>> 17;
  seed ^= seed << 5;
  return (seed >>> 0) / 2 ** 32;
};
const pick = (a) => a[Math.floor(rnd() * a.length)];

const PIC = "data:image/png;base64,iVBORw0KGgo=";
const EMOJI = { ab: PIC, color: PIC, xx: PIC, a__b: PIC, _ab_: PIC, ab_: PIC };
const NAMES = ["Ann", "Ann Lee", "39", "abc", "color:#abc", "twemoji", "\x01", "a\x000\x00", 'q"x', "<b>"];
const REFS = {
  roles: [{ name: "mods", color: "#e0555b" }, { name: "x", color: 'red" onclick="1' }, { name: "abc" }],
  channels: [{ id: "c1", name: "general" }, { id: "c2", name: "abc" }, { id: "c3", name: "39" }, { id: 'c"4', name: "x" }],
};
const ATOMS = [
  "\x00", "\x01", "\x02", "\x03", "\x04", "\x07", "\x1b", "\x7f", "\t", "\n", "\r",
  "\x000\x00", "\x010\x01", "\x020\x02", "\x030\x03",
  "`", "``", "```", "*", "**", "_", "__", "~~", "||", ">", ">>>", "# ", "- ", "1. ", "\\", "\\*",
  "[", "]", "(", ")", "](", "](https://a.example)", "https://b.example/", "www.c.example", "<https://d.example>",
  "concord://msg/abcd/efgh", "@", "@Ann", "@Ann Lee", "@mods", "@everyone", "#", "#general", "#abc", "#39",
  "{#abc|", "{red|", "}", "{#abc|t}", ":ab:", ":color:", ":a__b:", ":_ab_:", ":ab_:", "😀", "#️⃣", "👍🏽", "‮", "&", "&amp;", "&#39;",
  "'", '"', "<", ">", "<img src=x onerror=alert(1)>", "javascript:", "![image](" + PIC + ")", "¯\\_(ツ)_/¯", "x", " ", "word",
];
const randomBody = (n) => Array.from({ length: n }, () => pick(ATOMS)).join("");

// Our tags, and for each the attributes it may carry and what their values may be.
const ATTR_OK = {
  class: /^[a-z -]+$/,
  role: /^(button|link)$/,
  tabindex: /^0$/,
  style: /^color:#[0-9a-fA-F]{3,6}$/,
  href: /^https?:\/\/[^"<>\s]+$/,
  target: /^_blank$/,
  rel: /^noopener noreferrer$/,
  src: /^(data:image\/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+|\/twemoji\/[0-9a-f-]+\.svg)$/,
  alt: /^[^"<>]*$/,
  title: /^:[a-z0-9_]+:$/,
  draggable: /^false$/,
  loading: /^lazy$/,
  dir: /^(ltr|rtl)$/,
  "data-anim": /^[^"<>\s]+$/,
  "data-mention": /^[^"<>]*$/,
  "data-role": /^[^"<>]*$/,
  "data-channel": /^[^"<>]*$/,
  "data-jump-channel": /^[A-Za-z0-9_-]+$/,
  "data-jump-msg": /^[A-Za-z0-9_-]+$/,
  "data-lang": /^[a-zA-Z0-9+-]+$/,
  "data-code-copy": /^$/,
  type: /^button$/,
  "aria-label": /^Copy code$/,
};
const TAGS = new Set(["strong", "em", "s", "u", "span", "img", "ul", "ol", "li", "blockquote", "div", "pre", "code", "button", "a", "h3", "h4", "h5", "br"]);
const TAG_RE = /<(\/?)([a-z0-9]+)((?:\s+[a-z-]+(?:="[^"]*")?)*)\s*\/?>/y;

function strict(html, label) {
  if (/[\x00-\x08\x0b\x0c\x0e-\x1f]/.test(html)) return fail(`${label}: a control character in the HTML`);
  for (let i = html.indexOf("<"); i >= 0; i = html.indexOf("<", i + 1)) {
    TAG_RE.lastIndex = i;
    const m = TAG_RE.exec(html);
    if (!m) return fail(`${label}: a "<" that is not one of our tags at ${i}: ${JSON.stringify(html.slice(i, i + 80))}`);
    if (!TAGS.has(m[2])) return fail(`${label}: tag <${m[2]}>`);
    for (const a of m[3].matchAll(/([a-z-]+)(?:="([^"]*)")?/g)) {
      const ok = ATTR_OK[a[1]];
      if (!ok || !ok.test(a[2] ?? "")) return fail(`${label}: attribute ${a[1]}=${JSON.stringify(a[2])} on <${m[2]}>`);
    }
  }
}

function check(body, label) {
  resetScreenEmoji();
  let out;
  const t0 = performance.now();
  try {
    out = renderMarkdown(body, NAMES, EMOJI, REFS);
  } catch (e) {
    return fail(`${label}: threw ${e}`);
  }
  const ms = performance.now() - t0;
  if (ms > 400) fail(`${label}: ${ms.toFixed(0)}ms`);
  if (out.length > MAX_HTML_CHARS + 2 * body.length + (1 << 20)) fail(`${label}: ${out.length} characters of HTML`);
  strict(out, label);
}

// 1. The known hostile bodies, and the mark bomb at every size.
for (const h of HOSTILE) check(h.body, h.name);
for (const k of [1, 10, 100, 1000, 5000]) check(markBomb(k, 2000), `mark bomb ${k}`);

// 2. Random bodies of every length, short and long.
for (let i = 0; i < 4000; i++) check(randomBody(1 + Math.floor(rnd() * 60)), `random short #${i}`);
for (let i = 0; i < 60; i++) check(randomBody(500 + Math.floor(rnd() * 3000)), `random long #${i}`);

// 3. Deep nesting of every kind, and bodies at and past the length limit.
for (const unit of [">>>", ">>> x\n", "> ", "- ", "  - ", "**", "[", "](", "||", "{red|", "```", "`", "~~", "\\"]) {
  check(unit.repeat(Math.ceil(MAX_MARKDOWN_CHARS / unit.length)), `nesting ${JSON.stringify(unit)} at the limit`);
  check(unit.repeat(Math.ceil((4 * MAX_MARKDOWN_CHARS) / unit.length)), `nesting ${JSON.stringify(unit)} past the limit`);
}
check(randomBody(200000), "a huge random body");
check("😀".repeat(MAX_MARKDOWN_CHARS / 2), "a body of nothing but emoji at the limit");

// 4. Not text at all.
for (const v of [undefined, null, 0, 7, NaN, {}, [], ["**a**"], { toString: () => "x" }]) {
  try {
    const out = renderMarkdown(v);
    if (typeof out !== "string") fail(`${String(v)}: not a string`);
  } catch (e) {
    fail(`${String(v)}: threw ${e}`);
  }
}

// 5. The one-line forms and the helpers that read a received body before or
// beside the renderer (previews, notifications, quotes, alert words): each
// read a body of a hundred thousand characters in seconds, some on arrival.
const MB = 1 << 20;
for (const [what, body] of [
  ["brackets", "[".repeat(MB)],
  ["image openers", "![".repeat(MB / 2)],
  ["link openers", "[a](".repeat(MB / 4)],
  ["underscores", " _a".repeat(MB / 3)],
  ["stars", "**".repeat(MB / 2)],
  ["spoilers", "||".repeat(MB / 2)],
  ["file tokens", "[file](concord://file/v2/".repeat(MB / 25)],
  ["random", randomBody(100000)],
]) {
  for (const [fn, f] of [
    ["plainSnippet", (b) => plainSnippet(b, 120)],
    ["stripFallback", stripFallback],
    ["markInHtml", (b) => markInHtml(renderMarkdown(b), "bob")],
  ]) {
    const t0 = performance.now();
    try {
      f(body);
    } catch (e) {
      fail(`${fn} on ${what}: threw ${e}`);
    }
    const ms = performance.now() - t0;
    if (ms > 1500) fail(`${fn} on ${what}: ${ms.toFixed(0)}ms`);
  }
}
{
  const t0 = performance.now();
  markInHtml(renderMarkdown("bob ".repeat(MB / 4)), "bob");
  const ms = performance.now() - t0;
  if (ms > 1500) fail(`markInHtml on a long body of alert words: ${ms.toFixed(0)}ms`);
}

if (failures) {
  console.error(`${failures} failure(s)`);
  process.exit(1);
}
console.log("markdown-fuzz: all properties hold");
