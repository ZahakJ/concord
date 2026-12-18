// Peeks, wired to the app: the watcher's one session, the sharer's server,
// the doors on both sides, and the room's view of who is watching.
//
// The rules (design: concord-peek-design.md, section 3):
//   - A peek blob is routed here by its kind, which the core decided, before
//     the mesh's door; the mesh never sees one (lib/voice.js drops any that
//     reach it). signalLetIn and the presence door are unchanged.
//   - The sharer serves only a watcher whose peek the room has heard (so the
//     room sees its eye), only in an unlocked ordinary guild room it holds the
//     call in, only a source it shares and lets be peeked, within the cap.
//     Anything else gets one deny.
//   - The watcher takes an offer only from the member it asked, for the
//     session it started.
//   - Locking the room, the source stopping, the setting going off, the
//     watcher joining or going quiet: each ends the peek.
import { S, nameFor, isCallLocked, callSettled, isBlocked, flashSlot } from "./state.svelte.js";
import { api } from "./api.js";
import { own } from "./lookup.js";
import { callIce } from "./callice.js";
import { PeekSend, PeekRecv, peekNonce, PEEK_DENIALS } from "./peek.js";
import { parsePeek, peekServeLetIn, peekLetIn, PeekServer, liveFlag } from "./peekdoor.js";

// A heard peek lasts three 2 s beats; an eye stays up at least this long after
// the peek ends, so a short one is still seen.
const PEEKER_TTL = 6000;
const EYE_LINGER = 1500;
// A want that lands just before its watcher's presence waits this long.
const WANT_HOLD_MS = 2000;
// No offer this long after asking: "Couldn't reach the stream".
const OFFER_WAIT_MS = 4000;
// No picture this long after the offer: the same.
const FRAME_WAIT_MS = 12000;
// A hover peek in a hidden tab ends after this long.
const HIDDEN_MS = 5000;

// peekEnabled: the feature flag, on unless this device turns it off
// (localStorage "concord.peek" = "0").
export function peekEnabled() {
  try {
    return localStorage.getItem("concord.peek") !== "0";
  } catch {
    return false;
  }
}

function guildOf(ch) {
  return S.guilds.find((g) => g.channels?.some((c) => c.id === ch)) || null;
}

// ordinaryVoiceRoom: a voice channel of an ordinary guild. DMs, group DMs and
// meetings have no peeks.
export function ordinaryVoiceRoom(ch) {
  const g = guildOf(ch);
  if (!g || g.kind) return false;
  return g.channels.some((c) => c.id === ch && c.type === "voice");
}

function hasWebRTC() {
  return typeof RTCPeerConnection === "function";
}

// roomSources: who in a room shares what for peeks, from their heartbeats.
export function roomSources(ch) {
  const out = [];
  for (const [peerId, p] of Object.entries(own(S.voiceRosters, ch) || {})) {
    const live = p?.live || "";
    if (live.includes("s")) out.push({ peerId, fingerprint: p.fingerprint, kind: "screen" });
    if (live.includes("c")) out.push({ peerId, fingerprint: p.fingerprint, kind: "camera" });
  }
  return out;
}

// canPeek: may this page ask to peek at a room at all? The sharer's door is
// what enforces it; this keeps the UI from asking.
export function canPeek(ch) {
  return (
    peekEnabled() &&
    hasWebRTC() &&
    ordinaryVoiceRoom(ch) &&
    !isCallLocked(ch) &&
    S.voice?.channelId !== ch &&
    S.joiningVoice !== ch
  );
}

// roomEyes: the fingerprints watching a room, as the room sees them: everyone
// heard announcing a peek, everyone any member says it serves, and whom this
// page serves. Never somebody who is in the room.
export function roomEyes(ch) {
  const now = Date.now();
  const roster = own(S.voiceRosters, ch) || {};
  const inRoom = new Set(Object.values(roster).map((p) => p?.fingerprint));
  if (S.voice?.channelId === ch) inRoom.add(S.identity?.fingerprint);
  const out = new Set();
  for (const p of Object.values(own(S.voicePeekers, ch) || {})) {
    if (!p?.fingerprint) continue;
    if (p.gone && now - p.gone > EYE_LINGER) continue;
    out.add(p.fingerprint);
  }
  for (const p of Object.values(roster)) for (const f of p?.eyes || []) out.add(f);
  if (S.voice?.channelId === ch && server) for (const f of server.eyes()) out.add(f);
  for (const f of inRoom) out.delete(f);
  return [...out];
}

