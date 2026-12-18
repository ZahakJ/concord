// muteend.js — a mute with no end, and how every surface says when a mute ends.
//
// The service takes minutes < 0 as "no end" and writes the fixed deadline
// 9999-12-31T23:59:59Z (internal/app/govern.go MuteForever). That is a real
// date, so a client that predates it keeps the member muted and does the
// arithmetic safely — but nobody should ever be shown "until 31/12/9999".
// These helpers are where that date turns back into words.

import { numLocale } from "./numerals.js";

// The minutes value the picker sends for "No end".
export const MUTE_NO_END = -1;

// The deadline the service writes for it (unix seconds).
export const MUTE_FOREVER = 253402300799;

// muteHasNoEnd: whether a stored deadline is the no-end sentinel. "At or past"
// rather than "equal": a hand-made op naming an even later date means the same
// thing and should read the same way.
export const muteHasNoEnd = (until) => Number(until) >= MUTE_FOREVER;

// muteLeft: a remaining time in seconds, in the largest unit that reads well.
export function muteLeft(secs) {
  if (secs <= 90) {
    const n = Math.max(1, Math.round(secs));
    return `${n} second${n === 1 ? "" : "s"}`;
  }
  const m = Math.round(secs / 60);
  if (m < 60) return `${m} minute${m === 1 ? "" : "s"}`;
  const h = Math.round(secs / 3600);
  if (h < 48) return `${h} hour${h === 1 ? "" : "s"}`;
  const d = Math.round(secs / 86400);
  return `${d} day${d === 1 ? "" : "s"}`;
}

// mutedNote: the line the muted member's own composer shows.
export function mutedNote(until, now) {
  if (muteHasNoEnd(until)) return "You're muted here until a moderator unmutes you.";
  return `You're muted here — you can post again in ${muteLeft(until - now)}.`;
}

// mutedTitle: the hover text on a muted member's badge.
export function mutedTitle(until) {
  if (muteHasNoEnd(until)) return "Muted until unmuted";
  const t = Number(until);
  return t > 0 ? `Muted until ${new Date(t * 1000).toLocaleString(numLocale())}` : "Muted";
}
