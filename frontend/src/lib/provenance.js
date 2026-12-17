// provenance.js — how a brought-over row says it was brought over
// (docs/MIGRATION-DISCORD.md 2.18; the design's 6.2, decision D1).
//
// A row the owner imported (archived) or the guild's mirror copied
// (mirrored) is not signed by the person whose face is on it. The one mark
// that says so is a dotted underline under the row's time, on every head
// line, in every state and theme. Behind it is one sentence: who wrote it,
// under which old name, and who brought it here. The words "imported",
// "imported as", the link glyph and the source's logo are not on the row.
//
// Away from the channel (a search hit, a pin, a notification) the byline is
// written in full instead: "Malik · from the archive", "Malik · via the
// mirror".
//
// Pure functions: the core decides who a row is drawn as (link.look); this
// file only says it. Product text here names no other service (D8): a row is
// "written in the old guild", "before the guild moved here".

// dayText is "12 March 2021": the date a sentence carries.
export function dayText(d, locale = "en-GB") {
  if (!(d instanceof Date) || isNaN(d)) return "";
  return d.toLocaleDateString(locale, { day: "numeric", month: "long", year: "numeric" });
}

// monthText is "March 2021", for the in-archive control.
export function monthText(d, locale = "en-GB") {
  if (!(d instanceof Date) || isNaN(d)) return "";
  return d.toLocaleDateString(locale, { month: "long", year: "numeric" });
}

function sameDay(a, b) {
  return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate();
}

// whenText is "on 12 March 2021 at 14:02", or "today at 14:02".
// clock formats the time (the reader's 12 or 24 hour setting).
export function whenText(d, { now = new Date(), locale = "en-GB", clock = null } = {}) {
  if (!(d instanceof Date) || isNaN(d)) return "";
  const t = clock ? clock(d) : d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
  if (sameDay(d, now)) return `today at ${t}`;
  return `on ${dayText(d, locale)} at ${t}`;
}

// rowSentence is the sentence behind the dotted time, as parts so the names
// can be drawn strong: [{text}, {name}, ...].
//
//   kind     "archive" or "mirror"
//   oldName  the name the row was written under, as the archive or the
//            mirror has it
//   when     the result of whenText
//   by       who brought the archive over (its signer), for "archive"
//   member   the member the row is drawn as, or "" when it is drawn quiet.
//            Only a link the core draws (link.look) names one: an
//            unconfirmed link, or one whose member left, is not said here.
//   owner    who links that name, for a mirrored row drawn as a member
export function rowSentence({ kind, oldName, when, by = "", member = "", owner = "" }) {
  const old = oldName || "unknown";
  if (kind === "mirror") {
    const head = [{ text: "Written in the old guild as " }, { name: old }, { text: `${when ? `, ${when}` : ""}. Copied here by the mirror. ` }];
    if (!member) return [...head, { text: "Not signed by a member." }];
    return [...head, { name: owner || "The owner" }, { text: " links that name to " }, { name: member }, { text: ", who did not sign this message." }];
  }
  const head = [{ text: "Written as " }, { name: old }, { text: `${when ? ` ${when}` : ""}, before the guild moved here. Brought over by ` }, { name: by || "the owner" }];
  if (!member) return [...head, { text: ". Not signed by a member." }];
  return [...head, { text: ", who links that name to " }, { name: member }, { text: ". " }, { name: member }, { text: " accepted the link but did not sign this message." }];
}

// sentenceText is a sentence as plain text, for a title or a sheet.
export function sentenceText(parts) {
  return (parts || []).map((p) => p.text ?? p.name).join("");
}

// timeLabel is what a screen reader hears for the dotted time: the time,
// then the sentence shortened. The old name is always in it.
export function timeLabel({ kind, oldName, time, member = "" }) {
  const old = oldName || "unknown";
  const t = time ? `${time}. ` : "";
  if (kind === "mirror") {
    return member
      ? `${t}Written in the old guild as ${old}, copied by the mirror, linked to ${member}, not signed by ${member}.`
      : `${t}Written in the old guild as ${old}, copied by the mirror, not signed by a member.`;
  }
  return member
    ? `${t}Written as ${old} before the guild moved here, linked to ${member}, not signed by ${member}.`
    : `${t}Written as ${old} before the guild moved here, not signed by a member.`;
}

// BYLINE_ARCHIVE and BYLINE_MIRROR follow the name away from the channel.
export const BYLINE_ARCHIVE = "from the archive";
export const BYLINE_MIRROR = "via the mirror";

// byline is the full byline of a brought-over row away from its channel:
// "Malik · from the archive". kind "" (a signed row) is the name alone.
export function byline(name, kind) {
  const n = name || "unknown";
  if (kind === "archive") return `${n} · ${BYLINE_ARCHIVE}`;
  if (kind === "mirror") return `${n} · ${BYLINE_MIRROR}`;
  return n;
}

