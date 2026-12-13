import {
  step,
  idle,
  isRinging,
  RING_MS,
  GRACE_MS,
  LOST_MS,
  DECLINED,
  SOLO_MS,
  recordText,
  callLength,
  declineBlob,
  parseDecline,
  sharersOf,
  ghostsToReap,
  GHOST_MS,
  callPreview,
  CONNECT_MS,
  ANSWERING_MS,
  FAILED_DROP_MS,
  ownDeviceHolds,
  oneDevicePerPerson,
  lingeringDevices,
  lingeringOwnDevice,
  ownDevicePlacedCall,
  callerOf,
  shunDelay,
  signalIsFor,
} from "./callflow.js";

let failures = 0;
const check = (name, ok) => {
  if (!ok) {
    failures++;
    console.log("  FAIL", name);
  }
};
const has = (fx, pred) => fx.some(pred);
const run = (st, ...evs) => {
  let fx = [];
  for (const ev of evs) ({ st, fx } = step(st, ev));
  return { st, fx };
};

// ---- caller ----
let r = step(idle(), { type: "dial", now: 0, reachable: true });
check("dial while they are online rings", r.st.phase === "ringing" && isRinging(r.st) && r.fx.length === 0);
r = step(idle(), { type: "dial", now: 0, reachable: false });
check("dial while nobody of theirs is online is unreachable, not ringing", r.st.phase === "unreachable" && isRinging(r.st));
r = run(idle(), { type: "dial", now: 0, reachable: false }, { type: "reach", reachable: true });
check("they come online mid-ring: unreachable becomes ringing", r.st.phase === "ringing");
r = run(idle(), { type: "dial", now: 0 }, { type: "reach", reachable: false });
check("they drop mid-ring: ringing becomes unreachable", r.st.phase === "unreachable");

r = run(idle(), { type: "dial", now: 0 }, { type: "arrive", now: 5000 });
check("they answer: active, and the clock starts then", r.st.phase === "active" && r.st.answeredAt === 5000 && has(r.fx, (f) => f.clock === "start"));
r = run(idle(), { type: "dial", now: 0, reachable: false }, { type: "arrive", now: 5000 });
check("an unreachable callee who answers is answered", r.st.phase === "active");

r = run(idle(), { type: "dial", now: 0 }, { type: "declined", by: "ben", now: 4000 });
check(
  "1:1 decline: the caller stays in the room, waiting; Declined is posted and said",
  r.st.phase === "active" && r.st.aloneSince === 4000 && !has(r.fx, (f) => f.leave) && has(r.fx, (f) => f.wire === DECLINED) && has(r.fx, (f) => f.say === "declined"),
);
{
  const d = r.st;
  let q = step(d, { type: "arrive", now: 9000 });
  check("they come after declining: the call starts, clock and all", q.st.phase === "active" && q.st.answeredAt === 9000 && q.st.aloneSince === undefined && has(q.fx, (f) => f.clock === "start"));
  q = step(d, { type: "hangup", now: 9000 });
  check("the caller gives up after a decline: ended, no call length recorded", q.st.phase === "ended" && q.fx.length === 0);
  q = step(d, { type: "tick", now: 4000 + SOLO_MS });
  check("nobody comes for SOLO_MS: it ends on its own, and says why", q.st.phase === "ended" && has(q.fx, (f) => f.leave) && has(q.fx, (f) => f.say === "alone") && !has(q.fx, (f) => f.local));
}
r = run(idle(), { type: "dial", now: 0, group: true }, { type: "declined", by: "ben", now: 4000 });
check("group: one decline keeps ringing the others", r.st.phase === "ringing" && r.st.declinedBy.includes("ben") && !has(r.fx, (f) => f.leave));
r = run(idle(), { type: "dial", now: 0, group: true }, { type: "declined", by: "ben", now: 4000, everyone: true });
check("group: when everyone has declined, the caller waits in the room", r.st.phase === "active" && r.st.aloneSince === 4000 && !has(r.fx, (f) => f.leave));
r = run(idle(), { type: "dial", now: 0 }, { type: "arrive", now: 1 }, { type: "declined", by: "ben", now: 2 });
check("a stale decline after the answer changes nothing", r.st.phase === "active" && r.fx.length === 0);

