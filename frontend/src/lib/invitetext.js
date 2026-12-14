// The invitation Copy invite puts on the clipboard, and the way back out of it.
//
// A bare invite code is three hundred characters of base64 that means nothing
// to the person it lands on. The copy is a sentence a person can read: which
// guild, that it is Concord, the code, and where in the app it goes. It
// carries nothing the code does not already carry: no link, no web page to
// visit, no server of ours in the middle (DESIGN §1, §6.5). Whoever reads it
// learns the guild's name, which the code holds in the clear anyway.
//
// Join takes the whole message as well as the bare code (inviteCodeIn), so
// pasting what a friend sent just works.

export const JOIN_HINT = 'To join: in Concord, tap + by your guilds, choose "Join with an invite code" and paste this whole message.';

export function inviteText(guildName, code) {
  const name = String(guildName || "").replace(/\s+/g, " ").trim() || "my guild";
  return `Join ${name} on Concord: ${code}\n${JOIN_HINT}`;
}

// The invite code inside a pasted text: the longest run that looks like one
// (a compact "CI1…" or personal "CP1…" code, or a legacy base64url code of 80+ characters). The
// longest, because the guild's name, which the sentence also shows, is inside
// the code and so always shorter than it. A text with none comes back
// trimmed, unchanged, for the core to judge.
export function inviteCodeIn(text) {
  const t = String(text || "").trim();
  let best = "";
  for (const m of t.matchAll(/C[IP]1[A-Za-z0-9_-]{8,}/g)) if (m[0].length > best.length) best = m[0];
  if (best) return best;
  for (const m of t.matchAll(/[A-Za-z0-9_-]{80,}={0,2}/g)) if (m[0].length > best.length) best = m[0];
  return best || t;
}