function relayPeek(to, ch, nonce, msg) {
  // peek and n first; nothing here ever carries channelId or decline.
  const blob = JSON.stringify({ peek: ch, n: nonce, ...msg });
  Promise.resolve(api.relaySignal(to, blob)).catch(() => {});
}

// ---- the watcher ----

let recv = null;
let renewTimer = null;
let offerTimer = null;
let frameTimer = null;
let hiddenAt = 0;

async function iceFor(ch) {
  const noThirdParty = S.prefs.noThirdPartyIce !== false;
  try {
    const cfg = await api.callIceServers();
    const forceRelay = S.prefs.hideCallIp === true && cfg?.relayAvailable === true;
    return { iceServers: callIce(cfg?.iceServers, { noThirdParty }), iceTransportPolicy: forceRelay ? "relay" : "all" };
  } catch {
    return { iceServers: callIce(null, { noThirdParty }), iceTransportPolicy: "all" };
  }
}

function setPeek(patch) {
  if (!S.peek) return;
  S.peek = { ...S.peek, ...patch };
}

function clearWatcherTimers() {
  clearInterval(renewTimer);
  clearTimeout(offerTimer);
  clearTimeout(frameTimer);
  renewTimer = offerTimer = frameTimer = null;
}

const WANT_GAP_MS = 2100; // just over the sharer's 2 s per-watcher rate (peekdoor.js)
const lastWant = new Map(); // sharer peer id -> when we last asked it
const retriedBusy = new Set(); // rooms whose "busy" was already tried again

// startPeek: begin watching a room's shared source. Without a source there is
// no connection and no announcement: the card shows the roster only.
export async function startPeek(ch, { kind = "", target = "", tier = "thumb", mode = "hover" } = {}) {
  if (!canPeek(ch)) return false;
  const sources = roomSources(ch);
  const src =
    sources.find((s) => (!target || s.peerId === target) && (!kind || s.kind === kind)) ||
    sources.find((s) => s.kind === "screen") ||
    sources[0];
  if (S.peek && (S.peek.channelId !== ch || S.peek.target !== src?.peerId || S.peek.kind !== src?.kind)) endPeek();
  // Already watching this (or on the way): nothing to do. A peek that ended,
  // or was refused, starts again.
  if (S.peek?.channelId === ch && (S.peek.state === "connecting" || S.peek.state === "live")) return true;
  if (S.peek) S.peek = null;
  if (!src) {
    S.peek = { channelId: ch, kind: "", target: "", fingerprint: "", nonce: "", tier, mode, state: "none", stream: null, speaking: [], since: Date.now() };
    return false;
  }
  const nonce = peekNonce();
  S.peek = {
    channelId: ch,
    kind: src.kind,
    target: src.peerId,
    fingerprint: src.fingerprint,
    nonce,
    tier,
    mode,
    state: "connecting",
    stream: null,
    speaking: [],
    since: Date.now(),
  };
  try {
    await api.peekVoice(ch);
  } catch {
    if (S.peek?.nonce === nonce) stopWatching("failed");
    return false;
  }
  if (S.peek?.nonce !== nonce) return false;
  renewTimer = setInterval(() => {
    if (S.peek?.nonce !== nonce) return;
    api.peekVoice(ch).catch(() => {});
  }, 2000);
  const ice = await iceFor(ch);
  if (S.peek?.nonce !== nonce) return false;
  recv = new PeekRecv({
    ...ice,
    send: (m) => relayPeek(src.peerId, ch, nonce, m),
    onTrack: (stream) => {
      if (S.peek?.nonce !== nonce) return;
      clearTimeout(frameTimer);
      retriedBusy.delete(ch);
      setPeek({ stream, state: "live" });
    },
    onSpeaking: (fprs) => {
      if (S.peek?.nonce === nonce) setPeek({ speaking: fprs });
    },
    onClose: (reason) => {
      if (S.peek?.nonce !== nonce || S.peek.state !== "live" && S.peek.state !== "connecting") return;
      stopWatching(reason === "failed" || reason === "tripwire" || reason === "error" ? "failed" : "ended");
    },
  });
  // The sharer takes one new peek from a watcher every 2 s and says "busy" to
  // a faster one. Closing a card and opening it again, or switching streams,
  // can be quicker than that: wait out the rest here rather than be refused.
  const gap = WANT_GAP_MS - (Date.now() - (lastWant.get(src.peerId) || 0));
  if (gap > 0) {
    await new Promise((r) => setTimeout(r, gap));
    if (S.peek?.nonce !== nonce) return false;
  }
  lastWant.set(src.peerId, Date.now());
  relayPeek(src.peerId, ch, nonce, { t: "want", kind: src.kind, tier });
  offerTimer = setTimeout(() => {
    if (S.peek?.nonce === nonce && S.peek.state === "connecting" && !recv?.accepted) stopWatching("failed");
  }, OFFER_WAIT_MS);
  return true;
}

