import { lineDir, draftDir, hasRtl, cursive } from "./bidi.js";
import { renderMarkdown } from "./markdown.js";

let failures = 0;
const check = (what, ok, got) => {
  if (!ok) {
    console.error(`  FAIL ${what}${got !== undefined ? `: ${JSON.stringify(got)}` : ""}`);
    failures++;
  }
};

// The direction each line of the rendered body is laid out in: the isolate's
// dir where the renderer put one, else what `unicode-bidi: plaintext` does
// with the line (its first strong letter), which is what the browser does.
function firstStrong(text) {
  for (const ch of text) {
    if (/[֐-ࣿיִ-﷿ﹰ-﻿]/.test(ch)) return "rtl";
    if (/\p{L}/u.test(ch)) return "ltr";
  }
  return "";
}
function shownDirs(body, opts) {
  const html = renderMarkdown(body, [], null, null, opts);
  return html.split("\n").map((ln) => {
    const m = /^(?:<[^>]+>)*<span class="bidi-ln" dir="(rtl|ltr)">/.exec(ln);
    return m ? m[1] : firstStrong(ln.replace(/<[^>]*>/g, ""));
  });
}

const cases = [
  ["pure Arabic", "مرحبا بكم في كونكورد", ["rtl"]],
  ["pure English", "hello and welcome to Concord", ["ltr"]],
  ["an Arabic word starting an English line", "ميزان for a scale app is honestly elite", ["ltr"]],
  ["an English word inside Arabic", "هذا التطبيق اسمه Concord وهو رائع جدا", ["rtl"]],
  ["an English word starting an Arabic line", "Concord تطبيق رائع جدا للمحادثة مع الأصدقاء", ["rtl"]],
  [
    "multi-line mixed",
    "ميزان for a scale app is honestly elite\nهذا التطبيق اسمه Concord وهو رائع\nplain English line",
    ["ltr", "rtl", "ltr"],
  ],
  ["a list item", "- ميزان for a scale app is honestly elite", ["ltr"]],
  ["a quote", "> هذا التطبيق اسمه Concord وهو رائع", ["rtl"]],
];
for (const [what, body, want] of cases) {
  const got = shownDirs(body);
  check(`${what}: rendered direction`, JSON.stringify(got) === JSON.stringify(want), got);
}

check("lineDir: majority of letters", lineDir("ميزان for a scale app") === "ltr");
check("lineDir: a tie goes to the first strong letter", lineDir("ab جد") === "ltr" && lineDir("جد ab") === "rtl");
check("lineDir: no letters", lineDir("123 !! 🙂") === "");
check("lineDir: a URL does not vote", lineDir("شاهد هذا https://example.com/a/very/long/path") === "rtl");
check("lineDir: escaped entities do not vote", lineDir("مرحبا &amp; &lt;3") === "rtl");
check("hasRtl", hasRtl("abc ب") && !hasRtl("abc") && !hasRtl(""));
check("draftDir: a single mixed line", draftDir("ميزان for a scale app is honestly elite") === "ltr");
check("draftDir: lines that agree", draftDir("مرحبا\nكيف حالك") === "rtl");
check("draftDir: lines that disagree keep the per-line rule", draftDir("ميزان for a scale app\nهذا التطبيق رائع") === "");
check("draftDir: no Arabic leaves it alone", draftDir("plain English") === "");
check("the author's direction wins: no per-line isolates", !renderMarkdown("ميزان for a scale app", [], null, null, { lineDir: false }).includes("bidi-ln"));
check("English-only output is unchanged", renderMarkdown("hello **world**") === "hello <strong>world</strong>");

// Cost: a long Arabic/English message rendered many times.
const long = Array.from({ length: 40 }, (_, i) => (i % 2 ? "هذا التطبيق اسمه Concord وهو رائع جدا" : "ميزان for a scale app is honestly elite")).join("\n");
const t0 = performance.now();
for (let i = 0; i < 200; i++) renderMarkdown(long);
const per = (performance.now() - t0) / 200;
check(`a 40-line mixed message renders in under 2 ms (${per.toFixed(3)} ms)`, per < 2);

// cursive: which text loses letter-spacing (joined scripts only).
for (const [text, want] of [
  ["مرحبا", true],
  ["Team ميزان", true],
  ["ܫܠܡܐ", true], // Syriac
  ["ᠮᠣᠩᠭᠣᠯ", true], // Mongolian
  ["שלום", null], // Hebrew does not join: its tracking is harmless
  ["General", null],
  ["١٢٣", true], // Arabic-Indic digits are Arabic script; harmless either way
  ["", null],
  [undefined, null],
]) {
  check(`cursive(${JSON.stringify(text)}) is ${want}`, cursive(text) === want, cursive(text));
}

if (failures) {
  console.error(`bidi: ${failures} failure(s)`);
  process.exit(1);
}
console.log(`bidi: ok (40-line mixed render ${per.toFixed(3)} ms)`);
