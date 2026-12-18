// callflow.js — what a call in a direct message IS, from one side of it.
//
// A DM call used to have no state of its own. "Ringing" was whatever the stage
// derived from being alone in the room, so every way of becoming alone again —
// the other person hanging up, a decline nobody heard about, a ring nobody
// answered — re-entered it: the caller was told "Ringing…" after the call had
// ended, a declined call rang on for half a minute and then sat open forever,
// the callee's ringtone went on for as long as the caller stayed in the room,
// and the sidebar said "Voice connected" in green with a clock counting ring
// time as call time. Each surface was locally reasonable and the sum lied.
//
// So the call is a small state machine, one per DM channel, the same on every
// device, and every surface reads it instead of guessing:
//
//   caller                                    callee
//   ------                                    ------
//   idle --dial--> ringing                    idle --ring--> incoming
//                  unreachable  (nobody of        incoming --accept--> idle (we join;
//                    theirs is online; still         the join makes us "active")
//                    times out, they see a           incoming --decline--> ended:declined
//                    missed call on return)          incoming --tick ≥ RING_MS--> ended:missed
//   ringing|unreachable --arrive--> active         incoming --gone--> ended:missed
//   ringing|unreachable --declined--> ended:declined   (caller hung up / timed out)
//   ringing|unreachable --tick ≥ RING_MS--> ended:missed
//   ringing|unreachable --hangup--> ended:cancelled  incoming --elsewhere--> ended:elsewhere
//                                                    (another page of this node answered)
//   active --hangup--> ended:ended            (we pressed End call)
//   active --depart(goodbye, nobody left)--> active, alone   (1:1: they left; the
//                                              call stays up for us, so they
//                                              can come back, and ends when
//                                              the last one leaves)
//   active --depart(goodbye from a page going away)--> reconnecting (GRACE_MS)
//   active --depart(no goodbye, nobody left)--> reconnecting (LOST_MS)  (1:1: their
//                                              network dropped or their app died)
//   reconnecting --present/arrive--> active    (they came back: same call, same clock)
//   reconnecting --tick ≥ GRACE_MS, page went away--> active, alone
//   reconnecting --tick ≥ LOST_MS, no goodbye--> ended:ended
//   reconnecting --hangup--> ended:ended
//
//   A goodbye is not always a hang-up. Reloading or closing the page sends one
//   too (lib/api.js leaveVoiceOnUnload), and a reload is somebody who means to
//   be right back. A goodbye that says it came from a page going away (the
//   announce's optional `reason: "unload"`, which an older peer ignores and an
//   older sender never sets) shows "Reconnecting…" for GRACE_MS; if they
//   rejoin inside it the call simply carries on, and if they do not they have
//   left, which leaves us in the call as any leave does.
//
//   No goodbye at all (their heartbeat stopped: the network dropped, the app
//   was killed) holds a 1:1 behind "Reconnecting…" for LOST_MS, long enough
//   for a phone to change networks, and then ends it. Before this a lone call
//   stayed open with nobody in it until we hung up, and in the background that
//   kept the microphone, the call service and its locks for as long as the
//   other side was gone, and let them walk back into a live microphone with no
//   ring on this side.
//
//   Ringing is entered ONCE per call. Once anybody has answered, being alone in
//   the room again is "everyone else left" (a group) or the end of the call (a
//   1:1) — never "Ringing…".
//
// Both sides time the ring with the same RING_MS. The callee cannot see the
// caller's clock, so it counts from the moment it first heard the call, which
// is never earlier than the caller's start: the caller always gives up first,
// and its leave stops the callee's ring on the same beat. The callee's own
// timer is the backstop for a caller who never gives up — an older client
// does not, and that is exactly the case where a ringtone used to sound
// forever.
//
// A decline is a signalling blob sent straight to the caller's devices (see
// declineBlob). It deliberately carries no `channelId` field, because every
// client before it opened a media connection for any blob naming the room: an
// older caller drops it unread and behaves exactly as it always did, which is
// to ring out and leave a "Missed call".
//
// Records. Exactly one line per call per side, saying what happened on THAT
// side:
//   · nobody answered (cancelled / timed out / unreachable) — the caller posts
//     the shared "call-missed" line, as it always has: "You called — no answer"
//     to the caller, "Missed call from Ada" to the callee (who was perhaps
//     offline, which is why it has to travel).
//   · declined — the caller posts the same shared kind with content "Declined":
//     "Ben declined" / "You declined Ada's call". An older client ignores the
//     content and shows its old missed-call line, which is what it said before.
//   · answered, then ended — each side writes its OWN "Call ended · 2m" locally;
//     it never travels, because an older client would render a new shared kind
//     as a plain message, and the two sides' lengths differ by a second anyway.
//   · group DM, somebody else answered and we never did — a local "Missed call
//     from Ada", because the caller's shared line is only posted when NOBODY
//     answered, and the member who ignored the ring was otherwise left with no
//     trace a call ever happened.

