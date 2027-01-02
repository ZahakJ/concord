// Run with: node src/lib/handinvite.test.mjs
import { word, line, fresh, out, triesLine, message, whyNot, whyNobody, refusedCode } from "./handinvite.js";

let fails = 0;
function eq(got, want, what) {
  if (JSON.stringify(got) !== JSON.stringify(want)) {
    fails++;
    console.error("FAIL:", what, "\n  got ", JSON.stringify(got), "\n  want", JSON.stringify(want));
  }
}
const day = Date.UTC(2026, 11, 20, 12) / 1000;

eq(word(null), "", "no invite, no word");
eq(word({ status: "minted" }), "link out", "a minted link is out");
eq(word({ status: "linked", code: true }), "check code", "a redemption to check");
eq(word({ status: "confirmed" }), "", "a confirmed link is drawn as the member");
eq(word({ status: "expired" }), "link expired", "expired");

const ask = line({ status: "linked", code: true, device: "android", redeemed: day, tries: 3 }, "Ada", "en-US");
eq(ask.includes("Ask them, in the chat you sent the link to"), true, "the check says which chat");
eq(ask.includes("Never read a code out first"), true, "and that the owner never reads it out");
eq(line({ status: "confirmed", confirmedBy: "owner" }, "Ada", "en-US").includes("by you, by hand"), true, "confirmed by hand");
eq(line({ status: "minted", expires: day }, "Ada", "en-US"), "A link for Ada is out, until December 20. It works once.", "out until");

eq(fresh({ invitable: true }), true, "never invited");
eq(fresh({ invitable: true, invite: { status: "minted" } }), false, "a link out is not fresh");
eq(fresh({ invitable: true, invite: { status: "expired" } }), true, "expired is fresh");
eq(fresh({ invitable: false }), false, "not invitable");
eq(out({ status: "sent" }), true, "sent is out");
eq(out({ status: "linked" }), false, "linked is not out");

eq(triesLine({ mismatch: false }), "", "no mismatch, no line");
eq(triesLine({ mismatch: true, status: "confirmed" }), "", "a confirmed link has no tries line");
eq(triesLine({ mismatch: true, status: "linked", code: true, tries: 2 }).startsWith("That code did not match. 2 tries left"), true, "two left");
eq(triesLine({ mismatch: true, status: "linked", code: true, tries: 1 }).startsWith("That code did not match. One more try"), true, "one left");
eq(triesLine({ mismatch: true, status: "linked", code: false }).startsWith("Three codes"), true, "closed");

eq(
  message({ name: "Ada", expires: "2027-01-19", url: "https://x/j#c=CP1abc" }, "Benzene"),
  "Ada, this is your personal invite to Benzene on Concord. It works once, until 2027-01-19; don't pass it on. https://x/j#c=CP1abc",
  "a list line names the person",
);
// With the moment, the date is written as the sheet writes it, in the
// reader's own zone: 23:30 UTC on 18 January is already the 19th east of it
// and still the 18th west of it, and the message says what the sheet says.
{
  const at = Date.UTC(2027, 0, 18, 23, 30) / 1000;
  const l = { name: "Ada", expires: "2027-01-18", expiresAt: at, url: "https://x/j#c=CP1abc" };
  const sheet = line({ status: "minted", expires: at }, "Ada", "en-GB");
  const local = new Date(at * 1000).toLocaleDateString("en-GB", { day: "numeric", month: "long" });
  eq(message(l, "Benzene", "en-GB").includes(`until ${local};`), true, "the message date is local");
  eq(sheet.includes(local), true, "the sheet date is local");
}

// Every reason the core gives has its own plain sentence, naming the person.
for (const code of ["noexport", "searching", "noserver", "mirror", "bot", "deleted", "noid", "linked", "retired", "offered"]) {
  const w = whyNot(code, "Rami");
  eq(w.length > 20 && w !== whyNot("someday", "Rami"), true, `${code} has its own words`);
  eq(/Manage says why/.test(w), false, `${code} says the reason, not where to look`);
}
eq(/locate the export/i.test(whyNot("noexport", "Rami")), true, "no author map: says what to do");
eq(whyNot("noid", "Rami").includes("Rami"), true, "names the person");
eq(whyNot("", "Rami"), "", "no reason, no words");
eq(whyNot("someday", "Rami"), "Rami can't get a personal invite.", "an unknown code still says something true");
eq(refusedCode("app: this name cannot be invited (noexport)"), "noexport", "the reason in a refused mint");
eq(refusedCode("app: this name cannot be invited"), "", "an old core gives none");
eq(refusedCode(null), "", "nothing");
eq(whyNobody("noexport").includes("locate the export"), true, "the page says what to do");
eq(whyNobody("noserver").includes("Locate the export again"), true, "and for a map with no guild id");
eq(whyNobody(""), "", "nothing to say");
eq(/locate/i.test(whyNot("searching", "Rami")) || /locate/i.test(whyNobody("searching")), false, "while the core reads the export, no Locate step is asked for");

if (fails) {
  console.error(`${fails} failed`);
  process.exit(1);
}
console.log("handinvite: ok");
