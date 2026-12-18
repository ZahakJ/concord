// Run with: node src/lib/setup.test.mjs
import assert from "node:assert/strict";

// setup.js keeps its record in the account store (acct), a Map in memory.
const { acct, openAccountStore } = await import("./pagestore.js");
await openAccountStore({ read: async () => ({}), write: async () => {}, writeNow() {}, key: async () => "" });
const {
  armGuildSetup,
  isGuildSetupArmed,
  dismissGuildSetup,
  markSetupInvite,
  setupInviteDone,
  setupOpen,
  setSetupOpen,
  setupSteps,
  setupProgress,
} = await import("./setup.js");

// Armed, open by default, folded on request, gone on dismissal.
assert.equal(isGuildSetupArmed("g1"), false);
armGuildSetup("g1");
assert.equal(isGuildSetupArmed("g1"), true);
assert.equal(setupOpen("g1"), true);
setSetupOpen("g1", false);
assert.equal(setupOpen("g1"), false);
assert.equal(markSetupInvite("g1"), true);
assert.equal(setupInviteDone("g1"), true);
assert.equal(setupOpen("g1"), false, "latching a step keeps the fold");
dismissGuildSetup("g1");
assert.equal(isGuildSetupArmed("g1"), false);
assert.equal(setupOpen("g1"), false);
setSetupOpen("g1", true); // no record: no-op, does not re-arm
assert.equal(isGuildSetupArmed("g1"), false);

// An old "1" record still reads as armed and open.
acct.setItem("setup:g2", "1");
assert.equal(isGuildSetupArmed("g2"), true);
assert.equal(setupOpen("g2"), true);

// Steps tick from the guild; import is offered but not counted.
const fresh = { id: "g", icon: "", channels: [{ id: "c1" }] };
let steps = setupSteps(fresh);
assert.deepEqual(steps.map((s) => s.id), ["face", "channels", "roles", "invite", "import"]);
assert.deepEqual(setupProgress(steps), { done: 0, total: 4, frac: 0 });
steps = setupSteps(
  { ...fresh, icon: "data:x", channels: [{ id: "c1" }, { id: "c2" }, { id: "t", parent: "c1" }] },
  { roles: 1, invited: false, imported: true },
);
const p = setupProgress(steps);
assert.equal(p.done, 3);
assert.equal(p.total, 4);
assert.ok(steps.find((s) => s.id === "import").done);
// A thread is not a second channel.
assert.equal(setupSteps({ ...fresh, channels: [{ id: "c1" }, { id: "t", parent: "c1" }] })[1].done, false);
assert.deepEqual(setupSteps(null), []);
// The move shows on the card: an import sets the channels up, and the
// import row says what happened.
{
  const moved = setupSteps(fresh, { imported: true, mirroring: "Benzene" });
  assert.equal(moved[1].done, true);
  assert.equal(moved[4].sub, "Mirroring Benzene");
  assert.equal(setupProgress(moved).done, 1);
}
assert.deepEqual(setupProgress([]), { done: 0, total: 0, frac: 0 });

console.log("setup: ok");
process.exit(0); // the store's flush timer would otherwise hold the process
