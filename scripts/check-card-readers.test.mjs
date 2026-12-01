// Zero-dependency test for check-card-readers.mjs.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { problems, DEBUG_CERT } from "./check-card-readers.mjs";

let failures = 0;
const assert = (c, m) => {
  if (!c) {
    console.error("FAIL:", m);
    failures++;
  }
};
const JAYB = "90".repeat(32);
function tree(files) {
  const d = fs.mkdtempSync(path.join(os.tmpdir(), "cards-"));
  for (const [p, body] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(d, p)), { recursive: true });
    fs.writeFileSync(path.join(d, p), body);
  }
  return d;
}
const dmArr = (...items) => `<resources><string-array name="dm_clients">${items.map((i) => `<item>${i}</item>`).join("")}</string-array></resources>`;
const DMA = dmArr(JAYB);
const arr = (...items) => `<resources><string-array name="card_readers">${items.map((i) => `<item>${i}</item>`).join("")}</string-array></resources>`;

assert(problems(tree({ "src/main/res/values/card_readers.xml": arr(JAYB), "src/main/res/values/dm_clients.xml": DMA, "src/debug/res/values/card_readers.xml": arr(JAYB, DEBUG_CERT), "src/debug/res/values/dm_clients.xml": dmArr(JAYB, DEBUG_CERT) })).length === 0, "debug key under src/debug only: ok");
assert(problems(tree({ "src/main/res/values/card_readers.xml": arr(JAYB, DEBUG_CERT), "src/main/res/values/dm_clients.xml": DMA })).length === 1, "debug key in src/main fails");
assert(problems(tree({ "src/main/res/values/card_readers.xml": arr(JAYB), "src/main/res/values/dm_clients.xml": DMA, "src/release/res/values/x.xml": arr(DEBUG_CERT.toUpperCase()) })).length === 1, "in any other source set, any case, fails");
assert(problems(tree({ "src/main/res/values/card_readers.xml": arr(), "src/main/res/values/dm_clients.xml": DMA })).length === 1, "an empty list fails");
assert(problems(tree({ "src/main/res/values/card_readers.xml": arr(JAYB) }), { merged: true }).some((p) => p.includes("no merged")), "--merged without a build fails");
assert(problems(tree({ "src/main/res/values/card_readers.xml": arr(JAYB), "src/main/res/values/dm_clients.xml": DMA, "build/intermediates/merged_res/release/values/values.xml": arr(JAYB, DEBUG_CERT) }), { merged: true }).length === 1, "a merged release with the debug key fails");

const RA = arr(JAYB);
const base = (extra) => ({ "src/main/res/values/card_readers.xml": RA, "src/main/res/values/dm_clients.xml": DMA, ...extra });
const DM_PERM = `<permission android:name="app.concord.mobile.permission.DM_CLIENT" android:protectionLevel="signature|knownSigner" android:knownCerts="@array/dm_clients" />`;
const GOOD_A = `<activity android:name=".OpenConversationActivity" android:exported="true" android:permission="app.concord.mobile.permission.OPEN_CONVERSATION" />`;
const GOOD_P = `<provider android:name=".CardsProvider" android:authorities="x" android:exported="true" android:permission="app.concord.mobile.permission.READ_CARDS" />`;
const GOOD_S = `<service android:name=".DmService" android:exported="true" android:permission="app.concord.mobile.permission.DM_CLIENT" />`;
const GOOD_G = `<activity android:name=".DmGateActivity" android:exported="true" android:permission="app.concord.mobile.permission.DM_CLIENT" />`;
const GOOD_T = `<activity android:name=".DmTapActivity" android:exported="false" />`;
const mf = ({ provider = GOOD_P, activity = GOOD_A, service = GOOD_S, gate = GOOD_G, tap = GOOD_T, perms = DM_PERM } = {}) =>
  `<manifest><application>${provider}${activity}${service}${gate}${tap}</application>${perms}</manifest>`;
const m = (o) => problems(tree(base({ "src/main/AndroidManifest.xml": mf(o) })));
assert(m().length === 0, "guarded whole: ok");
assert(m({ provider: GOOD_P.replace("android:permission", "android:readPermission") }).length >= 1, "readPermission only fails");
assert(m({ provider: GOOD_P.replace(" />", ' android:writePermission="x" />') }).length === 1, "an extra writePermission fails");
assert(m({ activity: GOOD_A.replace(/ android:permission="[^"]*"/, "") }).length === 1, "an unguarded open activity fails");
assert(m({ provider: "" }).length === 1, "no provider fails");
assert(m({ service: GOOD_S.replace(/ android:permission="[^"]*"/, "") }).length === 1, "an unguarded DmService fails");
assert(m({ service: GOOD_S.replace("DM_CLIENT", "READ_CARDS") }).length === 1, "DmService behind the cards' permission fails");
assert(m({ gate: GOOD_G.replace(/ android:permission="[^"]*"/, "") }).length === 1, "an unguarded DmGateActivity fails");
assert(m({ tap: GOOD_T.replace("false", "true") }).length === 1, "an exported DmTapActivity fails");
assert(m({ perms: DM_PERM.replace("@array/dm_clients", "@array/card_readers") }).length === 1, "DM_CLIENT trusting the card readers fails");
assert(m({ perms: DM_PERM.replace("signature|knownSigner", "normal") }).length === 1, "a DM_CLIENT that is not signature|knownSigner fails");
assert(m({ perms: DM_PERM + `<permission android:name="app.concord.mobile.permission.READ_CARDS" android:knownCerts="@array/dm_clients" />` }).length === 1, "another permission on dm_clients fails");
assert(m({ perms: "" }).length === 1, "no DM_CLIENT fails");
assert(problems(tree({ "src/main/res/values/card_readers.xml": RA, "src/main/res/values/dm_clients.xml": dmArr() })).length === 1, "an empty dm_clients fails");
assert(problems(tree({ "src/main/res/values/card_readers.xml": RA })).length === 1, "no dm_clients fails");
assert(problems(tree({ "src/main/res/values/card_readers.xml": RA, "src/main/res/values/dm_clients.xml": DMA, "src/main/res/values/x.xml": dmArr(DEBUG_CERT) })).length === 1, "the debug key in a main dm_clients fails");

// The real tree.
const real = path.join(path.dirname(new URL(import.meta.url).pathname), "../apps/mobile/android/app");
assert(problems(real).length === 0, `the real tree: ${problems(real)}`);

if (failures) process.exit(1);
console.log("check-card-readers: ok");
