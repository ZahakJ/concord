import test from "node:test";
import assert from "node:assert/strict";
import { reorderPlan, movableRange } from "./rolesort.js";

const R = (id, position) => ({ id, position });
const roles = [R("a", 9), R("b", 7), R("c", 4), R("d", 2), R("e", 1)];

test("moving down shifts the span up, keeping its positions", () => {
  const p = reorderPlan(roles, 0, 2);
  assert.deepEqual(
    p.map((x) => [x.role.id, x.position]),
    [["b", 9], ["c", 7], ["a", 4]],
  );
});

test("moving up, and a no-op", () => {
  const p = reorderPlan(roles, 4, 3);
  assert.deepEqual(
    p.map((x) => [x.role.id, x.position]),
    [["e", 2], ["d", 1]],
  );
  assert.deepEqual(reorderPlan(roles, 2, 2), []);
  assert.deepEqual(reorderPlan(roles, 2, 9), []);
});

test("the positions outside the span never change", () => {
  const p = reorderPlan(roles, 1, 3);
  const used = p.map((x) => x.position).sort();
  assert.deepEqual(used, [2, 4, 7]);
});

test("a manager moves only roles below their own top", () => {
  assert.deepEqual(movableRange(roles, 0, { isOwner: true, top: 0 }), [0, 4]);
  assert.equal(movableRange(roles, 1, { isOwner: false, top: 7 }), null);
  assert.deepEqual(movableRange(roles, 3, { isOwner: false, top: 7 }), [2, 4]);
});
