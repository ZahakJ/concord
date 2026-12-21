// Zero-dependency test for lib/editbody.js (`npm test`): an edit on a phone
// shows only the words, and saving puts every token back where it was.
import assert from "node:assert/strict";
import { splitBody, editSeed, editSave } from "./editbody.js";
import { FALLBACK_LINE } from "./largefile.js";

const PIC = `![image](concord://attach/v1/${"a".repeat(64)}/${"k".repeat(75)}/png/2x2)`;
const LP = "[lp](concord://lp/v1/eyJ9)";
const EPH = "[eph](concord://eph/v1/1900000000)";
const TS = "[ts](concord://ts/v1/1800000000)";
const BIG = `[file](concord://file/v2/${"b".repeat(64)}/${"c".repeat(43)}/12/${"d".repeat(64)}/dmlkZW8vbXA0/eC5tcDQ/)`;

// Plain words are all words.
assert.deepEqual(splitBody("hello there"), { head: "", text: "hello there", tail: "" });
// A picture with a caption: the token and its rider are kept, the caption is the text.
{
  const body = `${PIC}${LP}\n${EPH}a caption`;
  const s = editSeed(body);
  assert.equal(s.text, "a caption");
  assert.equal(editSave("a new caption", s), `${PIC}${LP}\n${EPH}a new caption`);
  assert.equal(editSave("a caption", s), body, "an unchanged edit gives back the same body");
}
// Stamps that run straight into the words stay straight against them.
{
  const s = editSeed(`${TS}${EPH}fix me`);
  assert.equal(s.text, "fix me");
  assert.equal(editSave("fixed", s), `${TS}${EPH}fixed`);
}
// A large file's old-peer line is not words.
{
  const s = editSeed(`${BIG}\n${FALLBACK_LINE}\nlook at this`);
  assert.equal(s.text, "look at this");
  assert.equal(editSave("look", s), `${BIG}\n${FALLBACK_LINE}\nlook`);
}
// Emptied: a message of words is offered for deletion (""), a picture keeps its picture.
assert.equal(editSave("   ", editSeed(`${EPH}words`)), "");
assert.equal(editSave("", editSeed("words")), "");
assert.equal(editSave("", editSeed(`${PIC}${LP}\n${EPH}a caption`)), `${PIC}${LP}\n${EPH}`.trim());
// A link the writer typed inside the words is words.
assert.equal(editSeed("see concord://join/abc and [x](concord://ch/1) here").text, "see concord://join/abc and [x](concord://ch/1) here");

console.log("editbody: ok");