// stopWatching ends the connection and the announcement but keeps S.peek, with
// why, for the card or viewer to say so. Its last frame stays where it is.
export function stopWatching(state = "ended") {
  const p = S.peek;
  clearWatcherTimers();
  if (recv) {
    const r = recv;
    recv = null;
    r.close("bye");
  }
  if (!p) return;
  if (p.target && p.nonce && p.state !== "failed" && state !== "joining") {
    relayPeek(p.target, p.channelId, p.nonce, { t: "bye" });
  }
  if (p.nonce) api.unpeekVoice(p.channelId).catch(() => {});
  S.peek = { ...p, state, nonce: "" };
}

// endPeek: the peek is over and nothing of it is shown any more.
export function endPeek() {
  if (!S.peek) return;
  retriedBusy.delete(S.peek.channelId);
  stopWatching("ended");
  S.peek = null;
}

// setPeekTier: the card grew into the viewer, or back.
export function setPeekTier(tier) {
  const p = S.peek;
  if (!p || p.tier === tier) return;
  setPeek({ tier, mode: tier === "view" ? "view" : p.mode });
  if (p.target && p.nonce) relayPeek(p.target, p.channelId, p.nonce, { t: "tier", tier });
}

// retryPeek: "Try again", once, by hand.
export function retryPeek() {
  const p = S.peek;
  if (!p) return;
  const { channelId, kind, target, tier, mode } = p;
  S.peek = null;
  startPeek(channelId, { kind, target, tier, mode });
}

function watcherSignal(v, msg) {
  const p = S.peek;
  const onRoster = !!own(own(S.voiceRosters, v.channelId) || {}, v.from);
  if (!peekLetIn(p, v.from, msg, onRoster)) return;
  switch (msg.t) {
    case "offer":
      clearTimeout(offerTimer);
      if (typeof msg.sdp !== "string") return;
      recv?.accept(msg.sdp).then((ok) => {
        if (ok && S.peek?.nonce === p.nonce && S.peek.state === "connecting") {
          frameTimer = setTimeout(() => {
            if (S.peek?.nonce === p.nonce && S.peek.state === "connecting") stopWatching("failed");
          }, FRAME_WAIT_MS);
        }
      });
      return;
    case "ice":
      recv?.addIce(msg.c);
      return;
    case "deny": {
      const why = PEEK_DENIALS.includes(msg.why) ? msg.why : "off";
      // "busy" is the sharer's call still settling, or asking too fast: one
      // quiet second try after the rate's gap, then the card says so.
      if (why === "busy" && !retriedBusy.has(S.peek?.channelId)) {
        const { channelId, kind, target, tier, mode } = S.peek;
        retriedBusy.add(channelId);
        stopWatching("connecting");
        setTimeout(() => {
          if (S.peek?.channelId === channelId && S.peek.state === "connecting" && !S.peek.nonce) {
            S.peek = null;
            startPeek(channelId, { kind, target, tier, mode });
          }
        }, WANT_GAP_MS);
        return;
      }
      stopWatching(why);
      return;
    }
    case "bye":
      stopWatching("ended");
      return;
  }
}

// ---- the sharer ----

let server = null;
let lastState = "";
const pendingWants = new Map(); // peerId -> { v, msg, at }
const deniedNonces = new Set();

