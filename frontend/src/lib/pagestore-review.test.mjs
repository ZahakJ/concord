// pagestore-review.test.mjs — the S1 review's three repros (lib/pagestore.js):
// migration that loses values, one oversize value that stops all saving, and
// a hide flush that drops what it cannot send.
//
// Run: node src/lib/pagestore-review.test.mjs
const lib = new URL(".", import.meta.url).href.replace(/\/$/, "");
const mkStore = (init = {}) => {
  const m = new Map(Object.entries(init));
  return { get length() { return m.size; }, key: (i) => [...m.keys()][i] ?? null, getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => void m.set(k, String(v)), removeItem: (k) => void m.delete(k), _m: m };
};
let fails = 0;
const check = (ok, msg) => { console.log((ok ? "ok   " : "FAIL ") + msg); if (!ok) fails++; };

// 1. Migration: the core refuses the first write (App Lock gate shut, core gone, a bound), the tab is closed.
{
  globalThis.localStorage = mkStore({ "concord.draft.chan1": "a long unsent message", "concord.prefs": '{"theme":"light"}', "concord.mutes": '{"g1":true}' });
  globalThis.sessionStorage = mkStore();
  const ps = await import(lib + "/pagestore.js?one");
  const core = {};
  await ps.openAccountStore({ read: async () => ({}), write: async () => { throw new Error("core refused"); }, writeNow() {}, key: async () => "" });
  const left = [...globalThis.localStorage._m.keys()];
  check(Object.keys(core).length > 0 || left.includes("concord.draft.chan1"),
    `after a refused first write the old values are still somewhere durable (core has ${Object.keys(core).length}, page storage has ${JSON.stringify(left)})`);
  await ps.closeAccountStore();
}

// 2. One value over the core's 1 MiB bound: does anything else still get saved?
{
  globalThis.localStorage = mkStore({ "concord.pageStore": "1" });
  const ps = await import(lib + "/pagestore.js?two");
  const core = {};
  const write = async (set) => { for (const v of Object.values(set)) if (v.length > (1 << 20)) throw new Error("store: page value out of bounds"); Object.assign(core, set); };
  await ps.openAccountStore({ read: async () => ({}), write, writeNow() {}, key: async () => "" });
  ps.acct.setItem("concord.draft.big", "x".repeat((1 << 20) + 1));
  await ps.flushAccountStore().catch(() => {});
  ps.acct.setItem("concord.prefs", '{"theme":"dark"}');
  ps.acct.setItem("concord.draft.other", "hello");
  for (let i = 0; i < 3; i++) await ps.flushAccountStore().catch(() => {});
  check("concord.prefs" in core && "concord.draft.other" in core, `values changed after one oversize draft reach the core (core has ${JSON.stringify(Object.keys(core))})`);
  await ps.closeAccountStore();
}

// 3. Tab switched away with a batch the keepalive request cannot carry (browsers cap keepalive bodies at 64 KiB).
{
  globalThis.localStorage = mkStore({ "concord.pageStore": "1" });
  const ps = await import(lib + "/pagestore.js?three");
  const core = {};
  const writeNow = (set) => { const size = JSON.stringify(set).length; if (size > 64 << 10) return void Promise.reject(new TypeError("keepalive body too large")).catch(() => {}); Object.assign(core, set); };
  await ps.openAccountStore({ read: async () => ({}), write: async (set) => void Object.assign(core, set), writeNow, key: async () => "" });
  ps.acct.setItem("concord.draft.long", "y".repeat(100 << 10));
  ps.flushOnHide(); // visibilitychange: hidden. The page lives on.
  for (let i = 0; i < 3; i++) await ps.flushAccountStore().catch(() => {});
  check("concord.draft.long" in core, "a 100 KiB draft is saved after the tab is switched away and back");
  await ps.closeAccountStore();
}
process.exit(fails ? 1 : 0);
