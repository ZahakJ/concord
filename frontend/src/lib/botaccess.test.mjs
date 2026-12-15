import assert from "node:assert/strict";
import { draftOf, grants, setChannel, setAll, toWire, changes, listening, reasonText } from "./botaccess.js";

const name = (f) => ({ B1: "Robo", B2: "Mirror" })[f] || f;
const chan = (id) => ({ c1: "general", c2: "requests" })[id] || id;

// A draft starts from the record, else the suggestion, else deny with nothing.
assert.deepEqual(toWire(draftOf(null, null)), { deny: true });
const sug = { deny: true, bots: [{ bot: "B1", ch: [{ id: "c2" }] }] };
let d = draftOf(null, sug);
assert.ok(grants(d, "B1", "c2") && !grants(d, "B1", "c1"));

// A newly ticked channel is from now on; with history it is from 0.
setChannel(d, "B1", "c1", true);
assert.deepEqual(toWire(d), { deny: true, bots: [{ bot: "B1", ch: [{ id: "c2" }, { id: "c1", from: -1 }] }] });
setChannel(d, "B1", "c1", true, true);
assert.deepEqual(toWire(d).bots[0].ch[1], { id: "c1" });
setChannel(d, "B1", "c1", false);
assert.ok(!grants(d, "B1", "c1"));

// Every channel clears the list; an empty line is not sent.
setAll(d, "B2", true);
assert.ok(grants(d, "B2", "anything"));
setAll(d, "B2", false);
assert.deepEqual(toWire(d), { deny: true, bots: [{ bot: "B1", ch: [{ id: "c2" }] }] });
d.deny = false;
assert.deepEqual(toWire(d), { deny: false });

// Changes in words.
const rec = { deny: true, bots: [{ bot: "B1", ch: [{ id: "c2" }] }] };
d = draftOf(rec, null);
setChannel(d, "B1", "c1", true);
setChannel(d, "B1", "c2", false);
assert.deepEqual(changes(rec, d, name, chan), [
  "Robo will read #general from now on.",
  "Robo will stop reading #requests; an up-to-date bot deletes its copy.",
]);
assert.match(changes(null, draftOf(null, sug), name, chan)[0], /only the channels chosen/);
assert.match(changes(rec, { deny: false, bots: [] }, name, chan)[0], /every channel that does not keep them out/);

assert.equal(listening([]), "");
assert.equal(listening(["Robo"]), "Robo reads this");
assert.equal(listening(["Robo", "Mirror"]), "Robo and Mirror read this");
assert.equal(listening(["a", "b", "c"]), "3 bots read this");
assert.equal(reasonText("channel rule"), "kept out by this channel's own rule");
console.log("botaccess ok");
