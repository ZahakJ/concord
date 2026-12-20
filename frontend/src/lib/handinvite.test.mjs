// Run with: node src/lib/handinvite.test.mjs
import { word, line, fresh, out, triesLine, message } from "./handinvite.js";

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

if (fails) {
  console.error(`${fails} failed`);
  process.exit(1);
}
console.log("handinvite: ok");
