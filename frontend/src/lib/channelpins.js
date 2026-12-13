// channelpins.js — the sidebar's Pinned section: guild channels the user keeps
// at the top, in an order the user picked, from any guild.
//
// A pin is the same private record a pinned chat is (lib/chatlist.js): the
// backend's chat-prefs map { [channelId]: { p, k, pa, ... } }, held in the
// encrypted store and synced only between this account's OWN devices over the
// Notes self-group (internal/app/chatprefs.go). Nothing here is ever sent to
// another person or written into guild state. Pure functions; no state.

import { own } from "./lookup.js";

export const MAX_CHANNEL_PINS = 12; // internal/app MaxPinnedChannels

const rec = (prefs, id) => own(prefs, id) || null;
export const isChannelPinned = (prefs, id) => !!rec(prefs, id)?.p;

// A channel the sidebar lists, so one a pin may name: a guild's (not a DM's),
// and not a thread, which belongs to its forum.
const listable = (g, c) => g && g.kind !== "dm" && c && !c.parent && c.type !== "thread";

/**
 * The live pins in order: [{ g, c }], by order key, ties by channel id. A pin
 * whose channel is gone (deleted, or a guild left) is simply not here.
 */
export function pinnedChannels(guilds, prefs) {
  const out = [];
  for (const g of guilds || []) {
    if (!g || g.kind === "dm") continue;
    for (const c of g.channels || []) {
      if (listable(g, c) && isChannelPinned(prefs, c.id)) out.push({ g, c });
    }
  }
  out.sort((a, b) => {
    const d = (rec(prefs, a.c.id).k || 0) - (rec(prefs, b.c.id).k || 0);
    return d || (a.c.id < b.c.id ? -1 : a.c.id > b.c.id ? 1 : 0);
  });
  return out;
}

/** Whether one more channel can be pinned, and what to say when not. */
export function canPinChannel(pins, max = MAX_CHANNEL_PINS) {
  if (pins.length < max) return { ok: true, message: "" };
  return { ok: false, message: `You can pin up to ${max} channels. Unpin one to pin another.` };
}

/** The pinned ids after moving id one step (-1 up, +1 down). */
export function movePinned(pins, id, dir) {
  const ids = pins.map((p) => p.c.id);
  const i = ids.indexOf(id);
  const j = i + dir;
  if (i < 0 || j < 0 || j >= ids.length) return ids;
  [ids[i], ids[j]] = [ids[j], ids[i]];
  return ids;
}

/**
 * The pinned ids after a drag: id lands before the pin `beforeId` (or last,
 * when beforeId is empty). Null when nothing would move, so a drop on its own
 * slot costs no write.
 */
export function dropPinned(pins, id, beforeId) {
  const ids = pins.map((p) => p.c.id);
  const from = ids.indexOf(id);
  if (from < 0 || id === beforeId) return null;
  const rest = ids.filter((x) => x !== id);
  const at = beforeId ? rest.indexOf(beforeId) : rest.length;
  if (at < 0) return null;
  rest.splice(at, 0, id);
  return rest.every((x, i) => x === ids[i]) ? null : rest;
}

/**
 * Whether the rows should say which guild each pin is in: only when some pin
 * is from a guild other than the one in view. Pins from just the guild you are
 * looking at need no mark.
 */
export function marksGuilds(pins, viewedGuildId) {
  return pins.some((p) => p.g.id !== viewedGuildId);
}
