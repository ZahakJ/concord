// grouping.js — whether a feed row tucks under the one above it (no avatar,
// no name) or starts a new group with its author's header.
import { authorKey, isMirrored } from "./mirror.js";

// continuesGroup(prev, m, ctx): ctx carries what only the list knows —
// newDay (a day divider sits between them), emote (either row is an emote),
// firstUnread (m is the first row under the NEW line) and windowMs.
export function continuesGroup(prev, m, ctx = {}) {
  if (!prev || !m) return false;
  if (ctx.newDay) return false;
  // Grouping follows the AUTHOR, not the signing key: a relayed guest is a
  // different author even though the host signed their message, so their
  // words never tuck under the host's name (and two lines from the same
  // guest still group together).
  // Mirrored rows are the same: the bridge sent all of them, and each is by
  // the Discord author its origin names (mirror.js authorKey).
  const sameAuthor =
    prev.sender === m.sender &&
    prev.kind === m.kind &&
    (m.kind !== "guest" || prev.senderName === m.senderName) &&
    authorKey(prev) === authorKey(m);
  if (!sameAuthor) return false;
  // Groups break on provenance (MIGRATION-DISCORD 2.18): a brought-over row
  // never tucks under a signed one, nor a signed one under it, so the head
  // line and its dotted time are drawn again. Implied by authorKey today
  // (the bridge sends every mirrored row), and said here so it stays true
  // whoever a mirrored row is drawn as.
  if (isMirrored(prev) !== isMirrored(m)) return false;
  if (m.kind !== "" && m.kind !== "guest") return false;
  // An emote never groups. Its whole grammar is "this person is doing
  // something", and a row with no name header cannot say who — which is
  // exactly what tucking "*Amina Sadiq waves*" under the message above it
  // did. Neither does the row AFTER one, or a plain sentence would inherit
  // the emote's header.
  if (ctx.emote) return false;
  if (m.replyTo || prev.deleted) return false;
  // The first unread row wears its author: it sits under the NEW line, and a
  // headless continuation there left you scrolling up past the divider to
  // learn who started the part you had not read.
  if (ctx.firstUnread) return false;
  return new Date(m.sent) - new Date(prev.sent) < (ctx.windowMs ?? 5 * 60 * 1000);
}