// seamText is the one line between the archive and the channel's own
// history while a move is under way: "The move began on 12 December 2026".
// started is the mirror's start, unix seconds. Only a move draws a seam
// (showSeam): a plain import has moved nothing, and "Moved here" over rows
// the mirror marks as still in the old guild said the opposite of them
// (walkthrough 008–011, 023–027).
export function seamText(started, locale = "en-GB") {
  const n = Number(started) || 0;
  if (n <= 0) return "The move began";
  return `The move began on ${dayText(new Date(n * 1000), locale)}`;
}

// showSeam: a move is under way, which is a mirror policy that is on or
// paused. No policy is a plain import; an ended one reads as an ordinary
// guild with its history (DISCORD-BRIDGE 14.1), so no seam either.
export function showSeam(policy) {
  return !!policy && (policy.state === "on" || policy.state === "paused");
}

// archiveSpot is the control that returns to the present while the reader
// is inside the archive: "From the archive · March 2021 · Jump to now".
// plain, once the mirror has ended (DISCORD-BRIDGE 14.1), leaves the archive
// unnamed: "March 2021 · Jump to now".
export function archiveSpot(d, locale = "en-GB", { plain = false } = {}) {
  const m = monthText(d, locale);
  if (plain) return m ? `${m} · Jump to now` : "Jump to now";
  return m ? `From the archive · ${m} · Jump to now` : "From the archive · Jump to now";
}

// ---- the system line drawn from a link (the design's 4.5) ----
//
// When the owner confirms a link, every member's client draws one line where
// join lines go: "Malik wrote here as Malikovnikov's Rule." It is drawn from
// the owner's signed table, for a link the core draws (look), at the time the
// owner confirmed it; nothing is sent. Lines next to each other in the feed
// are one line. A link that stops drawing takes its line away, as its rows
// go quiet.

// linkNotes is the notes for a guild's links, oldest first: {key, at (ms),
// member (fingerprint), oldName}. links is ChronicleLinks.
export function linkNotes(links) {
  const out = [];
  for (const l of Object.values(links || {})) {
    if (!l || !l.look || !l.member || !(Number(l.confirmed) > 0)) continue;
    out.push({ key: `link:${l.author}`, at: Number(l.confirmed) * 1000, member: l.member, oldName: l.name || "" });
  }
  out.sort((a, b) => a.at - b.at || (a.key < b.key ? -1 : 1));
  return out;
}

// LINK_NOTE_NAMED is how many pairs one coalesced line names before "and N
// more".
export const LINK_NOTE_NAMED = 3;

// linkNoteParts is one coalesced line, as parts: "Malik wrote here as
// Malikovnikov's Rule." / "Malik wrote here as X, Sam as Y, and 3 more."
// nameOf maps a member's fingerprint to their shown name.
export function linkNoteParts(notes, nameOf = (f) => f) {
  const list = notes || [];
  if (!list.length) return [];
  const out = [];
  const shown = list.slice(0, LINK_NOTE_NAMED);
  shown.forEach((n, i) => {
    if (i > 0) out.push({ text: shown.length === 2 && list.length === 2 ? " and " : ", " });
    out.push({ name: nameOf(n.member) || "a member" });
    out.push({ text: i === 0 ? " wrote here as " : " as " });
    out.push({ name: n.oldName || "unknown" });
  });
  const more = list.length - shown.length;
  if (more > 0) out.push({ text: `, and ${more} more` });
  out.push({ text: "." });
  return out;
}

// mergeLinkNotes puts the notes into a channel's rows in time order and
// coalesces neighbours. rows are messages ({sent}); a note goes in only when
// it falls inside what the feed holds: at or after the oldest loaded row, or
// anywhere when the channel's start is loaded. Returns new rows; a note row
// is {id, kind: "linknote", sent, notes}.
export function mergeLinkNotes(rows, notes, { reachedStart = false } = {}) {
  const list = rows || [];
  if (!notes || !notes.length) return list;
  const first = list.length ? Date.parse(list[0].sent) : Infinity;
  const take = notes.filter((n) => reachedStart || n.at >= first);
  if (!take.length) return list;
  const out = [];
  let j = 0;
  const push = (n) => {
    const last = out[out.length - 1];
    if (last && last.kind === "linknote") {
      last.notes.push(n);
      return;
    }
    out.push({ id: `linknote:${n.key}`, kind: "linknote", sender: "", content: "", sent: new Date(n.at).toISOString(), notes: [n] });
  };
  for (const m of list) {
    const t = Date.parse(m.sent);
    while (j < take.length && take[j].at <= t) push(take[j++]);
    out.push(m);
  }
  while (j < take.length) push(take[j++]);
  return out;
}