function serverFor() {
  if (server) return server;
  server = new PeekServer({
    makeSend: ({ peerId, kind, tier, nonce, onClose }) => {
      const ch = S.voice?.channelId;
      const mesh = S.voice?.mesh;
      const track = mesh?.peekTrack(kind);
      if (!ch || !track) {
        queueMicrotask(() => onClose("nothing"));
        return null;
      }
      const ps = new PeekSend({
        track,
        kind,
        tier,
        iceServers: mesh.iceServers,
        iceTransportPolicy: mesh.iceTransportPolicy,
        send: (m) => relayPeek(peerId, ch, nonce, m),
        onClose,
      });
      ps.start();
      return ps;
    },
  });
  server.onClosed = (s, reason) => {
    const ch = S.voice?.channelId;
    if (ch && s.nonce) {
      // Tell the watcher why, unless it is the one who went.
      if (reason === "locked" || reason === "full" || reason === "off") relayPeek(s.peerId, ch, s.nonce, { t: "deny", why: reason });
      else if (reason !== "bye" && reason !== "silent" && reason !== "gone" && reason !== "replaced") relayPeek(s.peerId, ch, s.nonce, { t: "bye" });
    }
    syncPeekState();
  };
  return server;
}

function allowFor(kind) {
  return kind === "camera" ? S.prefs.peekCamera === true : S.prefs.peekScreen !== false;
}

function freshPeeker(ch, peerId) {
  const p = own(own(S.voicePeekers, ch) || {}, peerId);
  if (!p || p.gone || Date.now() - p.ts > PEEKER_TTL) return null;
  return p;
}

function deny(v, msg, why) {
  const key = `${v.from}|${msg.n}`;
  if (deniedNonces.has(key)) return;
  if (deniedNonces.size > 256) deniedNonces.clear();
  deniedNonces.add(key);
  relayPeek(v.from, v.channelId, msg.n, { t: "deny", why });
}

const toldPeek = new Set(); // fingerprints already announced this call
function serveWant(v, msg, held = false) {
  const ch = v.channelId;
  const peeker = freshPeeker(ch, v.from);
  if (!peeker && !held) {
    // Its presence may be a moment behind its want.
    pendingWants.set(v.from, { v, msg, at: Date.now() });
    setTimeout(() => {
      const w = pendingWants.get(v.from);
      if (w?.msg === msg) {
        pendingWants.delete(v.from);
        serveWant(v, msg, true);
      }
    }, WANT_HOLD_MS);
    return;
  }
  const kind = msg.kind === "camera" ? "camera" : "screen";
  const fpr = peeker?.fingerprint || "";
  const roster = own(S.voiceRosters, ch) || {};
  const inRoster =
    !!own(roster, v.from) || !!own(S.voicePeerFpr, v.from) || (!!fpr && Object.values(roster).some((p) => p?.fingerprint === fpr));
  const base = peekServeLetIn({
    inRoom: S.voice?.channelId === ch,
    ordinary: ordinaryVoiceRoom(ch),
    locked: isCallLocked(ch),
    settled: callSettled(),
    eye: !!peeker,
    inRoster,
    blocked: !!fpr && isBlocked(fpr),
    publishing: !!S.voice?.mesh?.videoSources?.[kind],
    allowed: peekEnabled() && allowFor(kind),
    rate: "",
    capacity: "",
  });
  if (base === "nope") return; // not somebody this page answers at all
  if (base) return deny(v, msg, base);
  const srv = serverFor();
  const rate = srv.rate(v.from);
  if (rate === "silent") return;
  if (rate) return deny(v, msg, rate);
  const cap = srv.capacity(v.from, kind);
  if (cap) return deny(v, msg, cap);
  srv.open({ peerId: v.from, fpr, kind, tier: msg.tier === "view" ? "view" : "thumb", nonce: msg.n });
  // The first time somebody peeks during this call, the sharer is told in so
  // many words; after that the eye on the stage says it.
  if (fpr && !toldPeek.has(fpr)) {
    toldPeek.add(fpr);
    flashSlot("peek", `${nameFor(fpr)} is peeking at your ${kind === "camera" ? "camera" : "screen"}`);
  }
  // The eye goes out with the heartbeat before the first frame does.
  syncPeekState();
}

