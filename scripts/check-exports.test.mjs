// Zero-dependency test for check-exports.mjs.
import assert from "node:assert/strict";
import fs from "node:fs";
import { problems } from "./check-exports.mjs";

const app = (inner, extra = "") => `<?xml version="1.0"?><manifest xmlns:android="http://schemas.android.com/apk/res/android"><application>${inner}</application>${extra}</manifest>`;
const MAIN = `<activity android:name=".MainActivity" android:exported="true"><intent-filter><action android:name="android.intent.action.MAIN" /></intent-filter></activity>`;
const n = (xml, opts) => problems(xml, opts).length;

// What passes.
assert.deepEqual(problems(app(MAIN + `<receiver android:name=".MarkReadReceiver" android:exported="false" />`)), [], "MainActivity and a private receiver");
assert.deepEqual(problems(app(MAIN + `<service android:name=".S" />`)), [], "a service with no filter and no attribute is private");
assert.deepEqual(problems(app(MAIN + `<!-- <service android:name=".Old" android:exported="true" /> -->`)), [], "comments do not count");
assert.deepEqual(problems(app(MAIN + `<receiver android:name=".R" android:exported='false'><intent-filter><action android:name="a"/></intent-filter></receiver>`)), [], "single-quoted false is false");

// Exported, however it is spelt.
assert.equal(n(app(MAIN + `<service android:name=".X" android:exported="true" android:permission="p" />`)), 1, "another exported service");
assert.equal(n(app(MAIN + `<provider android:name=".P" android:exported="true" />`)), 1, "an exported provider");
assert.equal(n(app(MAIN + `<provider android:name=".P" />`)), 1, "a provider that does not say false");
assert.equal(n(app(MAIN + `<receiver android:name=".R"><intent-filter><action android:name="a" /></intent-filter></receiver>`)), 1, "a filter with no exported attribute");
for (const v of [`"@bool/x"`, `"\${exp}"`, `"TRUE"`, `'true'`, `"False"`, `""`, `" false"`]) {
  assert.equal(n(app(MAIN + `<service android:name=".X" android:exported=${v} />`)), 1, `exported=${v} fails closed`);
}
assert.equal(n(app(MAIN + `<service android:label="a>b" android:name=".X" android:exported="true" />`)), 1, "a '>' inside an attribute does not hide the rest");
assert.equal(n(app(MAIN + `<service android:name=".X" android:exported="false" android:exported="true" />`)), 1, "exported given twice");
assert.equal(n(app(MAIN + `<service xmlns:a="http://schemas.android.com/apk/res/android" a:name=".X" a:exported="true" />`)), 1, "another namespace prefix");
assert.equal(n(app(MAIN + `<activity-alias android:name=".A" android:targetActivity=".MainActivity" android:exported="true" />`)), 1, "an exported alias");
assert.equal(n(app(`<activity android:name=".MainActivityX" android:exported="true" />`)), 1, "only MainActivity by its exact name");
assert.ok(n(app(MAIN + `<service android:name=".X" android:exported="true"`)) >= 1, "an unreadable tag fails");

// Permissions and keys.
assert.equal(n(app(MAIN, `<permission android:name="app.concord.mobile.permission.X" android:protectionLevel="signature" />`)), 1, "a permission of its own");
assert.equal(n(app(MAIN, `<permission-tree android:name="app.concord.mobile.t" />`)), 1, "a permission tree");
assert.equal(n(app(MAIN, `<permission android:name="x" android:knownCerts="@array/k" />`)), 2, "knownCerts");

// --merged: the two library receivers, each only behind its permission, and AndroidX's signature permission.
const FIREBASE = (perm) => `<receiver android:name="com.google.firebase.iid.FirebaseInstanceIdReceiver" android:exported="true" android:permission="${perm}"><intent-filter><action android:name="com.google.android.c2dm.intent.RECEIVE" /></intent-filter></receiver>`;
const PROFILE = (perm) => `<receiver android:name="androidx.profileinstaller.ProfileInstallReceiver" android:exported="true" android:permission="${perm}"><intent-filter><action android:name="androidx.profileinstaller.action.INSTALL_PROFILE" /></intent-filter></receiver>`;
const DYN = (lvl) => `<permission android:name="app.concord.mobile.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION" android:protectionLevel="${lvl}" />`;
const merged = (inner, extra) => app(MAIN.replace(".MainActivity", "app.concord.mobile.MainActivity") + inner, extra);
assert.deepEqual(problems(merged(FIREBASE("com.google.android.c2dm.permission.SEND") + PROFILE("android.permission.DUMP"), DYN("signature")), { merged: true }), [], "the merged allowlist");
assert.equal(n(merged(FIREBASE("x"), ""), { merged: true }), 1, "Firebase's receiver without its permission");
assert.equal(n(merged(PROFILE("com.google.android.c2dm.permission.SEND"), ""), { merged: true }), 1, "a receiver behind another's permission");
assert.equal(n(merged(FIREBASE("com.google.android.c2dm.permission.SEND"), ""), {}), 1, "the library receivers only in --merged");
assert.equal(n(merged("", DYN("normal")), { merged: true }), 1, "the dynamic-receiver permission only at signature");

// The shipped source manifest passes; 0.68.0's would not.
const src = new URL("../apps/mobile/android/app/src/main/AndroidManifest.xml", import.meta.url);
assert.deepEqual(problems(fs.readFileSync(src, "utf8")), [], "the source manifest");
console.log("check-exports: ok");
