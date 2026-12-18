// A mute with no end: the sentinel deadline the service writes, and the words
// every surface uses for it instead of a date in the year 9999.
import { MUTE_NO_END, MUTE_FOREVER, muteHasNoEnd, muteLeft, mutedNote, mutedTitle } from "./muteend.js";

let failures = 0;
const eq = (got, want, msg) => {
  if (got !== want) {
    console.error(`  FAIL ${msg}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    failures++;
  }
};

// The same instant the Go side names (internal/app/govern.go MuteForever).
eq(new Date(MUTE_FOREVER * 1000).toISOString(), "9999-12-31T23:59:59.000Z", "the sentinel is the last second of 9999");
eq(MUTE_NO_END < 0, true, "no end is a negative minutes value");

eq(muteHasNoEnd(MUTE_FOREVER), true, "the sentinel");
eq(muteHasNoEnd(MUTE_FOREVER + 1), true, "later than the sentinel reads the same");
eq(muteHasNoEnd(String(MUTE_FOREVER)), true, "as a string");
eq(muteHasNoEnd(1_800_000_000), false, "a real deadline");
eq(muteHasNoEnd(0), false, "not muted");
eq(muteHasNoEnd(undefined), false, "missing");

const now = 1_800_000_000;
eq(mutedNote(MUTE_FOREVER, now), "You're muted here until a moderator unmutes you.", "composer, no end");
eq(mutedNote(now + 600, now), "You're muted here — you can post again in 10 minutes.", "composer, timed");
eq(mutedNote(now + 30, now), "You're muted here — you can post again in 30 seconds.", "composer, seconds");

eq(mutedTitle(MUTE_FOREVER), "Muted until unmuted", "badge, no end");
eq(mutedTitle(0), "Muted", "badge, no deadline");
eq(mutedTitle(now).startsWith("Muted until "), true, "badge, timed");
eq(mutedTitle(now).includes("9999"), false, "a timed badge is not the sentinel");

eq(muteLeft(0), "1 second", "never zero, and singular");
eq(muteLeft(3600), "1 hour", "an hour");
eq(muteLeft(7200), "2 hours", "hours");
eq(muteLeft(3 * 86400), "3 days", "days");

if (failures) {
  console.error(`muteend: ${failures} failure(s)`);
  process.exit(1);
}
console.log("muteend: ok");
