// dashview.svelte.js — this device's toggle between a dashboard channel's
// grid and its timeline (docs/CHANNEL-PANELS.md §12.3). The channel's view
// is shared; whether YOU are looking at the timeline right now is yours, and
// is remembered per channel in the account store, like a panel card's fold.
import { acct } from "./pagestore.js";
import { timelineKey, showsGrid } from "./dashboard.js";

// Bumped on every change, so a reader re-runs; the values live in acct.
const dv = $state({ v: 0 });

/** Whether this device shows the timeline of a dashboard channel. */
export function wantsTimeline(channelId) {
  void dv.v;
  return !!channelId && acct.getItem(timelineKey(channelId)) === "1";
}

/** Switch a dashboard channel between grid (false) and timeline (true). */
export function setTimeline(channelId, on) {
  if (!channelId) return;
  if (on) acct.setItem(timelineKey(channelId), "1");
  else acct.removeItem(timelineKey(channelId));
  dv.v++;
}

/** Whether the grid is what is drawn for this channel now. */
export const gridShown = (ch) => !!ch && showsGrid(ch, wantsTimeline(ch.id));
