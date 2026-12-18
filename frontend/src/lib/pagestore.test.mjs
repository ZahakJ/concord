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
  flushOnHide,
  onRefused,
  onStoreFull,
  applyRemoteValues,
  onAccountChange,
  mergeLegacy,
  VALUE_MAX_BYTES,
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

await t("the sweep deletes bad shapes of allowlisted keys, and the tab's other values", () => {
  const local = new FakeStorage({
    [MIGRATED]: "1",
    "concord.sounds": "off",
    "concord.soundVolume": "0.4",
    "concord.dockPos": '{"x":4,"y":5}',
    "concord.ringtone": "<b>",
    "concord.draft.c1": "written by an older build after the migration",
    random: "x",
  });
  const session = new FakeStorage({ "concord.sessionEnded": "signed-out", "concord.pendingLink": "CL1-xyz", "concord.leftCall": "{}" });
  const gone = sweepPageStorage(local, session).sort();
  assert.deepEqual(gone, ["concord.leftCall", "concord.pendingLink", "concord.ringtone"]);
  // Not on the allowlist is the account's: it waits for the unlock, which
  // carries it, and is never deleted before.
  assert.deepEqual(
    [...local.m.keys()].sort(),
    [MIGRATED, "concord.dockPos", "concord.draft.c1", "concord.soundVolume", "concord.sounds", "random"].sort(),
  );
  assert.deepEqual([...session.m.keys()], ["concord.sessionEnded"]);
});

await t("the migration finds old values and deletes nothing itself", () => {
  const local = new FakeStorage({
    "concord.draft.c1": "from the old build",
    "concord.draft.c2": "older than the sealed one",
    "concord.outbox": "[]",
    "setup:g1": "{}",
    "concord.sounds": "on",
    "has space": "a name the core cannot keep",
  });
  const session = new FakeStorage({ "concord.pendingLink": "CL1-abc" });
  const sealed = new Map([["concord.draft.c2", "the sealed one"]]);
  const { set, carried } = migrateLegacy(sealed, local, session);
  assert.deepEqual(set, { "concord.draft.c1": "from the old build", "concord.outbox": "[]", "setup:g1": "{}" });
  assert.deepEqual(carried.sort(), ["concord.draft.c1", "concord.draft.c2", "concord.outbox", "has space", "setup:g1"]);
  assert.equal(local.m.size, 6, "page storage untouched");
  assert.equal(session.getItem("concord.pendingLink"), null);
});

await t("merging: field by field; stamps on the first migration, the core's side after", () => {
  const core = JSON.stringify({ theme: "dark", a: { at: 10, v: 1 } });
  const old = JSON.stringify({ theme: "light", density: "compact", a: { at: 20, v: 2 } });
  assert.deepEqual(JSON.parse(mergeLegacy(core, old, true)), { theme: "dark", density: "compact", a: { at: 20, v: 2 } });
  assert.deepEqual(JSON.parse(mergeLegacy(core, old, false)), { theme: "dark", density: "compact", a: { at: 10, v: 1 } });
  const rows = (ids) => JSON.stringify(ids.map((sendId) => ({ sendId, body: sendId })));
  assert.deepEqual(JSON.parse(mergeLegacy(rows(["s1"]), rows(["s1", "s2"]), true)).map((r) => r.sendId), ["s1", "s2"]);
  assert.equal(mergeLegacy("the sealed draft", "the old draft", true), "the sealed draft");
  assert.equal(mergeLegacy(undefined, "the old draft", false), "the old draft");
});

await t("old values are deleted only once the core has them; after a downgrade they are carried again", async () => {
  const local = new FakeStorage({ "concord.draft.c1": "unsent", "concord.prefs": '{"theme":"light"}' });
  globalThis.localStorage = local;
  globalThis.sessionStorage = new FakeStorage();
  let core = {};
  let refuse = true;
  const io = {
    read: async () => ({ ...core }),
    write: async (set) => {
      if (refuse) throw new Error("gate shut");
      Object.assign(core, set);
    },
    writeNow: () => {},
  };
  await openAccountStore(io);
  assert.equal(acct.getItem("concord.draft.c1"), "unsent", "this session sees it");
  assert.equal(local.getItem("concord.draft.c1"), "unsent", "and page storage keeps it");
  assert.equal(local.getItem(MIGRATED), null);
  await closeAccountStore();
  refuse = false;
  await openAccountStore(io);
  assert.equal(core["concord.draft.c1"], "unsent");
  assert.deepEqual([...local.m.keys()], [MIGRATED]);
  await closeAccountStore();
  // An older build ran and wrote page storage again, or somebody wrote it
  // before unlock: only a draft the core has none of is carried; everything
  // else is deleted unread.
  core["concord.prefs"] = '{"theme":"dark"}';
  core["concord.draft.c1"] = "the sealed one";
  local.setItem("concord.prefs", '{"theme":"light","density":"compact"}');
  local.setItem("concord.mutes", '{"g1":true}');
  local.setItem("concord.draft.c1", "planted over a draft");
  local.setItem("concord.draft.c7", "typed in the older build");
  local.setItem("concord.compose.c8", "half a post");
  await openAccountStore(io);
  assert.equal(core["concord.prefs"], '{"theme":"dark"}');
  assert.equal(core["concord.mutes"], undefined);
  assert.equal(core["concord.draft.c1"], "the sealed one");
  assert.equal(core["concord.draft.c7"], "typed in the older build");
  assert.equal(core["concord.compose.c8"], "half a post");
  assert.deepEqual([...local.m.keys()], [MIGRATED]);
  await closeAccountStore();
});

