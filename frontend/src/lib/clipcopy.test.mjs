// clipcopy.test.mjs: a copy from a tap lands, and after a refusal the next tap
// copies the way that works inside the tap. Run: node src/lib/clipcopy.test.mjs
import assert from "node:assert/strict";
import { makeCopier } from "./clipcopy.js";

const rig = ({ api = true, allow = true, legacyOk = true } = {}) => {
  const log = [];
  const cb = api
    ? { writeText: (t) => (log.push(["write", t]), allow ? Promise.resolve() : Promise.reject(new Error("NotAllowed"))) }
    : undefined;
  const legacy = (t) => (log.push(["legacy", t]), legacyOk);
  return { log, copy: makeCopier(legacy, () => cb) };
};

// The async API, when it works: no execCommand.
{
  const r = rig();
  assert.equal(await r.copy("a"), true);
  assert.deepEqual(r.log, [["write", "a"]]);
}

// No async API (not a secure context): execCommand inside the tap, synchronously.
{
  const r = rig({ api: false });
  const p = r.copy("a");
  assert.deepEqual(r.log, [["legacy", "a"]]); // before any await
  assert.equal(await p, true);
  assert.equal(await rig({ api: false, legacyOk: false }).copy("a"), false);
}

// writeText refused: this tap falls back (may fail on Safari); the next tap
// runs execCommand first, inside the tap, before writeText is asked again.
{
  const r = rig({ allow: false, legacyOk: false });
  assert.equal(await r.copy("a"), false);
  assert.deepEqual(r.log, [["write", "a"], ["legacy", "a"]]);
  r.log.length = 0;
  const p = r.copy("b");
  assert.deepEqual(r.log, [["legacy", "b"], ["write", "b"]]); // both inside the tap
  assert.equal(await p, false);
}
{
  const r = rig({ allow: false, legacyOk: true });
  await r.copy("a");
  r.log.length = 0;
  const p = r.copy("b");
  assert.deepEqual(r.log, [["legacy", "b"]]);
  assert.equal(await p, true);
}

console.log("clipcopy: ok");
