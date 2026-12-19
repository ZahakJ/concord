// The same toast raised again while it is still up is one toast, not a
// stack: three refused picks used to leave three identical "Not attached"
// lines on screen.
import assert from "node:assert/strict";
import { repeatOf } from "./toastrepeat.js";

const up = [
  { id: 1, kind: "error", text: "Not attached: 1 file over 25 MB", action: null },
  { id: 2, kind: "success", text: "Saved", action: null },
  { id: 3, kind: "info", text: "Message deleted", action: { label: "Undo", run() {} } },
];
assert.equal(repeatOf(up, "error", "Not attached: 1 file over 25 MB", null)?.id, 1, "the same error again is the one already up");
assert.equal(repeatOf(up, "info", "Not attached: 1 file over 25 MB", null), null, "another kind is another toast");
assert.equal(repeatOf(up, "error", "Not attached: 2 files over 25 MB", null), null, "other words are another toast");
assert.equal(repeatOf(up, "info", "Message deleted", null), null, "a toast with a button is never merged into");
assert.equal(repeatOf(up, "success", "Saved", { label: "Open", run() {} }), null, "nor is a new one that has a button");
assert.equal(repeatOf([], "error", "x", null), null, "nothing up");
console.log("toastrepeat: ok");