r = run(idle(), { type: "dial", now: 0 }, { type: "tick", now: RING_MS - 1 });
check("still ringing just before the timeout", r.st.phase === "ringing" && r.fx.length === 0);
r = run(idle(), { type: "dial", now: 0 }, { type: "tick", now: RING_MS });
check(
  "ring timeout: caller hangs up and posts the missed-call line",
  r.st.phase === "ended" && r.st.outcome === "missed" && has(r.fx, (f) => f.leave) && has(r.fx, (f) => f.wire === "Missed call") && has(r.fx, (f) => f.say === "missed"),
);
r = run(idle(), { type: "dial", now: 0, reachable: false }, { type: "tick", now: RING_MS });
check("unreachable also times out, and says why", r.st.outcome === "missed" && has(r.fx, (f) => f.say === "unreachable"));
r = run(idle(), { type: "dial", now: 0 }, { type: "arrive", now: 10 }, { type: "tick", now: RING_MS * 10 });
check("an answered call never times out", r.st.phase === "active");

r = run(idle(), { type: "dial", now: 0 }, { type: "hangup", now: 3000 });
check(
  "caller hangs up while ringing: cancelled, missed-call line, no second leave",
  r.st.outcome === "cancelled" && has(r.fx, (f) => f.wire === "Missed call") && !has(r.fx, (f) => f.leave),
);
r = run(idle(), { type: "dial", now: 0 }, { type: "arrive", now: 1000 }, { type: "hangup", now: 121000 });
check(
  "hanging up an answered call writes a local Call ended record with its length",
  r.st.outcome === "ended" && has(r.fx, (f) => f.local === "ended:120") && !has(r.fx, (f) => f.wire),
);

