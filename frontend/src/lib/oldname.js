// oldname.js — what the cards say about an old name (docs/MIGRATION-DISCORD.md
// 2.18): the three-line card of a name that is not a member, the private line
// a link's member and the owner see on it, and the one line, "Also wrote as",
// on a member's profile card. Pure functions over what the core hands the
// page; the core decides every link (link.look), this only words it.
//
// Words (D8): a card never names another service. It says "before the
// move", "the old guild", "the old account".

import { linkDate } from "./chronlink.js";

function count(n, locale) {
  return Number(n || 0).toLocaleString(locale);
}

function year(nano) {
  const d = new Date((Number(nano) || 0) / 1e6);
  return isNaN(d) || !nano ? "" : String(d.getFullYear());
}

// countLine is "12,345 messages · 2021 to 2026", or "" when the count is not
// known (this device does not hold every page of the archive).
export function countLine(stat, locale = "en-US") {
  if (!stat || !(stat.messages > 0)) return "";
  const n = `${count(stat.messages, locale)} ${stat.messages === 1 ? "message" : "messages"}`;
  const a = year(stat.first);
  const b = year(stat.last);
  if (!a) return n;
  return `${n} · ${a === b || !b ? a : `${a} to ${b}`}`;
}

// cardLines is the card's second and third lines.
//   archived  the name is an archived author (else the mirror alone knows it)
//   gone      a mirror-only name that has left the old guild
//   stat      the author's count, when known
export function cardLines({ archived = true, gone = false, stat = null, locale } = {}) {
  let line = "Wrote here before the move. Not a member.";
  if (!archived) line = gone ? "Wrote in the old guild. Not a member." : "Writes in the old guild. Not a member.";
  return { line, count: archived ? countLine(stat, locale) : "" };
}

// kindLine is what members read about how a link was made (the design's
// 4.4): three wordings, because "every device checked this", "the owner saw
// this" and "the owner says so" are the whole content of the line.
export function kindLine(link, member, owner) {
  if (!link) return [];
  const on = linkDate(link.confirmed);
  switch (link.basis) {
    case "self":
      return [{ name: owner }, { text: "’s own." }];
    case "post":
    case "bot":
      return [{ name: owner }, { text: " saw the code posted from the old account." }];
    case "invite":
      if (link.confirmedBy === "discord") return [{ text: `The old account confirmed this${on ? ` on ${on}` : ""}.` }];
      return [{ text: "Given to " }, { name: member }, { text: " by " }, { name: owner }, { text: " on their own word." }];
    case "word":
      return [{ text: "Given to " }, { name: member }, { text: " by " }, { name: owner }, { text: " on their own word." }];
  }
  return [];
}

// privateLine is what a name's card says about its link, to the link's
// member and to the owner only. Everyone else is told nothing about a link
// the rows do not draw: an unconfirmed or ended link is not public.
export function privateLine({ link, viewer, isOwner, memberName, ownerName }) {
  if (!link) return [];
  const mine = !!viewer && link.member === viewer;
  if (!mine && !isOwner) return [];
  const who = mine ? [{ text: "Linked to you" }] : [{ text: "Linked to " }, { name: memberName || "a member" }];
  if (link.seated === false) return mine ? [{ text: "Linked to you, but you are no longer a member." }] : [...who, { text: ", who is no longer a member." }];
  if (link.unconfirmed) return [...who, { text: ". Not yet confirmed: the rows keep the old name until it is." }];
  if (!link.look) return [...who, { text: ". The rows keep the old name for now." }];
  if (link.basis === "self") return mine ? [{ text: "Your own old name." }] : [...who, { text: ". " }, ...kindLine(link, memberName, ownerName)];
  return [...who, { text: ". " }, ...kindLine(link, mine ? "you" : memberName || "a member", ownerName)];
}

// alsoWrote is the one line on a member's profile card: "Also wrote as
// Malikovnikov's Rule". Shown for a link the rows draw, and, for the
// member and the owner alone, for one they do not yet.
export function alsoWrote(links, { member, viewer, isOwner }) {
  return Object.values(links || {}).filter((l) => l && l.member === member && (l.look || l.member === viewer || isOwner));
}

// linkedLine is the disclosure's sentence: "Linked by Avicenna on 13
// December 2026. Avicenna saw the code posted from the old account."
export function linkedLine(link, member, owner) {
  if (!link) return [];
  const on = linkDate(link.confirmed);
  return [{ text: "Linked by " }, { name: owner }, { text: `${on ? ` on ${on}` : ""}. ` }, ...kindLine(link, member, owner)];
}
