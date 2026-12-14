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
//     drawn under the remote author's name and portrait, at the time it was
//     written there, ALWAYS with the Discord mark;
//   - m.mirror = { unattributed: true }: the bridge sent it in a mirrored
//     room with an origin that failed a check, one dated after the room ended
//     or the bridge was turned off, or none at all. Drawn as the bridge's own
//     message, marked.

import { numLocale } from "./numerals.js";

// The mark's words. Exported so the tests can hold the row to them.
export const MIRROR_MARK_LABEL = "Mirrored from Discord";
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

// mirrorMark says what mark a row carries, if any. There is no option that
// removes it: a mirrored row is always marked (3.1 rule 3), whatever the
// settings and whoever is looking.
export function mirrorMark(m) {
  if (isMirrored(m)) return { kind: "discord", label: MIRROR_MARK_LABEL };
  if (isUnattributed(m)) return { kind: "unattributed", label: UNATTRIBUTED_LABEL };
  return null;
}

// authorName is the name a row is shown under anywhere a row names its author:
// the feed, a reply quote, a notification, a forward.
export function authorName(m, nameFor) {
  if (isMirrored(m)) return m.mirror.name;
  return nameFor ? nameFor(m.sender, m.senderName) : m?.senderName || "";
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

// mirrorTip is the full line under the mark and the time: where it came from
// and when it was written there.
export function mirrorTip(m, fmt = (d) => d.toLocaleString(numLocale())) {
  if (!isMirrored(m)) return "";
  const where = m.mirror.space ? ` server ${m.mirror.space}` : "";
  return `Mirrored from the Discord${where} · written ${fmt(originalTime(m))}`;
}

// personaCard is what the persona card says (9.4): the name, "on Discord",
// that this is not a member here, and the display roles.
export function personaCard(m) {
  if (!isMirrored(m)) return null;
  const v = m.mirror;
  const space = v.space || "the Discord server";
  const hex = (c) => (/^#[0-9a-f]{6}$/i.test(c || "") ? c : "");
  return {
    name: v.name,
    avatar: typeof v.avatar === "string" && v.avatar.startsWith("data:image/") ? v.avatar : "",
    bot: !!v.bot,
    sub: v.gone
      ? `No longer in ${v.space ? `the Discord server ${v.space}` : "the Discord server"}.`
      : `Not a member here. This is how they appear in ${v.space ? `the Discord server ${space}` : space}.`,
    roles: (Array.isArray(v.roles) ? v.roles : [])
      .slice(0, 32)
      .filter((r) => r && typeof r.name === "string" && r.name)
      .map((r) => ({ name: r.name, color: hex(r.color) })),
  };
}

// seamLabel is the divider between an imported archive and the live channel
// below it. When what follows the archive is the mirror, it says so (9.4).
export function seamLabel(firstLive, range = "") {
  if (isMirrored(firstLive)) return "Imported history above · mirrored live from here";
  return `imported archive${range ? ` · ${range}` : ""}`;
}