await t("a draft too large for the core stays in page storage, and the person is told", async () => {
  const local = new FakeStorage({ [MIGRATED]: "1", "concord.draft.big": "x".repeat(VALUE_MAX_BYTES + 1), "concord.draft.ok": "fine" });
  globalThis.localStorage = local;
  const core = {};
  const told = [];
  const off = onRefused((k) => told.push(k));
  await openAccountStore({ read: async () => ({}), write: async (set) => void Object.assign(core, set), writeNow: () => {} });
  assert.deepEqual(Object.keys(core), ["concord.draft.ok"]);
  assert.ok(local.getItem("concord.draft.big"), "kept");
  assert.equal(local.getItem("concord.draft.ok"), null);
  assert.deepEqual(told, ["concord.draft.big"]);
  off();
  await closeAccountStore();
});

await t("a store at its totals is said once, and not retried until the next change", async () => {
  let writes = 0;
  let fullTold = 0;
  const off = onStoreFull(() => fullTold++);
  await openAccountStore({
    read: async () => ({}),
    write: async () => {
      writes++;
      throw Object.assign(new Error("bounds"), { code: "page-value-bounds", detail: { key: "" } });
    },
    writeNow: () => {},
  });
  acct.setItem("concord.draft.c1", "one");
  await flushAccountStore().catch(() => {});
  await sleep(2500);
  assert.equal(writes, 1, "no retry on its own");
  acct.setItem("concord.draft.c1", "one more");
  await flushAccountStore().catch(() => {});
  assert.equal(writes, 2);
  assert.equal(fullTold, 1, "told once");
  off();
  await closeAccountStore();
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

await t("one value over the core's bound is set aside, and the rest still saves", async () => {
  const core = {};
  const told = [];
  const off = onRefused((k) => told.push(k));
  await openAccountStore({
    read: async () => ({}),
    write: async (set) => {
      for (const [k, v] of Object.entries(set)) if (k.includes(" ")) throw Object.assign(new Error("bounds"), { code: "page-value-bounds", detail: { key: k } });
      Object.assign(core, set);
    },
    writeNow: () => {},
  });
  // Counted in bytes, as the core counts: 400 Ki of a three-byte character is
  // over a MiB, though it is far fewer UTF-16 units.
  const big = "€".repeat(400 << 10);
  assert.ok(big.length < VALUE_MAX_BYTES);
  assert.equal(acct.setItem("concord.draft.big", big), false);
  assert.equal(acct.getItem("concord.draft.big"), big, "this page still holds it");
  acct.setItem("concord.draft.big", big + "!");
  assert.deepEqual(told, ["concord.draft.big"], "told once");
  // A value the core names is set aside the same way.
  acct.setItem("bad key", "x");
  acct.setItem("concord.prefs", '{"theme":"dark"}');
  await flushAccountStore();
  assert.deepEqual(Object.keys(core), ["concord.prefs"]);
  assert.deepEqual(told, ["concord.draft.big", "bad key"]);
  off();
  await closeAccountStore();
});

await t("going away: a small batch rides keepalive and comes back if refused; a large one goes the ordinary way", async () => {
  const core = {};
  let refuseNow = true;
  const now = [];
  await openAccountStore({
    read: async () => ({}),
    write: async (set) => void Object.assign(core, set),
    writeNow: (set) => {
      now.push(Object.keys(set));
      return refuseNow ? Promise.reject(new Error("key held")) : Promise.resolve(Object.assign(core, set));
    },
  });
  acct.setItem("concord.draft.s", "short");
  flushOnHide();
  await sleep(0);
  assert.deepEqual(now, [["concord.draft.s"]]);
  assert.equal(core["concord.draft.s"], undefined);
  await flushAccountStore();
  assert.equal(core["concord.draft.s"], "short", "put back, then saved");
  acct.setItem("concord.draft.l", "y".repeat(100 << 10));
  flushOnHide();
  await flushAccountStore();
  assert.equal(now.length, 1, "no keepalive for 100 KiB");
  assert.equal(core["concord.draft.l"].length, 100 << 10);
  await closeAccountStore();
});

await t("another page's change: taken when untouched here, merged field by field when not", async () => {
  const writes = [];
  await openAccountStore({
    read: async () => ({ "concord.prefs": '{"theme":"dark","density":"cozy"}', "concord.draft.c1": "old" }),
    write: async (set) => void writes.push(set),
    writeNow: () => {},
  });
  const seen = [];
  const off = onAccountChange((keys) => seen.push(...keys));
  // This page changes density and has not saved it; the other changed theme.
  acct.setItem("concord.prefs", '{"theme":"dark","density":"compact"}');
  applyRemoteValues({ origin: "tab-b", set: { "concord.prefs": '{"theme":"light","density":"cozy"}', "concord.draft.c1": "new" }, del: [] }, "tab-a");
  assert.deepEqual(JSON.parse(acct.getItem("concord.prefs")), { theme: "light", density: "compact" });
  assert.equal(acct.getItem("concord.draft.c1"), "new");
  assert.deepEqual(seen.sort(), ["concord.draft.c1", "concord.prefs"]);
  await flushAccountStore();
  assert.deepEqual(JSON.parse(writes.at(-1)["concord.prefs"]), { theme: "light", density: "compact" });
  // Its own change, announced back, is left alone.
  applyRemoteValues({ origin: "tab-a", set: { "concord.draft.c1": "stale echo" }, del: [] }, "tab-a");
  assert.equal(acct.getItem("concord.draft.c1"), "new");
  off();
  await closeAccountStore();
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
