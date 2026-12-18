// reactors.js — what a reaction pill says about itself: which emoji it is, by
// name, and who put it there.
//
// Pure, so the wording is tested once instead of being re-derived in three
// templates (the hover card, the phone's who-reacted sheet, the pill's
// accessible name).
import { emojiName, emojiLabel } from "./emoji.js";

const CUSTOM = /^:([a-z0-9_]{2,32}):$/;

// reactionName: { code, label, custom } for a reaction key.
//
//   code   the shortcode, without colons — "thumbsup", or the guild emoji's
//          own name. "" when nothing names the char.
//   label  the name read aloud — Unicode's "thumbs up" once the full table is
//          in, the shortcode with spaces before that; a guild emoji's name
//          with its underscores as spaces. Never empty: an emoji nothing names
//          is called "emoji", not "".
//   custom whether it is a guild emoji. Its name survives the emoji being
//          deleted from the guild, so this does not look the table up.
export function reactionName(emoji) {
  const key = typeof emoji === "string" ? emoji : "";
  const m = CUSTOM.exec(key);
  if (m) return { code: m[1], label: m[1].replace(/_/g, " "), custom: true };
  const code = key ? emojiName(key) : "";
  return { code, label: (key && emojiLabel(key)) || "emoji", custom: false };
}

// Whether the label says anything the code does not. ":fire:" over "fire" is
// the same word twice, and so is ":thumbsup:" over "thumbs up"; ":joy:" over
// "face with tears of joy" is the whole point of having both.
export function labelAddsToCode({ code, label }) {
  const flat = (s) => s.toLowerCase().replace(/[^a-z0-9]/g, "");
  return !!label && flat(label) !== flat(code);
}

// reactorOrder: the fingerprints in the order a reader wants them — the
// viewer first, then everyone else by name. Not the stored order: the core
// keeps a set, not a history, so "the order they reacted" is not known, and a
// list that shuffles between two renders is worse than an alphabetical one.
export function reactorOrder(fprs, self, nameOf) {
  const list = Array.isArray(fprs) ? fprs : [];
  const label = (f) => nameOf(f) || String(f).slice(0, 9);
  const others = list
    .filter((f) => f !== self)
    .sort((x, y) => label(x).localeCompare(label(y), undefined, { sensitivity: "base" }) || (x < y ? -1 : 1));
  return self && list.includes(self) ? [self, ...others] : others;
}

// reactorNames: reactorOrder as display names, the viewer as "You".
export function reactorNames(fprs, self, nameOf) {
  return reactorOrder(fprs, self, nameOf).map((f) => (f === self ? "You" : nameOf(f) || String(f).slice(0, 9)));
}

// summarise: "You", "You and Brahma", "You, Brahma and Ilyas", then
// "You, Brahma and 2 others". Three names are shown whole; past three the
// sentence keeps two and counts the rest — "and 1 other" would be a name's
// worth of space spent hiding a name. Returns { shown, rest, text }, so a
// caller can make the "N others" part a control of its own.
export function summarise(names, keep = 2) {
  const n = names.length;
  if (n === 0) return { shown: [], rest: 0, text: "" };
  if (n <= keep + 1) {
    const text = n === 1 ? names[0] : `${names.slice(0, -1).join(", ")} and ${names[n - 1]}`;
    return { shown: names.slice(), rest: 0, text };
  }
  const shown = names.slice(0, keep);
  const rest = n - keep;
  return { shown, rest, text: `${shown.join(", ")} and ${othersText(rest)}` };
}

export const othersText = (rest) => `${rest} ${rest === 1 ? "other" : "others"}`;

// reactionAria: the pill's accessible name. The pill itself only draws an
// emoji and a number, which a screen reader would announce as "👍 3" or, for a
// guild emoji, as nothing at all.
// Takes the label rather than the emoji so a caller that already named it
// (and re-renders when the name improves) does not name it twice.
export function reactionAria(label, names, remote = 0) {
  const who = summarise(names).text;
  if (remote > 0) return who ? `${label}, ${remote} on Discord, and ${who} here` : `${label}, ${remote} on Discord`;
  return who ? `${label}, reacted by ${who}` : label;
}

// withTally is a row's reactions with the counts a mirrored message has on
// Discord (docs/DISCORD-BRIDGE.md 3.4): one entry per emoji, [emoji, the
// fingerprints of members here, the count on Discord], members' first in
// the order they came, then the emoji only Discord has, most counted first.
export function withTally(reactions, tally) {
  const out = Object.entries(reactions || {}).map(([e, f]) => [e, f, 0]);
  if (!tally) return out;
  const at = new Map(out.map((r, i) => [r[0], i]));
  const rest = [];
  for (const [e, n] of Object.entries(tally)) {
    if (!(n > 0)) continue;
    if (at.has(e)) out[at.get(e)][2] = n;
    else rest.push([e, [], n]);
  }
  rest.sort((a, b) => b[2] - a[2] || (a[0] < b[0] ? -1 : 1));
  return out.concat(rest);
}

// Unicode's names are lower case ("face with tears of joy"); a label line
// under the code reads as one in sentence case.
export const sentenceCase = (s) => (s ? s[0].toUpperCase() + s.slice(1) : "");
