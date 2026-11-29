// The photo grid's page half (lib/mediagrid.js), against a fake ConcordMedia.
import { mediaPlugin, viewFor, ThumbCache, GridSession, nearEnd, accessChanged, PAGE, THUMB_BATCH, LRU_MAX } from "./mediagrid.js";
import { stageShare } from "./pickmedia.js";

let failures = 0;
const eq = (got, want, msg) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) {
    console.error(`FAIL: ${msg}: got ${g}, want ${w}`);
    failures++;
  }
};

// ---- the plugin ----
const android = (plugins) => ({ Plugins: plugins, getPlatform: () => "android" });
eq(mediaPlugin(null), null, "no Capacitor");
eq(mediaPlugin(android({})), null, "an APK without the grid");
eq(mediaPlugin({ Plugins: { ConcordMedia: { list() {} } }, getPlatform: () => "web" }), null, "not Android");
eq(!!mediaPlugin(android({ ConcordMedia: { list() {} } })), true, "the grid");

// ---- the views ----
const P = {}, K = {};
eq(viewFor({ access: { state: "full" }, plugin: P, picker: K, recentOk: false }), { view: "hidden", partial: false }, "screen share hides it");
eq(viewFor({ access: null, plugin: null, picker: null }), { view: "web", partial: false }, "a browser");
eq(viewFor({ access: null, plugin: null, picker: K }), { view: "unsupported", partial: false }, "an APK without the grid");
eq(viewFor({ access: null, plugin: P, picker: K }), { view: "loading", partial: false }, "reading access");
eq(viewFor({ access: { state: "full" }, plugin: P, picker: K }), { view: "grid", partial: false }, "full");
eq(viewFor({ access: { state: "partial" }, plugin: P, picker: K }), { view: "grid", partial: true }, "partial");
eq(viewFor({ access: { state: "full" }, plugin: P, picker: K, empty: true }), { view: "empty", partial: false }, "empty library");
eq(viewFor({ access: { state: "none", canAsk: true }, plugin: P, picker: K }), { view: "ask", partial: false }, "can ask");
eq(viewFor({ access: { state: "none", canAsk: false }, plugin: P, picker: K }), { view: "declined", partial: false }, "declined");
eq(viewFor({ access: { state: "unsupported" }, plugin: P, picker: K }), { view: "unsupported", partial: false }, "Android 12");
eq(viewFor({ access: { state: "full" }, plugin: P, picker: K, force: "declined" }), { view: "declined", partial: false }, "forced");
eq(viewFor({ access: null, plugin: null, picker: null, force: "partial" }), { view: "grid", partial: true }, "forced partial");
eq(viewFor({ access: { state: "full" }, plugin: P, picker: K, force: "nonsense" }).view, "grid", "an unknown force is ignored");

// ---- the cache ----
{
  const revoked = [];
  let n = 0;
  const c = new ThumbCache(3, { make: () => `blob:${++n}`, revoke: (u) => revoked.push(u) });
  c.put("a", "x");
  c.put("b", "x");
  c.put("c", "x");
  eq(c.get("a"), "blob:1", "hit");
  c.put("d", "x"); // evicts b, the least recently used
  eq(revoked, ["blob:2"], "evicted url revoked");
  eq(c.has("b"), false, "b gone");
  eq(c.put("a", "x"), "blob:1", "no double make");
  c.clear();
  eq(revoked.length, 4, "clear revokes everything");
  eq(c.size, 0, "empty");
  eq(LRU_MAX, 300, "design's LRU");
}

// ---- a session against a fake plugin ----
function fake(total, { failOn } = {}) {
  const calls = [];
  let session = 0;
  const lib = Array.from({ length: total }, (_, i) => ({ id: total - i }));
  const p = {
    calls,
    async open() {
      calls.push(["open"]);
      return { session: `s${++session}` };
    },
    async list({ session: s, cursor, limit }) {
      calls.push(["list", s, cursor ?? null, limit]);
      if (failOn === "list") throw Object.assign(new Error("access changed"), { code: "ACCESS_CHANGED" });
      if (limit > PAGE) throw new Error("over cap");
      const start = cursor ? Number(cursor.slice(1)) : 0;
      const page = lib.slice(start, start + limit).map((r) => ({ h: `h${s}-${r.id}`, kind: r.id % 5 ? "image" : "video", w: 4, hgt: 3, taken: 0 }));
      const out = { items: page };
      if (start + limit < total) out.next = `c${start + limit}`;
      return out;
    },
    async thumbs({ session: s, handles }) {
      calls.push(["thumbs", s, handles.length]);
      if (handles.length > THUMB_BATCH) throw new Error("over cap");
      const thumbs = {};
      for (const h of handles) if (!h.endsWith("-7")) thumbs[h] = "AA==";
      return { thumbs, gone: handles.filter((h) => h.endsWith("-7")) };
    },
    async stage({ session: s, handles }) {
      calls.push(["stage", s, handles]);
      return { files: [{ path: "/data/cache/share-in/u1", name: "photo-1.jpg", type: "image/jpeg" }] };
    },
    async close({ session: s }) {
      calls.push(["close", s]);
    },
  };
  return p;
}

