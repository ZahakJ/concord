// mediagrid.js — the page half of the "+" panel's photo grid.
//
// The native half is MediaGridPlugin.java (ConcordMedia). The grid is opt-in:
// nothing is asked until the person taps "Show recent photos", and Android's
// "selected photos only" is a full answer, with an "Add photos" tile to
// choose more. Android 12 and older, where reading the library would need
// broad storage access, get no grid, only the system picker.
//
// What this file sees of the library: opaque handles (random, per session),
// a kind, pixel sizes, a video's length and a date. Never a path, a URI, an
// id or a name. Thumbnails arrive as 256-px JPEGs the native side re-encoded,
// held here as blob: URLs in an LRU of 300 and revoked on eviction and on
// close. Staging goes through the share path (stageShare in pickmedia.js):
// a private copy, fetched once, attached, deleted.
//
// No DOM beyond URL.createObjectURL and atob; tested with a fake plugin in
// mediagrid.test.mjs.

export const PAGE = 60; // MediaGridState.LIST_MAX
export const THUMB_BATCH = 24; // MediaGridState.THUMBS_MAX
export const LRU_MAX = 300;

// mediaPlugin is ConcordMedia when this is the Android app and its build has
// the grid, else null (desktop, a browser, an older APK).
export function mediaPlugin(cap) {
  const p = cap?.Plugins?.ConcordMedia;
  if (!p || typeof p.list !== "function") return null;
  const platform = typeof cap.getPlatform === "function" ? cap.getPlatform() : "";
  return platform === "android" ? p : null;
}

// The states a devtools session can force, to look at each without changing
// the phone's settings: window.__concordMediaForce = "ask" and so on, then
// reopen the panel. "grid" and "partial" force the drawing only; the list
// still needs the permission.
export const FORCEABLE = ["grid", "partial", "ask", "declined", "unsupported", "web", "empty", "hidden", "loading"];

// viewFor: what the Attach panel's grid area shows (AttachPanel's VIEWS),
// and whether access is partial.
//   access: the plugin's access() answer, or null while it is being read
//   plugin: mediaPlugin(...) or null; picker: the system picker or null
//   recentOk: false while the screen is shared or a guest is in the call
//   empty: access allows a grid and the first page came back empty
export function viewFor({ access, plugin, picker, recentOk = true, empty = false, force = "" }) {
  if (FORCEABLE.includes(force)) return { view: force === "partial" ? "grid" : force, partial: force === "partial" };
  if (!recentOk) return { view: "hidden", partial: false };
  if (!picker && !plugin) return { view: "web", partial: false };
  if (!plugin) return { view: "unsupported", partial: false };
  if (!access) return { view: "loading", partial: false };
  switch (access.state) {
    case "full":
    case "partial":
      return { view: empty ? "empty" : "grid", partial: access.state === "partial" };
    case "none":
      return { view: access.canAsk ? "ask" : "declined", partial: false };
    default:
      return { view: "unsupported", partial: false };
  }
}

// ThumbCache: handle -> blob: URL, least recently used out first, every URL
// revoked when it leaves. `revoke` and `make` are injectable for tests.
export class ThumbCache {
  constructor(max = LRU_MAX, { make = b64ToUrl, revoke = (u) => URL.revokeObjectURL(u) } = {}) {
    this.max = max;
    this.make = make;
    this.revoke = revoke;
    this.map = new Map();
  }
  get(h) {
    const u = this.map.get(h);
    if (u === undefined) return "";
    this.map.delete(h);
    this.map.set(h, u);
    return u;
  }
  has(h) {
    return this.map.has(h);
  }
  put(h, b64) {
    if (this.map.has(h)) return this.get(h);
    const u = this.make(b64);
    this.map.set(h, u);
    while (this.map.size > this.max) {
      const [old, url] = this.map.entries().next().value;
      this.map.delete(old);
      this.revoke(url);
    }
    return u;
  }
  clear() {
    for (const u of this.map.values()) this.revoke(u);
    this.map.clear();
  }
  get size() {
    return this.map.size;
  }
}

function b64ToUrl(b64) {
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return URL.createObjectURL(new Blob([bytes], { type: "image/jpeg" }));
}

// "access changed": a partial grant expired, or access was taken away in
// Settings. The session is over; re-read access() and redraw, do not retry.
export const accessChanged = (err) => err?.code === "ACCESS_CHANGED" || /access changed/.test(String(err?.message || err));

// "stale session": the native side no longer knows this session (the app was
// paused, or another open() replaced it). Nothing it holds will ever answer
// again, so it is over just as surely: the page opens a fresh one.
export const staleSession = (err) => /stale session/.test(String(err?.message || err));

// Any other refusal (the per-minute caps, "not in the foreground", "locked")
// passes; the session waits RETRY_MS and asks again by itself.
export const RETRY_MS = 1000;

// GridSession: one open panel's worth of the library. Pages in 60 at a time,
// fetches thumbnails in batches of 24 for what is near the screen, and ends
// (handles, cursors and every blob URL) on close. Everything it learns goes
// through onUpdate, so the component only redraws. A session that is no
// longer the native side's (onLost) never lingers on screen as empty cells.
export class GridSession {
  constructor(plugin, { onUpdate = () => {}, onLost = () => {}, cache, retryMs = RETRY_MS } = {}) {
    this.p = plugin;
    this.onUpdate = onUpdate;
    this.onLost = onLost;
    this.retryMs = retryMs;
    this.retryTimer = 0;
    this.listCool = 0;
    this.cache = cache || new ThumbCache();
    this.session = "";
    this.items = [];
    this.next = undefined; // undefined: not loaded; null: no more
    this.loading = false;
    this.closed = false;
    this.wanted = new Set();
    this.inflight = new Set();
    this.gone = new Set();
  }

