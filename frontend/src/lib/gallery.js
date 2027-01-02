// gallery.js — the pure half of a conversation's Media tab (MediaGallery.svelte).
//
// Items come from the core a page at a time (api.mediaPage: newest first,
// keyed by message id and the item's position in the body). The grid is
// virtual: every row has a fixed height for the column count, month headings
// are rows too, and only the rows near the viewport are mounted. Everything
// here is arithmetic on plain data so it can be tested without a page.

import { numLocale } from "./numerals.js";
import { fileLabel } from "./attachments.js";
import { showUnsignedMark } from "./unsigned.js";

export const KIND_PHOTO = 1;
export const KIND_VIDEO = 2;
export const KIND_FILE = 3;
export const TAB_VISUAL = 1;
export const TAB_FILES = 2;

// The core's page size, and how close to the end of what is loaded the grid
// asks for the next page (in rows).
export const PAGE = 120;
export const PREFETCH_ROWS = 6;
// The core's cap on one page (store.MediaPageMax).
export const PAGE_MAX = 2000;

export const itemKey = (it) => `${it.messageId}:${it.ord}`;

// mergePage appends a page to what is loaded, skipping anything already
// there (a page fetched again after a refresh overlaps the one before).
export function mergePage(items, page) {
  if (!page?.length) return items;
  const have = new Set(items.map(itemKey));
  const add = page.filter((it) => !have.has(itemKey(it)));
  return add.length ? items.concat(add) : items;
}

// mergeHead puts a freshly fetched first page (head, and the cursor after
// it) in front of what is loaded, for a refresh after a new message. The page
// replaces the loaded items it covers; the loaded items older than its last
// stay as they are, with the loaded list's own cursor, so a refresh neither
// cuts a long list nor refetches it. Returns { items, next }, or null when
// the page does not meet what is loaded (more new items than a page): the
// caller then fetches again as much as it had.
export function mergeHead(items, next, head, headNext) {
  if (!headNext || !head.length) return { items: head, next: "" };
  const lastKey = itemKey(head[head.length - 1]);
  const j = items.findIndex((it) => itemKey(it) === lastKey);
  if (j >= 0) return { items: head.concat(items.slice(j + 1)), next };
  const inHead = new Set(head.map(itemKey));
  if (items.every((it) => inHead.has(itemKey(it)))) return { items: head, next: headNext };
  return null;
}

// unsignedItem: the feed's "unsigned copy" mark (lib/unsigned.js), for the
// message a gallery item came in.
export function unsignedItem(it, selfFingerprint) {
  return showUnsignedMark({ unverified: it.unverified, sender: it.sender, kind: it.guest ? "guest" : "" }, selfFingerprint);
}

// withoutMessage drops every item of one message: it was deleted, hidden,
// erased or expired. The array is returned unchanged when nothing matched.
export function withoutMessage(items, messageId) {
  const out = items.filter((it) => it.messageId !== messageId);
  return out.length === items.length ? items : out;
}

// onHidden is what a hide or an unhide of one message does to an open
// gallery. A hide drops its items and links at once, and the counts in the
// header are asked for again: the core leaves hidden messages out of them.
// An unhide can bring items back anywhere, so it fetches again (refresh),
// which asks for the counts too.
export function onHidden(items, links, h) {
  if (!h.hidden) return { items, links, recount: false, refresh: true };
  return {
    items: withoutMessage(items, h.messageId),
    links: links.filter((l) => l.messageId !== h.messageId),
    recount: true,
    refresh: false,
  };
}

// liveItems drops items whose disappearing deadline (unix seconds) has
// passed: the core stops listing them, and a grid left open must too.
export function liveItems(items, nowSec) {
  const out = items.filter((it) => !(it.expires > 0 && it.expires <= nowSec));
  return out.length === items.length ? items : out;
}

// nextExpiry is the soonest deadline among the items still live, or 0.
export function nextExpiry(items, nowSec) {
  let at = 0;
  for (const it of items) if (it.expires > nowSec && (!at || it.expires < at)) at = it.expires;
  return at;
}

