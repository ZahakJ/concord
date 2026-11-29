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

// ---- one native session at a time ----
// The native side as it is: one current session, a new open() ends the last,
// and every call naming any other is refused "stale session". closeAny: the
// 0.67 build's close(), which ended whatever session was current.
function native(total, { closeAny = false, refuse = 0 } = {}) {
  const calls = [];
  let n = 0;
  let cur = "";
  const stale = (s) => {
    if (s !== cur) throw new Error("stale session");
  };
  return {
    calls,
    refuse, // the next `refuse` thumbs calls are refused "too many calls"
    pause() {
      cur = "";
    },
    async open() {
      calls.push(["open"]);
      cur = `n${++n}`;
      return { session: cur };
    },
    async list({ session: s }) {
      calls.push(["list", s]);
      stale(s);
      return { items: Array.from({ length: total }, (_, i) => ({ h: `${s}-${i}`, kind: "image", w: 4, hgt: 3, taken: 0 })) };
    },
    async thumbs({ session: s, handles }) {
      calls.push(["thumbs", s, handles.length]);
      stale(s);
      if (this.refuse > 0) {
        this.refuse--;
        throw new Error("too many calls");
      }
      return { thumbs: Object.fromEntries(handles.map((h) => [h, "AA=="])), gone: [] };
    },
    async close({ session: s }) {
      calls.push(["close", s]);
      if (closeAny || s === cur) cur = "";
    },
  };
}
const settle = async (g) => {
  for (let i = 0; i < 50 && (g.pumping || g.retryTimer || g.wanted.size); i++) await new Promise((r) => setTimeout(r, 2));
};
const shown = (g) => g.items.filter((it) => g.thumb(it.h)).length;

{
  // The device check: after Send the panel's session was replaced, and an
  // open() from the superseded one (Composer's retry after "not in the
  // foreground") landed late. It ended the new session natively, every
  // thumbs call after was "stale session", swallowed, and the cells stayed
  // empty however far one scrolled.
  const p = native(10, { closeAny: true });
  const old = new GridSession(p, { cache: cache() });
  old.close(); // the next panel's endGrid, while old's retry was waiting
  let lost = 0;
  const g = new GridSession(p, { cache: cache(), onLost: () => lost++ });
  await g.open();
  eq(g.items.length, 10, "the new session lists");
  await old.open(); // the retry wakes
  eq(p.calls.filter((c) => c[0] === "open").length, 1, "a closed session never opens");
  g.want(g.items.map((i) => i.h));
  await settle(g);
  eq(shown(g), 10, "every thumbnail arrives after a superseded open");
  g.want(g.items.map((i) => i.h)); // a scroll
  await settle(g);
  eq(shown(g), 10, "and they stay");
  eq(lost, 0, "nothing lost");
}

{
  // The native side ended the session without the page seeing it hidden (a
  // pause): the session says so (onLost) instead of leaving empty cells,
  // and does not close what is now someone else's session.
  const p = native(6);
  let lost = 0;
  const g = new GridSession(p, { cache: cache(), onLost: () => lost++ });
  await g.open();
  p.pause();
  const other = await p.open(); // say, the next session already open
  g.want(g.items.map((i) => i.h));
  await settle(g);
  eq(lost, 1, "a stale session is reported lost");
  eq(g.closed, true, "and closed");
  eq(p.calls.some((c) => c[0] === "close"), false, "no native close for a stale session");
  const g2 = new GridSession(p, { cache: cache() });
  await g2.open();
  g2.want(g2.items.map((i) => i.h));
  await settle(g2);
  eq(shown(g2), 6, "the reopened session draws");
  eq(other.session !== g2.session, true, "a fresh session");
}

{
  // A refusal that passes (the call cap): the cells are asked for again by
  // the session, once, after a pause, not in a loop and not only on scroll.
  const p = native(30, { refuse: 1 });
  let updates = 0;
  const g = new GridSession(p, { cache: cache(), retryMs: 20, onUpdate: () => updates++ });
  await g.open();
  g.want(g.items.slice(0, 24).map((i) => i.h));
  await new Promise((r) => setTimeout(r, 0));
  for (let i = 0; i < 5; i++) g.want(g.items.slice(0, 24).map((i) => i.h)); // redraws meanwhile
  eq(p.calls.filter((c) => c[0] === "thumbs").length, 1, "no spin against a refusal");
  await settle(g);
  eq(shown(g), 24, "retried by itself");
  eq(p.calls.filter((c) => c[0] === "thumbs").length, 2, "once");
  g.close();
}

{
  // Refresh: the library changed. Handles are per row in a session, so the
  // thumbnails already fetched are kept, and nothing is fetched twice.
  const p = native(8);
  const g = new GridSession(p, { cache: cache() });
  await g.open();
  g.want(g.items.map((i) => i.h));
  await settle(g);
  const before = p.calls.filter((c) => c[0] === "thumbs").length;
  await g.refresh();
  g.want(g.items.map((i) => i.h));
  await settle(g);
  eq(shown(g), 8, "thumbnails survive a refresh");
  eq(p.calls.filter((c) => c[0] === "thumbs").length, before, "not fetched again");
  g.close();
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