  // Once closed, a session never opens: the native side holds one session at
  // a time, so a late open from a superseded panel would end the live one.
  async open() {
    if (this.closed) return;
    const { session } = await this.p.open();
    if (this.closed) {
      this.p.close({ session }).catch?.(() => {});
      return;
    }
    this.session = session;
    await this.more();
  }

  get done() {
    return this.next === null;
  }

  // The next page; nothing while one is on its way or after the last.
  async more() {
    if (this.loading || this.done || !this.session || this.closed || Date.now() < this.listCool) return;
    this.loading = true;
    try {
      const args = { session: this.session, limit: PAGE };
      if (this.next) args.cursor = this.next;
      const r = await this.p.list(args);
      if (this.closed) return;
      this.items = [...this.items, ...(r?.items || [])];
      this.next = r?.next || null;
    } catch (err) {
      if (!this.fail(err)) this.later(() => this.onUpdate(), true);
    } finally {
      this.loading = false;
      if (!this.closed) this.onUpdate();
    }
  }

  // A fresh first page (the library changed: a photo was just taken). The
  // handles already shown stay valid; thumbnails already fetched stay too.
  async refresh() {
    if (!this.session || this.closed || this.loading) return;
    this.loading = true;
    try {
      const r = await this.p.list({ session: this.session, limit: PAGE });
      if (this.closed) return;
      // The handles of rows already shown come back the same (the native
      // side keeps one per row a session), so their thumbnails stay; paging
      // starts over from the new first page. Something that was gone may be
      // readable again: it is asked for once more.
      this.items = r?.items || [];
      this.next = r?.next || null;
      this.gone.clear();
    } catch (err) {
      this.fail(err);
    } finally {
      this.loading = false;
      if (!this.closed) this.onUpdate();
    }
  }

  thumb(h) {
    return this.cache.get(h);
  }

  // The cells near the screen ask for their thumbnails; asked ones are
  // fetched in batches of 24, one batch at a time.
  want(hs) {
    for (const h of hs) if (!this.cache.has(h) && !this.inflight.has(h) && !this.gone.has(h)) this.wanted.add(h);
    this.pump();
  }

  async pump() {
    if (this.pumping || this.closed || !this.session || this.retryTimer) return;
    this.pumping = true;
    try {
      while (this.wanted.size && !this.closed) {
        const batch = [...this.wanted].slice(0, THUMB_BATCH);
        for (const h of batch) {
          this.wanted.delete(h);
          this.inflight.add(h);
        }
        let refused = false;
        try {
          const r = await this.p.thumbs({ session: this.session, handles: batch });
          if (this.closed) return;
          for (const [h, b64] of Object.entries(r?.thumbs || {})) this.cache.put(h, b64);
          for (const h of r?.gone || []) this.gone.add(h);
        } catch (err) {
          if (this.fail(err)) return;
          // A refusal that passes (a cap, the app not yet in front): those
          // cells keep their places and are asked for again shortly, by the
          // session itself rather than at the next scroll, and without
          // spinning against the refusal meanwhile.
          refused = true;
        } finally {
          for (const h of batch) this.inflight.delete(h);
        }
        if (refused) {
          for (const h of batch) if (!this.cache.has(h)) this.wanted.add(h);
          this.later(() => this.pump());
          return;
        }
        this.onUpdate();
      }
    } finally {
      this.pumping = false;
    }
  }

  // Runs fn after retryMs, once; list: also holds more() back until then.
  later(fn, list = false) {
    if (this.closed) return;
    if (list) {
      this.listCool = Date.now() + this.retryMs;
      setTimeout(() => !this.closed && fn(), this.retryMs);
      return;
    }
    if (this.retryTimer) return;
    this.retryTimer = setTimeout(() => {
      this.retryTimer = 0;
      if (!this.closed) fn();
    }, this.retryMs);
  }

  // One cell's original, as a share-shaped result for stageShare.
  stage(hs) {
    return this.p.stage({ session: this.session, handles: hs });
  }

  // The session is over (access changed, or the native side no longer knows
  // it): close it and tell the page, which re-reads access and opens a new
  // one. True when it was over.
  fail(err) {
    const stale = staleSession(err);
    if (!stale && !accessChanged(err)) return false;
    // A stale session is not the native side's to close any more; the
    // current one may be someone else's.
    this.close({ native: !stale });
    this.onLost(err);
    return true;
  }

  close({ native = true } = {}) {
    if (this.closed) return;
    this.closed = true;
    const s = this.session;
    this.session = "";
    this.items = [];
    this.wanted.clear();
    clearTimeout(this.retryTimer);
    this.retryTimer = 0;
    this.cache.clear();
    if (s && native) Promise.resolve(this.p.close({ session: s })).catch(() => {});
  }
}

// nearEnd: the next page is asked for when the last visible row is within
// two rows of the end.
export function nearEnd(lastVisibleIndex, count, columns) {
  return count > 0 && lastVisibleIndex >= count - 2 * columns;
}