// ---- the other side leaving ----
const gActive0 = () => run(idle(), { type: "dial", now: 0, group: true }, { type: "arrive", now: 1000 }).st;
const active = run(idle(), { type: "dial", now: 0 }, { type: "arrive", now: 1000 }).st;
r = step(active, { type: "depart", goodbye: true, remaining: 0, now: 61000 });
check(
  "1:1: they leave, and the call stays up for us: no hang-up, nothing recorded yet, told once",
  r.st.phase === "active" && r.st.aloneSince === 61000 && !has(r.fx, (f) => f.leave || f.local || f.wire) && has(r.fx, (f) => f.say === "left"),
);
const alone = r.st;
r = run(alone, { type: "tick", now: 61000 + SOLO_MS - 1 });
check("a call the other person left waits for them", r.st.phase === "active" && r.fx.length === 0);
r = run(alone, { type: "tick", now: 61000 + SOLO_MS });
check(
  "…for SOLO_MS, then ends on its own, timed to when they left",
  r.st.phase === "ended" && has(r.fx, (f) => f.leave) && has(r.fx, (f) => f.local === "ended:60") && has(r.fx, (f) => f.say === "alone"),
);
r = run(alone, { type: "present", now: 90000 });
check("their node back in the room: no longer alone, same call", r.st.phase === "active" && r.st.aloneSince === undefined && r.st.answeredAt === 1000);
r = run(alone, { type: "arrive", now: 90000 });
check("they rejoin and connect: same call, clock untouched", r.st.phase === "active" && r.st.aloneSince === undefined && !has(r.fx, (f) => f.clock));
r = run(alone, { type: "hangup", now: 200000 });
check("we leave last, alone: the record is the part they were in", r.st.phase === "ended" && has(r.fx, (f) => f.local === "ended:60"));
r = run(alone, { type: "arrive", now: 90000 }, { type: "hangup", now: 200000 });
check("they came back and we leave: the record is the whole call", has(r.fx, (f) => f.local === "ended:199"));
r = run(alone, { type: "arrive", now: 90000 }, { type: "depart", goodbye: true, remaining: 0, now: 100000 }, { type: "hangup", now: 200000 });
check("left alone a second time: the record runs to the second leave", has(r.fx, (f) => f.local === "ended:99"));
// ---- the other side gone without a goodbye (network dropped, app killed) ----
const lost = { type: "depart", goodbye: false, remaining: 0, now: 61000 };
r = step(active, lost);
check("1:1: a heartbeat that went quiet is not a hang-up: Reconnecting", r.st.phase === "reconnecting" && r.fx.length === 0);
r = run(active, lost, { type: "tick", now: 61000 + GRACE_MS });
check("a lost peer gets the long grace, not the reload one", r.st.phase === "reconnecting" && r.fx.length === 0);
r = run(active, lost, { type: "tick", now: 61000 + LOST_MS - 1 });
check("still reconnecting just inside the long grace", r.st.phase === "reconnecting");
r = run(active, lost, { type: "arrive", now: 100000 });
check(
  "they come back inside the long grace: the same call carries on",
  r.st.phase === "active" && r.st.answeredAt === 1000 && r.st.grace === undefined && r.st.lostAt === undefined && r.fx.length === 0,
);
r = run(active, lost, { type: "arrive", now: 100000 }, { type: "tick", now: 61000 + LOST_MS + 5000 });
check("a call that came back is not ended by the old grace", r.st.phase === "active");
r = run(active, lost, { type: "tick", now: 61000 + LOST_MS });
check(
  "nobody back in a minute: we stay in the room, alone since they went",
  r.st.phase === "active" && r.st.aloneSince === 61000 && !has(r.fx, (f) => f.leave) && has(r.fx, (f) => f.say === "left"),
);
r = run(active, lost, { type: "tick", now: 61000 + LOST_MS }, { type: "tick", now: 61000 + SOLO_MS });
check("…and SOLO_MS after they went it ends, timed to then", r.st.phase === "ended" && has(r.fx, (f) => f.leave) && has(r.fx, (f) => f.local === "ended:60"));
r = run(active, lost, { type: "depart", goodbye: true, remaining: 0, now: 70000 });
check(
  "their goodbye while we wait for them: they left, we stay, alone since they were lost",
  r.st.phase === "active" && r.st.aloneSince === 61000 && r.st.lostAt === undefined && !has(r.fx, (f) => f.leave),
);
r = step(active, { type: "depart", goodbye: false, remaining: 1, now: 61000 });
check("1:1: one of their devices going quiet while another is in is nothing", r.st.phase === "active");
r = step(gActive0(), { type: "depart", goodbye: false, remaining: 0, now: 5000 });
check("group: a quiet heartbeat does not end our side", r.st.phase === "active");
r = run(active, lost, { type: "hangup", now: 62000 });
check("End call while they are lost ends it at once", r.st.phase === "ended" && has(r.fx, (f) => f.local === "ended:61"));
r = step(active, { type: "depart", goodbye: true, remaining: 1, now: 61000 });
check("1:1: one of their two devices leaving is not a hang-up", r.st.phase === "active");
const gActive = run(idle(), { type: "dial", now: 0, group: true }, { type: "arrive", now: 1000 }).st;
r = step(gActive, { type: "depart", goodbye: true, remaining: 0, now: 5000 });
check("group: the others leaving does not end our side, and never rings again", r.st.phase === "active" && !isRinging(r.st));
r = run(active, { type: "depart", goodbye: true, remaining: 0, now: 61000 }, { type: "hangup", now: 62000 });
check("our hang-up after they left writes our record once", r.fx.length === 1 && has(r.fx, (f) => f.local === "ended:60"));
r = run(active, { type: "depart", goodbye: true, remaining: 0, now: 61000 }, { type: "hangup", now: 62000 }, { type: "hangup", now: 63000 });
check("…and a second hang-up writes nothing", r.fx.length === 0);

