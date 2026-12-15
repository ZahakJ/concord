// msgpick.svelte.js: picking several messages at once (long-press or
// right-click a message -> Select, then tap more). One selection, in one
// channel, at a time; the bar that acts on it is SelectBar.svelte, which the
// composer swaps itself out for while a pick is on.
import { rangeBetween, pickable } from "./pickrange.js";

// sel: id -> the message as it was picked (the feed may have scrolled it out).
export const pick = $state({ on: false, channelId: "", sel: {}, anchor: "" });

// The messages the feed draws as rows, oldest first (MessageList keeps it
// current). Plain, not $state: only read at the moment of a shift-click.
export const pickFeed = { list: [] };

export const pickCount = () => Object.keys(pick.sel).length;

export function startPick(m) {
  if (!pickable(m)) return;
  pick.on = true;
  pick.channelId = m.channelId;
  pick.sel = { [m.id]: m };
  pick.anchor = m.id;
}

// A long-press or right-click while picking only ever ticks: a long hold
// that the platform also reports as a click (or a touch laptop that fires
// both) must not tick and untick the same row.
export function addPick(m) {
  if (!pickable(m)) return;
  pick.sel[m.id] = m;
  pick.anchor = m.id;
}

export function togglePick(m) {
  if (!pickable(m)) return;
  if (pick.sel[m.id]) delete pick.sel[m.id];
  else pick.sel[m.id] = m;
  pick.anchor = m.id;
  if (!pickCount()) endPick(); // the last tick off leaves select mode, as everywhere
}

// Shift-click: everything between the last pick and this one, among the rows
// the feed actually draws.
export function rangePick(m, feed = pickFeed.list) {
  const byId = new Map(feed.map((x) => [x.id, x]));
  for (const id of rangeBetween(feed.map((x) => x.id), pick.anchor, m.id)) {
    const x = byId.get(id) || (id === m.id ? m : null);
    if (pickable(x)) pick.sel[id] = x;
  }
  if (pickable(m)) pick.anchor = m.id;
}

export function endPick() {
  pick.on = false;
  pick.channelId = "";
  pick.sel = {};
  pick.anchor = "";
}