export const RING_MS = 30000;
// How long a 1:1 waits for somebody whose page went away (a reload, a closed
// tab) before the call is over.
export const GRACE_MS = 10000;
// How long a 1:1 waits for somebody who went without a goodbye (their
// heartbeat stopped) before the call is over and our microphone is released.
export const LOST_MS = 60000;
// How long a call that has somebody's presence in the room, but no media
// connection to anyone yet, waits for one. Presence is a node saying it is in
// the room; only a connection says a person's page is there to talk to. A node
// whose page had gone (a suspended phone tab) kept saying it, and a call into
// that room counted as answered the moment it was placed.
// A minute: the mesh retries hard for about half of that and slowly after, and
// a path that heals inside the minute is a call worth having waited for.
export const CONNECT_MS = 60000;

// How long one person may sit alone in a DM call's room before it ends on its
// own. A DM call is a room that lasts while anyone is in it, so the one who
// left can come back; this is what keeps a forgotten call from holding the
// microphone open all evening.
export const SOLO_MS = 5 * 60 * 1000;

// Content of the shared "call-missed" line for a decline. Anything else is the
// historical "Missed call".
export const DECLINED = "Declined";

const RINGING = new Set(["ringing", "unreachable"]);

export function isRinging(st) {
  return !!st && RINGING.has(st.phase);
}

export function idle() {
  return { phase: "idle" };
}