// ---- every offer to them failed and they were dropped from the stage ----
// Their node goes on announcing itself. That must not bring the call back:
// it did, on every heartbeat, and the call never ended with the mic open.
const gaveUp = { type: "depart", goodbye: false, unreachable: true, remaining: 0, now: 61000 };
r = step(active, gaveUp);
check("a peer we could not reach: Reconnecting, marked unreachable", r.st.phase === "reconnecting" && r.st.unreachable === true);
r = run(active, gaveUp, { type: "present", now: 64000 });
check("its heartbeat does not bring the call back", r.st.phase === "reconnecting" && r.st.lostAt === 61000);
r = run(active, gaveUp, { type: "present", now: 64000 }, { type: "present", now: 67000 }, { type: "tick", now: 61000 + LOST_MS });
check("active, dropped, present, present, tick: alone, still marked unreachable", r.st.phase === "active" && r.st.aloneSince === 61000 && r.st.unreachable === true);
{
  const q = run(r.st, { type: "present", now: 70000 }, { type: "tick", now: 61000 + SOLO_MS });
  check("…its heartbeat does not stop the solo clock: the call ends and our side leaves", q.st.phase === "ended" && has(q.fx, (f) => f.leave) && has(q.fx, (f) => f.local === "ended:60"));
  const back = step(r.st, { type: "arrive", now: 70000 });
  check("…a real connection brings it back, unmarked", back.st.phase === "active" && back.st.aloneSince === undefined && back.st.unreachable === undefined);
}
r = run(active, gaveUp, { type: "present", now: 64000 }, { type: "arrive", now: 65000 });
check("a real connection does bring it back, unmarked", r.st.phase === "active" && r.st.unreachable === undefined && r.st.answeredAt === 1000);
r = run(active, lost, { type: "present", now: 64000 });
check("a heartbeat that had only gone quiet still brings the call back", r.st.phase === "active");

// ---- a page that went away (reload, closed tab) ----
const unload = { type: "depart", goodbye: true, unload: true, remaining: 0, now: 61000 };
r = step(active, unload);
check("1:1: a goodbye from a page going away holds the call as Reconnecting", r.st.phase === "reconnecting" && r.fx.length === 0);
r = run(active, unload, { type: "tick", now: 61000 + GRACE_MS - 1 });
check("still reconnecting just inside the grace", r.st.phase === "reconnecting" && r.fx.length === 0);
r = run(active, unload, { type: "arrive", now: 65000 });
check(
  "they rejoin inside the grace: the same call carries on, clock untouched",
  r.st.phase === "active" && r.st.answeredAt === 1000 && !has(r.fx, (f) => f.clock || f.leave || f.local),
);
r = run(active, unload, { type: "tick", now: 61000 + GRACE_MS });
check(
  "nobody back by the end of the grace: they have left, and the call stays up for us",
  r.st.phase === "active" && r.st.aloneSince === 61000 && !has(r.fx, (f) => f.leave || f.local) && has(r.fx, (f) => f.say === "left"),
);
r = run(active, unload, { type: "tick", now: 61000 + GRACE_MS }, { type: "present", now: 90000 });
check("they come back after the grace: the same call, clock untouched", r.st.phase === "active" && r.st.aloneSince === undefined && r.st.answeredAt === 1000 && r.fx.length === 0);
r = run(active, unload, { type: "tick", now: 61000 + GRACE_MS }, { type: "hangup", now: 99000 });
check("we leave after they never came back: the record stops where they left", has(r.fx, (f) => f.local === "ended:60"));
r = run(active, unload, { type: "hangup", now: 63000 });
check("End call while they are reconnecting ends it at once", r.st.phase === "ended" && has(r.fx, (f) => f.local === "ended:62"));
r = step(gActive, { ...unload });
check("group: an unload goodbye changes nothing, as any goodbye", r.st.phase === "active");
r = step(active, { type: "depart", goodbye: true, unload: false, remaining: 0, now: 61000 });
check("an explicit leave from them keeps our side in the call", r.st.phase === "active" && r.st.aloneSince === 61000);

