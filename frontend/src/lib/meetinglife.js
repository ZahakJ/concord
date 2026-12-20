// How an instant meeting says when it closes. The core deletes an expired
// meeting on every device once no call is live in it (app/guild.go,
// sweepExpiredMeetings), so the room says ahead of time when that will be, and
// a room that went says why rather than just vanishing from the rail.

const MIN = 60 * 1000;
const HOUR = 60 * MIN;

// closesIn is "3 h", "45 min", "under a minute": how long until at (Unix
// ms), or "" once it has passed.
export function closesIn(at, now = Date.now()) {
  const left = at - now;
  if (!(left > 0)) return "";
  if (left < MIN) return "under a minute";
  if (left < HOUR) return `${Math.ceil(left / MIN)} min`;
  if (left < 48 * HOUR) return `${Math.round(left / HOUR)} h`;
  return `${Math.round(left / (24 * HOUR))} days`;
}

// meetingLifeLine is the room's line about its expiry, and whether it is a
// warning (under an hour left, or past it with the call still going).
export function meetingLifeLine(at, now = Date.now()) {
  if (!at) return null;
  const left = closesIn(at, now);
  if (!left) {
    return { text: "This meeting has expired. It closes on every device once the call ends.", warn: true };
  }
  return { text: `This meeting closes in ${left}, on every device.`, warn: at - now < HOUR };
}

// closedMeetings lists the meetings in before that are gone from after and
// whose expiry had passed: the ones the sweep closed, which deserve a word.
// A meeting left by hand, or one gone before its time, is not one of them.
export function closedMeetings(before, after, now = Date.now()) {
  const still = new Set((after || []).map((g) => g.id));
  return (before || []).filter(
    (g) => g.kind === "meeting" && !still.has(g.id) && g.meetingExpires > 0 && g.meetingExpires <= now,
  );
}
