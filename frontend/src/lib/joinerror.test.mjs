// The Join dialog's failure copy, per cause (`npm test`). The raw core string
// must never be the message, and an offline inviter must not be blamed on the
// code.
import { joinFailure } from "./joinerror.js";
import { humanError } from "./errors.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};

const banned = joinFailure(new Error("app: invite rejected: you are banned from this guild"));
assert(/banned/.test(banned.title) && !/fresh|new code/.test(banned.title), "ban says banned, no fresh-code advice");
assert(!banned.field, "a ban is not the field's fault");

const removed = joinFailure("app: invite rejected: you were removed from this guild");
assert(/removed/.test(removed.title), "removal says removed");

// A DM invite someone else already redeemed: say so, calmly, from the core's
// string and from humanError's sentence alike. Not the field's fault.
const used = joinFailure("app: invite rejected: this invite was already used");
assert(used.title === "This invite was already used." && /new one/.test(used.detail), "a used DM invite says so");
assert(!used.field, "a used invite is not the field's fault");
assert(humanError("app: invite rejected: this invite was already used") === "This invite was already used. Ask for a new one.", "humanError maps a used invite");
assert(joinFailure(humanError("app: invite rejected: this invite was already used")).title === used.title, "mapped used invite");

const bad = joinFailure("bad invite code");
assert(bad.field && /whole invite code/.test(bad.title), "a malformed code marks the field");

const offline = joinFailure("Couldn't reach them — they're probably offline, or on a network this device can't get to from here.");
assert(/code is fine/.test(offline.title) && /online/.test(offline.detail), "offline inviter: the code is fine, they need to be online");
const dial = joinFailure("net: open invite stream: connection failed");
assert(dial.title === offline.title, "a raw dial failure reads as offline");

const gone = joinFailure("app: invite rejected: unknown guild");
assert(/isn't in the guild/.test(gone.title), "inviter who left");

const raw = "app: invite rejected: something nobody planned for";
const other = joinFailure(raw);
assert(!other.title.includes("app:") && !other.detail.includes("app:"), "no raw core string");

// The dialog is handed humanError()'s sentence, not the core's: the mapped
// words must still find their cause.
assert(/banned/.test(joinFailure(humanError("app: invite rejected: you are banned from this guild")).title), "mapped ban");
assert(joinFailure(humanError("app: bad invite code")).field === true, "mapped bad code is the field's fault");

// A committer that turns the join down without a reason ("invite failed")
// gets its own sentence, raw or through humanError, not the generic fallback.
const refused = joinFailure("app: invite rejected: invite failed");
assert(/couldn't add this device/.test(refused.title) && /earlier copy/.test(refused.detail), "a refused join is not 'that code didn't get you in'");
assert(/couldn't add this device/.test(joinFailure(humanError("app: invite rejected: invite failed")).title), "mapped refused join");

// An answer that does not match the guild it names: the core joined nothing,
// and the dialog says so in its own sentence, raw or through humanError.
const mismatch = "app: this invite's copy of the guild does not match the guild";
for (const m of [mismatch, humanError(mismatch)]) {
  const f = joinFailure(m);
  assert(/doesn't match the guild it names/.test(f.title) && /nothing was saved/.test(f.detail) && f.field === false, "a mismatched answer has its own sentence");
}
assert(/doesn't match the guild it names/.test(humanError(mismatch)) && !humanError(mismatch).includes("app:"), "humanError maps the mismatch");

if (failures) {
  console.error(`\n${failures} joinerror test(s) failed`);
  process.exit(1);
}
console.log("joinerror.test.mjs: all checks passed");
