// forwardparts.test.mjs: a forward never carries the source's attachment keys
// on. Run: node src/lib/forwardparts.test.mjs
import assert from "node:assert/strict";
import { forwardParts, forwardBody, sendForward, KEYLESS } from "./forwardparts.js";

const b64 = (t) => Buffer.from(t).toString("base64url");
const KEY = "K".repeat(75);
const img = `![image](concord://attach/v2/${"a".repeat(64)}/${KEY}/png/600x400/1/${b64("photo.png")}/${b64("a cat")})`;
const card = `![image](concord://attach/v2/${"c".repeat(64)}/${KEY}/jpeg/60x40/2/${b64("")}/${b64("")})`;
const file = `[file](concord://file/v1/${"b".repeat(64)}/${KEY}/5008/${b64("text/markdown")}/${b64("notes.md")})`;
const LKEY = "L".repeat(43);
const big = `[file](concord://file/v2/${"d".repeat(64)}/${LKEY}/40000000/${"e".repeat(64)}/${b64("video/mp4")}/${b64("film.mp4")}/)`;
const rider = `[lp](concord://lp/v1/${b64(JSON.stringify([{ pv: "f".repeat(64), i: { b: "9".repeat(64), k: KEY, t: "jpeg" } }]))})`;

const p = forwardParts(`look at these\n${img}\n${card}\n${file}\n${big}\n${rider}`);
assert.equal(p.text, "look at these");
assert.deepEqual(
  p.images.map((a) => [a.blobId[0], a.name, a.desc, a.spoiler]),
  [["a", "photo.png", "a cat", true]],
); // the card thumbnail stays behind; its link is in the words
assert.deepEqual(p.files.map((f) => f.name), ["notes.md"]);
assert.deepEqual(p.large, ["film.mp4"]);

const body = forwardBody("↪ Forwarded from a direct message · Alice", p);
assert.equal(body, "> ↪ Forwarded from a direct message · Alice\nlook at these\n[film.mp4: large file, not forwarded]");
// No key of any kind goes on in the text.
for (const k of [KEY, LKEY]) assert.ok(!body.includes(k));
assert.doesNotMatch(body, /concord:\/\//);

// Plain words go on exactly as written.
assert.deepEqual(forwardParts("just *words*\ntwo lines"), { text: "just *words*\ntwo lines", images: [], files: [], large: [] });
// An attachment alone: only the attribution leads it.
assert.equal(forwardBody("↪ x", forwardParts(file)), "> ↪ x");
assert.equal(forwardParts(""). text, "");

// forwardMessage uses it, and re-uploads under the destination's keys.
import { readFileSync } from "node:fs";
const state = readFileSync(new URL("./state.svelte.js", import.meta.url), "utf8");
const fn = state.slice(state.indexOf("export async function forwardMessage"), state.indexOf("// deleteMsg asks first"));
assert.match(fn, /forwardBody\(attribution, parts\)/);
assert.match(fn, /sendForward\(api, m\.channelId, destChannelId, forwardBody\(attribution, parts\), parts, prog\)/);
assert.doesNotMatch(fn, /m\.content\}/); // the raw content (and its tokens) never sent on

// Any key-shaped string (43+ base64url chars: a 32-byte key) must not survive
// into the text, whatever token it rides in, including a token kind nobody
// has listed yet: only KEYLESS kinds go on, the rest are dropped.
const KEYISH = /[A-Za-z0-9_-]{43,}/;
const future = `[x](concord://newrider/v1/${b64(JSON.stringify({ k: KEY }))})`;
const futureImg = `![y](concord://thumb/v3/${"9".repeat(64)}/${LKEY})`;
const keyless = "[eph](concord://eph/v1/1900000000)[ts](concord://ts/v1/1800000000)[fx](concord://fx/v1/confetti)";
const all = forwardParts(`${keyless}hi ${future} there\n${futureImg}\n${img}\n${file}\n${big}\n${rider}`);
assert.equal(all.text, `${keyless}hi  there`);
const allBody = forwardBody("↪ x", all);
assert.doesNotMatch(allBody, KEYISH);
assert.doesNotMatch(allBody, /newrider|thumb/);
for (const k of ["eph", "ts", "fx", "poll", "doodle", "sfx", "embed", "event", "game", "announce"]) assert.ok(KEYLESS.has(k), k);
for (const k of ["attach", "file", "lp"]) assert.ok(!KEYLESS.has(k), k);
// A bare message link is not a token and stays.
assert.equal(forwardParts("see concord://msg/c1/m1").text, "see concord://msg/c1/m1");

// sendForward: words first, then each picture and file; a send that fails
// part way is resumed, on retry, after the last part that went.
function fakeApi(failAt = new Set(), fetchFail = false) {
  const log = [];
  let n = 0;
  const send = (what) => async () => {
    n++;
    if (failAt.has(n)) throw new Error("net down");
    log.push(what);
  };
  return {
    log,
    fetchAttachment: async (src, blob) => { if (fetchFail) throw new Error("no holder"); log.push(`fetch:${blob[0]}`); return `blob:${blob[0]}`; },
    fetchFile: async (src, blob) => { log.push(`fetch:${blob[0]}`); return `blob:${blob[0]}`; },
    sendMessage: (d, body) => send(`text:${body}`)(),
    sendAttachment: (d, url) => send(`pic:${url}`)(),
    sendFile: (d, url, name) => send(`file:${name}`)(),
  };
}
const two = forwardParts(`hey\n${img}\n${file}`);
// All three go, in order, after both fetches.
let fa = fakeApi();
await sendForward(fa, "src", "dst", "B", two);
assert.deepEqual(fa.log, ["fetch:a", "fetch:b", "text:B", "pic:blob:a", "file:notes.md"]);
// The picture's send fails: words went, nothing else. The retry with the same
// prog sends the picture and the file, never the words again.
fa = fakeApi(new Set([2]));
const prog = { done: 0 };
await assert.rejects(sendForward(fa, "src", "dst", "B", two, prog), /net down/);
assert.equal(prog.done, 1);
assert.deepEqual(fa.log, ["fetch:a", "fetch:b", "text:B"]);
fa.log.length = 0;
await sendForward(fa, "src", "dst", "B", two, prog);
assert.deepEqual(fa.log, ["fetch:a", "fetch:b", "pic:blob:a", "file:notes.md"]);
assert.equal(prog.done, 3);
// Resuming after the picture: only the file is fetched and sent.
fa = fakeApi();
await sendForward(fa, "src", "dst", "B", two, { done: 2 });
assert.deepEqual(fa.log, ["fetch:b", "file:notes.md"]);
// A picture nobody holding is online: a plain reason, and nothing sent.
fa = fakeApi(new Set(), true);
await assert.rejects(sendForward(fa, "src", "dst", "B", two), (e) => {
  assert.match(e.message, /Couldn't forward "photo\.png": it isn't available right now/);
  assert.equal(e.cause.message, "no holder");
  return true;
});
assert.ok(!fa.log.some((x) => !x.startsWith("fetch:")));

// The modal keeps one prog per message in flight, reset per message and per
// destination, and passes it on (single forward as well as several).
const modal = readFileSync(new URL("../modals/ModalForward.svelte", import.meta.url), "utf8");
assert.match(modal, /forwardMessage\(messages\[sent\], dest\.id, part\)/);
assert.match(modal, /forwardMessage\(message, dest\.id, part\)/);
assert.match(modal, /sent\+\+, part = \{ done: 0 \}/);

console.log("forwardparts: ok");
