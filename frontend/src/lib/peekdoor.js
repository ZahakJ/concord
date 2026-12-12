// The page's doors for peeks, and the sharer's bookkeeping of whom it serves.
// Pure: everything comes in as arguments, so it can be tested without a page
// (peekdoor.test.mjs). lib/peekroom.svelte.js wires it to the app.
import { PEEK_MAX_PER_STREAM, PEEK_MAX_VIEW, PEEK_TIERS } from "./peek.js";

// parsePeek reads a peek blob the way the core does: an object whose "peek"
// names the channel the node verified, a "t" from the fixed set and a nonce.
// The page takes the kind from the core and requires the blob to agree.
export function parsePeek(raw, verifiedChannel) {
  let msg;
  try {
    msg = typeof raw === "string" ? JSON.parse(raw) : raw;
  } catch {
    return null;
  }
  if (!msg || typeof msg !== "object" || Array.isArray(msg)) return null;
  if (typeof msg.peek !== "string" || !msg.peek || msg.peek !== verifiedChannel) return null;
  if ("channelId" in msg || "decline" in msg) return null;
  if (typeof msg.t !== "string" || typeof msg.n !== "string" || !msg.n) return null;
  return msg;
}

export const PEEK_SOURCE = { screen: "s", camera: "c" };

// liveFlag: what a page shares and lets be peeked, as the heartbeat says it.
export function liveFlag({ sharing, cameraOn, allowScreen, allowCamera }) {
  return `${sharing && allowScreen ? "s" : ""}${cameraOn && allowCamera ? "c" : ""}`;
}

// peekServeLetIn: may this page serve the watcher? "" when it may, else the
// reason it sends back in its one deny. ctx is a plain snapshot:
//   inRoom      this page holds the call in exactly this channel
//   ordinary    the channel's guild is an ordinary guild
//   locked      the room is locked (as this page knows it)
//   settled     our own join has settled (a fresh joiner's view of the lock
//               may be seconds old; it serves nobody yet)
//   eye         the watcher's peek has been heard, so the room sees its eye
//   inRoster    the watcher is in the room itself
//   blocked     the watcher's account is blocked
//   publishing  this page is sharing the source asked for
//   allowed     the user lets that source be peeked
//   capacity    the cap's answer ("" or "full")
//   rate        the rate limit's answer ("" | "busy" | "silent")
export function peekServeLetIn(c) {
  if (!c.inRoom || !c.ordinary || c.inRoster || c.blocked || !c.eye) return "nope";
  if (c.locked) return "locked";
  if (!c.settled) return "busy";
  if (!c.publishing) return "nothing";
  if (!c.allowed) return "off";
  if (c.rate) return c.rate;
  if (c.capacity) return c.capacity;
  return "";
}

// peekLetIn: may a blob from the room reach the watcher's one peek? Only from
// the member it asked, still on the room's roster, for this session.
export function peekLetIn(peek, from, msg, onRoster) {
  if (!peek || !msg) return false;
  if (peek.channelId !== msg.peek) return false;
  if (!peek.target || from !== peek.target) return false;
  if (!peek.nonce || msg.n !== peek.nonce) return false; // an ended peek takes nothing
  return !!onRoster;
}

// PeekServer: the sessions a sharer is serving in one call, with the cap, the
// rate limit and load shedding. makeSend({ peerId, kind, tier, nonce, onClose })
// builds the session (a PeekSend in the app, a stub in tests).
export class PeekServer {
  constructor({ makeSend, now = () => Date.now() }) {
    this.makeSend = makeSend;
    this.now = now;
    this.sessions = new Map(); // `${peerId}|${kind}` -> { peerId, fpr, kind, tier, nonce, send, at }
    this.starts = new Map(); // peerId -> [times a session was started]
    this.denied = new Map(); // peerId -> true once "busy" was said
    this.limitedSince = 0;
  }

  key(peerId, kind) {
    return `${peerId}|${kind}`;
  }

