// digest.js — the Inbox's "Since you were away" summary, computed from what
// this device already knows.
//
// Coming back to a busy guild after a night away means opening every channel to
// find out whether any of it was for you. The card answers that in one place: how
// long you were gone, what is unread and where, and — first, because it is the
// only part most people need — the messages that named you or said one of your
// own alert words.
//
// Every input is local: the unread counts the sidebar already keeps, the inbox
// entries the local query already produced, and the guild's own channel list.
// Nothing here asks the network anything, and nothing here is written down.
//
// Pure functions, so the boundary rule — the thing most likely to be subtly
// wrong — is testable without a browser.

// How long "away" has to be before a summary is worth interrupting for. Four
// hours is roughly "you slept, or you had a working day": short enough to catch
// an overnight, long enough that switching guilds during a conversation never
// produces one.
export const CATCH_UP_HOURS = 4;

// The card is a summary, not a second feed. Past this many highlights it stops
// listing and starts counting, because a list of forty things is the problem the
// card exists to solve.
export const MAX_HIGHLIGHTS = 5;

// awayLongEnough is the whole gate. lastSeenMs of 0 — a guild this device has
// never read — is deliberately NOT long enough: an empty history is not an
// absence, and greeting someone's first visit with "you were away for 56 years"
// is the kind of thing that happens when a zero is treated as a date.
export function awayLongEnough(lastSeenMs, nowMs, hours = CATCH_UP_HOURS) {
  if (!lastSeenMs || lastSeenMs <= 0) return false;
  if (!nowMs || nowMs < lastSeenMs) return false;
  return nowMs - lastSeenMs >= hours * 3600_000;
}

// humanAway is the phrase the heading uses. Rounded down and never more precise
// than the unit above it: "2 days" rather than "2 days, 7 hours", because the
// number is scene-setting and the detail is in the rows below.
export function humanAway(ms) {
  const mins = Math.floor(Math.max(0, ms) / 60000);
  if (mins < 60) return `${mins} minute${mins === 1 ? "" : "s"}`;
  const hours = Math.floor(mins / 60);
  if (hours < 48) return `${hours} hour${hours === 1 ? "" : "s"}`;
  const days = Math.floor(hours / 24);
  if (days < 14) return `${days} days`;
  const weeks = Math.floor(days / 7);
  if (weeks < 9) return `${weeks} weeks`;
  const months = Math.floor(days / 30);
  return months < 24 ? `${months} months` : `${Math.floor(days / 365)} years`;
}

// shortAway is the same span in the form a header's meta line has room for:
// "9h", "2d", "3w". One unit, rounded down, like humanAway.
export function shortAway(ms) {
  const mins = Math.floor(Math.max(0, ms) / 60000);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 48) return `${hours}h`;
  const days = Math.floor(hours / 24);
  if (days < 14) return `${days}d`;
  const weeks = Math.floor(days / 7);
  if (weeks < 9) return `${weeks}w`;
  const months = Math.floor(days / 30);
  return months < 24 ? `${months}mo` : `${Math.floor(days / 365)}y`;
}

// guildLastSeen: when this device last read anything in a guild, taken from the
// read marks the sidebar already keeps. Deriving it rather than storing a second
// "last visited" timestamp means there is only one thing to keep true, and it is
// already kept true by the act of reading.
export function guildLastSeen(guild, lastRead) {
  let newest = 0;
  for (const c of guild?.channels || []) {
    const t = Date.parse(lastRead?.[c.id] || "");
    if (Number.isFinite(t) && t > newest) newest = t;
  }
  return newest;
}

// buildDigest assembles the card. `entries` are inbox entries (any guild); only
// the ones for this guild, newer than the mark, are kept.
//
// A channel with a level of "none" is excluded from both halves: the person
// silenced it, and a card that reports it anyway is the app arguing with a
// setting.
export function buildDigest({ guild, unread, entries, sinceMs, nowMs, muted }) {
  const isMuted = muted || (() => false);
  const channels = [];
  let total = 0;
  let mentions = 0;
  for (const c of guild?.channels || []) {
    if (isMuted(c.id)) continue;
    const u = unread?.[c.id];
    if (!u?.count) continue;
    // The kind travels with the row. A forum POST is a channel with a parent,
    // so the chip row was printing "# Can we get a dark-mode toggle that is not
    // tied to the system the" beside "# general" — the wrong glyph, saying
    // "channel" about a thread, at eight times the width of its neighbours.
    channels.push({
      id: c.id,
      name: c.name,
      type: c.type || "text",
      count: u.count,
      mentions: u.mentions || 0,
    });
    total += u.count;
    mentions += u.mentions || 0;
  }
  // Busiest first: the reason to show counts at all is to say where to go, and
  // the alphabet does not know.
  channels.sort((a, b) => b.mentions - a.mentions || b.count - a.count);

  const highlights = (entries || [])
    .filter((e) => e.guildId === guild?.id && e.at > sinceMs && !isMuted(e.channelId))
    .slice(0, MAX_HIGHLIGHTS);

  return {
    guildId: guild?.id || "",
    awayMs: Math.max(0, (nowMs || 0) - (sinceMs || 0)),
    total,
    mentions,
    channels,
    highlights,
    // moreHighlights is what the list could not fit, so the card can say so
    // rather than silently truncating.
    moreHighlights: Math.max(
      0,
      (entries || []).filter((e) => e.guildId === guild?.id && e.at > sinceMs && !isMuted(e.channelId))
        .length - highlights.length,
    ),
  };
}

// worthShowing keeps the card off the screen when it would have nothing to say.
// An empty summary is worse than no summary: it costs a scroll position and
// tells you something you could already see.
export const worthShowing = (d) => !!d && (d.total > 0 || d.highlights.length > 0);

