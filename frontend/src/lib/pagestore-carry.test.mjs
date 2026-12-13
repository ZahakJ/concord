// pagestore-carry.test.mjs — the S1 re-review's repro (M13): on a device that has
// migrated, values written into page storage before unlock are not taken
// into the unlocked account.
//
// Run: node src/lib/pagestore-carry.test.mjs
const lib = new URL(".", import.meta.url).href.replace(/\/$/, "");
const mkStore = (init = {}) => {
  const m = new Map(Object.entries(init));
  return { get length() { return m.size; }, key: (i) => [...m.keys()][i] ?? null, getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => void m.set(k, String(v)), removeItem: (k) => void m.delete(k), _m: m };
};
// The device migrated long ago. Somebody with the page open before unlock (dev tools, or a page served by
// whatever held the port) writes three values into the origin's storage.
globalThis.localStorage = mkStore({
  "concord.pageStore": "1",
  "concord.outbox": JSON.stringify([{ sendId: "planted-1", channelId: "general", content: "sent as you", at: 1 }]),
  "concord.prefs": JSON.stringify({ plantedField: "x" }),
  "concord.mutes": JSON.stringify({ "guild-of-a-friend": true }),
});
globalThis.sessionStorage = mkStore();
const ps = await import(lib + "/pagestore.js");
const core = { "concord.outbox": JSON.stringify([{ sendId: "real-1", channelId: "general", content: "mine", at: 2 }]), "concord.prefs": JSON.stringify({ theme: "dark" }) };
await ps.openAccountStore({ read: async () => ({ ...core }), write: async (set, del) => { Object.assign(core, set); for (const k of del) delete core[k]; }, writeNow() {}, key: async () => "" });
console.log("outbox in the sealed store:", core["concord.outbox"]);
console.log("prefs  in the sealed store:", core["concord.prefs"]);
console.log("mutes  in the sealed store:", core["concord.mutes"]);
const bad = /planted-1/.test(core["concord.outbox"]) || /plantedField/.test(core["concord.prefs"]) || !!core["concord.mutes"];
console.log(bad ? "FAIL planted page-storage values were taken into the unlocked account" : "ok");
process.exit(bad ? 1 : 0);
