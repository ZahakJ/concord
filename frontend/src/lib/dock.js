// dock.js — the phone composer's dock: which panel owns the space under the
// composer, how tall that space is, and when the keyboard has finished arriving.
//
// On a phone, "+" and the emoji button no longer raise sheets over the
// conversation. Each opens a panel exactly where the keyboard would be and
// exactly as tall, so the composer does not move when one replaces the other.
// ComposerDock.svelte draws it; this file holds the rules and nothing that
// touches the DOM, so every one of them can be tested on its own
// (dock.test.mjs).

// ---- the state machine ----
//
// States: "none" (nothing under the composer), "keyboard" (the IME), the two
// Attach pages, the two Express tabs, and the Express search strips, which sit
// ABOVE the keyboard rather than in its place. "sticker" is reserved for a
// third Express tab and behaves as "gif" until one exists.
export const PANELS = ["attach", "attach.more", "emoji", "gif", "sticker", "emoji.search", "gif.search"];
const PANEL_SET = new Set(PANELS);

export const isPanel = (s) => PANEL_SET.has(s);
export const isSearch = (s) => s === "emoji.search" || s === "gif.search";
export const isAttach = (s) => s === "attach" || s === "attach.more";
export const isExpress = (s) => isPanel(s) && !isAttach(s);
// The Express tab a state shows: "emoji" or "gif" ("sticker" reads as gif).
export const expressTab = (s) => (s === "gif" || s === "gif.search" || s === "sticker" ? "gif" : "emoji");
// Whether the software keyboard should be up in this state. A search strip
// types into its own field, so the IME is up there too.
export const wantsKeyboard = (s) => s === "keyboard" || isSearch(s);

// next(state, event, ctx) is the whole machine; anything not listed leaves the
// state as it is. ctx.lastExpress is the Express tab used last ("emoji" or
// "gif"), which the emoji button reopens.
//
// Events: tapField, kbHidden, tapPlus, tapEmoji, tapMore, tapPhotosBack,
// tabEmoji, tabGif, openGif, tapSearch, searchBack, systemBack, openModal, reset, send,
// pick.
export function next(state, ev, ctx = {}) {
  const s = state === "sticker" ? "gif" : PANEL_SET.has(state) || state === "keyboard" ? state : "none";
  const last = ctx.lastExpress === "gif" ? "gif" : "emoji";
  switch (ev) {
    case "tapField":
      // The field takes the keyboard back from any panel, search included.
      return "keyboard";
    case "kbHidden":
      // The IME went away by itself (its own back key, a hardware keyboard).
      // In a search strip that is the strip's back; elsewhere nothing changes,
      // because a panel already owns the dock.
      if (s === "keyboard") return "none";
      if (isSearch(s)) return s.slice(0, -".search".length);
      return s;
    case "tapPlus":
      return isAttach(s) ? "none" : "attach";
    case "tapEmoji":
      // While Express is open the button is a keyboard glyph.
      if (isExpress(s)) return "keyboard";
      return last;
    case "tapMore":
      return s === "attach" ? "attach.more" : s;
    case "tapPhotosBack":
      return s === "attach.more" ? "attach" : s;
    case "openGif":
      // The More page's GIF tile: straight to the GIF tab, from anywhere.
      return "gif";
    case "tabGif":
      return s === "emoji" ? "gif" : s;
    case "tabEmoji":
      return s === "gif" ? "emoji" : s;
    case "tapSearch":
      return s === "emoji" || s === "gif" ? `${s}.search` : s;
    case "searchBack":
      return isSearch(s) ? s.slice(0, -".search".length) : s;
    case "systemBack":
      if (isSearch(s)) return s.slice(0, -".search".length);
      return isPanel(s) || s === "keyboard" ? "none" : s;
    case "openModal":
      return isPanel(s) ? "none" : s;
    case "reset":
      // Channel switch, app lock, screen share: every handle is dropped.
      return "none";
    case "send":
    case "pick":
      // Sending never changes the state, as a keyboard stays up after a send.
      return s;
    default:
      return s;
  }
}

