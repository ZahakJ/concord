// Zero-dependency test for check-exports.mjs.
import assert from "node:assert/strict";
import fs from "node:fs";
import { problems } from "./check-exports.mjs";

const app = (inner, extra = "") => `<manifest><application>${inner}</application>${extra}</manifest>`;
const MAIN = `<activity android:name=".MainActivity" android:exported="true"><intent-filter><action android:name="android.intent.action.MAIN" /></intent-filter></activity>`;

assert.deepEqual(problems(app(MAIN + `<receiver android:name=".MarkReadReceiver" android:exported="false" />`)), [], "MainActivity and a private receiver: ok");
assert.equal(problems(app(MAIN + `<service android:name=".X" android:exported="true" android:permission="p" />`)).length, 1, "another exported service fails");
assert.equal(problems(app(MAIN + `<provider android:name=".P" android:exported="true" />`)).length, 1, "an exported provider fails");
assert.equal(problems(app(MAIN + `<receiver android:name=".R"><intent-filter><action android:name="a" /></intent-filter></receiver>`)).length, 1, "a filter with no exported attribute counts as exported");
assert.equal(problems(app(MAIN, `<permission android:name="app.concord.mobile.permission.X" android:protectionLevel="signature" />`)).length, 1, "a permission of its own fails");
assert.equal(problems(app(MAIN, `<permission android:name="x" android:knownCerts="@array/k" />`)).length, 2, "knownCerts fails");
assert.deepEqual(problems(app(MAIN + `<!-- <service android:name=".Old" android:exported="true" /> -->`)), [], "comments do not count");

// The shipped manifest passes.
const src = new URL("../apps/mobile/android/app/src/main/AndroidManifest.xml", import.meta.url);
assert.deepEqual(problems(fs.readFileSync(src, "utf8")), [], "the source manifest");
console.log("check-exports: ok");