let made = 0;
const cache = () => new ThumbCache(LRU_MAX, { make: () => `blob:${++made}`, revoke: () => {} });

{
  const p = fake(130);
  let updates = 0;
  const g = new GridSession(p, { onUpdate: () => updates++, cache: cache() });
  await g.open();
  eq(g.items.length, 60, "first page");
  eq(g.done, false, "more to come");
  await Promise.all([g.more(), g.more()]); // a double scroll asks once
  eq(g.items.length, 120, "second page, once");
  await g.more();
  eq(g.items.length, 130, "last page");
  eq(g.done, true, "no more");
  await g.more();
  eq(p.calls.filter((c) => c[0] === "list").length, 3, "no list past the end");
  eq(p.calls.every((c) => c[0] !== "list" || c[3] <= PAGE), true, "every list within the cap");

  g.want(g.items.slice(0, 50).map((i) => i.h));
  while (g.pumping) await new Promise((r) => setTimeout(r, 0));
  const tcalls = p.calls.filter((c) => c[0] === "thumbs");
  eq(tcalls.map((c) => c[2]), [24, 24, 2], "thumbnails in batches of 24");
  eq(!!g.thumb("hs1-130"), true, "thumbnail cached");
  eq(g.gone.has("hs1-7") || !g.items.slice(0, 50).some((i) => i.h === "hs1-7"), true, "a gone item is remembered");
  g.want(["hs1-130"]);
  eq(g.wanted.size, 0, "a cached thumbnail is not asked again");
  eq(updates > 0, true, "updates");

  const res = await g.stage(["hs1-130"]);
  eq(p.calls.at(-1), ["stage", "s1", ["hs1-130"]], "stage passes handles only");

  // The share half: fetched once, attached, released.
  const attached = [], released = [];
  const r = await stageShare({
    res,
    core: { releaseShared: async ({ paths }) => released.push(...paths) },
    cap: { convertFileSrc: (p) => `https://localhost/_capacitor_file_${p}` },
    attach: async (f) => attached.push(f.name),
    fetchImpl: async () => ({ ok: true, blob: async () => new Blob(["x"]) }),
  });
  eq(attached, ["photo-1.jpg"], "staged under its neutral name");
  eq(released, ["/data/cache/share-in/u1"], "copy released");
  eq(r.staged, 1, "one staged");

  g.close();
  eq(p.calls.at(-1), ["close", "s1"], "closed natively");
  eq(g.items.length, 0, "items dropped");
  await g.more();
  eq(p.calls.at(-1)[0], "close", "nothing after close");
}

{
  // Access taken away mid-session: the session ends, the page is told.
  const p = fake(10, { failOn: "list" });
  let lost = 0;
  const g = new GridSession(p, { onLost: () => lost++, cache: cache() });
  await g.open();
  eq(lost, 1, "lost reported");
  eq(g.closed, true, "session closed");
  eq(p.calls.at(-1)[0], "close", "native close");
}

{
  // A close while open() is in flight closes the new session too.
  const p = fake(10);
  const g = new GridSession(p, { cache: cache() });
  const pending = g.open();
  g.close();
  await pending;
  eq(p.calls.some((c) => c[0] === "close" && c[1] === "s1"), true, "late session closed");
  eq(p.calls.some((c) => c[0] === "list"), false, "no list after close");
}

eq(accessChanged({ code: "ACCESS_CHANGED" }), true, "code");
eq(accessChanged(new Error("too many thumbnails")), false, "a rate refusal is not lost access");

eq(nearEnd(40, 60, 4), false, "far from the end");
eq(nearEnd(52, 60, 4), true, "two rows from the end");
eq(nearEnd(0, 0, 4), false, "nothing loaded");

if (failures) {
  console.error(`mediagrid: ${failures} failure(s)`);
  process.exit(1);
}
console.log("mediagrid: ok");