// step(state, event) → { st, fx }. Pure: the effects are returned as data and
// carried out by whoever owns the side effects (state.svelte.js), so every
// transition can be checked without a call, a network or a clock.
//
// fx entries:
//   { leave: true }                     hang up our side of the call
//   { ring: true|false }                start / stop the incoming ringtone + card
//   { clock: "start" }                  the call is answered: start counting
//   { sendDecline: true }               tell the caller's devices we declined
//   { wire: content }                   post the shared "call-missed" line
//   { local: content }                  write a local-only call record
//   { say: "declined"|"missed"|"ended"|"unreachable"|"failed"|"left" }   tell the user
export function step(st, ev) {
  st = st || idle();
  const same = { st, fx: [] };
  switch (ev.type) {
    // ---- caller ----
    case "dial":
      if (st.phase !== "idle" && st.phase !== "ended") return same;
      return {
        st: {
          phase: ev.reachable === false ? "unreachable" : "ringing",
          role: "caller",
          group: !!ev.group,
          since: ev.now,
          declinedBy: [],
        },
        fx: [],
      };
    case "reach":
      if (!isRinging(st)) return same;
      return { st: { ...st, phase: ev.reachable ? "ringing" : "unreachable" }, fx: [] };
    case "join-existing":
      // We walked into a room somebody else's node was already in: we answered
      // a ring, or rejoined a call in progress. It is a call once a media
      // connection to one of them comes up ("arrive"), and not before: until
      // then it is "joining", with no clock and nothing recorded as answered.
      return {
        st: { phase: "joining", role: st.role || "callee", group: !!ev.group, since: ev.now },
        fx: [],
      };
    case "present":
      // Another account's node announced itself in the room we are in. That
      // brings back a call that was waiting for them; for a ring it only
      // notes that somebody is there, so an answer in the ring's last second
      // still gets CONNECT_MS to connect.
      // …unless we are waiting because every offer to them failed. Their
      // node saying it is there is exactly what it said all along; only a
      // connection ("arrive") brings that call back. Otherwise the next
      // heartbeat undid the wait, and the call never ended.
      if (st.phase === "reconnecting" && st.unreachable) return same;
      if (st.phase === "reconnecting") {
        const { lostAt: _lost, grace: _grace, away: _away, unreachable: _unreach, ...back } = st;
        return { st: { ...back, phase: "active" }, fx: [] };
      }
      if (isRinging(st) && !st.seenAt) return { st: { ...st, seenAt: ev.now }, fx: [] };
      if (st.phase === "active" && st.aloneSince !== undefined && !st.unreachable) return { st: together(st), fx: [] };
      return same;
    case "arrive":
      // A media connection to another account's device is up.
      if (st.phase === "reconnecting") {
        const { lostAt: _lost, grace: _grace, away: _away, unreachable: _unreach, ...back } = st;
        return { st: { ...back, phase: "active" }, fx: [] };
      }
      if (st.phase === "active" && st.aloneSince !== undefined) {
        // Somebody came (back). A call that had never been answered (they
        // declined, then came after all) starts its clock now.
        if (st.answeredAt === undefined) return { st: { ...together(st), answeredAt: ev.now }, fx: [{ clock: "start" }] };
        return { st: together(st), fx: [] };
      }
      if (!isRinging(st) && st.phase !== "joining") return same;
      return { st: { ...st, phase: "active", answeredAt: ev.now }, fx: [{ clock: "start" }] };
    case "declined": {
      if (!isRinging(st)) return same;
      const declinedBy = st.declinedBy.includes(ev.by) ? st.declinedBy : [...st.declinedBy, ev.by];
      // In a group one "no" is not the end of the call: the others may still
      // pick up. It ends when everyone who could answer has said no.
      if (st.group && !ev.everyone) return { st: { ...st, declinedBy }, fx: [{ say: "declined" }] };
      // Declining is not leaving, and it does not end the call for the one
      // who placed it: the caller stays in the room, waiting, and either side
      // can still come to the other. The decline is recorded all the same.
      return {
        st: { ...st, phase: "active", declinedBy, declined: true, aloneSince: ev.now ?? st.since },
        fx: [{ wire: DECLINED }, { say: "declined" }],
      };
    }
    case "tick":
      if (isRinging(st) && ev.now - st.since >= RING_MS && !(st.seenAt && ev.now - st.seenAt < CONNECT_MS)) {
        return {
          st: { ...st, phase: "ended", outcome: "missed" },
          // Their node was in the room and no connection came up: that is a
          // call that could not connect, not a person who did not pick up.
          fx: [{ leave: true }, { wire: "Missed call" }, { say: st.seenAt ? "failed" : st.phase === "unreachable" ? "unreachable" : "missed" }],
        };
      }
      if (st.phase === "reconnecting" && st.away && ev.now - st.lostAt >= GRACE_MS) {
        // Their page went away and did not come back: they have left. The
        // call stays up for us, as it does when they press End call.
        const { lostAt, grace: _grace, away: _away, unreachable: _unreach, ...back } = st;
        return { st: { ...back, phase: "active", aloneSince: lostAt }, fx: [{ say: "left" }] };
      }
      if (st.phase === "reconnecting" && ev.now - st.lostAt >= (st.grace || GRACE_MS)) {
        // They never came back from going quiet. That ends nothing for us:
        // the room stays ours, waiting for them, as it does when they press
        // End call, until they return or SOLO_MS of being alone runs out.
        // One we could not reach stays marked: its heartbeat must not count
        // as them being back (see "present"), or the solo clock never runs.
        const { lostAt, grace: _grace, away: _away, ...back } = st;
        return { st: { ...back, phase: "active", aloneSince: lostAt }, fx: [{ say: "left" }] };
      }
      if (st.phase === "active" && st.aloneSince !== undefined && ev.now - st.aloneSince >= SOLO_MS) {
        return {
          st: { ...st, phase: "ended", outcome: "ended" },
          fx: [
            { leave: true },
            ...(st.answeredAt !== undefined ? [{ local: ended(st.aloneSince - st.answeredAt) }] : []),
            { say: "alone" },
          ],
        };
      }
      if (st.phase === "joining" && ev.now - st.since >= CONNECT_MS) {
        return { st: { ...st, phase: "ended", outcome: "failed" }, fx: [{ leave: true }, { say: "failed" }] };
      }
      if (st.phase === "incoming" && ev.now - st.since >= RING_MS) {
        return { st: { ...st, phase: "ended", outcome: "missed" }, fx: [{ ring: false }, ...calleeMissed(st)] };
      }
      return same;
    case "hangup":
      if (isRinging(st)) {
        return { st: { ...st, phase: "ended", outcome: "cancelled" }, fx: [{ wire: "Missed call" }] };
      }
      if (st.phase === "active" || st.phase === "reconnecting") {
        // Left alone in the room and nobody came back: the call we record is
        // the part somebody else was in.
        // A call that was declined and never answered records nothing more.
        return {
          st: { ...st, phase: "ended", outcome: "ended" },
          fx: st.answeredAt !== undefined ? [{ local: ended((st.aloneSince ?? ev.now) - st.answeredAt) }] : [],
        };
      }
      if (st.phase === "joining") return { st: { ...st, phase: "ended", outcome: "cancelled" }, fx: [] };
      return same;
    case "depart":
      // A 1:1 is a room: when the other person leaves, the call stays up for
      // the one still in it, so the one who left can come back, and it ends
      // when the last person leaves. What still ends it from the far side is
      // a peer that went WITHOUT saying so. A heartbeat that went quiet may be
      // a network problem the mesh is already reconnecting, so it waits
      // LOST_MS behind "Reconnecting…" and only then ends, which is what
      // keeps a lone call from holding the microphone open behind a peer that
      // is never coming back. A page that went away (a reload, a closed tab)
      // gets the short GRACE_MS the same way.
      if (st.group || ev.remaining > 0) return same;
      if (st.phase === "reconnecting" && ev.goodbye && !ev.unload) {
        // We were waiting for them and they said goodbye after all: alone in
        // the room since they were lost.
        const { lostAt, grace: _grace, away: _away, unreachable: _unreach, ...back } = st;
        return { st: { ...back, phase: "active", aloneSince: lostAt }, fx: [{ say: "left" }] };
      }
      // They left before any connection came up: there is no call to hold.
      if (st.phase === "joining" && ev.goodbye) {
        return { st: { ...st, phase: "ended", outcome: "failed" }, fx: [{ leave: true }, { say: "ended" }] };
      }
      if (st.phase !== "active") return same;
      if (!ev.goodbye) {
        const wait = { ...st, phase: "reconnecting", lostAt: ev.now, grace: LOST_MS };
        // ev.unreachable: they did not go quiet, we gave up on connecting to them.
        return { st: ev.unreachable ? { ...wait, unreachable: true } : wait, fx: [] };
      }
      if (ev.unload) return { st: { ...st, phase: "reconnecting", lostAt: ev.now, grace: GRACE_MS, away: true }, fx: [] };
      // aloneSince: from when nobody else was in the call. Our own record of
      // the call stops there if nobody comes back before we leave.
      return { st: { ...st, aloneSince: st.aloneSince ?? ev.now }, fx: [{ say: "left" }] };

    // ---- callee ----
    case "ring":
      if (st.phase !== "idle") return same;
      return {
        st: {
          phase: "incoming",
          role: "callee",
          group: !!ev.group,
          since: ev.now,
          caller: ev.caller || "",
          answeredElsewhere: !!ev.answeredElsewhere,
        },
        fx: [{ ring: true }],
      };
    case "elsewhere":
      // Another page of this same node answered it: that page has the call.
      if (st.phase !== "incoming") return same;
      return { st: { ...st, phase: "ended", outcome: "elsewhere" }, fx: [{ ring: false }] };
    case "seen-answer":
      if (st.phase !== "incoming" || st.answeredElsewhere) return same;
      return { st: { ...st, answeredElsewhere: true }, fx: [] };
    case "accept":
      if (st.phase !== "incoming") return same;
      return { st: idle(), fx: [{ ring: false }] };
    case "decline":
      if (st.phase !== "incoming") return same;
      // A group's caller is not hanging up on our account, so there is nothing
      // to tell it beyond the news; a 1:1 caller ends its side on hearing it.
      return {
        st: { ...st, phase: "ended", outcome: "declined" },
        fx: [{ ring: false }, { sendDecline: true }],
      };
    case "gone":
      // The room emptied. A ring that was still going is a missed call; a call
      // that already ended has nothing more to say.
      if (st.phase === "incoming") {
        return { st: idle(), fx: [{ ring: false }, ...calleeMissed(st)] };
      }
      if (st.phase === "ended") return { st: idle(), fx: [] };
      return same;
    case "reset":
      return { st: idle(), fx: st.phase === "incoming" ? [{ ring: false }] : [] };
    default:
      return same;
  }
}