r = step(idle(), { type: "join-existing", now: 7, group: false });
check("joining a room a node is in is not yet a call: no clock, not answered", r.st.phase === "joining" && r.st.answeredAt === undefined && r.fx.length === 0);
r = run(idle(), { type: "join-existing", now: 7 }, { type: "arrive", now: 900 });
check("the first media connection makes it a call and starts the clock", r.st.phase === "active" && r.st.answeredAt === 900 && has(r.fx, (f) => f.clock === "start"));
r = run(idle(), { type: "join-existing", now: 0 }, { type: "present", now: 10 }, { type: "tick", now: CONNECT_MS - 1 });
check("presence alone never answers a call we joined", r.st.phase === "joining");
r = run(idle(), { type: "join-existing", now: 0 }, { type: "tick", now: CONNECT_MS });
check(
  "a room whose node never connects is left, with no call recorded",
  r.st.phase === "ended" && r.st.outcome === "failed" && has(r.fx, (f) => f.leave) && has(r.fx, (f) => f.say === "failed") && !has(r.fx, (f) => f.local || f.wire),
);
r = run(idle(), { type: "join-existing", now: 0 }, { type: "hangup", now: 5000 });
check("hanging up before any connection records no call", r.st.phase === "ended" && r.fx.length === 0);
r = run(idle(), { type: "join-existing", now: 0 }, { type: "depart", goodbye: true, remaining: 0, now: 5000 });
check("they leave before any connection: our side leaves too", r.st.phase === "ended" && has(r.fx, (f) => f.leave));

// A ring is answered by a connection, not by a node's presence.
r = run(idle(), { type: "dial", now: 0 }, { type: "present", now: 1000 });
check("the callee's node in the room is not an answer", r.st.phase === "ringing" && r.fx.length === 0);
r = run(idle(), { type: "dial", now: 0 }, { type: "present", now: 1000 }, { type: "tick", now: 1000 + Math.max(RING_MS, CONNECT_MS) - 1 });
check("a present node that never connects still gets its connect window", r.st.phase === "ringing");
r = run(idle(), { type: "dial", now: 0 }, { type: "present", now: 1000 }, { type: "tick", now: 1000 + Math.max(RING_MS, CONNECT_MS) });
check("…and then the ring ends as a missed call", r.st.phase === "ended" && r.st.outcome === "missed" && has(r.fx, (f) => f.wire === "Missed call"));
check("…said as a call that could not connect, not as no answer", has(r.fx, (f) => f.say === "failed") && !has(r.fx, (f) => f.say === "missed"));
r = run(idle(), { type: "dial", now: 0 }, { type: "tick", now: RING_MS });
check("a ring nobody's node ever joined is still no answer", has(r.fx, (f) => f.say === "missed"));
r = run(idle(), { type: "dial", now: 0 }, { type: "present", now: RING_MS - 1000 }, { type: "tick", now: RING_MS + 5000 });
check("an answer in the ring's last second has time to connect", r.st.phase === "ringing");
r = run(idle(), { type: "dial", now: 0 }, { type: "present", now: RING_MS - 1000 }, { type: "arrive", now: RING_MS + 5000 });
check("…and connecting makes it a call", r.st.phase === "active" && has(r.fx, (f) => f.clock === "start"));
r = run(active, { type: "depart", goodbye: false, remaining: 0, now: 61000 }, { type: "present", now: 70000 });
check("their node coming back ends Reconnecting…", r.st.phase === "active");

