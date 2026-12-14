import { localeFor, setEasternDigits, numLocale, easternDigits } from "./numerals.js";
import { formatClock } from "./clockfmt.js";
import { dayLabel } from "./daylabel.js";
import { sealShort } from "./timestamp.js";
import { renderMarkdown } from "./markdown.js";

let failures = 0;
const check = (what, ok, got) => {
  if (!ok) {
    console.error(`  FAIL ${what}${got !== undefined ? `: ${JSON.stringify(got)}` : ""}`);
    failures++;
  }
};
const EASTERN = /[٠-٩]/;
const WESTERN = /[0-9]/;

// Off: the locales argument every call site passed before.
check("off is undefined", localeFor(false) === undefined);
check("default is off", easternDigits() === false && numLocale() === undefined);

// On: the reader's language with the Arabic-Indic numbering system.
check("en-US on", localeFor(true, "en-US")?.[0] === "en-US-u-nu-arab", localeFor(true, "en-US"));
check("a tag that already has -u- stays well formed", localeFor(true, "en-US-u-ca-gregory")?.[0] === "en-US-u-ca-gregory-nu-arab", localeFor(true, "en-US-u-ca-gregory"));
check("garbage falls back", localeFor(true, "not a tag!!")?.[0] === "en-u-nu-arab", localeFor(true, "not a tag!!"));

const ISO = "2026-12-13T19:28:00";
const loc = localeFor(true, "en-US");
const clock = formatClock(ISO, "24", loc);
check("the feed clock in Eastern digits", EASTERN.test(clock) && !WESTERN.test(clock), clock);
const plain = formatClock(ISO, "24", undefined);
check("and back, the kept formatter re-keyed", plain === "19:28", plain);

const day = dayLabel("2025-03-04", new Date("2026-12-13"), loc);
check("a day divider: digits change, the month stays English", EASTERN.test(day) && /March/.test(day) && !WESTERN.test(day), day);

// The plain libs follow the switch through numLocale.
setEasternDigits(true);
check("switch on", easternDigits() && numLocale()?.[0].endsWith("-nu-arab"));
const seal = sealShort(Date.parse(ISO), { hour12: false });
check("a sealed time chip follows the switch", EASTERN.test(seal) && !WESTERN.test(seal), seal);
check("dayLabel's default locale follows the switch", EASTERN.test(dayLabel("2025-03-04", new Date("2026-12-13"))));
check("Today is still a word", dayLabel(new Date(), new Date()) === "Today");

// What people write is never rewritten.
const body = renderMarkdown("meet at 12:30, room 42", [], null, null, {});
check("message digits stay as typed", body.includes("12:30") && body.includes("42") && !EASTERN.test(body), body);
setEasternDigits(false);
check("switch off", numLocale() === undefined);
setEasternDigits("yes");
check("only true turns it on", numLocale() === undefined);

if (failures) {
  console.error(`numerals: ${failures} failure(s)`);
  process.exit(1);
}
console.log("numerals: ok");
