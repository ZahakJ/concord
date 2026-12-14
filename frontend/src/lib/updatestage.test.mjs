import assert from "node:assert/strict";
import { progressWords, updateStage, readRestartNote, restartNote } from "./updatestage.js";

const MB = 1024 * 1024;
assert.equal(progressWords(0, 48 * MB), "0 MB of 48.0 MB");
assert.equal(progressWords(12.4 * MB, 48 * MB), "12.4 MB of 48.0 MB");
assert.equal(progressWords(60 * MB, 48 * MB), "48.0 MB of 48.0 MB", "never more than the total");
assert.equal(progressWords(3 * MB, 0), "3.0 MB", "no announced size");
assert.equal(progressWords(0, 0), "Starting…");

assert.equal(updateStage({ phase: "idle" }, null), "offer");
assert.equal(updateStage({ phase: "downloading" }, "failed"), "downloading");
assert.equal(updateStage({ phase: "verifying" }, null), "verifying");
assert.equal(updateStage({ phase: "error" }, null), "error");
assert.equal(updateStage({ phase: "ready", install: "restart" }, null), "restart");
assert.equal(updateStage({ phase: "ready", install: "android" }, null), "install");
assert.equal(updateStage({ phase: "ready", install: "android" }, "needs-permission"), "needs-permission");
assert.equal(updateStage({ phase: "ready", install: "android" }, "cancelled"), "cancelled");
assert.equal(updateStage(null, null), "offer");

const now = 1_000_000;
assert.ok(readRestartNote(restartNote(now), now + 1000));
assert.ok(!readRestartNote(restartNote(now), now + 121000), "stale after two minutes");
assert.ok(!readRestartNote("restarted", now));
assert.ok(!readRestartNote("updated:abc", now));
console.log("updatestage: ok");