function serverSignal(v, msg) {
  if (msg.t === "want") return serveWant(v, msg);
  const s = server?.find(v.from, msg.n);
  if (!s) return;
  switch (msg.t) {
    case "answer":
      if (typeof msg.sdp === "string") s.send?.accept(msg.sdp);
      return;
    case "ice":
      s.send?.addIce(msg.c);
      return;
    case "tier":
      server.setTier(s, msg.tier);
      return;
    case "bye":
      server.close(s.peerId, s.kind, "bye");
      return;
  }
}

// syncPeekState tells the core what this page shares for peeks and whom it
// serves, for the heartbeat; only when it changes.
export function syncPeekState() {
  const ch = S.voice?.channelId;
  if (!ch) {
    lastState = "";
    return;
  }
  const live =
    peekEnabled() && ordinaryVoiceRoom(ch) && !isCallLocked(ch)
      ? liveFlag({
          sharing: !!S.sharing,
          cameraOn: !!S.cameraOn,
          allowScreen: S.prefs.peekScreen !== false,
          allowCamera: S.prefs.peekCamera === true,
        })
      : "";
  const eyes = server ? server.eyes() : [];
  const sig = `${ch}|${live}|${eyes.join(",")}`;
  if (sig === lastState) return;
  lastState = sig;
  api.setVoicePeekState(ch, live, eyes).catch(() => {});
}

// ---- hooks the rest of the app calls ----

// onPeekSignal: a voice-signal the core marked as a peek.
export function onPeekSignal(v) {
  const msg = parsePeek(v.data, v.channelId);
  if (!msg) return;
  if (S.voice?.channelId === v.channelId) {
    if (["want", "answer", "tier", "ice", "bye"].includes(msg.t)) serverSignal(v, msg);
    return;
  }
  if (S.peek?.channelId === v.channelId && ["offer", "deny", "ice", "bye"].includes(msg.t)) watcherSignal(v, msg);
}

// notePeekPresence: a peek or unpeek heard on the guild's peek topic.
export function notePeekPresence(v) {
  const ch = v.channelId;
  if (!ch || !v.from || v.from === S.identity?.peerId) return;
  const room = { ...(own(S.voicePeekers, ch) || {}) };
  if (v.action === "peek") {
    // Somebody in the room is not watching it.
    if (own(own(S.voiceRosters, ch) || {}, v.from)) return;
    const was = own(room, v.from);
    room[v.from] = { fingerprint: v.fingerprint, ts: Date.now(), since: was && !was.gone ? was.since : Date.now() };
    S.voicePeekers = { ...S.voicePeekers, [ch]: room };
    const w = pendingWants.get(v.from);
    if (w && w.v.channelId === ch) {
      pendingWants.delete(v.from);
      serveWant(w.v, w.msg, true);
    }
    return;
  }
  if (v.action === "unpeek") {
    if (own(room, v.from)) {
      room[v.from] = { ...room[v.from], gone: Date.now() };
      S.voicePeekers = { ...S.voicePeekers, [ch]: room };
      setTimeout(() => dropPeeker(ch, v.from, true), EYE_LINGER + 50);
    }
    if (S.voice?.channelId === ch) server?.closePeer(v.from, "bye");
  }
}

function dropPeeker(ch, peerId, onlyGone = false) {
  const room = { ...(own(S.voicePeekers, ch) || {}) };
  const p = own(room, peerId);
  if (!p || (onlyGone && !p.gone)) return;
  delete room[peerId];
  const next = { ...S.voicePeekers };
  if (Object.keys(room).length) next[ch] = room;
  else delete next[ch];
  S.voicePeekers = next;
}

// notePeekJoin: a join heard in a room. A watcher who joins is a member now:
// no eye, and its peek closes once the mesh has it, or after 5 s.
export function notePeekJoin(v) {
  const ch = v.channelId;
  if (own(own(S.voicePeekers, ch) || {}, v.from)) dropPeeker(ch, v.from);
  if (S.voice?.channelId === ch && server?.sessions.size) {
    const peerId = v.from;
    if (![...server.sessions.values()].some((s) => s.peerId === peerId)) return;
    const until = Date.now() + 5000;
    const check = () => {
      if (!server) return;
      if (S.voicePeerStatus[peerId]?.state === "connected" || Date.now() >= until) server.closePeer(peerId, "joined");
      else setTimeout(check, 250);
    };
    check();
  }
  // The member we were watching left the room in all but name? No: a join is
  // a heartbeat. A leave is handled by notePeekLeave.
}

