// Back to stable is never offered on Android, where the system would refuse
// the older APK; a dev build there is told when it returns to Stable.
import assert from "node:assert/strict";
import { backToStableOffer, RETURNS_NOTE } from "./updatechannel.js";

assert.equal(backToStableOffer({ devBuild: true, platform: "android" }), "note");
assert.equal(backToStableOffer({ devBuild: true, platform: "web" }), "button");
assert.equal(backToStableOffer({ devBuild: true, platform: "ios" }), "button");
for (const platform of ["android", "web"]) assert.equal(backToStableOffer({ devBuild: false, platform }), "none");
assert.equal(RETURNS_NOTE, "Returns to Stable with the next release");
console.log("updatechannel: ok");
