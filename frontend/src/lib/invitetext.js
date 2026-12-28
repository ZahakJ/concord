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

// Where to get Concord, named but not linked: the invitation carries no web
// address of any kind (invitetext.test), so a pasted invite never turns into
// a link preview or a lure.
export const JOIN_HINT = 'To join: in Concord, tap + by your guilds, choose "Join with an invite code" and paste this whole message. No Concord yet? It is free on GitHub, as ZahakJ/concord.';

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

function b64url(s) {
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - (s.length % 4)) % 4));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}
function uvarint(b, i) {
  let x = 0,
    s = 1;
  for (;;) {
    if (i >= b.length) throw new Error("truncated");
    const c = b[i++];
    x += (c & 0x7f) * s;
    if (c < 0x80) return [x, i];
    s *= 128;
  }
}

// Read the guild id + name straight out of a code, so a screen can
// show WHERE the invite leads before anything touches the network. Mirrors
// internal/app/invitecode.go: "CI1" + base64url(flag, gid, name, …) for
// compact codes, base64url(JSON{g,n,p,…}) for legacy ones. We only peek at
// the first two fields; the server remains the authority on validity — a
// decode failure here never blocks joining, it just means no preview.
export function peekInvite(t) {
  try {
    // A personal invite ("CP1", PERSONAL-INVITES 2.2) is a version byte
    // and then the same body, so the same two fields lead it.
    const personal = t.startsWith("CP1");
    if (t.startsWith("CI1") || personal) {
      let b = b64url(t.slice(3));
      if (personal) {
        if (b[0] !== 1) return null;
        b = b.subarray(1);
      }
      const flag = b[0];
      if (flag !== 0 && flag !== 1) return null;
      let [len, i] = uvarint(b, 1);
      if (i + len > b.length) return null;
      const gid =
        flag === 1
          ? Array.from(b.slice(i, i + len), (x) => x.toString(16).padStart(2, "0")).join("")
          : new TextDecoder().decode(b.slice(i, i + len));
      i += len;
      let nlen;
      [nlen, i] = uvarint(b, i);
      if (i + nlen > b.length) return null;
      return { id: gid, name: new TextDecoder().decode(b.slice(i, i + nlen)), personal };
    }
    if (t.length > 80 && !/\s/.test(t)) {
      const j = JSON.parse(new TextDecoder().decode(b64url(t)));
      if (j && typeof j.g === "string" && j.g && j.p) return { id: j.g, name: j.n || "" };
    }
  } catch {
    /* not a decodable code */
  }
  return null;
}


// personalCodeFromURL is the code in a concord://join?c=CP1… link (any case,
// with or without the slashes), or "".
export function personalCodeFromURL(url) {
  const u = String(url || "").trim();
  if (!/^concord:(\/\/)?join\b/i.test(u)) return "";
  const q = u.split("?")[1] || "";
  const m = /(?:^|&)c=([^&#]+)/.exec(q);
  if (!m) return "";
  let c = "";
  try {
    c = decodeURIComponent(m[1]);
  } catch {
    return "";
  }
  return /^CP1[A-Za-z0-9_-]{8,2045}$/.test(c) ? c : "";
}

// joinCodeFromURL is the invite in a concord://join?c=… link: a personal
// invite (CP1) or a guild invite (CI1), or "". It only ever fills in the Join
// dialog; joining takes the person's own press. The core judges the code.
export function joinCodeFromURL(url) {
  const personal = personalCodeFromURL(url);
  if (personal) return personal;
  const u = String(url || "").trim();
  if (!/^concord:(\/\/)?join\b/i.test(u)) return "";
  const m = /(?:^|&)c=([^&#]+)/.exec(u.split("?")[1] || "");
  if (!m) return "";
  let c = "";
  try {
    c = decodeURIComponent(m[1]);
  } catch {
    return "";
  }
  return /^CI1[A-Za-z0-9_-]{20,4093}$/.test(c) ? c : "";
}
