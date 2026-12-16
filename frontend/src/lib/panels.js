// panels.js — the pure half of the status panel card (docs/CHANNEL-PANELS.md
// §5, §14): grouping, release order, ETA wording, string cleaning and the
// anchor test; who is offered "New panel". No DOM; the one piece of state is
// the first-item hand-off at the end.

export const PANEL_MARKER = "[panel](concord://panel/v1)";

/** Whether a message row is a panel anchor by its shape (the core decides
 *  for certain: an unverified row is not one). */
export const isPanelAnchor = (m) =>
  !!m && !m.deleted && !m.kind && typeof m.content === "string" && m.content.endsWith(PANEL_MARKER);

/** The four statuses, in the order work moves. */
export const STATUSES = ["asked", "building", "review", "shipped"];
export const STATUS_LABEL = { asked: "Asked", building: "Building", review: "Review", shipped: "Shipped", other: "Other" };

/** The status an item is grouped under: one of the four, or "other". */
export const statusKey = (st) => (STATUSES.includes(st) ? st : "other");

/** Drop control and format characters (bidi controls, zero-width), trim and
 *  cut to max characters. The core cleans already; this is the second wall. */
export function cleanText(s, max = 120) {
  if (typeof s !== "string") return "";
  const out = s.replace(/[\u0000-\u001f\u007f-\u009f­؜᠎​-‏‪-‮⁠-⁤⁦-⁯﻿￹-￻]/g, "").trim();
  const chars = Array.from(out);
  return chars.length > max ? chars.slice(0, max).join("").trim() : out;
}

/** Compare two release labels as versions: "0.70.x" before "0.71", numbers
 *  numerically, an empty label last. */
export function compareRelease(a, b) {
  if (!a && !b) return 0;
  if (!a) return 1;
  if (!b) return -1;
  const pa = a.split(/[.\-\s]+/);
  const pb = b.split(/[.\-\s]+/);
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const x = pa[i];
    const y = pb[i];
    if (x === undefined) return -1;
    if (y === undefined) return 1;
    const nx = /^\d+$/.test(x) ? Number(x) : NaN;
    const ny = /^\d+$/.test(y) ? Number(y) : NaN;
    if (!Number.isNaN(nx) && !Number.isNaN(ny)) {
      if (nx !== ny) return nx - ny;
    } else if (!Number.isNaN(nx)) {
      return -1;
    } else if (!Number.isNaN(ny)) {
      return 1;
    } else if (x !== y) {
      return x < y ? -1 : 1;
    }
  }
  return 0;
}

const byOrd = (a, b) =>
  (a.item.ord || 0) - (b.item.ord || 0) || (a.author < b.author ? -1 : a.author > b.author ? 1 : 0) || a.slot - b.slot;

/** Group items for the card. by "status": the four statuses in order, then
 *  Other; by "release": releases in version order, then Unscheduled. Archived
 *  items are left out unless showArchived. Empty groups are not returned. */
export function groupItems(items, by = "status", showArchived = false) {
  const live = (items || []).filter((x) => showArchived || !x.item.x);
  const groups = new Map();
  if (by === "release") {
    for (const x of live) {
      const k = x.item.rel || "";
      if (!groups.has(k)) groups.set(k, []);
      groups.get(k).push(x);
    }
    return [...groups.keys()]
      .sort(compareRelease)
      .map((k) => {
        const rows = groups.get(k).sort(byOrd);
        return { key: k || "~", label: k || "Unscheduled", status: null, rows, done: rows.every((r) => r.item.st === "shipped") };
      });
  }
  for (const k of [...STATUSES, "other"]) groups.set(k, []);
  for (const x of live) groups.get(statusKey(x.item.st)).push(x);
  return [...groups.entries()]
    .filter(([, rows]) => rows.length)
    .map(([k, rows]) => ({ key: k, label: STATUS_LABEL[k], status: k, rows: rows.sort(byOrd), done: k === "shipped" }));
}

/** Counts per status, for the progress strip: { asked, building, review, shipped, other, total }. */
export function statusCounts(items) {
  const c = { asked: 0, building: 0, review: 0, shipped: 0, other: 0, total: 0 };
  for (const x of items || []) {
    if (x.item.x) continue;
    c[statusKey(x.item.st)]++;
    c.total++;
  }
  return c;
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

/** An ETA as the card shows it: "3d" within a week ahead, "today", "Dec 20"
 *  otherwise; late is true when the date has passed and the item is not
 *  shipped. now is a Date (local time). */
export function formatEta(eta, st, now = new Date()) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(eta || "");
  if (!m) return { text: "", late: false };
  const day = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const days = Math.round((day - today) / 86400000);
  const late = days < 0 && st !== "shipped";
  let text;
  if (days === 0) text = "today";
  else if (days > 0 && days < 7) text = `${days}d`;
  else text = `${MONTHS[day.getMonth()]} ${day.getDate()}` + (day.getFullYear() !== today.getFullYear() ? ` ’${String(day.getFullYear()).slice(2)}` : "");
  return { text, late };
}

/** A link the card may follow: a message link (jumped to) or an https URL
 *  (opened as every external link is). Anything else is no link. */