// ---- panel height ----
//
// The panel is as tall as the keyboard was the last time it was up in this
// orientation, so the swap between them is invisible. Before any keyboard has
// been seen there is a default, and every answer is clamped so a panel never
// takes more than about half the screen.
export const KB_MIN = 120; // anything shorter is a toolbar or a hardware keyboard's strip
export const KB_KEYS = { portrait: "concord.kbH.portrait", landscape: "concord.kbH.landscape" };
export const TABLET_MAX = 360;

const clamp = (lo, v, hi) => Math.max(lo, Math.min(v, hi));

export const orientationOf = (vw, vh) => (vw > vh ? "landscape" : "portrait");

// panelHeight({ vw, vh, lastKb }) in CSS px. lastKb is { portrait, landscape },
// either missing when not yet seen.
export function panelHeight({ vw, vh, lastKb = {} }) {
  const o = orientationOf(vw, vh);
  if (vh < 500) {
    // Compact landscape: one or two rows of the grid at 6 to 8 columns.
    return Math.round(clamp(160, lastKb.landscape || 200, 0.5 * vh));
  }
  const cap = (vh < 640 ? 0.46 : 0.5) * vh;
  const kb = lastKb[o] || Math.min(320, 0.42 * vh);
  let h = clamp(240, kb, cap);
  // A tablet (smallest side 600 or more) keeps the panel modest.
  if (Math.min(vw, vh) >= 600) h = Math.min(h, TABLET_MAX);
  return Math.round(h);
}

// readKb / noteKb keep lastKb in storage (localStorage in the app).
export function readKb(storage) {
  const out = {};
  for (const [o, k] of Object.entries(KB_KEYS)) {
    try {
      const n = Number(storage?.getItem(k));
      if (Number.isFinite(n) && n > KB_MIN && n < 2000) out[o] = Math.round(n);
    } catch {
      /* storage blocked */
    }
  }
  return out;
}
export function noteKb(storage, kb, orientation) {
  if (!(kb > KB_MIN) || !KB_KEYS[orientation]) return false;
  try {
    storage?.setItem(KB_KEYS[orientation], String(Math.round(kb)));
    return true;
  } catch {
    return false;
  }
}

// ---- the keyboard settling ----
//
// Going from a panel back to the keyboard, the panel stays mounted until the
// keyboard has arrived: two equal pushes of its height in a row, a height that
// has not moved for QUIET_MS, or SETTLE_MS after the request, whichever is
// first. Unmounting earlier would show the conversation through the gap for a
// frame. (A page cannot always see two equal pushes: writing the same value
// twice changes nothing it can observe, hence the quiet rule.)
export const SETTLE_MS = 300;
export const QUIET_MS = 100;

// kbSettled(samples, since, now): samples are { t, kb } pushes in order.
export function kbSettled(samples, since, now) {
  if (now - since >= SETTLE_MS) return true;
  const after = samples.filter((x) => x.t >= since);
  if (!after.length) return false;
  const b = after[after.length - 1];
  if (b.kb <= KB_MIN) return false;
  if (now - b.t >= QUIET_MS) return true;
  const a = after[after.length - 2];
  return !!a && a.kb === b.kb;
}

// ---- the search strip ----
//
// Express search types into the panel's own field, so the keyboard is up and
// the panel shrinks to a strip directly above it: the search row (48) and one
// row of results (56 for emoji, 96 for GIFs). On a cramped screen the results
// take the row's place.
export const SEARCH_ROW = 48;
export const STRIP_RESULTS = { emoji: 56, gif: 96 };
export function stripHeight(tab, cramped = false) {
  const r = STRIP_RESULTS[tab === "gif" ? "gif" : "emoji"];
  return cramped ? r : SEARCH_ROW + r;
}

// ---- the grid ----
//
// Square cells about 96 wide with 2 gutters: 4 columns on a 411 phone, 3 below
// 390, more in landscape.
export function gridColumns(width) {
  return Math.max(3, Math.floor((Math.max(0, width) + 2) / 98));
}