// notePeekLeave: somebody left a room. If it was whom we watch, it is over.
export function notePeekLeave(v) {
  if (S.peek?.channelId === v.channelId && S.peek.target === v.from && S.peek.nonce) stopWatching("ended");
}

// peekOnLock: a room locked. Members close every peek; a watcher stops.
export function peekOnLock(ch) {
  if (S.voice?.channelId === ch) {
    server?.closeAll("locked");
    syncPeekState();
  }
  if (S.peek?.channelId === ch && S.peek.nonce) stopWatching("locked");
  else if (S.peek?.channelId === ch && S.peek.state === "none") setPeek({ state: "locked" });
}

// peekSourceChanged: our screen or camera started or stopped.
export function peekSourceChanged(kind, on) {
  if (!on) server?.closeKind(kind, "ended");
  syncPeekState();
}

// setPeekAllowed: the sharer's "People outside the call can peek" switch.
// Turning it off ends every peek on that source at once.
export function peekAllowChanged(kind, on) {
  if (!on) server?.closeKind(kind, "off");
  syncPeekState();
}

let lastSpeakAt = 0;
let speakTimer = null;
// peekSpeaking: who is talking in our call, as booleans by fingerprint, to
// whoever we serve; at most four times a second.
export function peekSpeaking(keys) {
  if (!server?.sessions.size) return;
  const send = () => {
    lastSpeakAt = Date.now();
    speakTimer = null;
    const fprs = (S.voiceSpeaking || [])
      .map((k) => (k === "self" ? S.identity?.fingerprint : own(S.voicePeerFpr, k)))
      .filter(Boolean)
      .sort();
    for (const s of server?.sessions.values() || []) s.send?.sendSpeaking(fprs);
  };
  void keys;
  const wait = 250 - (Date.now() - lastSpeakAt);
  if (wait <= 0) send();
  else if (!speakTimer) speakTimer = setTimeout(send, wait);
}

// peekLimited: the mesh's stats say our sending is held back.
export function peekLimited(limited) {
  server?.shed(limited);
}

// peekCallEnded: we left our call. Every peek we served ends.
export function peekCallEnded() {
  server?.closeAll("ended");
  server = null;
  lastState = "";
  pendingWants.clear();
  toldPeek.clear();
}

// peekBeforeJoin: we are joining a room. A peek at it ends first; nothing of
// it is reused.
export function peekBeforeJoin(ch) {
  if (S.peek?.channelId === ch) stopWatching("joining");
  else if (S.peek) endPeek();
}

// Watchers whose presence stopped, and the watcher's hidden-tab rule.
if (typeof window !== "undefined") {
  setInterval(() => {
    const now = Date.now();
    for (const [ch, room] of Object.entries(S.voicePeekers || {})) {
      for (const [pid, p] of Object.entries(room)) {
        if (!p.gone && now - p.ts > PEEKER_TTL) {
          dropPeeker(ch, pid);
          if (S.voice?.channelId === ch) server?.closePeer(pid, "gone");
        }
      }
    }
    if (S.peek?.nonce && S.peek.mode === "hover" && document.hidden) {
      if (!hiddenAt) hiddenAt = now;
      else if (now - hiddenAt > HIDDEN_MS) endPeek();
    } else hiddenAt = 0;
  }, 1000);
  window.addEventListener("pagehide", () => {
    if (S.peek?.nonce) endPeek();
  });
}

// The watcher's name for a fingerprint, for the card and the eye line.
export function peekName(fpr) {
  return nameFor(fpr);
}

// A test seam for the end-to-end proofs, off unless this device asks for it
// (localStorage "concord.peek.debug" = "1"). It reaches nothing the card does
// not: it starts and ends this page's own peek and reads what it shows.
if (typeof window !== "undefined") {
  try {
    if (localStorage.getItem("concord.peek.debug") === "1") {
      window.__concordPeek = {
        startPeek,
        endPeek,
        setPeekTier,
        canPeek,
        roomEyes,
        roomSources,
        state: () => (S.peek ? { ...S.peek, stream: !!S.peek.stream } : null),
        serving: () => (server ? [...server.sessions.values()].map((s) => ({ peerId: s.peerId, fpr: s.fpr, kind: s.kind, tier: s.tier })) : []),
      };
    }
  } catch {}
}
