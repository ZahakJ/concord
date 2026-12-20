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
export function message(l, guild) {
  return `${l.name}, this is your personal invite to ${guild} on Concord. It works once, until ${l.expires}; don't pass it on. ${l.url}`;
}
