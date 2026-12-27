// Run: node src/lib/announce.test.mjs
//
// Any member can write an announcement token by hand, so what is parsed out of
// one is text or nothing: a number or a list in it must not reach a component
// that calls a text method on it.
import assert from "node:assert/strict";
import { encodeAnnounce, parseAnnounce } from "./announce.js";

const token = (v) =>
  `[announcement](concord://announce/v1/${Buffer.from(JSON.stringify(v)).toString("base64url")})`;

const whole = { from: "general", author: "ab".repeat(32), body: "**Doors** at seven", note: "read this" };
assert.deepEqual(parseAnnounce(encodeAnnounce(whole)), whole, "an honest announcement comes back whole");

for (const bad of [7, 0, true, false, null, [], ["a"], {}, { length: 3 }]) {
  assert.deepEqual(
    parseAnnounce(token({ from: bad, author: bad, body: "hi", note: bad })),
    { from: "", author: "", body: "hi", note: "" },
    `${JSON.stringify(bad)} in a text part is no text`,
  );
  assert.equal(parseAnnounce(token({ body: bad })), null, `${JSON.stringify(bad)} is no body`);
}
assert.deepEqual(parseAnnounce(token({ body: "hi" })), { from: "", author: "", body: "hi", note: "" });
for (const bad of [null, 7, "text", []]) assert.equal(parseAnnounce(token(bad)), null);

console.log("announce.test.mjs: all checks passed");