// Our own other device in the room.
check("an own device that predates the report holds the call", ownDeviceHolds({ since: 0 }, 5, 999999));
check("an own device with a connection holds the call", ownDeviceHolds({ since: 0, links: 1 }, 5, 999999));
check("an own device that placed the call holds it while it rings", ownDeviceHolds({ since: 0, links: 0 }, 5, RING_MS));
check("an own device that sat there first and never connected does not", !ownDeviceHolds({ since: 0, links: 0 }, 5, RING_MS + ANSWERING_MS));
check("an own device that just answered holds it while it connects", ownDeviceHolds({ since: 100, links: 0 }, 5, 100 + ANSWERING_MS - 1));
check("…and not once it has had time and has no connection", !ownDeviceHolds({ since: 100, links: 0 }, 5, 100 + ANSWERING_MS));
check("no device holds nothing", !ownDeviceHolds(undefined, 5, 0));

check("a failed peer is kept off the stage for a minute, then longer", shunDelay(0) === 60000 && shunDelay(1) === 120000 && shunDelay(9) === 300000 && FAILED_DROP_MS > 0);
r = step(active, { type: "dial", now: 5 });
check("dial does not restart a call in progress", r.st.phase === "active");

// ---- callee ----
r = step(idle(), { type: "ring", now: 100, caller: "ada" });
check("a ring starts the ringtone", r.st.phase === "incoming" && has(r.fx, (f) => f.ring === true));
const inc = r.st;
r = step(inc, { type: "ring", now: 200, caller: "ada" });
check("a second heartbeat does not restart the ring clock", r.st.since === 100 && r.fx.length === 0);
r = step(inc, { type: "tick", now: 100 + RING_MS - 1 });
check("callee still ringing just before the timeout", r.st.phase === "incoming");
r = step(inc, { type: "tick", now: 100 + RING_MS });
check("callee ring times out on the same clock", r.st.phase === "ended" && r.st.outcome === "missed" && has(r.fx, (f) => f.ring === false) && !has(r.fx, (f) => f.local));
r = run(inc, { type: "tick", now: 100 + RING_MS }, { type: "ring", now: 100 + RING_MS + 3000, caller: "ada" });
check("an old caller still sitting in the room does not re-ring after the timeout", r.st.phase === "ended" && r.fx.length === 0);
r = step(inc, { type: "decline" });
check("decline stops the ring and tells the caller", r.st.phase === "ended" && r.st.outcome === "declined" && has(r.fx, (f) => f.ring === false) && has(r.fx, (f) => f.sendDecline));
r = step(inc, { type: "accept" });
check("accept stops the ring", r.st.phase === "idle" && has(r.fx, (f) => f.ring === false));
r = step(inc, { type: "gone" });
check("caller gave up: ring stops, no local record in a 1:1", r.st.phase === "idle" && has(r.fx, (f) => f.ring === false) && !has(r.fx, (f) => f.local));
r = step(inc, { type: "elsewhere" });
check("answered on another page of this node: the ring stops, nothing is recorded", r.st.phase === "ended" && r.st.outcome === "elsewhere" && has(r.fx, (f) => f.ring === false) && !has(r.fx, (f) => f.local || f.wire || f.sendDecline));
r = run(inc, { type: "elsewhere" }, { type: "ring", now: 5000, caller: "ada" });
check("that page hanging up while the caller is still leaving does not ring here", r.st.phase === "ended" && r.fx.length === 0);
r = run(inc, { type: "elsewhere" }, { type: "gone" });
check("the room emptying after it was answered elsewhere resets for the next call", r.st.phase === "idle" && r.fx.length === 0);
r = run(inc, { type: "decline" }, { type: "gone" });
check("the room emptying after a decline resets for the next call", r.st.phase === "idle" && r.fx.length === 0);

