// pagestore.test.mjs — the sweep, the migration and the account store's
// batching (lib/pagestore.js), and the sealed IndexedDB record
// (lib/memerecipe.js).
//
// Run: node src/lib/pagestore.test.mjs
import assert from "node:assert/strict";
import {
  DEVICE_LOCAL,
  DEVICE_SESSION,
  MIGRATED,
  sweepPageStorage,
  migrateLegacy,
  openAccountStore,
  closeAccountStore,
  flushAccountStore,
  acct,
  pageStoreStats,
  pageCryptoKey,
} from "./pagestore.js";
import { sealRecord, openRecord } from "./memerecipe.js";

class FakeStorage {
  constructor(entries = {}) {
    this.m = new Map(Object.entries(entries));
  }
  get length() {
    return this.m.size;
  }
  key(i) {
    return [...this.m.keys()][i] ?? null;
  }
  getItem(k) {
    return this.m.has(k) ? this.m.get(k) : null;
  }
  setItem(k, v) {
    this.m.set(k, String(v));
  }
  removeItem(k) {
    this.m.delete(k);
  }
}

let n = 0;
async function t(name, fn) {
  try {
    await fn();
    n++;
  } catch (e) {
    console.error(`FAIL ${name}`);
    throw e;
  }
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// Values a session in one account might plant for another to run.
const HOSTILE = [
  "<img src=x onerror=alert(1)>",
  "javascript:alert(1)",
  "url(https://evil.example/x)",
  "red;background:url(//x)",
  '{"x":"<b>"}',
  '{"x":1,"html":"<svg onload=alert(1)>"}',
  "",
];

await t("no allowlisted value can carry markup, style, a URL or code", () => {
  for (const [k, ok] of [...Object.entries(DEVICE_LOCAL), ...Object.entries(DEVICE_SESSION)]) {
    for (const v of HOSTILE) assert.equal(ok(v), false, `${k} accepts ${JSON.stringify(v)}`);
  }
  assert.ok(!DEVICE_LOCAL["concord.soundVolume"]("1e400"));
  assert.ok(DEVICE_LOCAL["concord.dockPos"]('{"x":10,"y":20,"corner":true}'));
  assert.ok(DEVICE_LOCAL["concord.bootBg"]("#1a2b3c"));
  assert.ok(!DEVICE_LOCAL["concord.bootBg"]("rgb(1,2,3)"));
  assert.ok(DEVICE_LOCAL["concord.look.pack"]("nord"));
  assert.ok(!DEVICE_LOCAL["concord.look.pack"]("nord\" onload=\""));
});

await t("the sweep deletes what is not on the allowlist, and bad shapes of what is", () => {
  const local = new FakeStorage({
    [MIGRATED]: "1",
    "concord.sounds": "off",
    "concord.soundVolume": "0.4",
    "concord.dockPos": '{"x":4,"y":5}',
    "concord.planted": "<script>alert(1)</script>",
    "concord.ringtone": "<b>",
    "concord.draft.c1": "left over after the migration",
    "concord.bioEnrolled": "1",
    "concord.bootPaint": '{"bg":"red","fg":"url(x)"}',
    random: "x",
  });
  const session = new FakeStorage({ "concord.sessionEnded": "signed-out", "concord.pendingLink": "CL1-xyz", "concord.leftCall": "{}" });
  const gone = sweepPageStorage(local, session).sort();
  assert.deepEqual(gone, [
    "concord.bioEnrolled",
    "concord.bootPaint",
    "concord.draft.c1",
    "concord.leftCall",
    "concord.pendingLink",
    "concord.planted",
    "concord.ringtone",
    "random",
  ]);
  assert.deepEqual([...local.m.keys()].sort(), [MIGRATED, "concord.dockPos", "concord.soundVolume", "concord.sounds"].sort());
  assert.deepEqual([...session.m.keys()], ["concord.sessionEnded"]);
});

await t("before the first unlock, an older build's account values wait for it", () => {
  const local = new FakeStorage({ "concord.draft.c1": "half a thought", "concord.prefs": "{}", "concord.planted": "x" });
  sweepPageStorage(local, new FakeStorage());
  assert.deepEqual([...local.m.keys()].sort(), ["concord.draft.c1", "concord.prefs"]);
});

await t("the migration carries old values over once, and the sealed copy wins", () => {
  const local = new FakeStorage({
    "concord.draft.c1": "from the old build",
    "concord.draft.c2": "older than the sealed one",
    "concord.outbox": "[]",
    "setup:g1": "{}",
    "concord.sounds": "on",
  });
  const session = new FakeStorage({ "concord.pendingLink": "CL1-abc" });
  const sealed = new Map([["concord.draft.c2", "the sealed one"]]);
  const moved = migrateLegacy(sealed, local, session);
  assert.deepEqual(moved, { "concord.draft.c1": "from the old build", "concord.outbox": "[]", "setup:g1": "{}" });
  assert.deepEqual([...local.m.keys()].sort(), [MIGRATED, "concord.sounds"].sort());
  assert.equal(session.getItem("concord.pendingLink"), null);
  // Once: a value planted after the migration is not carried into anyone's store.
  local.setItem("concord.draft.c9", "planted later");
  assert.deepEqual(migrateLegacy(new Map(), local, session), {});
  sweepPageStorage(local, session);
  assert.equal(local.getItem("concord.draft.c9"), null);
});

await t("the account store: nothing before unlock, batched writes after", async () => {
  const writes = [];
  acct.setItem("concord.draft.x", "before unlock");
  assert.equal(acct.getItem("concord.draft.x"), null, "a write before unlock is dropped");
  const local = new FakeStorage({ [MIGRATED]: "1" });
  globalThis.localStorage = local;
  globalThis.sessionStorage = new FakeStorage();
  await openAccountStore({
    read: async () => ({ "concord.draft.c1": "kept" }),
    write: async (set, del) => writes.push({ set, del }),
    writeNow: () => {},
  });
  assert.equal(acct.getItem("concord.draft.c1"), "kept");
  const before = pageStoreStats.batches;
  // A burst of typing: one Map write per key, one batch to the core.
  let text = "";
  for (const ch of "a sentence typed one key at a time") {
    text += ch;
    acct.setItem("concord.draft.c1", text);
  }
  acct.removeItem("concord.draft.gone");
  acct.setItem("concord.draft.c2", "x");
  acct.removeItem("concord.draft.c2");
  assert.equal(writes.length, 0, "nothing is written while typing");
  await sleep(400);
  assert.equal(pageStoreStats.batches - before, 1);
  assert.deepEqual(writes, [{ set: { "concord.draft.c1": text }, del: ["concord.draft.c2"] }]);
  assert.equal(local.getItem("concord.draft.c1"), null, "and nothing of it in page storage");
  await closeAccountStore();
});

await t("a batch the core refuses is kept and sent again", async () => {
  let fail = true;
  const writes = [];
  await openAccountStore({
    read: async () => ({}),
    write: async (set, del) => {
      if (fail) throw new Error("locked");
      writes.push({ set, del });
    },
    writeNow: () => {},
  });
  acct.setItem("concord.draft.c1", "one");
  await flushAccountStore().catch(() => {});
  fail = false;
  acct.setItem("concord.draft.c2", "two");
  await flushAccountStore();
  assert.deepEqual(writes, [{ set: { "concord.draft.c1": "one", "concord.draft.c2": "two" }, del: [] }]);
  await closeAccountStore();
});

await t("closing sends what is pending and forgets the account", async () => {
  const writes = [];
  await openAccountStore({ read: async () => ({}), write: async (set) => writes.push(set), writeNow: () => {} });
  acct.setItem("concord.prefs", "{}");
  await closeAccountStore();
  assert.deepEqual(writes, [{ "concord.prefs": "{}" }]);
  assert.equal(acct.getItem("concord.prefs"), null);
  assert.equal(acct.ready, false);
  assert.equal(pageCryptoKey(), null);
});

await t("a meme recipe is sealed under the page key, bound to its blob id", async () => {
  const raw = new Uint8Array(32).fill(7);
  await openAccountStore({
    read: async () => ({}),
    write: async () => {},
    writeNow: () => {},
    key: async () => Buffer.from(raw).toString("base64"),
  });
  const key = await pageCryptoKey();
  assert.ok(key, "a key while the account is open");
  const rec = { blobId: "b1", at: 5, bytes: 9, base: "data:image/png;base64,SECRET", captions: ["my caption"] };
  const row = await sealRecord(key, rec);
  assert.deepEqual(Object.keys(row).sort(), ["at", "blobId", "bytes", "ct", "iv"]);
  assert.ok(!Buffer.from(row.ct).toString("latin1").includes("caption"), "sealed");
  assert.deepEqual(await openRecord(key, row), rec);
  assert.equal(await openRecord(key, { ...row, blobId: "b2" }), null, "moved to another id, it does not open");
  await closeAccountStore();
  assert.equal(await sealRecord(pageCryptoKey(), rec), null, "nothing is sealed with no account open");
});

console.log(`pagestore: all ${n} tests passed`);
