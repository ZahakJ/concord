#!/usr/bin/env node
// The Android versionCode of a version, computed, never typed (review 29, U3).
//
//   major*10000000 + minor*10000 + patch*100 + N     for vX.Y.Z-dev.N (1..98)
//   major*10000000 + minor*10000 + patch*100 + 99    for vX.Y.Z
//
// Minor runs to 999 and patch to 99; major to 209, past which the code would
// exceed Android's largest.
//
// Android installs an APK only over an equal or lower code, so the codes must
// follow the versions exactly: every dev build of a release below it, the
// release below the next line's dev builds. Computing them makes that true by
// construction; a code typed by hand once at or above its release's would
// leave every Dev user on Android unable to install that release without
// uninstalling. Every code here is above the codes used before this scheme
// (minor*100 + patch, up to 6995 for v0.69.x): the smallest, v0.69.0-dev.1,
// is 690001.
//
//   node scripts/version-code.mjs v0.70.0-dev.2   -> 700002
import { realpathSync } from "node:fs";
import { fileURLToPath } from "node:url";

export function versionCode(version) {
  const m = /^v(\d{1,3})\.(\d{1,3})\.(\d{1,2})(?:-dev\.([1-9]\d?))?$/.exec(String(version));
  if (!m) throw new Error(`not a release or dev version: ${version}`);
  const [major, minor, patch] = [+m[1], +m[2], +m[3]];
  const n = m[4] === undefined ? 99 : +m[4];
  if (m[4] !== undefined && n > 98) throw new Error(`dev builds of one release stop at -dev.98: ${version}`);
  const code = major * 10000000 + minor * 10000 + patch * 100 + n;
  if (code > 2100000000) throw new Error(`past Android's largest versionCode: ${version}`);
  return code;
}

if (process.argv[1] && fileURLToPath(import.meta.url) === realpathSync(process.argv[1])) {
  try {
    console.log(versionCode(process.argv[2]));
  } catch (e) {
    console.error(`version-code: ${e.message}`);
    process.exit(1);
  }
}