const gInc = step(idle(), { type: "ring", now: 0, caller: "ada", group: true }).st;
r = run(gInc, { type: "seen-answer" }, { type: "gone" });
check("group: somebody else answered, we never did → our own Missed call line", has(r.fx, (f) => f.local === "missed:ada"));
r = step(gInc, { type: "gone" });
check("group: nobody answered → the caller's shared line covers it", !has(r.fx, (f) => f.local));
r = run(gInc, { type: "seen-answer" }, { type: "tick", now: RING_MS });
check("group: ring timed out while the others talk → Missed call line", has(r.fx, (f) => f.local === "missed:ada"));
r = step(inc, { type: "reset" });
check("reset of a ringing call silences it", r.st.phase === "idle" && has(r.fx, (f) => f.ring === false));

// ---- records ----
check("caller's missed", recordText({ kind: "call-missed", content: "Missed call", mine: true, other: "Ben" }) === "You called — no answer");
check("callee's missed", recordText({ kind: "call-missed", content: "Missed call", mine: false, other: "Ada" }) === "Missed call from Ada");
check("caller's declined", recordText({ kind: "call-missed", content: DECLINED, mine: true, other: "Ben" }) === "Ben declined");
check("callee's declined", recordText({ kind: "call-missed", content: DECLINED, mine: false, other: "Ada" }) === "You declined Ada's call");
check("ended", recordText({ kind: "call", content: "ended:125", mine: true }) === "Call ended · 2m");
check("group missed", recordText({ kind: "call", content: "missed:f1", mine: true, nameOf: () => "Ada" }) === "Missed call from Ada");
check("lengths", callLength(45) === "45s" && callLength(60) === "1m" && callLength(3900) === "1h 5m" && callLength(7200) === "2h");

// ---- DM list preview (mirrors internal/app/snippet.go) ----
check("preview: caller's missed", callPreview("call-missed", "Missed call", true) === "You called — no answer");
check("preview: callee's missed", callPreview("call-missed", "Missed call", false) === "Missed call");
check("preview: declined", callPreview("call-missed", DECLINED, true) === "Call declined" && callPreview("call-missed", DECLINED, false) === "You declined a call");
check("preview: ended", callPreview("call", "ended:125", true) === "Call ended · 2m");
check("preview: not a call", callPreview("", "hi", true) === "");

// ---- decline wire ----
check("decline round-trips", parseDecline(declineBlob("ch1")) === "ch1");
check("decline carries no channelId (older meshes would open a connection for it)", !("channelId" in JSON.parse(declineBlob("ch1"))));
check("an ordinary signal is not a decline", parseDecline(JSON.stringify({ channelId: "ch1", description: {} })) === "");
check("garbage is not a decline", parseDecline("{") === "");

// ---- live badge ----
const sh = sharersOf([
  { peerId: "p1", kind: "camera" },
  { peerId: "p2", kind: "screen" },
  { peerId: "me", kind: "screen", self: true },
  { peerId: "p3" },
]);
check("only a remote screen share is LIVE", sh.p2 === true && !sh.p1 && !sh.me && !sh.p3);

// ---- ghost tiles ----
let g = ghostsToReap(["a", "b"], { a: {} }, {}, 1000);
check("an unlisted peer gets a grace first", g.reap.length === 0 && g.firstSeen.b === 1000);
g = ghostsToReap(["a", "b"], { a: {} }, g.firstSeen, 1000 + GHOST_MS);
check("…and is reaped after it", g.reap.length === 1 && g.reap[0] === "b");
g = ghostsToReap(["b"], { b: {} }, { b: 0 }, 99999);
check("a peer that turns up in presence is forgotten, not reaped", g.reap.length === 0 && !("b" in g.firstSeen));

// ---- which call a signalling blob is for ----
check("a blob verified for our call, naming our call, is ours", signalIsFor("room", "room", "room"));
check("a blob verified for another room is not, whatever it says", !signalIsFor("other", "room", "room"));
check("a blob that names another room than it was verified for is not", !signalIsFor("room", "other", "room"));
check("a blob that came with no verified channel is not", !signalIsFor(undefined, "room", "room") && !signalIsFor("", "room", "room"));
check("a blob with no channel of its own is not", !signalIsFor("room", undefined, "room"));
check("no call of ours, nothing applies", !signalIsFor("room", "room", ""));