// A callee's own record of a ring it never answered. Only a group needs one:
// in a 1:1, and in a group nobody answered, the caller's shared line already
// says it.
// The other person is back in a call we were alone in.
function together(st) {
  const { aloneSince: _alone, unreachable: _unreach, ...back } = st;
  return back;
}

function calleeMissed(st) {
  return st.group && st.answeredElsewhere && st.caller ? [{ local: `missed:${st.caller}` }] : [];
}

function ended(ms) {
  return `ended:${Math.max(0, Math.round((ms || 0) / 1000))}`;
}

// ---- reading the records back --------------------------------------------

// callLength turns seconds into the short form a record line uses: "45s",
// "2m", "1h 5m". A call log reads in minutes; the seconds are noise past one.
export function callLength(secs) {
  const s = Math.max(0, Math.floor(secs || 0));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
}

// recordText is what a call line says, for whichever side is reading it.
//   kind     "call-missed" (shared) or "call" (local)
//   content  the line's stored content
//   mine     did this side post it
//   other    the other side's name (the DM peer's name, or the sender's)
//   nameOf   fingerprint → name, for a group's local missed line
export function recordText({ kind, content, mine, other, nameOf = (f) => f }) {
  if (kind === "call") {
    if (content?.startsWith("ended:")) return `Call ended · ${callLength(Number(content.slice(6)))}`;
    if (content?.startsWith("missed:")) return `Missed call from ${nameOf(content.slice(7)) || "someone"}`;
    return "Call";
  }
  if (content === DECLINED) {
    return mine ? `${other || "They"} declined` : `You declined ${other ? `${other}'s` : "a"} call`;
  }
  return mine ? "You called — no answer" : `Missed call from ${other || "someone"}`;
}

