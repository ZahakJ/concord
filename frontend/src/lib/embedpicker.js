// embedpicker.js — Android's embedded photo picker in the "+" panel.
//
// The picker is the system's: it runs in Android's photo picker process and
// draws into a surface the native side (PickerPlugin, ConcordPicker) lays
// over the page, exactly over the panel's photo area. Concord asks for no
// permission. The app is granted an item only when the person taps it in
// the picker, and page script cannot tap there. The page never sees a URI:
// each pick is an opaque key, and the copy native made of it in the app's
// private share-in folder, fetched once and released (lib/pickmedia.js
// stageShare), as for a share or a pick from Android's full picker.
//
// The surface sits above the page, so the page cannot draw over it, and it
// does not move with the page's own motion. The rule that keeps the two
// together: the picker is on screen only while the panel is at rest. Before
// the panel moves (closing, switching to Express or the More page, a
// keyboard coming up, growing) the page asks for it to be covered and waits
// until the frame without it has been committed; the panel then moves with
// its own placeholder in the picker's place, and once at rest shows the
// picker again. A change of the WebView's size is covered by native itself,
// in the same layout pass ("covered"), and the page shows it again at the
// new place.
//
// The session lives as long as the dock is open: Express, the keyboard and
// the More page only hide it (off screen, and told it is not seen), and
// coming back the page primes it first (told it is seen, still off screen),
// so the photos are drawn by the time the panel is back. It is closed when
// the dock closes, and by native on pause, lock, sign-out, an error, and
// after three minutes hidden.
//
// Everything here is the transport and its ordering, tested with a fake
// plugin in embedpicker.test.mjs. Svelte holds the rest (Composer.svelte,
// PickerSlot.svelte).

import { parseShare } from "./sharein.js";

// embedPlugin is the native plugin when this is the Android app and its build
// has it, else null (desktop, a browser, an older APK).
export function embedPlugin(cap) {
  const p = cap?.Plugins?.ConcordPicker;
  if (!p || typeof p.show !== "function") return null;
  const platform = typeof cap.getPlatform === "function" ? cap.getPlatform() : "";
  return platform === "android" ? p : null;
}

// rectOf: the part of a DOMRect native needs, in CSS px, or null when the box
// has no area (not laid out yet, or display:none).
export function rectOf(r) {
  if (!r || !(r.width > 0) || !(r.height > 0)) return null;
  return { x: r.left, y: r.top, w: r.width, h: r.height };
}

export function sameRect(a, b) {
  if (!a || !b) return a === b;
  const e = 0.01;
  return Math.abs(a.x - b.x) < e && Math.abs(a.y - b.y) < e && Math.abs(a.w - b.w) < e && Math.abs(a.h - b.h) < e;
}

// parsePicked reads a "picked" event: its key and a share-shaped result for
// stageShare. Anything malformed comes back with key "" and nothing to stage.
export function parsePicked(ev) {
  const key = typeof ev?.key === "string" && /^[A-Za-z0-9_-]{16,32}$/.test(ev.key) ? ev.key : "";
  const share = parseShare(ev);
  const thumb = typeof ev?.thumb === "string" && ev.thumb.startsWith("data:image/jpeg;base64,") ? ev.thumb : "";
  const durMs = Number(ev?.durMs) > 0 ? Number(ev.durMs) : 0;
  return { key, files: ev?.files || [], skipped: ev?.skipped || [], share, thumb, durMs };
}

// The most a prime may hold up the panel's return: native answers after the
// picker's own settle (48 ms).
export const PRIME_WAIT_MS = 90;
// The most a cover may hold up the panel's own motion if native is slow to
// answer. A committed frame is normally 1 to 3 frames away.
export const COVER_WAIT_MS = 120;

// EmbedPicker: one per composer. State: "idle" (no session), "opening",
// "open", "error" (the panel shows the fallback until the next try).
export class EmbedPicker {
  constructor(plugin, { onState, onPicking, onPicked, onUnpicked, onDone, setTimer = (f, ms) => setTimeout(f, ms), clearTimer = (t) => clearTimeout(t) } = {}) {
    this.p = plugin;
    this.state = "idle";
    this.onState = onState;
    this.onPicking = onPicking;
    this.onPicked = onPicked;
    this.onUnpicked = onUnpicked;
    this.onDone = onDone;
    // Kept as plain functions: a bare setTimeout called as this.setTimer()
    // throws "Illegal invocation" in a browser.
    this.setTimer = setTimer;
    this.clearTimer = clearTimer;
    this.q = Promise.resolve();
    this.wanted = null; // the rect the page wants it shown at, or null for covered
    this.onScreen = false; // shown, or a show is on its way
    this.night = false;
    this.lastShown = null; // where it was last shown, for prime
    this.lastGrown = false;
    this.subs = [];
    this.closed = false;
    this.openNight = null;
    this.onCovered = null;
  }

  // listen subscribes to native's events. Returns the instance.
  listen() {
    const on = (name, fn) => {
      const r = this.p.addListener?.(name, fn);
      if (r?.then) r.then((h) => (this.closed ? h?.remove?.() : this.subs.push(h)));
      else if (r) this.subs.push(r);
    };
    on("picking", (ev) => {
      if (typeof ev?.key === "string") this.onPicking?.(ev.key, ev.kind === "video" ? "video" : "image");
    });
    on("picked", (ev) => this.onPicked?.(parsePicked(ev)));
    on("unpicked", (ev) => this.onUnpicked?.(Array.isArray(ev?.keys) ? ev.keys.filter((k) => typeof k === "string") : []));
    // The expanded picker's Done.
    on("done", () => this.onDone?.());
    // Native ended the session (pause, lock, idle, an error): the slot asks again
    // when it can, which opens a new one, or shows the fallback after an error.
    on("closed", (ev) => {
      this.onScreen = false;
      this.wanted = null;
      this.set(ev?.reason === "error" ? "error" : "idle");
      this.onCovered?.();
    });
    // Native took it off screen itself (the WebView changed size): the slot
    // shows it again where the page now has it, once laid out (onCovered).
    on("covered", () => {
      this.onScreen = false;
      this.wanted = null;
      this.onCovered?.();
    });
    return this;
  }