// monthKey buckets a send time by the reader's own calendar month.
export function monthKey(sent) {
  const d = new Date(sent);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
}

export function monthLabel(sent, now = new Date()) {
  const d = new Date(sent);
  const opts = d.getFullYear() === now.getFullYear() ? { month: "long" } : { month: "long", year: "numeric" };
  return d.toLocaleDateString(numLocale(), opts);
}

// columnsFor: three across a phone held upright, five on its side; on a
// desktop panel, as many ~110 px tiles as fit, three to six.
export function columnsFor(width, { phone = false, landscape = false } = {}) {
  if (phone) return landscape ? 5 : 3;
  return Math.max(3, Math.min(6, Math.floor((width || 0) / 110)));
}

// buildRows lays items out as rows: a heading at each new month, then that
// month's items in rows of `cols`. A row is { kind: "head", key, label } or
// { kind: "tiles", key, items }.
export function buildRows(items, cols, now = new Date()) {
  const rows = [];
  let month = "";
  let cur = null;
  for (const it of items) {
    const m = monthKey(it.sent);
    if (m !== month) {
      month = m;
      rows.push({ kind: "head", key: `h:${m}`, label: monthLabel(it.sent, now) });
      cur = null;
    }
    if (!cur || cur.items.length === cols) {
      cur = { kind: "tiles", key: `r:${itemKey(it)}`, items: [] };
      rows.push(cur);
    }
    cur.items.push(it);
  }
  return rows;
}

// layout gives each row its top offset and the grid its height. Heights are
// fixed per row kind, so this is a prefix sum and nothing is measured.
export function layout(rows, tileRowH, headH) {
  const tops = new Array(rows.length);
  let y = 0;
  for (let i = 0; i < rows.length; i++) {
    tops[i] = y;
    y += rows[i].kind === "head" ? headH : tileRowH;
  }
  return { tops, height: y };
}

// visibleRange is the half-open range of rows that intersect
// [scrollTop - overscan, scrollTop + viewH + overscan]: a binary search for
// the first, a walk for the rest.
export function visibleRange(tops, height, scrollTop, viewH, overscan = 0) {
  const n = tops.length;
  if (!n) return [0, 0];
  const lo = Math.max(0, scrollTop - overscan);
  const hi = Math.min(height, scrollTop + viewH + overscan);
  // last row whose top is <= lo
  let a = 0;
  let b = n - 1;
  while (a < b) {
    const mid = (a + b + 1) >> 1;
    if (tops[mid] <= lo) a = mid;
    else b = mid - 1;
  }
  let end = a;
  while (end < n && tops[end] < hi) end++;
  return [a, Math.max(end, a + 1)];
}

// needMore: should the grid ask for the next page? When the last mounted row
// is within PREFETCH_ROWS of the end of what is loaded, and there is a next.
export function needMore(range, rowCount, next) {
  return !!next && range[1] >= rowCount - PREFETCH_ROWS;
}

// needOlder: the viewer's half of needMore. Within VIEW_AHEAD items of the end
// of what is loaded, and there is a next page. Half a page, because a held
// arrow key walks 30 a second and the answer can wait behind the pictures.
export const VIEW_AHEAD = 60;
export function needOlder(index, count, next) {
  return !!next && index >= count - VIEW_AHEAD;
}

// seatOf is where the viewer's item sits in the list now. An item that has
// left it (deleted, hidden, expired) gives its seat to the next older one, or
// to the last there is; -1 when the list is empty. Send times are the core's
// fixed-width UTC strings, so they compare as text.
export function seatOf(items, it) {
  const k = itemKey(it);
  const i = items.findIndex((x) => itemKey(x) === k);
  if (i >= 0) return i;
  const older = items.findIndex((x) => x.sent <= it.sent);
  return older >= 0 ? older : items.length - 1;
}

// tileRatio is the placeholder's aspect ratio from the token's dimensions,
// clamped so a panorama or a receipt still reads as a tile.
export function tileRatio(it) {
  if (!(it.w > 0 && it.h > 0)) return 1;
  return Math.max(0.5, Math.min(2, it.w / it.h));
}

