// Two rules for an incoming DM call's ring, shared by the page and (in Java)
// the phone's native ring, so both decide alike.
//
// answerVerdict: what to do with an Answer tapped on the phone's native ring
// (NativeRing.java), which may reach the page late: a cold start from the
// lock screen, or an event retained until the page listened. Joining then
// could put the microphone into a room that has emptied, or into a call
// that rang a minute ago. So the page joins only a call that is still
// ringing here, and gives up on an answer older than ANSWER_LATE_MS.
//
//   "join"  it rings here: answer it
//   "wait"  the page has not caught up with the ring yet: ask again shortly
//   "drop"  too late, or no tap time: never join
export const ANSWER_LATE_MS = 45000;

export function answerVerdict({ phase, at, now }) {
  if (typeof at !== "number" || !Number.isFinite(at)) return "drop";
  if (now - at > ANSWER_LATE_MS || at - now > 5000) return "drop";
  return phase === "incoming" ? "join" : "wait";
}

// The ring cool-down: two rings in one DM that ended unanswered within
// COOL_WINDOW_MS of each other make that DM's next rings silent for COOL_MS.
// The card still shows; only the ringtone stops. One caller cannot keep a
// device ringing on a loop. (RingTracker.java has the same numbers.)
export const COOL_WINDOW_MS = 120000;
export const COOL_MS = 300000;

export function ringCool() {
  return new Map(); // channelId -> { last, until }
}

export function noteUnanswered(cool, channelId, now) {
  const c = cool.get(channelId) || { last: -Infinity, until: 0 };
  if (now - c.last <= COOL_WINDOW_MS) c.until = now + COOL_MS;
  c.last = now;
  cool.set(channelId, c);
}

export function ringQuiet(cool, channelId, now) {
  const c = cool.get(channelId);
  return !!c && now < c.until;
}