  set(s) {
    if (this.state === s) return;
    this.state = s;
    this.onState?.(s);
  }

  enqueue(fn) {
    const run = this.q.then(fn, fn);
    this.q = run.catch(() => {});
    return run;
  }

  // open makes sure a session is open, sized for `rect`, without showing it:
  // the panel calls it as it starts to slide in, so the picker is ready by
  // the time the panel is at rest.
  open(rect, { night = false, keep = [] } = {}) {
    if (this.closed || !rect) return Promise.resolve(false);
    return this.enqueue(() => this.ensure(rect, night, keep));
  }

  async ensure(rect, night, keep) {
    if (this.state === "open" && this.openNight === night) return true;
    if (this.state === "error") return false;
    this.set("opening");
    try {
      await this.p.open({ ...rect, night, keep });
      this.openNight = night;
      this.set("open");
      return true;
    } catch (err) {
      this.onScreen = false;
      // Refusals that pass (background, lock, a burst of calls) leave the
      // panel as it was; a picker that failed shows the fallback.
      this.set(/picker failed|unsupported|no window/.test(String(err?.message || err)) ? "error" : "idle");
      return false;
    }
  }

  // retry: the panel opened again after an error; try the picker once more.
  retry() {
    if (this.state === "error") this.set("idle");
  }

  // show places the picker over `rect` (CSS px), opening a session first if
  // there is none. expanded: the panel is grown, and the picker is told so.
  // The latest call wins: a show or cover queued after this one makes it a
  // no-op.
  show(rect, { night = false, keep = [], expanded = false } = {}) {
    if (this.closed || !rect) return Promise.resolve(false);
    this.wanted = rect;
    this.night = night;
    this.onScreen = true;
    return this.enqueue(async () => {
      if (!sameRect(this.wanted, rect) || this.closed) return false;
      if (!(await this.ensure(rect, night, keep))) return false;
      if (!sameRect(this.wanted, rect) || this.closed) return false;
      try {
        const r = await this.p.show({ ...rect, expanded: !!expanded });
        if (r?.shown) {
          this.lastShown = rect;
          this.lastGrown = !!expanded;
        }
        return !!r?.shown;
      } catch {
        this.onScreen = false;
        return false;
      }
    });
  }

  // cover takes it off screen and resolves once that frame is committed, or
  // after COVER_WAIT_MS at most. idle: the panel is leaving the photos, so
  // the picker is told it is not seen; the session stays for the panel's
  // return (native lets it go after three minutes hidden).
  // expanded: the panel is about to grow (true) or come down (false), and
  // the hidden picker is told now, so its own change of layout is done by
  // the time it is shown.
  cover({ idle = false, expanded } = {}) {
    const was = this.onScreen || this.wanted;
    this.wanted = null;
    this.onScreen = false;
    const grow = typeof expanded === "boolean";
    if (!was && !idle && !grow) return Promise.resolve();
    const o = grow ? { idle, expanded } : { idle };
    const done = this.enqueue(() => (this.state === "open" ? this.p.cover(o).catch(() => {}) : undefined));
    return Promise.race([done, new Promise((r) => this.setTimer(r, COVER_WAIT_MS))]);
  }

  // prime: the panel is about to come back to the photos. A hidden session is
  // told it is seen while still off screen, so it has drawn by the time the
  // panel is at rest, and native puts it back where it was last shown (if
  // the panel is the same; the slot's own show corrects it otherwise).
  // Resolves when that is done, or after PRIME_WAIT_MS at most. The caller
  // covers again if it then does not go back to the photos after all.
  // Nothing to do without an open session.
  prime() {
    if (this.closed || this.state !== "open" || typeof this.p.prime !== "function") return Promise.resolve();
    const rect = this.lastShown && !this.lastGrown ? this.lastShown : null;
    const done = this.enqueue(async () => {
      if (this.state !== "open") return;
      try {
        const r = await this.p.prime(rect || {});
        if (r?.placed && rect) {
          this.wanted = rect;
          this.onScreen = true;
        }
      } catch {
        /* refused: the slot's show does it */
      }
    });
    return Promise.race([done, new Promise((r) => this.setTimer(r, PRIME_WAIT_MS))]);
  }

  // Whether a cover is needed before the panel may move.
  get showing() {
    return this.onScreen || !!this.wanted;
  }

  deselect(keys) {
    const list = (Array.isArray(keys) ? keys : [keys]).filter(Boolean);
    if (!list.length || this.state !== "open") return;
    this.p.deselect({ keys: list }).catch(() => {});
  }

  // After Send: the picker unticks everything.
  reset() {
    if (this.state === "open") this.p.reset().catch(() => {});
  }

  // release ends the session (the next show opens a new one): the dock
  // closed, or the conversation changed.
  release() {
    this.wanted = null;
    this.onScreen = false;
    const was = this.state;
    this.set("idle");
    if (was !== "idle") return this.enqueue(() => this.p.close().catch(() => {}));
    return Promise.resolve();
  }

  // destroy: the composer is gone.
  destroy() {
    this.release();
    this.closed = true;
    for (const h of this.subs) h?.remove?.();
    this.subs = [];
  }
}
