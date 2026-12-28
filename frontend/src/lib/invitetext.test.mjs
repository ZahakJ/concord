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

// A guild name from a link is cleaned before it is shown (review 0.69.38).
{
  const { cleanInviteName } = await import("./invitetext.js");
  const assert = (await import("node:assert/strict")).default;
  assert.equal(cleanInviteName("Bad‮emaN\n\tGuild"), "BademaN Guild");
  assert.equal([...cleanInviteName("x".repeat(500))].length, 65);
  console.log("invitetext clean: ok");
}

// Whole or cut, wrapped or not (walkthrough 0.69.38).
{
  const { peekInvite, inviteCodeIn } = await import("./invitetext.js");
  const assert = (await import("node:assert/strict")).default;
  const code = "CI1ARAKGyw9Tl9gcYKTpLXG1-j5B0JlbnplbmUBJgAkCAESIC8_153b0J6rjhq4yaEYovzU469ZhBxIr9cA1lr1z8EsAAAA";
  assert.equal(peekInvite(code).whole, true);
  assert.equal(peekInvite(code).name, "Benzene");
  for (const cut of [code.slice(0, 40), code.slice(0, 60), code.slice(0, code.length - 6)]) {
    const p = peekInvite(cut);
    assert.ok(!p || p.whole === false, `a cut code reads whole: ${cut.length}`);
  }
  assert.equal(inviteCodeIn(code.slice(0, 50) + "\n" + code.slice(50)), code);
  assert.equal(inviteCodeIn("   " + code), code);
  console.log("invitetext whole: ok");
}
