// dashboard.js — the dashboard channel's pure half (docs/CHANNEL-PANELS.md
// §12.3): whether a channel draws as a grid, who is offered a panel that
// would land in it, and the layout setting's words. Which panels are in the
// grid is the core's (DashboardPanels): it reads the roster as it is now.
import { mayCreatePanel, formatEta, statusKey } from "./panels.js";

export const DASHBOARD = "dashboard";

// The Manage Channels bit (lib/perms.js PERM.MANAGE_CHANNELS), repeated so
// this module stays free of imports beyond panels.js.
const MANAGE_CHANNELS = 1 << 2;

/** Whether a channel is set to draw as a dashboard. Only a guild's text
 *  channel can be: a view on anything else is ignored, as the core does. */
export const isDashboard = (ch) => !!ch && ch.view === DASHBOARD && (ch.type || "text") === "text" && !ch.parent;

/** Whether the grid is drawn now: a dashboard channel, and this device has
 *  not switched it to the timeline. */
export const showsGrid = (ch, timeline) => isDashboard(ch) && !timeline;

/** Whether the composer is drawn under a channel. A dashboard channel takes
 *  panels only (the core refuses a message there, from anyone), so neither
 *  its grid nor its timeline has one. */
export const showsComposer = (ch) => !isDashboard(ch);

/** The account value that remembers the timeline toggle for a channel. */
export const timelineKey = (channelId) => `dash-timeline:${channelId}`;

/** Whether this account manages the guild's channels. */
export const managesChannels = (guild) => !!guild && (!!guild.isOwner || !!((guild.myPerms || 0) & MANAGE_CHANNELS));

/** Whether "New panel" is offered from the grid itself: wherever a panel
 *  may be made at all. Every member's panels are on the grid (§11.2), and a
 *  dashboard has no composer, so the grid is where they are made. */
export const mayAddToGrid = (args = {}) => mayCreatePanel(args);

/** The layout setting's two choices, in the order shown. */
export const LAYOUTS = [
  { id: "", label: "Timeline", icon: "list", hint: "Messages in order, newest at the bottom." },
  { id: DASHBOARD, label: "Dashboard", icon: "dashboard", hint: "This channel's panels side by side. Messages stay one switch away." },
];

/** How many rows of the channel the grid does not draw: every message that
 *  is not one of its panels. Deleted rows and system notes do not count. */
export function hiddenCount(messages, channelId, gridIds) {
  const shown = new Set(gridIds || []);
  let n = 0;
  for (const m of messages || []) {
    if (!m || m.channelId !== channelId || m.deleted || m.kind === "system") continue;
    if (!shown.has(m.id)) n++;
  }
  return n;
}

const GLANCE_ORDER = { building: 0, review: 1, asked: 2, other: 3 };

/** What a phone tile shows under its row: the items in motion, at most n.
 *  Late ones first, then building, review, asked; shipped and archived
 *  never. Within a rank, by the author's ord. Each with its ETA wording. */
export function glance(items, n = 3, now = new Date()) {
  const rows = [];
  for (const r of items || []) {
    const st = statusKey(r?.item?.st);
    if (!r?.item?.t || r.item.x || st === "shipped") continue;
    const eta = formatEta(r.item.eta, r.item.st, now);
    rows.push({ key: `${r.author}:${r.slot}`, t: r.item.t, st, eta, ord: r.item.ord || 0 });
  }
  rows.sort((a, b) => (b.eta.late ? 1 : 0) - (a.eta.late ? 1 : 0) || GLANCE_ORDER[a.st] - GLANCE_ORDER[b.st] || a.ord - b.ord);
  return rows.slice(0, n);
}
