// timestamp.js — a sealed timestamp a message carries with it.
//
// Ordinary message times are a rendering detail: they come from `sent`, they are
// formatted to the reader's locale and clock preference, and on a grouped run of
// messages they are hidden behind a hover — which is to say, unreachable on a
// phone. That is fine for chat and useless the moment a time is the POINT of the
// message: "I'm leaving now", a handover, a bet, the moment something happened.
//
// A sealed timestamp is the author's deliberate mark. It rides in the content, so
// it is covered by the same MLS authentication as the words and cannot drift or
// be re-derived by a reader whose clock disagrees. It renders as a chip that says
// the time out loud instead of hiding it behind a pointer.
//
// The token is shaped like the disappearing-message one (ephemeral.svelte.js) —
// a markdown link the renderer strips — because that shape is already proven to
// survive the round trip through the store and the wire.

import { numLocale } from "./numerals.js";

export const TS_RE = /\[ts\]\(concord:\/\/ts\/v1\/(\d{9,12})\)/;

// stampTimestamp seals the current moment into the content. Epoch SECONDS, to
// match the ephemeral token and to keep the marker short — a message is not
// timed to the millisecond and pretending otherwise would be false precision.
export function stampTimestamp(content, nowMs = Date.now()) {
  if (!content) return content;
  if (TS_RE.test(content)) return content; // already sealed; never stack them
  return `[ts](concord://ts/v1/${Math.floor(nowMs / 1000)})${content}`;
}

// sealedAt -> epoch ms, or 0 when the message carries no seal.
export function sealedAt(content) {
  const m = content?.match(TS_RE);
  if (!m) return 0;
  const secs = Number(m[1]);
  // A seal from the far future or before Concord existed is a corrupt or
  // hostile token, not a time. Ignore it rather than rendering nonsense.
  if (!Number.isFinite(secs) || secs < 1_600_000_000 || secs > 4_100_000_000) return 0;
  return secs * 1000;
}

export function stripTimestamp(content) {
  return content ? content.replace(TS_RE, "") : content;
}

// A short label for the chip itself: the time only, because the chip sits beside
// a message whose day is already established by the feed's date divider.
export function sealShort(ms, clock = {}) {
  try {
    return new Date(ms).toLocaleTimeString(numLocale(), { hour: "2-digit", minute: "2-digit", ...clock });
  } catch {
    return "";
  }
}

// The full reading, for the hover card / tap sheet: weekday, date, and seconds,
// since a sealed time is one someone may need to quote exactly.
export function sealFull(ms, clock = {}) {
  try {
    return new Date(ms).toLocaleString(numLocale(), {
      weekday: "short",
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      ...clock,
    });
  } catch {
    return "";
  }
}

// How long ago, in words. Recomputed by the caller on a ticker so a fresh seal
// counts up while you watch it.
export function sealAgo(ms, nowMs = Date.now()) {
  const s = Math.max(0, Math.round((nowMs - ms) / 1000));
  if (s < 10) return "just now";
  if (s < 60) return `${s}s ago`;
  const m = Math.round(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.round(m / 60);
  if (h < 24) return `${h}h ago`;
  const d = Math.round(h / 24);
  return d === 1 ? "yesterday" : `${d}d ago`;
}

// shortWhen: "when did this happen", at the shortest length that is not
// ambiguous. Today is a time, yesterday says so and keeps the time, this week
// is a weekday, and anything older is a date.
//
// The inbox stamped every row with a full date — nine rows reading
// "Aug 29, 04:30 AM" for nine things that had all happened in the last half
// hour, so the date half was pure noise and the eye had to parse it nine times
// to reach the time. The channel list has always had this rule (dmWhen); this
// is that rule, in one place, with the time kept where the day is today or
// yesterday because an inbox row is about a moment rather than a day.
export function shortWhen(ms, clock = {}, now = Date.now()) {
  if (!ms) return "";
  try {
    const d = new Date(ms);
    // The feed's own clock (fmtClock): "7:15", not "07:15". A phone's message
    // sheet titled "Mira · 07:15" over a row that said "7:15" was two clocks.
    const t = d.toLocaleTimeString(numLocale(), { hour: "numeric", minute: "2-digit", ...clock });
    const days = Math.floor(
      (new Date(now).setHours(0, 0, 0, 0) - new Date(ms).setHours(0, 0, 0, 0)) / 86400000,
    );
    if (days <= 0) return t;
    if (days === 1) return `Yesterday ${t}`;
    if (days < 7) return `${d.toLocaleDateString(numLocale(), { weekday: "short" })} ${t}`;
    return d.toLocaleDateString(numLocale(), { month: "short", day: "numeric" });
  } catch {
    return "";
  }
}
