import test from "node:test";
import assert from "node:assert/strict";
import { dropIndex } from "./dragsort.js";

test("dropIndex rounds to the nearest slot and stays in the list", () => {
  assert.equal(dropIndex(3, 0, 48, 10), 3);
  assert.equal(dropIndex(3, 23, 48, 10), 3);
  assert.equal(dropIndex(3, 25, 48, 10), 4);
  assert.equal(dropIndex(3, -100, 48, 10), 1);
  assert.equal(dropIndex(3, -1000, 48, 10), 0);
  assert.equal(dropIndex(3, 1000, 48, 10), 9);
  assert.equal(dropIndex(0, 50, 0, 10), 0);
});