// callPreview is the DM list's line for a call record — the same words the
// backend's LastSaid uses (internal/app/snippet.go callPreview), so the row
// reads the same before and after a refresh. "" for anything not a call.
export function callPreview(kind, content, mine) {
  if (kind === "call-missed") {
    if (content === DECLINED) return mine ? "Call declined" : "You declined a call";
    return mine ? "You called — no answer" : "Missed call";
  }
  if (kind === "call") {
    if (content?.startsWith("ended:")) return `Call ended · ${callLength(Number(content.slice(6)))}`;
    return "Missed call";
  }
  return "";
}

// ---- the other things a call needs to get right ----------------------------

// declineBlob is the signalling payload a callee sends to each of the caller's
// devices. No `channelId` on purpose — see the top of this file.
export function declineBlob(channelId) {
  return JSON.stringify({ decline: channelId });
}

// parseDecline returns the channel a decline blob is about, or "".
export function parseDecline(raw) {
  try {
    const m = JSON.parse(raw);
    return m && typeof m.decline === "string" && !("channelId" in m) ? m.decline : "";
  } catch {
    return "";
  }
}

// sharersOf: which remote peers have a SCREEN up. The sidebar's "LIVE — click
// to watch" pill is the promise of something to watch, and it was handed to
// anyone with a camera on, so a room of four cameras was four LIVE badges and
// none of them a share.
export function sharersOf(metas) {
  const out = {};
  for (const m of metas) if (m?.peerId && !m.self && m.kind === "screen") out[m.peerId] = true;
  return out;
}

