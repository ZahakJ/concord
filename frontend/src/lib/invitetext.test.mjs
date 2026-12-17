// The copied invitation, and reading the code back out of it.
import assert from "node:assert/strict";
import { JOIN_HINT, inviteCodeIn, inviteText } from "./invitetext.js";

const code = "CI1" + "AQhMYW50ZXJuX01ha2Vyc19ndWlsZF9pZF9oZXJlX19fX19fX18".repeat(4);

// What Copy invite puts on the clipboard: the sentence, the code, the hint.
const t = inviteText("Lantern Makers", code);
assert.equal(t, `Join Lantern Makers on Concord: ${code}\n${JOIN_HINT}`);
assert.match(JOIN_HINT, /Join with an invite code/);
assert.match(JOIN_HINT, /GitHub, as ZahakJ\/concord/, "says where to get Concord");
// Nothing beyond what the code carries: no link, no web address of any kind.
assert.doesNotMatch(t, /https?:|www\.|\.com|\.app|concord:\/\//i);
// A name with odd whitespace stays on one line; no name still reads.
assert.equal(inviteText("  Night\n  Owls ", code).split("\n")[0], `Join Night Owls on Concord: ${code}`);
assert.equal(inviteText("", code).split("\n")[0], `Join my guild on Concord: ${code}`);

// Join takes the whole message, the bare code, or the code with stray space.
assert.equal(inviteCodeIn(t), code);
assert.equal(inviteCodeIn(code), code);
assert.equal(inviteCodeIn(`  ${code}\n`), code);
// A guild named like a code does not fool it: the real code is longer.
assert.equal(inviteCodeIn(inviteText("CI1fakefakefake", code)), code);
// A legacy code (base64url JSON, no prefix) inside the sentence.
const legacy = "eyJnIjoiZ3VpbGQiLCJuIjoiTGFudGVybiIsInAiOiJwZWVyIiwiYSI6WyIvaXA0LzEuMi4zLjQvdGNwLzEiXX0";
assert.equal(inviteCodeIn(`Join Lantern on Concord: ${legacy}\n${JOIN_HINT}`), legacy);
// Text with no code comes back trimmed, for the core to refuse.
assert.equal(inviteCodeIn("  hello there "), "hello there");

console.log("invitetext: ok");
