// bidi.js: which way a line of mixed Arabic (or Hebrew) and English reads.
//
// The browser's own rule, `unicode-bidi: plaintext` and dir="auto", takes the
// FIRST strong character of a line. That is wrong for the way bilingual people
// actually write: "ميزان for a scale app is honestly elite" is an English
// sentence that happens to open with an Arabic word, and the first-strong rule
// laid it out right to left, with the Arabic at the far right end and the
// English read backwards around it. Here a line reads the way most of its
// letters do; only a tie falls back to the first strong letter.
//
// Letters only: digits, punctuation, spaces and emoji are weak or neutral and
// do not vote. Neither do the parts of a line nobody reads as prose: a URL, a
// :shortcode:, an HTML entity left by escaping.

// The right-to-left scripts in use: Hebrew, Arabic, Syriac, Thaana, NKo,
// Samaritan, Mandaic, and the supplementary-plane historic ones Unicode gives
// bidi class R or AL.
const RTL_LETTER =
  /[\p{Script=Hebrew}\p{Script=Arabic}\p{Script=Syriac}\p{Script=Thaana}\p{Script=Nko}\p{Script=Samaritan}\p{Script=Mandaic}\p{Script=Adlam}\p{Script=Hanifi_Rohingya}\p{Script=Yezidi}]/u;
const LETTER = /\p{L}/u;
const NOT_PROSE = /https?:\/\/\S+|<a?:[\w~-]+:\d+>|:[\w~+-]+:|&(?:amp|lt|gt|quot|#39|#x27);/g;

// Cheap test first: most lines in most chats hold no right-to-left letter at
// all, and those read left to right whatever is counted.
const ANY_RTL = /[֐-ࣿיִ-﷿ﹰ-﻿]|[\u{10800}-\u{10FFF}\u{1E800}-\u{1EFFF}]/u;

export function hasRtl(text) {
  return !!text && ANY_RTL.test(text);
}

// lineDir: "rtl", "ltr", or "" when the line has no letters to go by.
export function lineDir(line) {
  if (!line) return "";
  const s = line.replace(NOT_PROSE, " ");
  let rtl = 0;
  let ltr = 0;
  let first = "";
  for (const ch of s) {
    if (!LETTER.test(ch)) continue;
    if (RTL_LETTER.test(ch)) {
      rtl++;
      if (!first) first = "rtl";
    } else {
      ltr++;
      if (!first) first = "ltr";
    }
  }
  if (rtl > ltr) return "rtl";
  if (ltr > rtl) return "ltr";
  return first;
}

// Memo for the composer: a draft is re-measured on every keystroke, and the
// same few lines are asked about again and again.
const memo = new Map();
const MEMO_MAX = 500;
export function lineDirMemo(line) {
  let d = memo.get(line);
  if (d === undefined) {
    d = lineDir(line);
    if (memo.size >= MEMO_MAX) memo.delete(memo.keys().next().value);
    memo.set(line, d);
  }
  return d;
}

// draftDir: the direction for a whole <textarea>, which can only have one.
// "" (leave it to the per-line CSS rule) unless the draft holds a
// right-to-left letter and every line that has letters agrees; then that
// direction, which the textarea takes with unicode-bidi: isolate. Lines that
// disagree keep the per-line rule: a textarea cannot give each its own
// direction, and the first-strong rule is right more often than one direction
// for both.
export function draftDir(text) {
  if (!hasRtl(text)) return "";
  let dir = "";
  for (const line of text.split("\n")) {
    const d = lineDirMemo(line);
    if (!d) continue;
    if (dir && d !== dir) return "";
    dir = d;
  }
  return dir;
}

// Scripts whose letters join: Arabic, Syriac, NKo, Mandaic, Mongolian, Adlam,
// Hanifi Rohingya. Letter-spacing puts a gap inside every joined word of these
// (WebKit, which draws the Linux and Apple builds, spaces each letter; recent
// Chromium skips cursive runs). So any element whose text may be in one of them
// wears data-cursive, and app.css zeroes the tracking there.
const CURSIVE =
  /[\p{Script=Arabic}\p{Script=Syriac}\p{Script=Nko}\p{Script=Mandaic}\p{Script=Mongolian}\p{Script=Adlam}\p{Script=Hanifi_Rohingya}]/u;

// cursive returns true, or null so a Svelte attribute bound to it is left off.
export function cursive(text) {
  return (!!text && CURSIVE.test(text)) || null;
}