// ownDeviceHolds says whether one of OUR OTHER devices in a DM's room means
// the call is already ours, so this device stays quiet instead of ringing.
//   dev         that device's roster entry { since, links }
//   otherSince  when the first other account's device was seen in the room
// links is how many media connections the device reports (voice.go), absent
// from a device that predates the report. A device that reports none is only
// believed for as long as placing or answering a call takes: after that it is
// a node sitting in the room with nobody behind it, and the call it appears to
// hold would otherwise never ring anywhere.
export const ANSWERING_MS = 10000;
export function ownDeviceHolds(dev, otherSince, now) {
  if (!dev) return false;
  if (dev.links === undefined || dev.links === null) return true;
  if (dev.links > 0) return true;
  const since = dev.since ?? now;
  const age = now - since;
  const placedIt = since <= (otherSince ?? Infinity);
  return placedIt ? age < RING_MS + ANSWERING_MS : age < ANSWERING_MS;
}

// oneDevicePerPerson: two devices of one account in a room are one
// participant. That happens for a moment every time a call moves between a
// person's devices ("Switch here"): the new one joins, and the old one leaves
// once the new one is connected. The stage shows one tile per account and the
// room plays one of them, so nobody sees the person twice or hears them echo.
//   ids        the mesh's peers, in its order
//   fprOf      peerId -> account fingerprint
//   connected  peerId -> whether its connection is up
//   since      peerId -> when it joined the room (ms)
// Of one account's devices the newest connected one is shown; while none is
// connected, the one that was there first. Returns { shown, hidden }.
export function oneDevicePerPerson(ids, fprOf, connected, since) {
  const pick = {};
  for (const id of ids) {
    const f = fprOf[id];
    if (!f) continue;
    const cur = pick[f];
    if (cur === undefined) {
      pick[f] = id;
      continue;
    }
    const a = !!connected[cur];
    const b = !!connected[id];
    const sa = since[cur] ?? 0;
    const sb = since[id] ?? 0;
    if (a !== b) {
      if (b) pick[f] = id;
    } else if (a ? sb > sa : sb < sa) {
      pick[f] = id;
    }
  }
  const shown = [];
  const hidden = [];
  for (const id of ids) {
    const f = fprOf[id];
    if (!f || pick[f] === id) shown.push(id);
    else hidden.push(id);
  }
  return { shown, hidden };
}

// lingeringDevices: the accounts whose devices have BOTH been in the room for
// longer than graceMs, which a moving call never takes: one of them did not
// leave. Somebody in the room twice is told by a mark on their one tile.
// Returns shown peerId -> how many devices of that account are in the room.
//   shown      the stage's peers (oneDevicePerPerson's shown)
//   ids        every peer in the mesh
export function lingeringDevices(shown, ids, fprOf, since, now, graceMs) {
  const byFpr = {};
  for (const id of ids) {
    const f = fprOf[id];
    if (f) (byFpr[f] ||= []).push(since[id] ?? now);
  }
  const out = {};
  for (const id of shown) {
    const all = byFpr[fprOf[id]] || [];
    if (all.length < 2) continue;
    const newest = Math.max(...all);
    if (now - newest > graceMs) out[id] = all.length;
  }
  return out;
}

