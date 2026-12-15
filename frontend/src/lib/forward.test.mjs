// forward.test.mjs — the forward token: what it carries, and what it must not.
//
// Run: node src/lib/forward.test.mjs
import assert from "node:assert/strict";
import { buildForward, parseForward, forwardMeta, stripForward, canJump, FWD_RE } from "./forward.js";
import { plainSnippet } from "./snippet.js";

const orig = {
  id: "msgA1b2c3",
  channelId: "chanGeneral",
  sender: "AMNA 2345 ABCD EFGH IJKL MNOP QRST UVWX",
  sent: "2026-12-14T10:30:00Z",
  content: "the proof is on page 4\n![image](concord://attach/v2/abc/def/ghi/jkl/12/x)",
};
const SAME = { guildId: "guildAxioms" };
const OTHER = { guildId: "guildElsewhere" };
const src = { guildId: "guildAxioms", channelId: "chanGeneral" };

// ---- building and parsing ----
{
  const body = buildForward(orig, src, SAME, "Amina");
  assert.ok(FWD_RE.test(body), "the body opens with the token");
  const f = parseForward(body);
  assert.ok(f, "a built forward parses");
  assert.equal(f.rest, orig.content, "the original content follows the token unchanged, attachments included");
  assert.equal(f.meta.n, "Amina");
  assert.equal(f.meta.t, Date.parse(orig.sent));
  assert.equal(f.meta.g, "guildAxioms");
  assert.equal(f.meta.c, "chanGeneral");
  assert.equal(f.meta.m, "msgA1b2c3");
  assert.equal(f.meta.k, "AMNA 2345 ABCD EFGH IJKL MNOP QRST UVWX");
  assert.equal(stripForward(body), orig.content);
}

// ---- the privacy rule: no ids across guilds ----
{
  const body = buildForward(orig, src, OTHER, "Amina");
  const f = parseForward(body);
  assert.deepEqual(Object.keys(f.meta).sort(), ["n", "t"], "cross-guild meta is name and time only");
  // Not just absent from the parsed view: absent from the bytes on the wire.
  const raw = Buffer.from(FWD_RE.exec(body)[1], "base64url").toString("utf8");
  for (const leak of ["guildAxioms", "chanGeneral", "msgA1b2c3", "AMNA 2345 ABCD EFGH IJKL MNOP QRST UVWX"]) {
    assert.ok(!raw.includes(leak), `cross-guild token must not carry ${leak}: ${raw}`);
    assert.ok(!body.split("\n")[0].includes(leak), `nor the token line`);
  }
  // No destination guild known: treated as crossing.
  assert.deepEqual(Object.keys(forwardMeta(orig, src, {}, "Amina")).sort(), ["n", "t"]);
  assert.deepEqual(Object.keys(forwardMeta(orig, {}, SAME, "Amina")).sort(), ["n", "t"]);
}

// ---- a forward of a forward ----
{
  const first = { ...orig, id: "msgF1", channelId: "chanOther", sender: "fprBashir", content: buildForward(orig, src, SAME, "Amina") };
  // Again within the original's guild: the original's ids, author and time stay.
  const again = parseForward(buildForward(first, { guildId: "guildAxioms", channelId: "chanOther" }, SAME, "Bashir"));
  assert.equal(again.meta.m, "msgA1b2c3");
  assert.equal(again.meta.n, "Amina");
  assert.equal(again.rest, orig.content, "one token, not two");
  // On into another guild: the ids drop.
  const out = parseForward(buildForward(first, { guildId: "guildAxioms" }, OTHER, "Bashir"));
  assert.deepEqual(Object.keys(out.meta).sort(), ["n", "t"]);
  assert.equal(out.meta.n, "Amina");
  // A cross-guild forward forwarded back cannot regain ids it never had.
  const crossed = { ...orig, content: buildForward(orig, src, OTHER, "Amina") };
  assert.deepEqual(Object.keys(parseForward(buildForward(crossed, { guildId: "guildElsewhere" }, SAME, "x")).meta).sort(), ["n", "t"]);
}

// ---- parsing fails closed ----
{
  assert.equal(parseForward("hello"), null);
  assert.equal(parseForward(""), null);
  assert.equal(parseForward(null), null);
  assert.equal(parseForward("[fwd](concord://fwd/v1/!!!)\nx"), null, "bad alphabet");
  assert.equal(parseForward("[fwd](concord://fwd/v1/bm90anNvbg)\nx"), null, "not JSON");
  assert.equal(parseForward("[fwd](concord://fwd/v1/WzFd)\nx"), null, "an array is not meta");
  assert.equal(parseForward("words first\n[fwd](concord://fwd/v1/e30)\nx"), null, "the token only counts at the start");
  const b = (o) => `[fwd](concord://fwd/v1/${Buffer.from(JSON.stringify(o)).toString("base64url")})\nbody`;
  // Ids outside the alphabet, or a partial set, are dropped as a whole.
  const bad = parseForward(b({ n: "A", t: 1, g: "g1", c: "c<script>", m: "m1" }));
  assert.deepEqual(Object.keys(bad.meta).sort(), ["n", "t"]);
  const badKey = parseForward(b({ n: "A", t: 1, g: "g1", c: "c1", m: "m1", k: "not a key" }));
  assert.deepEqual(Object.keys(badKey.meta).sort(), ["c", "g", "m", "n", "t"], "a malformed author key is dropped alone");
  const partial = parseForward(b({ n: "A", t: 1, c: "c1" }));
  assert.deepEqual(Object.keys(partial.meta).sort(), ["n", "t"]);
  // Names and times are bounded and typed.
  const long = parseForward(b({ n: "x".repeat(1000), t: "soon" }));
  assert.equal(long.meta.n.length, 100);
  assert.equal(long.meta.t, 0);
  // A forward of an empty-bodied message still parses.
  assert.equal(parseForward("[fwd](concord://fwd/v1/e30)").rest, "");
}

// ---- size: the token is small next to any cap ----
{
  const body = buildForward({ ...orig, content: "" }, src, SAME, "N".repeat(400));
  assert.ok(body.length < 600, `token is ${body.length} bytes`);
}

// ---- jumping ----
{
  const f = parseForward(buildForward(orig, src, SAME, "Amina"));
  assert.equal(canJump(f.meta, (c) => (c === "chanGeneral" ? "guildAxioms" : "")), true);
  assert.equal(canJump(f.meta, () => ""), false, "viewer without the channel");
  assert.equal(canJump(f.meta, () => "guildElsewhere"), false, "a channel id that resolves elsewhere");
  const x = parseForward(buildForward(orig, src, OTHER, "Amina"));
  assert.equal(canJump(x.meta, () => "guildAxioms"), false, "cross-guild card is never clickable");
}

// ---- previews show the words, not the token ----
{
  const s = plainSnippet(buildForward({ ...orig, content: "see you at noon" }, src, SAME, "Amina"));
  assert.equal(s, "see you at noon");
}

console.log("forward: ok");
