// arfold.js: the search panel's half of internal/textnorm. The core finds a
// message however its Arabic was spelled (alef forms, alef maqsura and ya, ta
// marbuta and ha, with or without tashkeel or tatweel); this marks the words it
// found, which are not always the letters typed.

const MARKS = "[\\u064B-\\u065F\\u0670\\u0640\\u06D6-\\u06ED]*";
const CLASS = { ا: "[اأإآٱ]", ي: "[يى]", ه: "[هة]" };
const FOLD = { أ: "ا", إ: "ا", آ: "ا", ٱ: "ا", ى: "ي", ة: "ه" };
const DROP = /[ً-ٰٟـۖ-ۭ]/g;
const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// termPattern: a regex source matching `term` the way the core does.
export function termPattern(term) {
  const t = term.replace(DROP, "");
  let out = "";
  for (const ch of t) {
    const c = FOLD[ch] || ch;
    if (/[؀-ۿ]/.test(c)) out += (CLASS[c] || escapeRe(c)) + MARKS;
    else out += escapeRe(ch);
  }
  return out;
}

// termsRegex: one case-insensitive regex, a capture group around the
// alternation, for splitting text into missed and hit runs.
export function termsRegex(terms, flags = "gi") {
  return new RegExp(`(${terms.map(termPattern).join("|")})`, flags);
}
