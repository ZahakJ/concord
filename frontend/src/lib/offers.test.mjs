// Run with: node src/lib/offers.test.mjs
import { offerEnds, nudgeOffer, ownerLine, canGive, canMove, pickable } from "./offers.js";

let fails = 0;
function eq(got, want, what) {
  if (JSON.stringify(got) !== JSON.stringify(want)) {
    fails++;
    console.error("FAIL:", what, "\n  got ", JSON.stringify(got), "\n  want", JSON.stringify(want));
  }
}
const day = Date.UTC(2026, 11, 27, 12) / 1000;

eq(offerEnds({ expires: day + 90 * 86400 }, "en-US"), "March 27", "an offer ends ninety days on");
eq(nudgeOffer([]), null, "no offers, no line");
eq(nudgeOffer([{ pid: "a", accepted: true }, { pid: "b" }]).pid, "b", "an unanswered offer comes first");
eq(nudgeOffer([{ pid: "a", accepted: true }]).pid, "a", "an accepted one still waiting is said");
eq(nudgeOffer([{ pid: "b" }], { b: true }), null, "a dismissed line stays gone");

const off = ownerLine({ state: "offered", since: day, expires: day + 90 * 86400 }, "Malik", "en-US");
eq(off.startsWith("Offered to Malik on December 27."), true, "the owner is told to whom and since when");
eq(off.includes("Nobody else can see whom it is for"), true, "and that it is blind");
eq(ownerLine({ state: "waiting" }, "Malik", "en-US").includes("goes out by itself"), true, "a waiting offer says it goes out by itself");
eq(ownerLine({ state: "declined", since: day }, "Chen", "en-US").startsWith("Chen turned it down on December 27."), true, "the owner is told who turned it down");
eq(ownerLine({ state: "offered", since: day, expires: day }, "", "en-US").includes("a member"), true, "an unknown addressee");

eq(canGive({ member: "", hasId: true }, null), true, "an unlinked name can be given");
eq(canGive({ member: "", hasId: true, base: "retired" }, null), false, "not a retired one");
eq(canGive({ member: "", hasId: true, base: "held", deleted: true }, null), false, "not Discord's deleted account");
eq(canGive({ member: "", hasId: true, invite: { status: "minted" } }, null), false, "not while a personal link is out");
eq(canGive({ member: "", hasId: true, invite: { status: "expired" } }, null), true, "an expired link is no bar");
eq(canGive({ member: "" }, null), false, "not one with no id");
eq(canGive({ member: "X" }, null), false, "a linked one is moved, not given");
eq(canGive({ you: true }, null), false, "not the owner's own");
eq(canGive({}, { state: "offered" }), false, "not while an offer is out");
eq(canGive({ hasId: true }, { state: "declined" }), true, "again after a decline");
eq(canMove({ member: "X" }, null), true, "a linked name can be moved");
eq(canMove({ member: "X", you: true }, null), false, "not the owner's own");
eq(canMove({ member: "X" }, { state: "offered" }), false, "not while an offer is out");

const ms = [
  { fingerprint: "o", name: "Owner" },
  { fingerprint: "h", name: "Holder" },
  { fingerprint: "b", name: "Bot", bot: true },
  { fingerprint: "m", name: "Malik" },
  { fingerprint: "a", name: "amina" },
];
eq(pickable(ms, { self: "o", holder: "h" }).map((m) => m.fingerprint), ["a", "m"], "everyone but the owner, the holder and bots");
eq(pickable(ms, { self: "o", holder: "", q: "MAL" }).map((m) => m.fingerprint), ["m"], "the query matches names");

if (fails) {
  console.error(`${fails} failed`);
  process.exit(1);
}
console.log("offers: ok");