  // rate: one new session per watcher every 2 s, ten a minute; beyond that
  // one "busy", then silence.
  rate(peerId) {
    const now = this.now();
    const list = (this.starts.get(peerId) || []).filter((t) => now - t < 60000);
    this.starts.set(peerId, list);
    const last = list[list.length - 1] || 0;
    if (list.length >= 10 || (last && now - last < 2000)) {
      if (this.denied.get(peerId)) return "silent";
      this.denied.set(peerId, true);
      return "busy";
    }
    return "";
  }

  // capacity: room for one more watcher of this source? One session per
  // watcher per source; a new want from the same watcher replaces its old one.
  capacity(peerId, kind) {
    let n = 0;
    for (const s of this.sessions.values()) if (s.kind === kind && s.peerId !== peerId) n++;
    return n >= PEEK_MAX_PER_STREAM ? "full" : "";
  }

  viewCount(kind, except = "") {
    let n = 0;
    for (const s of this.sessions.values()) if (s.kind === kind && s.tier === "view" && s.peerId !== except) n++;
    return n;
  }

  // open starts serving; the caller has been through peekServeLetIn.
  open({ peerId, fpr, kind, tier, nonce }) {
    this.close(peerId, kind, "replaced");
    const now = this.now();
    this.starts.set(peerId, [...(this.starts.get(peerId) || []), now]);
    this.denied.delete(peerId);
    const t = tier === "view" && this.viewCount(kind, peerId) < PEEK_MAX_VIEW ? "view" : "thumb";
    const key = this.key(peerId, kind);
    const s = { peerId, fpr, kind, tier: t, nonce, at: now, send: null };
    this.sessions.set(key, s);
    s.send = this.makeSend({
      peerId,
      kind,
      tier: t,
      nonce,
      onClose: (reason) => {
        if (this.sessions.get(key) === s) this.sessions.delete(key);
        this.onClosed?.(s, reason);
      },
    });
    return s;
  }

  find(peerId, nonce) {
    for (const s of this.sessions.values()) if (s.peerId === peerId && s.nonce === nonce) return s;
    return null;
  }

  // setTier: a third viewer at the view tier stays at thumb.
  setTier(s, tier) {
    if (!PEEK_TIERS[tier]) return s.tier;
    if (tier === "view" && this.viewCount(s.kind, s.peerId) >= PEEK_MAX_VIEW) tier = "thumb";
    if (tier !== s.tier) {
      s.tier = tier;
      s.send?.setTier?.(tier);
    }
    return s.tier;
  }

  close(peerId, kind, reason = "bye") {
    const s = this.sessions.get(this.key(peerId, kind));
    if (!s) return;
    this.sessions.delete(this.key(peerId, kind));
    s.send?.close?.(reason);
  }

  closePeer(peerId, reason = "bye") {
    for (const s of [...this.sessions.values()]) if (s.peerId === peerId) this.close(s.peerId, s.kind, reason);
  }

  closeKind(kind, reason = "ended") {
    for (const s of [...this.sessions.values()]) if (s.kind === kind) this.close(s.peerId, s.kind, reason);
  }

  closeAll(reason = "bye") {
    for (const s of [...this.sessions.values()]) this.close(s.peerId, s.kind, reason);
  }

  // eyes: whom this page is serving, for its heartbeat.
  eyes() {
    return [...new Set([...this.sessions.values()].map((s) => s.fpr).filter(Boolean))];
  }

  // shed: the mesh says our upload or encoder is struggling (limited) or not.
  // People in the call come first: after 5 s every view drops to thumb; after
  // 10 s the newest peek is closed, and again every 5 s while it lasts.
  // Returns the sessions closed, for the caller to tell their watchers.
  shed(limited) {
    const now = this.now();
    if (!limited) {
      this.limitedSince = 0;
      return [];
    }
    if (!this.limitedSince) this.limitedSince = now;
    const long = now - this.limitedSince;
    if (long < 5000) return [];
    for (const s of this.sessions.values()) if (s.tier === "view") this.setTier(s, "thumb");
    if (long < 10000 || !this.sessions.size) return [];
    const newest = [...this.sessions.values()].sort((a, b) => b.at - a.at)[0];
    this.close(newest.peerId, newest.kind, "full");
    this.limitedSince = now - 5000; // the next one only after another 5 s
    return [newest];
  }
}