// ---- videos ----------------------------------------------------------------
// A tile is a film glyph and, once this device has shown the clip in this
// session, its length: the feed's player notes it from the poster rider the
// sender measured (internal/app/poster.go) or from the loaded clip.
const durations = new Map(); // blobId -> seconds
export function noteDuration(blobId, secs) {
  if (blobId && Number.isFinite(secs) && secs > 0) durations.set(blobId, secs);
}
export const durationOf = (blobId) => durations.get(blobId) || 0;
export function fmtDuration(secs) {
  if (!(secs > 0)) return "";
  const s = Math.round(secs);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const r = String(s % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${r}` : `${m}:${r}`;
}

// ---- files -----------------------------------------------------------------
export const isVoice = (it) => it.kind === KIND_FILE && /^audio\//.test(it.mime || "");

// fileSub is a file row's second line: "Voice message", or "PDF · 1.2 MB".
export function fileSub(it) {
  if (isVoice(it)) return "Voice message";
  return fileLabel(it.name, it.size) || "File";
}

// ---- fetching what is not on this device ------------------------------------
// A tile whose blob this device does not hold asks the core to fetch it, only
// while the tile is on screen and one at a time (the feed's rule for a
// picture). On a billed connection the core fetches nothing until the person
// taps the tile. States: "" not asked, "asking", "local", "metered",
// "missing" (nobody reachable has it).

// FetchQueue runs `ensure(item, allowMetered)` for queued items, `limit` at a
// time (one by default), skipping any that `stillWanted` says have left the
// screen by the time their turn comes. Once a blob is on this device,
// `decode(item)`, when given, draws what its tile shows (a thumbnail): a tile
// is "local" only once it has something to show. A step that has not
// finished in `timeoutMs` counts as "missing", which a tap retries, so no
// tile asks forever. `onState(key, state)` reports each outcome, and
// `active` is how many items are being worked on now (also published as
// globalThis.__concordMediaFetches for the end-to-end suite).
export class FetchQueue {
  constructor({ ensure, decode = null, stillWanted, onState, limit = 1, timeoutMs = 45000 }) {
    this.ensure = ensure;
    this.decode = decode;
    this.stillWanted = stillWanted;
    this.onState = onState;
    this.limit = Math.max(1, limit);
    this.timeoutMs = timeoutMs;
    this.queue = [];
    this.queued = new Set();
    this.active = 0;
    this.closed = false;
  }
  push(item, allowMetered = false) {
    const k = itemKey(item);
    if (this.queued.has(k) || this.closed) return;
    this.queued.add(k);
    // A tap goes to the front: the person is waiting for that one.
    if (allowMetered) this.queue.unshift({ item, allowMetered });
    else this.queue.push({ item, allowMetered });
    this.pump();
  }
  close() {
    this.closed = true;
    this.queue = [];
  }
  _count(d) {
    this.active += d;
    globalThis.__concordMediaFetches = (globalThis.__concordMediaFetches || 0) + d;
  }
  _timed(p) {
    let t;
    const gone = new Promise((_, rej) => (t = setTimeout(() => rej(new Error("timed out")), this.timeoutMs)));
    return Promise.race([p, gone]).finally(() => clearTimeout(t));
  }
  pump() {
    while (this.active < this.limit && this.queue.length && !this.closed) {
      const { item, allowMetered } = this.queue.shift();
      const k = itemKey(item);
      this.queued.delete(k);
      if (!allowMetered && !this.stillWanted(item)) continue;
      this._count(1);
      this._run(item, k, allowMetered).finally(() => {
        this._count(-1);
        this.pump();
      });
    }
  }
  async _run(item, k, allowMetered) {
    this.onState(k, "asking");
    let state;
    try {
      const r = await this._timed(Promise.resolve(this.ensure(item, allowMetered)));
      state = r === "metered" ? "metered" : "local";
      if (state === "local" && this.decode) await this._timed(Promise.resolve(this.decode(item)));
    } catch {
      state = "missing";
    }
    if (!this.closed) this.onState(k, state);
  }
}
