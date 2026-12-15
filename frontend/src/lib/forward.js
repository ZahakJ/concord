// forward.js — what a forwarded message carries about the message it copies.
//
// A forward used to be a line of text ("Forwarded from axioms #general · Amina")
// above a copy of the words. Nothing in it pointed back at the original, and the
// line read like part of the message. A forward now opens with one token
//
//   [fwd](concord://fwd/v1/<base64url JSON>)
//
// followed by a newline and the original content exactly as it was sent, so
// the original's attachment tokens travel as the attachments of the copy. The
// token is part of the message body, and the body is end-to-end encrypted like
// any other.
//
// The privacy rule decides what the JSON may hold. Guild, channel and message
// ids, and the author's key, go in ONLY when the forward is posted in the guild
// the original lives in: everyone who can read the copy is then a member of
// that guild and could see those ids anyway. Forwarded into another guild or
// a DM, the copy names the author and the time and carries the words; no
// opaque id from one guild reaches people who are not in it.
import { b64urlEncode, b64urlDecode } from "./b64url.js";

export const FWD_RE = /^\[fwd\]\(concord:\/\/fwd\/v1\/([A-Za-z0-9_-]{1,2048})\)(?:\r?\n|$)/;

// Bounds on what the token holds. Ids in this app are short base64url or hex
// strings; a name is a display name. The token stays a few hundred bytes, so a
// forward is never meaningfully larger than the message it copies.
const ID_MAX = 128;
const NAME_MAX = 100;
const ID_OK = /^[A-Za-z0-9_-]{1,128}$/;
// An account fingerprint: base32, in groups of four separated by spaces.
const FPR_OK = /^[A-Z2-7]{4}(?: [A-Z2-7]{4}){1,15}$/;

const str = (v, max) => (typeof v === "string" ? v.slice(0, max) : "");
const id = (v) => (typeof v === "string" && ID_OK.test(v) ? v : "");

// forwardMeta builds the metadata for forwarding message `m`.
//   src:  { guildId, channelId } where the original lives
//   dest: { guildId } where the forward is being posted
//   author: the display name to show
// An original that is itself a forward is forwarded as the message it quotes:
// its author and time carry over, and its ids only when they still satisfy the
// rule for the new destination.
export function forwardMeta(m, src, dest, author) {
  const inner = parseForward(m?.content);
  if (inner) {
    const meta = { n: inner.meta.n, t: inner.meta.t };
    if (inner.meta.g && inner.meta.g === dest?.guildId) Object.assign(meta, pickIds(inner.meta));
    return meta;
  }
  const t = Date.parse(m?.sent || "");
  const meta = { n: str(author, NAME_MAX), t: Number.isFinite(t) ? t : 0 };
  if (src?.guildId && dest?.guildId && src.guildId === dest.guildId) {
    Object.assign(
      meta,
      pickIds({ g: src.guildId, c: src.channelId || m?.channelId, m: m?.id, k: m?.sender }),
    );
  }
  return meta;
}

function pickIds(o) {
  const out = {};
  for (const k of ["g", "c", "m"]) {
    const v = id(o[k]);
    if (v) out[k] = v;
  }
  if (typeof o.k === "string" && FPR_OK.test(o.k)) out.k = o.k;
  // Ids are all or nothing: a jump needs channel and message, and a partial
  // set would only be an opaque leftover.
  return out.g && out.c && out.m ? out : {};
}

// buildForward returns the body to send.
export function buildForward(m, src, dest, author) {
  const meta = forwardMeta(m, src, dest, author);
  const inner = parseForward(m?.content);
  const rest = inner ? inner.rest : String(m?.content ?? "");
  return `[fwd](concord://fwd/v1/${b64urlEncode(JSON.stringify(meta))})\n${rest}`;
}

// parseForward reads a forward's body. null for anything that is not one,
// including a token that does not decode or holds the wrong shapes: such a body
// renders as plain text, like every other card in this app that fails closed.
export function parseForward(body) {
  const s = String(body ?? "");
  const hit = FWD_RE.exec(s);
  if (!hit) return null;
  let v;
  try {
    v = JSON.parse(b64urlDecode(hit[1]));
  } catch {
    return null;
  }
  if (!v || typeof v !== "object" || Array.isArray(v)) return null;
  const meta = { n: str(v.n, NAME_MAX), t: Number.isFinite(v.t) && v.t > 0 ? v.t : 0, ...pickIds(v) };
  return { meta, rest: s.slice(hit[0].length) };
}

// stripForward: the body without its forward token (the original's content).
export function stripForward(body) {
  const f = parseForward(body);
  return f ? f.rest : String(body ?? "");
}

// canJump: the viewer holds the original's channel in the guild the token
// names. `guildOf(channelId)` returns that channel's guild id, or "" when the
// viewer has no such channel.
export function canJump(meta, guildOf) {
  if (!meta?.c || !meta?.m || !meta?.g) return false;
  return guildOf(meta.c) === meta.g;
}

// Exported for tests.
export const _bounds = { ID_MAX, NAME_MAX };
