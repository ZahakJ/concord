// Personal links the owner hands out himself, from People
// (docs/PERSONAL-INVITES.md 13). Words only: the core decides what a name's
// invite allows, and People draws it.

const DEVICE = { android: "an Android phone", desktop: "a computer", web: "a browser" };

// word is the State column for a name with an invite and no link drawn yet.
export function word(inv) {
  if (!inv) return "";
  if (inv.code) return "check code";
  switch (inv.status) {
    case "minted":
    case "sent":
      return "link out";
    case "expired":
      return "link expired";
    case "joined":
      return "joined";
    default:
      return "";
  }
}

const dateOf = (t, locale) => (t ? new Date(t * 1000).toLocaleDateString(locale, { day: "numeric", month: "long" }) : "");

// line is the sheet's one sentence about the invite.
export function line(inv, name, locale) {
  if (!inv) return "";
  if (inv.code)
    return `${name} joined from ${DEVICE[inv.device] || "a device"} on ${dateOf(inv.redeemed, locale)}. Ask them, in the chat you sent the link to, for the four digits their Concord shows, and type what they say. Never read a code out first.`;
  switch (inv.status) {
    case "minted":
    case "sent":
      return `A link for ${name} is out, until ${dateOf(inv.expires, locale)}. It works once.`;
    case "expired":
      return `The link for ${name} expired on ${dateOf(inv.expires, locale)}.`;
    case "confirmed":
      return inv.confirmedBy === "owner" ? `You checked ${name}'s code: the link is confirmed, by you, by hand.` : `${name} confirmed the link from Discord.`;
    case "linked":
    case "joined":
      return `${name} joined; the link waits for a check.`;
    case "disputed":
      return `The Discord account said it was not them; the link is gone.`;
    case "unlinked":
      return `The link from this invite was taken away.`;
    case "declined":
      return `${name} said no thanks.`;
    case "revoked":
    case "dead":
      return `The last link for ${name} was cancelled.`;
  }
  return "";
}

// fresh: the name may be minted a first link (nothing standing or out).
export function fresh(r) {
  if (!r?.invitable) return false;
  const s = r.invite?.status;
  return !s || ["expired", "revoked", "dead", "declined", "unlinked", "disputed"].includes(s);
}

// out: a link is out and unredeemed; New link replaces it.
export function out(inv) {
  return !!inv && ["minted", "sent"].includes(inv.status);
}

// triesLine says what is left after a wrong code.
export function triesLine(inv) {
  if (!inv?.mismatch || !["linked", "joined"].includes(inv.status)) return "";
  if (!inv.code) return "Three codes did not match. Unlink, or unlink and send a new link.";
  return `That code did not match. ${inv.tries === 1 ? "One more try" : `${inv.tries} tries`} left; a mismatch can mean the link reached someone else.`;
}

// message is one line of the Invite all list: a message ready to send,
// naming the person, so a link pasted into the wrong chat says whose it is.
//
// The date is the reader's own, as on the sheet (line): the core's expires
// string is a UTC date, a day off for half the world near midnight.
export function message(l, guild, locale) {
  const until = l.expiresAt ? dateOf(l.expiresAt, locale) : l.expires;
  return `${l.name}, this is your personal invite to ${guild} on Concord. It works once, until ${until}; don't pass it on. ${l.url}`;
}

// whyNot says, in words, why the core will not mint a name a personal link:
// code is the core's reason (InvitesWhyNot, a People row's inviteWhyNot, or
// the one in a refused mint). The rule is the core's; this only names it.
export function whyNot(code, name) {
  const who = name || "This name";
  switch (code) {
    case "noexport":
      return `Concord doesn't know which Discord account wrote as ${who} until you locate the export this history came from. Then invites open up.`;
    case "searching":
      return `Concord is reading the export this history was imported from, to learn which Discord account wrote as ${who}. Invites open when it's done.`;
    case "noserver":
      return "The located export doesn't say which Discord guild it came from, so no invite can be bound to it. Locate the export again.";
    case "mirror":
      return `${who} isn't in the export; they only write in the old guild through the mirror, so there is no recorded account to send an invite to.`;
    case "bot":
      return `${who} is a bot. Bots don't get personal invites.`;
    case "deleted":
      return `${who} is the name Discord gives a deleted account. Nobody is left behind it to invite.`;
    case "noid":
      return `The export doesn't record ${who}'s Discord account, so an invite couldn't be checked against it.`;
    case "linked":
      return `${who} is already linked to a member.`;
    case "retired":
      return `${who} is retired in the register, so it can't be handed to anyone.`;
    case "offered":
      return `${who} is offered to a member. Take the offer back first to invite someone instead.`;
  }
  return code ? `${who} can't get a personal invite.` : "";
}

// refusedCode is the core's reason in a refused mint ("… cannot be invited
// (noid)"), or "".
export function refusedCode(msg) {
  const m = /cannot be invited \(([a-z]+)\)/.exec(String(msg || ""));
  return m ? m[1] : "";
}

// whyNobody is the People page's line when no name can be invited, for a
// reason of the whole archive (the view's inviteWhyNot).
export function whyNobody(code) {
  if (code === "noexport")
    return "Nobody can be invited yet: Concord doesn't know which Discord account wrote as which name until you locate the export this history came from, at the foot of this page.";
  if (code === "searching")
    return "Nobody can be invited yet: Concord is reading the export this history was imported from, to learn which Discord account wrote as which name.";
  if (code === "noserver") return `Nobody can be invited yet. ${whyNot("noserver", "")}`;
  return code ? "Nobody can be invited yet." : "";
}
