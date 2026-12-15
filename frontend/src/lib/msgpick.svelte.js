// msgpick.svelte.js: picking several messages at once (long-press or
// right-click a message -> Select, then tap more). One selection, in one
// channel, at a time; the bar that acts on it is SelectBar.svelte, which the
// composer swaps itself out for while a pick is on.
import { rangeBetween } from "./pickrange.js";

// sel: id -> the message as it was picked (the feed may have scrolled it out).
export const pick = $state({ on: false, channelId: "", sel: {}, anchor: "" });

export const pickCount = () => Object.keys(pick.sel).length;

export function startPick(m) {
  pick.on = true;
  pick.channelId = m.channelId;
  pick.sel = { [m.id]: m };
  pick.anchor = m.id;
}

export function togglePick(m) {
  if (pick.sel[m.id]) delete pick.sel[m.id];
  else pick.sel[m.id] = m;
  pick.anchor = m.id;
  if (!pickCount()) endPick(); // the last tick off leaves select mode, as everywhere
}

// Shift-click: everything between the last pick and this one. `feed` is the
// loaded messages, oldest first.
export function rangePick(m, feed) {
  const byId = new Map(feed.map((x) => [x.id, x]));
  for (const id of rangeBetween(feed.map((x) => x.id), pick.anchor, m.id)) {
    const x = byId.get(id) || (id === m.id ? m : null);
    if (x && !x.deleted) pick.sel[id] = x;
  }
  pick.anchor = m.id;
}

export function endPick() {
  pick.on = false;
  pick.channelId = "";
  pick.sel = {};
  pick.anchor = "";
}
