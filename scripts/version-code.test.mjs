// versionCode follows the version order exactly, stays above the codes used
// before it, and refuses anything it cannot place.
import assert from "node:assert/strict";
import { versionCode } from "./version-code.mjs";

const order = ["v0.69.13", "v0.69.14-dev.1", "v0.69.14-dev.2", "v0.69.14-dev.98", "v0.69.14", "v0.70.0-dev.1", "v0.70.0", "v0.70.1", "v1.0.0-dev.1", "v1.0.0"];
for (let i = 1; i < order.length; i++) {
  assert.ok(versionCode(order[i - 1]) < versionCode(order[i]), `${order[i - 1]} < ${order[i]}`);
}
assert.equal(versionCode("v0.70.0-dev.2"), 700002);
// Widened (review 29b): major * 10,000,000 and three digits of minor; major 0
// codes are unchanged.
assert.equal(versionCode("v1.0.0"), 10000099);
assert.equal(versionCode("v0.999.99"), 9999999);
assert.ok(versionCode("v0.999.99") < versionCode("v1.0.0-dev.1"));
assert.ok(versionCode("v0.120.0") > versionCode("v0.99.99"));
assert.equal(versionCode("v0.69.14"), 691499);
assert.ok(versionCode("v0.69.0-dev.1") > 6995, "above every code of the old scheme");
for (const bad of ["0.70.0", "v0.70", "v0.70.0-dev.0", "v0.70.0-dev.99", "v0.70.0-rc.1", "v0.1000.0", "v210.0.0", "v0.70.100", "dev", "v0.70.0-dev.1 ", "v0.70.0-dev.01"]) {
  assert.throws(() => versionCode(bad), bad);
}
console.log("version-code: ok");