export function panelLink(l) {
  if (typeof l !== "string" || !l || l.length > 300) return null;
  const msg = /^concord:\/\/msg\/([0-9a-f]{1,64})\/([0-9a-f]{1,64})$/.exec(l);
  if (msg) return { kind: "msg", channelId: msg[1], messageId: msg[2] };
  if (/^https:\/\/[^\s"<>\\`]+$/.test(l)) return { kind: "url", href: l };
  return null;
}

/** "4m", "3h", "2d" since a unix-ms time; never negative. */
export function ago(ms, now = Date.now()) {
  const s = Math.max(0, Math.floor((now - ms) / 1000));
  if (s < 60) return "now";
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

// The Manage Messages bit (lib/perms.js PERM.MANAGE_MESSAGES), repeated here
// so this module stays free of imports.
const MANAGE_MESSAGES = 1 << 1;
const MANAGE_CHANNELS = 1 << 2;

/** Whether "New panel" is offered in a channel. A panel's anchor is an
 *  ordinary message, so the rule is the posting rule the core keeps in
 *  SendMessage (and the composer explains): a member of the guild, not muted,
 *  in a channel it may post in, not a closed post, not an announcement
 *  channel without moderation rights, not a mirror-only channel. A
 *  bot-marked account is never offered it; the core refuses it anyway
 *  (docs/CHANNEL-PANELS.md §4, §7). This is presentation, not the gate. */
export function mayCreatePanel({ guild, channel, bot = false, now = Date.now() / 1000, mirrorNote = "" } = {}) {
  if (!guild || !channel || bot) return false;
  if (guild.evicted) return false;
  const type = channel.type || "text";
  if (type === "forum" || type === "voice") return false;
  if (channel.readOnly || channel.hidden) return false;
  if (channel.parent && channel.locked) return false;
  if ((Number(guild.myMutedUntil) || 0) > now) return false;
  if (type === "announcement") {
    const p = guild.myPerms || 0;
    if (!guild.isOwner && !(p & MANAGE_MESSAGES) && !(p & MANAGE_CHANNELS)) return false;
  }
  if (mirrorNote) return false;
  return true;
}

/** Whether a new panel is pinned as the channel's sticky card right after
 *  it is made: the pin gate every receiver applies (mayPin), anyone in a DM
 *  or group, Manage Messages in a guild. Otherwise it sits inline. */
export const mayPinPanel = (guild) =>
  !!guild && (!!guild.kind || !!guild.isOwner || !!((guild.myPerms || 0) & MANAGE_MESSAGES));

// The hand-off from "New panel" to the card that shows it: the next card to
// load this panel, in the place it will be shown, opens its add form. One
// slot, taken once; nothing else reads it.
// A card that loaded before the hand-off was made hears of it through
// onFirstItem.
let addFirst = null;
const firstListeners = new Set();
export function requestFirstItem(panelId, pinned) {
  addFirst = panelId ? { panelId, pinned: !!pinned } : null;
  for (const fn of [...firstListeners]) fn(panelId);
}
export function onFirstItem(fn) {
  firstListeners.add(fn);
  return () => firstListeners.delete(fn);
}
// A dashboard tile (any) takes it whether or not the panel was pinned: the
// grid is where the panel is shown, whichever card would draw it elsewhere.
export function takeFirstItem(panelId, inline, any = false) {
  if (!addFirst || addFirst.panelId !== panelId || (!any && addFirst.pinned === !!inline)) return false;
  addFirst = null;
  return true;
}

// ---- the picture behind a row ---------------------------------------------
//
// A row's link may point at a message (concord://msg/<channel>/<message>).
// The row's detail shows the first pictures that message carries, so "the
// fix" can be looked at where the item is tracked. Nothing is added to the
// item: the pictures are the linked message's own attachments, read from this
// device's copy of it.

// How many of the linked message's pictures the detail shows.
export const MAX_LINK_PICTURES = 2;

// How far back the detail looks for the linked message when it is not in the
// newest page: this many older pages, of this size.
export const LINK_LOOKBACK_PAGES = 4;
export const LINK_PAGE = 100;

// linkedPictures decides what the detail shows for a linked message.
//   known   whether this account holds the link's channel at all
//   found   whether the message was found on this device
//   msg     the message, when found
//   images  its image tokens (lib/attachments.js parseAttachTokens)
// Returns { state, images, note }. state is "pictures", "none" (found, no
// pictures: nothing to say), or one of the quiet cases, each with its own
// sentence: "noaccess", "missing", "deleted".
export function linkedPictures({ known, found, msg, images }) {
  if (!known) return { state: "noaccess", images: [], note: "The linked message is in a channel you are not in." };
  if (!found || !msg) return { state: "missing", images: [], note: "The linked message is not on this device yet." };
  if (msg.deleted) return { state: "deleted", images: [], note: "The linked message was deleted." };
  const shown = (images || []).filter((t) => t && t.blobId).slice(0, MAX_LINK_PICTURES);
  if (!shown.length) return { state: "none", images: [], note: "" };
  return { state: "pictures", images: shown, note: "", more: Math.max(0, (images || []).length - shown.length) };
}

// shippedLine is the header's summary in words: "2 of 8 shipped". An empty
// panel says nothing here; its body does.
export function shippedLine(counts) {
  const total = counts?.total || 0;
  if (!total) return "";
  return `${counts.shipped || 0} of ${total} shipped`;
}

// countsTitle spells the counts out for a tooltip: "3 asked · 2 building".
export function countsTitle(counts) {
  const parts = [];
  for (const k of [...STATUSES, "other"]) if (counts?.[k]) parts.push(`${counts[k]} ${STATUS_LABEL[k].toLowerCase()}`);
  return parts.join(" · ");
}