{
  const fpr = { a1: "A", a2: "A", b: "B" };
  const one = (conn, since) => oneDevicePerPerson(["a1", "b", "a2"], fpr, conn, since);
  const r1 = one({ a1: true, b: true }, { a1: 1, a2: 5, b: 2 });
  check("a moving call shows the connected device while the new one connects", r1.shown.join() === "a1,b" && r1.hidden.join() === "a2");
  const r2 = one({ a1: true, a2: true, b: true }, { a1: 1, a2: 5, b: 2 });
  check("…and the new one once it is connected", r2.shown.join() === "b,a2" && r2.hidden.join() === "a1");
  const r3 = one({}, { a1: 1, a2: 5 });
  check("with neither connected, the one that was there first", r3.shown.join() === "a1,b");
  const r4 = oneDevicePerPerson(["x", "y"], {}, {}, {});
  check("peers of unknown account are all shown", r4.shown.join() === "x,y" && !r4.hidden.length);
}

{
  const fpr = { a1: "A", a2: "A", b: "B" };
  const ids = ["a1", "b", "a2"];
  const since = { a1: 0, b: 0, a2: 10000 };
  check("no mark while a call is moving", !Object.keys(lingeringDevices(["b", "a2"], ids, fpr, since, 20000, 15000)).length);
  const m = lingeringDevices(["b", "a2"], ids, fpr, since, 30000, 15000);
  check("two devices past the switch: a mark on the one tile", m.a2 === 2 && !("b" in m));
  check("one device, no mark", !Object.keys(lingeringDevices(["b"], ["b"], fpr, since, 99999, 15000)).length);
  const room = { me: { fingerprint: "A", ts: 9000 }, old: { fingerprint: "A", ts: 4000 }, b: { fingerprint: "B", ts: 9000 } };
  check("the old device went quiet after the ask: it left", lingeringOwnDevice(room, "A", "me", 2000, 3000) === "");
  check("the old device still heard after the ask: it stayed", lingeringOwnDevice({ ...room, old: { fingerprint: "A", ts: 8000 } }, "A", "me", 2000, 3000) === "old");
  check("others in the room are not ours", lingeringOwnDevice({ b: { fingerprint: "B", ts: 9e9 } }, "A", "me", 0, 0) === "");
}

{
  // Our phone placed the call; the callee came in 5 s later. However long
  // it goes unconnected, it is our call: no ring on our other devices.
  const r = [
    { fingerprint: "ME", since: 1000 },
    { fingerprint: "THEM", since: 6000 },
  ];
  check("our phone's call is ours", ownDevicePlacedCall(r, "ME"));
  check("the ring names them, not us", callerOf(r, "ME") === "THEM");
  // A device of ours that sat in the room long before they came: a ghost,
  // and their call rings as before.
  const ghost = [
    { fingerprint: "ME", since: 0 },
    { fingerprint: "THEM", since: 120000 },
  ];
  check("a ghost of ours is not a caller", !ownDevicePlacedCall(ghost, "ME"));
  // They were first: their call.
  check("their call rings", !ownDevicePlacedCall([{ fingerprint: "THEM", since: 0 }, { fingerprint: "ME", since: 5 }], "ME"));
  check("alone in the room: nothing to say", !ownDevicePlacedCall([{ fingerprint: "ME", since: 0 }], "ME"));
  check("ts stands in for since", ownDevicePlacedCall([{ fingerprint: "ME", ts: 10 }, { fingerprint: "THEM", ts: 20 }], "ME"));
}

console.log(failures ? `callflow.test.mjs: ${failures} failure(s)` : "callflow.test.mjs: OK");
process.exit(failures ? 1 : 0);
