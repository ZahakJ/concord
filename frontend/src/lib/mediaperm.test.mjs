// Concord never asks for storage access; the opt-in photo grid may ask for
// exactly READ_MEDIA_IMAGES, READ_MEDIA_VIDEO and READ_MEDIA_VISUAL_USER_SELECTED,
// declared together. scripts/check-media-permissions.mjs
// is the guard CI runs on the source manifest and on the merged one a Gradle
// build produces; this pins what it catches, and that the source manifest
// passes it today.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { forbiddenIn, partialAllowed, FORBIDDEN, ALLOWED } from "../../../scripts/check-media-permissions.mjs";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};

const wrap = (body) => `<?xml version="1.0"?><manifest xmlns:android="http://schemas.android.com/apk/res/android" xmlns:tools="http://schemas.android.com/tools">${body}</manifest>`;
for (const p of FORBIDDEN) {
  assert(forbiddenIn(wrap(`<uses-permission android:name="${p}" />`)).includes(p), `${p} is caught`);
}
assert(forbiddenIn(wrap(`<uses-permission android:name="android.permission.READ_EXTERNAL_STORAGE" android:maxSdkVersion="32"/>`)).length === 1, "a capped request is still a request");
assert(forbiddenIn(wrap(`<uses-permission-sdk-23 android:name="android.permission.READ_MEDIA_AUDIO"/>`)).length === 1, "the sdk-23 form is caught");
assert(forbiddenIn(wrap(`<uses-permission android:name="android.permission.MANAGE_EXTERNAL_STORAGE" tools:node="remove"/>`)).length === 0, "a removal is not a request");
assert(forbiddenIn(wrap(`<!-- <uses-permission android:name="android.permission.WRITE_EXTERNAL_STORAGE"/> -->`)).length === 0, "a comment is not a request");
for (const p of ["READ_EXTERNAL_STORAGE", "WRITE_EXTERNAL_STORAGE", "MANAGE_EXTERNAL_STORAGE", "ACCESS_MEDIA_LOCATION", "READ_MEDIA_AUDIO"]) {
  assert(FORBIDDEN.includes(`android.permission.${p}`), `${p} stays forbidden`);
}

// The allow-list: exactly the grid's three, never forbidden, all or none.
assert(ALLOWED.length === 3, "three allowed permissions");
for (const p of ALLOWED) assert(!FORBIDDEN.includes(p), `${p} is not forbidden`);
const all = ALLOWED.map((p) => `<uses-permission android:name="${p}"/>`).join("");
assert(forbiddenIn(wrap(all)).length === 0, "the three together pass the forbidden check");
assert(partialAllowed(wrap(all)).length === 0, "the three together are complete");
assert(partialAllowed(wrap("")).length === 0, "none of the three is fine");
for (const p of ALLOWED) {
  const one = wrap(`<uses-permission android:name="${p}"/>`);
  assert(partialAllowed(one).length === 2, `${p} alone is incomplete`);
  const two = wrap(ALLOWED.filter((x) => x !== p).map((x) => `<uses-permission android:name="${x}"/>`).join(""));
  assert(partialAllowed(two).join() === p, `missing ${p} is named`);
}
assert(
  partialAllowed(wrap(all.replace('READ_MEDIA_VIDEO"/>', 'READ_MEDIA_VIDEO" tools:node="remove"/>'))).join() === "android.permission.READ_MEDIA_VIDEO",
  "removing one of the three leaves the set incomplete",
);
assert(forbiddenIn(wrap(all + `<uses-permission android:name="android.permission.READ_EXTERNAL_STORAGE"/>`)).length === 1, "the three do not excuse a forbidden one");
assert(forbiddenIn(wrap(`<uses-permission android:name="android.permission.CAMERA"/><uses-permission android:name="android.permission.INTERNET"/>`)).length === 0, "other permissions pass");

const here = path.dirname(fileURLToPath(import.meta.url));
const manifest = path.join(here, "../../../apps/mobile/android/app/src/main/AndroidManifest.xml");
const src = fs.readFileSync(manifest, "utf8");
const hits = forbiddenIn(src);
assert(hits.length === 0, `the app's manifest asks for ${hits.join(", ")}`);
assert(partialAllowed(src).length === 0, `the app's manifest is missing ${partialAllowed(src).join(", ")}`);

if (failures) {
  console.error(`mediaperm: ${failures} failure(s)`);
  process.exit(1);
}
console.log("mediaperm: ok");