// lingeringOwnDevice: after this device asked its other devices at takeAt to
// hand over a call, the one of them still heard in the room more than graceMs
// later: the request did not reach it, or it refused it (its clock more than
// the window off ours). Returns its peer id, or "".
//   room   the room's roster: peerId -> { fingerprint, ts }
export function lingeringOwnDevice(room, selfFpr, myPeerId, takeAt, graceMs) {
  for (const [pid, e] of Object.entries(room || {})) {
    if (pid === myPeerId || e?.fingerprint !== selfFpr) continue;
    if ((e.ts ?? 0) > takeAt + graceMs) return pid;
  }
  return "";
}

// A peer whose connection the watchdog gave up on ("failed") leaves the stage
// after FAILED_DROP_MS, and presence does not bring it back for shunDelay(n):
// a minute the first time, doubling to five. A signalling message from it
// brings it back at once, because that is a page that is running.
export const FAILED_DROP_MS = 30000;
export function shunDelay(n) {
  return Math.min(60000 * 2 ** Math.max(0, n || 0), 300000);
}

// GHOST_MS is how long a media connection may exist for a peer the room's
// presence does not list. Presence and signalling race — an offer can land a
// beat before that peer's first heartbeat — so a fresh one gets this long;
// after that it is a connection to somebody who is not in the call, which is
// what a closed second window used to leave on everybody's stage for good.
export const GHOST_MS = 12000;

// ghostsToReap(meshPeers, roster, firstSeen, now) → { reap, firstSeen }.
//   meshPeers  peer ids the mesh holds
//   roster     { peerId: … } presence for the room
//   firstSeen  { peerId: ms } when each unlisted peer was first noticed
export function ghostsToReap(meshPeers, roster, firstSeen, now) {
  const next = {};
  const reap = [];
  for (const pid of meshPeers) {
    if (roster[pid]) continue;
    const at = firstSeen[pid] ?? now;
    if (now - at >= GHOST_MS) reap.push(pid);
    else next[pid] = at;
  }
  return { reap, firstSeen: next };
}

// signalIsFor says whether a signalling blob may be applied to the call in
// `ownChannel`. `verified` is the channel the node checked the sender's
// membership against and handed over beside the blob; the blob's own word
// for its channel is not what decides, because a blob can be written to say
// one thing to the node's parser and another to this one. The call is the
// verified one or the blob is dropped, and a blob that names a different
// channel than the one it was verified for is dropped too.
export function signalIsFor(verified, blobChannel, ownChannel) {
  if (typeof verified !== "string" || !verified || !ownChannel) return false;
  if (verified !== ownChannel) return false;
  return blobChannel === verified;
}

// ownDevicePlacedCall: one of OUR devices was in a DM's room first and the
// other side came in while it was still ringing out, so this is our own
// outgoing call, whether or not it has connected. A device of ours never
// rings for it: the owner's desktop said "Avicenna is calling you" for the
// call his phone placed, once the phone had gone longer without a connection
// than ownDeviceHolds believes a device with none. A device of ours that sat
// in the room for longer than a ring before anyone came is not a caller (it
// is the ghost ownDeviceHolds is about), and the call rings as before.
//   entries  the room's roster entries { fingerprint, since, ts }
export function ownDevicePlacedCall(entries, self) {
  const at = (i) => i.since ?? i.ts ?? 0;
  const others = entries.filter((i) => i.fingerprint !== self);
  if (!others.length) return false;
  const otherSince = Math.min(...others.map(at));
  return entries.some((i) => i.fingerprint === self && at(i) <= otherSince && otherSince - at(i) < RING_MS);
}

// callerOf: who a ring names. The first in the room of another account; never
// ourselves, whose devices may well have been there first.
export function callerOf(entries, self) {
  const at = (i) => i.since ?? i.ts ?? 0;
  return [...entries].filter((i) => i.fingerprint !== self).sort((a, b) => at(a) - at(b))[0]?.fingerprint || "";
}