// A guild summary's items, as keys: "m:" and a message id for each highlight
// it lists, "c:" and a channel id for each channel chip. Visiting is tracked by key so that a
// digest rebuilt when the inbox lands keeps the ticks of the one before it.
export const digestKeys = (d) => [
  ...(d?.highlights || []).map((e) => `m:${e.messageId}`),
  ...(d?.channels || []).map((c) => `c:${c.id}`),
];

// allVisited: every item a guild's summary lists has been visited, which is
// when it goes away by itself. Only what it LISTS counts — a highlight that has
// dropped out of the inbox no longer holds it open — and a summary with nothing
// listed is never "all visited", because it was never shown.
export function allVisited(d, seen) {
  const keys = digestKeys(d);
  return keys.length > 0 && keys.every((k) => seen?.has(k));
}

// chipChannels: the channels a guild's group offers as chips. A channel with
// something aimed at you is already in the list as that message's row, and the
// row says which channel it is, so a chip for it would be the same place twice.
// Only what the group actually lists as a row counts (`listed`, message ids):
// a highlight the list is not showing leaves its channel a chip, so there is
// always a way to visit it.
export function chipChannels(d, listed) {
  const taken = new Set();
  for (const e of d?.highlights || []) {
    if (!listed || listed.has(e.messageId)) taken.add(e.channelId);
  }
  return (d?.channels || []).filter((c) => !taken.has(c.id));
}

// groupInbox turns the inbox's entries and the away summaries into the one
// list the Inbox draws: a group per guild (or per direct conversation), each
// entry in exactly one group and exactly once.
//
// A group's place in the list is its newest entry, or the moment its away
// summary was taken if that is later: what you came back to sits above older
// activity, and something that arrives while you are looking goes above both.
// Entries keep the order they came in (newest first) inside their group.
export function groupInbox(entries, catchUps = []) {
  const groups = new Map();
  const seen = new Set();
  const group = (key, guildId) => {
    let g = groups.get(key);
    if (!g) groups.set(key, (g = { key, guildId, entries: [], catchUp: null, at: 0 }));
    return g;
  };
  for (const e of entries || []) {
    if (!e?.messageId || seen.has(e.messageId)) continue;
    seen.add(e.messageId);
    const g = group(e.guildId || `c:${e.channelId}`, e.guildId || "");
    g.entries.push(e);
    if (e.at > g.at) g.at = e.at;
  }
  for (const c of catchUps || []) {
    if (!c?.guildId) continue;
    const g = group(c.guildId, c.guildId);
    g.catchUp = c;
    if ((c.at || 0) > g.at) g.at = c.at;
  }
  // Array.prototype.sort is stable: groups that tie keep arrival order.
  return [...groups.values()].sort((a, b) => b.at - a.at);
}

// ---- cleared entries -------------------------------------------------------
//
// Clearing an entry says "I have dealt with this one" without reading its
// whole channel. It is a list of message ids kept on this device: the core's
// unread flag is two timestamps and cannot single out one message.

// How many cleared ids are kept. The inbox query returns fifty entries, and an
// id that is no longer among them has nothing left to hide.
export const MAX_CLEARED = 200;

// applyCleared: the entries with a cleared one no longer unread, and how many
// are still unread after that. Entries are copied only when they change.
export function applyCleared(entries, cleared) {
  let unread = 0;
  const out = (entries || []).map((e) => {
    if (!e.unread) return e;
    if (cleared?.has(e.messageId)) return { ...e, unread: false };
    unread++;
    return e;
  });
  return { entries: out, unread };
}

// pruneCleared drops ids the inbox no longer lists, newest kept, so the list
// cannot grow without bound. `ids` is oldest first.
export function pruneCleared(ids, entries, max = MAX_CLEARED) {
  const listed = new Set((entries || []).map((e) => e.messageId));
  const kept = (ids || []).filter((id) => listed.has(id));
  return kept.slice(Math.max(0, kept.length - max));
}

// splitInbox: what still wants you, and what is history. An entry is fresh
// while it is unread; everything else is "Earlier". Order is kept in both.
export function splitInbox(entries) {
  const fresh = [];
  const earlier = [];
  for (const e of entries || []) (e.unread ? fresh : earlier).push(e);
  return { fresh, earlier };
}

// stepSelection: the row j or k lands on. `ids` is the list in display order;
// with nothing selected (or a selection that has left the list) j takes the
// first row and k the last. It stops at the ends rather than wrapping: holding
// j should arrive at the bottom, not start again.
export function stepSelection(ids, current, dir) {
  if (!ids?.length) return "";
  const at = ids.indexOf(current);
  if (at < 0) return dir > 0 ? ids[0] : ids[ids.length - 1];
  return ids[Math.min(ids.length - 1, Math.max(0, at + dir))];
}

// afterClear: where the selection goes when the selected row is cleared and
// leaves its place: the row that was under it, else the one above.
export function afterClear(ids, current) {
  const at = (ids || []).indexOf(current);
  if (at < 0) return "";
  return ids[at + 1] || ids[at - 1] || "";
}

// swipeOutcome decides a horizontal swipe on release, with the numbers the
// app's sheets use (lib/sheet.js): gone past a third of the row (capped at
// 120px) or flung faster than 0.6 px/ms toward the clearing side, otherwise
// it springs back. `dx` is the distance travelled toward the clearing side
// (never negative), `v` the velocity that way in px/ms.
export function swipeOutcome(dx, v, width) {
  const threshold = Math.min(120, (width || 0) * 0.33);
  return dx > 0 && (dx >= threshold || v >= 0.6) ? "clear" : "back";
}
