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
  // A code on its own that picked up line breaks or spaces on the way (a
  // chat app wrapping it, a copy off another screen) is still the code.
  const joined = t.replace(/\s+/g, "");
  if (/^C[IP]1[A-Za-z0-9_-]{8,}$/.test(joined)) return joined;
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
  const r = peekRaw(t);
  // The name comes from whoever made the code, now often through a link any
  // page can open: no control or direction characters, one line, and short,
  // as the core cleans a guild's name.
  if (r) r.name = cleanInviteName(r.name);
  return r;
}

export function cleanInviteName(name) {
  const t = String(name || "")
    .replace(/\s+/g, " ")
    .replace(/[\u0000-\u001f\u007f-\u009f\u061c\u200b-\u200f\u202a-\u202e\u2066-\u2069\ufeff]/g, "")
    .trim();
  const chars = [...t];
  return chars.length > 64 ? chars.slice(0, 64).join("") + "…" : t;
}

// wholeBody reports whether the rest of a code's body, after the guild's
// name, is all there and ends where it should (internal/app/invitecode.go,
// pinvite.go): the host, its addresses, the rendezvous list, the circuit
// mask, and for a personal invite its seed and expiry. The preview reads only
// the first fields, so a code cut short still names its guild; this is what
// tells the person it is not whole before they press Join.
function wholeBody(b, j, personal) {
  try {
    const byte = () => {
      if (j >= b.length) throw new Error("short");
      j++;
    };
    const bytes = () => {
      let n;
      [n, j] = uvarint(b, j);
      if (j + n > b.length) throw new Error("short");
      j += n;
    };
    byte();
    bytes(); // the host's peer id
    for (let k = 0; k < 2; k++) {
      let n;
      [n, j] = uvarint(b, j);
      if (n > 64) return false;
      for (let q = 0; q < n; q++) {
        byte();
        bytes();
      }
    }
    if (personal) {
      [, j] = uvarint(b, j); // circuit mask
      if (j + 32 > b.length) return false;
      j += 32; // seed
      [, j] = uvarint(b, j); // expiry
    } else if (j < b.length) {
      [, j] = uvarint(b, j); // circuit mask, on codes made since it existed
    }
    return j === b.length;
  } catch {
    return false;
  }
}

function peekRaw(t) {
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
      return { id: gid, name: new TextDecoder().decode(b.slice(i, i + nlen)), personal, whole: wholeBody(b, i + nlen, personal) };
    }
    if (t.length > 80 && !/\s/.test(t)) {
      const j = JSON.parse(new TextDecoder().decode(b64url(t)));
      if (j && typeof j.g === "string" && j.g && j.p) return { id: j.g, name: j.n || "", whole: true };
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
