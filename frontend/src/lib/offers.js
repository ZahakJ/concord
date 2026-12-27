// Blind offers (docs/MIGRATION-DISCORD.md 2.19): the words of the member's
// sheet and nudge, and of the owner's Give to… part of a name's sheet. The
// core decides what each state allows; these only say it.

const dateOf = (t, locale) => (t ? new Date(t * 1000).toLocaleDateString(locale, { day: "numeric", month: "long" }) : "");

// offerEnds is the day an offer stops being open.
export function offerEnds(offer, locale) {
  return dateOf(offer?.expires, locale);
}

// nudgeOffer is the offer the member's one quiet line is about: the first
// not yet answered, else the first accepted and still waiting for the
// owner's device. Dismissed ones (by pid) are passed over.
export function nudgeOffer(offers, dismissed = {}) {
  const live = (offers || []).filter((o) => !dismissed[o.pid]);
  return live.find((o) => !o.accepted) || live.find((o) => o.accepted) || null;
}

// ownerLine is the owner's one sentence about a name's offer. member is the
// display name of the account it went to, when the core found it.
export function ownerLine(ov, member, locale) {
  if (!ov) return "";
  const who = member || "a member";
  switch (ov.state) {
    case "offered":
      return `Offered to ${who} on ${dateOf(ov.since, locale)}. It stays open until ${dateOf(ov.expires, locale)}, or until you take it back. Nobody else can see whom it is for.`;
    case "waiting":
      return `Waiting to offer it to ${who}: their devices have not reached yours yet. It goes out by itself when they do.`;
    case "declined":
      return `${member || "They"} turned it down on ${dateOf(ov.since, locale)}. You can give it again.`;
    case "accepted":
      return `${member || "They"} accepted it on ${dateOf(ov.since, locale)}.`;
    case "moved":
      return "You moved this name off its earlier holder.";
    default:
      return "";
  }
}

// canGive: the name's sheet offers Give to… (no link, no offer out or
// waiting, not closed for good, not the owner's own).
export function canGive(row, ov) {
  if (!row || row.member || row.you || row.base === "retired" || row.bot || row.deleted || !row.hasId) return false;
  // A personal link out and unused comes first: cancel it on the sheet.
  if (["minted", "sent"].includes(row.invite?.status)) return false;
  return !ov || ov.state === "declined" || ov.state === "accepted" || ov.state === "moved";
}

// canMove: a name linked to someone other than the owner can be moved.
export function canMove(row, ov) {
  return !!row?.member && !row.you && !(ov && (ov.state === "offered" || ov.state === "waiting"));
}

// pickable is the members Give to… lists: everyone seated but the owner and
// the name's present holder, matching the query, by name.
export function pickable(members, { self, holder, q = "" }) {
  const needle = q.trim().toLowerCase();
  return (members || [])
    .filter((m) => m.fingerprint && m.fingerprint !== self && m.fingerprint !== holder && !m.bot)
    .filter((m) => !needle || (m.name || "").toLowerCase().includes(needle))
    .sort((a, b) => (a.name || "").localeCompare(b.name || ""));
}
