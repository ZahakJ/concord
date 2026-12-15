// forwardparts.test.mjs: a forward never carries the source's attachment keys
// on. Run: node src/lib/forwardparts.test.mjs
import assert from "node:assert/strict";
import { forwardParts, forwardBody } from "./forwardparts.js";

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
assert.match(fn, /api\.sendAttachment\(destChannelId/);
assert.match(fn, /api\.sendFile\(destChannelId/);
assert.doesNotMatch(fn, /m\.content\}/); // the raw content (and its tokens) never sent on
// Fetched before anything is sent: a failed fetch sends nothing.
assert.ok(fn.indexOf("api.fetchFile") < fn.indexOf("api.sendMessage"));

console.log("forwardparts: ok");
