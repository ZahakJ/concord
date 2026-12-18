// mirror.js: how a row the guild's bridge mirrored from Discord is drawn
// (docs/DISCORD-BRIDGE.md 3.1, 9.4).
//
// The core decides whether a row is mirrored. It sets m.mirror only on a row
// whose sender is the bridge the owner's signed policy names, in a channel the
// policy mirrors, with an origin whose signature checks out
// (internal/app/mirror.go). Nothing here reads the raw origin: a row a member
// forged an origin onto arrives with no m.mirror at all and is drawn as that
// member's own message.
//
// Two shapes reach the page:
//   - m.mirror = { net, name, avatar, bot, pid, t, space, roles, gone }:
//     drawn under the old name and portrait (or the member's, where the core
//     draws a link), at the time it was written there, ALWAYS with the
//     dotted time of a brought-over row (lib/provenance.js);
//   - m.mirror = { unattributed: true }: the bridge sent it in a mirrored
//     room with an origin that failed a check, one dated after the room ended
//     or the bridge was turned off, or none at all. Drawn as the bridge's own
//     message, marked.

import { byline } from "./provenance.js";

// The unattributed row's words. Exported so the tests can hold the row to
// them. (Unlike a mirrored row's, these are the bridge's own row speaking.)
export const UNATTRIBUTED_LABEL = "Could not be attributed";
export const UNATTRIBUTED_TIP =
  "The bridge posted this in a mirrored channel, but without a valid record of who wrote it on Discord, or dated after the owner stopped mirroring. It is shown as the bridge's own message.";

// isMirrored: drawn as the remote author's.
export function isMirrored(m) {
  return !!(m && m.mirror && !m.mirror.unattributed && typeof m.mirror.name === "string" && m.mirror.name !== "");
}

// isUnattributed: the bridge's own row, with the mark that says why.
export function isUnattributed(m) {
  return !!(m && m.mirror && m.mirror.unattributed);
}

// broughtOver says whether a live row is one the mirror brought over:
// "mirror", or "". There is no option that changes it: such a row always
// carries the dotted time (MIGRATION-DISCORD 2.18), whatever the settings and
// whoever is looking. An unattributed row is the bridge's own, not brought
// over, and carries its own mark.
export function broughtOver(m) {
  return isMirrored(m) ? "mirror" : "";
}

// offersReactions says whether a row offers the reader a reaction of their
// own (MIGRATION-DISCORD 2.18, the design's 6.2 item 6). A brought-over row
// does not: its words were written elsewhere, and a reaction under them
// would be put beside someone who was never asked. The counts it carries
// from the old guild, and any members' reactions an older build allowed,
// are still drawn. Reply and quoting stay.
export function offersReactions(m) {
  return !!m && !isMirrored(m);
}

// authorName is the name a row is shown under anywhere a row names its author:
// the feed, a reply quote, a notification, a forward.
export function authorName(m, nameFor) {
  if (isMirrored(m)) return m.mirror.name;
  return nameFor ? nameFor(m.sender, m.senderName) : m?.senderName || "";
}

// fullByline is how a row is named away from its channel (a search hit, a
// pin, a notification): a mirrored row's name, the member's where the core
// draws the link, then "· via the mirror" (MIGRATION-DISCORD 2.18). A signed
// row is its author's name alone.
export function fullByline(m, nameFor) {
  if (!isMirrored(m)) return authorName(m, nameFor);
  return byline(drawnName(m, nameFor), "mirror");
}

// drawnName is the name a mirrored row is drawn under: the member's where
// the core draws its link, else the old name.
export function drawnName(m, nameFor) {
  if (!isMirrored(m)) return authorName(m, nameFor);
  const l = m.mirror.link;
  return l?.look && l.member && nameFor ? nameFor(l.member) : m.mirror.name;
}

// authorKey is who a row is BY, for grouping: two mirrored rows group only
// under the same persona, and never with the bridge's own rows.
export function authorKey(m) {
  if (!m) return "";
  if (isMirrored(m)) return `mirror:${m.mirror.net}:${m.mirror.pid || m.mirror.name}`;
  if (isUnattributed(m)) return `unattributed:${m.sender}`;
  return `${m.sender}`;
}

// originalTime is when the remote message was written, as a Date. The row's
// own sent carries the same instant (the core refuses an origin whose time and
// the row's disagree); this reads the origin's, so it is the author's time
// even when nothing else is known.
export function originalTime(m) {
  if (isMirrored(m) && Number.isFinite(m.mirror.t) && m.mirror.t > 0) return new Date(m.mirror.t);
  return new Date(m?.sent);
}

// personaCard is what the card of an old name that only the mirror knows
// says (MIGRATION-DISCORD 2.18): the name, the portrait, and one line. Not a
// member, so no profile, no message, no mention, and no old roles: a role
// would say "has a role here".
export function personaCard(m) {
  if (!isMirrored(m)) return null;
  const v = m.mirror;
  return {
    name: v.name,
    avatar: typeof v.avatar === "string" && v.avatar.startsWith("data:image/") ? v.avatar : "",
    bot: !!v.bot,
    sub: v.gone ? "Wrote in the old guild. Not a member." : "Writes in the old guild. Not a member.",
  };
}
