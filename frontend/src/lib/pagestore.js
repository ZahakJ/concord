// pagestore.js — what the page keeps, and where (docs/PERSONAL-INVITES.md
// 12.5, stage S1).
//
// The browser's own storage (localStorage, sessionStorage, IndexedDB) belongs
// to the origin, and the origin is served before anyone unlocks. Whoever can
// open the page can read that storage with the browser's own tools, with no
// passphrase at all. So the account's values do not live there any more.
//
//   - Device values stay in page storage: where a floating window was parked,
//     the sound volume, the look of the login screen. They are a FIXED
//     ALLOWLIST (DEVICE_LOCAL, DEVICE_SESSION below), each value a number or
//     one of a fixed set of words, never used as markup, style, a URL or code.
//     An allowlisted key holding anything but its one shape is deleted when
//     the page loads (sweepPageStorage). Any other key is left for the next
//     unlock, which carries it (the first time on a device; after that only a
//     draft) and deletes it; nothing reads it from page storage before.
//     The one value of an account's on the allowlist is the web build's
//     per-start key to the core (lib/api.js), which the page needs to reach
//     the core at all.
//
//   - Account values — drafts, failed sends, this account's settings — live in
//     the account's sealed store in the core (internal/store/pagevalues.go),
//     read once at unlock (openAccountStore) and written back in batches.
//     `acct` is their synchronous face: a Map the page reads and writes as it
//     did localStorage, flushed to the core a moment after the last change, so
//     typing costs a Map write and nothing else.
//
// Values from page storage written by older builds are carried into the
// sealed store at the first unlock and deleted once the core has them
// (migrateLegacy, openAccountStore); a value the core already holds under the
// same name is merged with it field by field, the newer of two stamped
// entries winning. After that only drafts are carried, where the core has
// none: page storage is writable by anyone who can open the page before
// unlock, and a draft is the one value that can do nothing unseen.
//
// Plain JS, no Svelte: the node tests import it.

import { PACKS } from "./packs.js";

const word = (...ws) => {
  const set = new Set(ws);
  return (v) => set.has(v);
};
const num = (lo, hi) => (v) => /^-?\d+(\.\d+)?$/.test(v) && Number(v) >= lo && Number(v) <= hi;
const count = num(0, Number.MAX_SAFE_INTEGER);
const colour = (v) => /^#[0-9a-f]{6}$/.test(v);
// A parked window: a JSON object of finite numbers (and the dock's corner
// flag), nothing else.
const POS_FIELDS = new Set(["x", "y", "w", "h", "corner"]);
function position(v) {
  if (v.length > 200) return false;
  let p;
  try {
    p = JSON.parse(v);
  } catch {
    return false;
  }
  if (!p || typeof p !== "object" || Array.isArray(p)) return false;
  return Object.entries(p).every(([k, x]) => POS_FIELDS.has(k) && (k === "corner" ? typeof x === "boolean" : Number.isFinite(x)));
}

export const LOOK_FONTS = ["comic", "cyber", "grotesk", "hyper", "inter", "mono", "rounded", "serif", "system"];

// The marker that this device's old page storage has been carried over.
export const MIGRATED = "concord.pageStore";

// localStorage keys this page may keep, each with the only shape its value
// may take. Everything here is per device and readable before unlock.
export const DEVICE_LOCAL = {
  [MIGRATED]: word("1"),
  // The browser build's key to the core is added by lib/api.js, the one module
  // that may name it (keydoor.test.mjs): allowDeviceKey below.
  // The login screen's look, before an account's settings are open
  // (state.svelte.js rememberLook), and the splash colours (boot-paint.js).
  "concord.look.theme": word("dark", "light", "system"),
  "concord.look.pack": (v) => PACKS.some((p) => p.id === v),
  "concord.look.density": word("compact", "cozy", "comfortable"),
  "concord.look.motion": word("reduced", "full"),
  "concord.look.shape": word("round", "sharp", "soft"),
  "concord.look.font": word(...LOOK_FONTS),
  "concord.look.scale": num(0.5, 3),
  "concord.bootBg": colour,
  "concord.bootFg": colour,
  // Where floating windows were parked, and the keyboard's height.
  "concord.dockPos": position,
  "concord.selfViewPos": position,
  "concord.peekViewer": position,
  "concord.kbH.portrait": num(0, 4000),
  "concord.kbH.landscape": num(0, 4000),
  // Sound on this device.
  "concord.sounds": word("on", "off"),
  "concord.soundboard": word("on", "off"),
  "concord.soundVolume": num(0, 1),
  "concord.ringtone": (v) => /^[a-z0-9-]{1,32}$/.test(v),
  // Peeks: on/off, the debug switch, how many times the card has explained.
  "concord.peek": word("0", "1"),
  "concord.peek.debug": word("0", "1"),
  "concord.peek.told": count,
  // The microphone was granted once; the fingerprint offer was declined; the
  // passphrase reminder's counters (passnudge.js).
  "concord.micAllowed": word("1"),
  "concord.bioOfferDeclined": word("1"),
  "concord.bioUnlocks": count,
  "concord.passSeenAt": count,
  // The last version whose notes were shown.
  "concord.seenVersion": (v) => /^[0-9A-Za-z.+-]{1,40}$/.test(v),
  // Two view choices.
  "concord.viewerInfo": word("0", "1"),
  "concord.mycal.view": word("month", "agenda"),
};

// allowDeviceKey puts one more key on the localStorage allowlist, for a module
// that alone may name it (the core's key, lib/api.js). It must run before the
// sweep: lib/pagesweep.js imports that module first.
export function allowDeviceKey(k, rule) {
  if (typeof rule === "function" && !Object.hasOwn(DEVICE_LOCAL, k)) DEVICE_LOCAL[k] = rule;
}

// sessionStorage keys this page may keep: why the last session ended, to be
// said once on the login screen (api.js sessionEnded, Login.svelte).
export const DEVICE_SESSION = {
  "concord.sessionEnded": word("1", "restarted", "signed-out", "unlinked", "unlinked-not-erased", "unlinked-replaced", "wiped"),
};

function keysOf(st) {
  const out = [];
  for (let i = 0; i < st.length; i++) {
    const k = st.key(i);
    if (k != null) out.push(k);
  }
  return out;
}

// sweepPageStorage deletes what may not stay in page storage at load: an
// allowlisted key whose value is not of its shape, and everything in the
// tab's sessionStorage but its allowlist (the tab's values are not worth
// carrying, and an older build kept a device-link code there). Any other
// localStorage key is left for the next unlock to carry (migrateLegacy).
// Returns the deleted keys, for the tests.
export function sweepPageStorage(local = globalThis.localStorage, session = globalThis.sessionStorage) {
  const gone = [];
  try {
    for (const k of keysOf(local || { length: 0 })) {
      if (!Object.hasOwn(DEVICE_LOCAL, k) || DEVICE_LOCAL[k](String(local.getItem(k)))) continue;
      local.removeItem(k);
      gone.push(k);
    }
  } catch {
    /* storage blocked: nothing to sweep */
  }
  try {
    for (const k of keysOf(session || { length: 0 })) {
      if (Object.hasOwn(DEVICE_SESSION, k) && DEVICE_SESSION[k](String(session.getItem(k)))) continue;
      session.removeItem(k);
      gone.push(k);
    }
  } catch {
    /* storage blocked */
  }
  return gone;
}

// ---- the account's values ----

const FLUSH_MS = 300;
const FLUSH_MAX_MS = 2000;
// The core's bound on one value, in UTF-8 bytes (store.PageValueMaxValue).
export const VALUE_MAX_BYTES = 1 << 20;
// A batch sent as the page goes away rides a keepalive request, whose body
// browsers cap at 64 KiB; past this it goes as an ordinary request instead.
const KEEPALIVE_MAX_BYTES = 60 << 10;
// One ordinary request carries at most this much; a larger batch is split.
const CHUNK_MAX_BYTES = 4 << 20;

const enc = new TextEncoder();
// utf8Len counts what the core counts: UTF-8 bytes, not UTF-16 units.
export function utf8Len(s) {
  return enc.encode(s).length;
}
// fits: within the core's bound on one value. A string of n UTF-16 units is
// at most 3n bytes, so a keystroke in a short draft encodes nothing.
const fits = (s) => s.length * 3 <= VALUE_MAX_BYTES || utf8Len(s) <= VALUE_MAX_BYTES;
const batchBytes = (set, del) => {
  let n = 0;
  for (const [k, v] of Object.entries(set)) n += k.length + utf8Len(v) + 8;
  for (const k of del) n += k.length + 4;
  return n;
};

let mem = new Map();
let base = new Map(); // what the core is known to hold, per key
let opened = false;
let writer = null; // { write(set, del), writeNow(set, del) }
const dirty = new Map(); // key -> value, or null for a delete
const inflight = new Map(); // key -> value (or null) a request is carrying
let timer = null;
let firstDirtyAt = 0;
let flushing = null;
const openHooks = new Set();
const changeHooks = new Set();
const refusedHooks = new Set();
const refused = new Set(); // keys the core cannot keep as they stand

// What the e2e tests read: how many values were set, how many batches went to
// the core, a value, and a way to send what is pending now. Nothing here that
// a script in the page could not already do through the core with the page's
// own key.
export const pageStoreStats = { sets: 0, batches: 0 };
if (typeof globalThis !== "undefined") {
  globalThis.__concordPageStore = Object.assign(pageStoreStats, {
    get: (k) => acct.getItem(k),
    flush: () => flushAccountStore().catch(() => {}),
  });
}

function takeBatch() {
  const set = {};
  const del = [];
  for (const [k, v] of dirty) {
    if (v === null) del.push(k);
    else set[k] = v;
    inflight.set(k, v);
  }
  dirty.clear();
  firstDirtyAt = 0;
  return { set, del };
}

function putBack(batch) {
  for (const [k, v] of Object.entries(batch.set)) {
    inflight.delete(k);
    if (!dirty.has(k)) dirty.set(k, v);
  }
  for (const k of batch.del) {
    inflight.delete(k);
    if (!dirty.has(k)) dirty.set(k, null);
  }
}

function landed(batch) {
  for (const [k, v] of Object.entries(batch.set)) {
    if (inflight.get(k) === v) inflight.delete(k);
    base.set(k, v);
  }
  for (const k of batch.del) {
    if (inflight.get(k) === null) inflight.delete(k);
    base.delete(k);
  }
}

// refuse sets one value aside: the core will not take it as it stands (over
// its bound, or a name it cannot keep). It stays in this page's copy, and the
// page is told, so the person can be (state.svelte.js: a toast).
function refuse(k) {
  if (refused.has(k)) return;
  refused.add(k);
  for (const fn of refusedHooks) {
    try {
      fn(k);
    } catch (e) {
      console.error("page store: refused hook", e);
    }
  }
}

let full = false;
const fullHooks = new Set();
// onStoreFull runs fn when the core refuses a batch for its totals (no one
// value at fault): nothing more is saved until something is deleted. Told
// once until a batch lands again. Returns an unsubscribe.
export function onStoreFull(fn) {
  fullHooks.add(fn);
  return () => fullHooks.delete(fn);
}

// onRefused runs fn(key) the first time a value cannot be kept, until it
// changes into one that can. Returns an unsubscribe.
export function onRefused(fn) {
  refusedHooks.add(fn);
  return () => refusedHooks.delete(fn);
}

// sendBatch writes one batch through `write`, in pieces of CHUNK_MAX_BYTES.
// A value the core names as out of bounds is set aside and the rest sent
// without it. Resolves to what did not land (empty when all did), with the
// error that stopped it.
async function sendBatch(write, set, del) {
  const dropped = [];
  const pieces = [];
  let cur = { set: {}, del: [] };
  let size = 0;
  const cut = () => {
    if (Object.keys(cur.set).length || cur.del.length) pieces.push(cur);
    cur = { set: {}, del: [] };
    size = 0;
  };
  for (const [k, v] of Object.entries(set)) {
    const n = k.length + utf8Len(v);
    if (size + n > CHUNK_MAX_BYTES) cut();
    cur.set[k] = v;
    size += n;
  }
  for (const k of del) cur.del.push(k);
  cut();
  for (let i = 0; i < pieces.length; i++) {
    const piece = pieces[i];
    for (;;) {
      try {
        await write(piece.set, piece.del);
        landed(piece);
        break;
      } catch (e) {
        const k = e?.code === "page-value-bounds" ? e.detail?.key : "";
        if (k && (Object.hasOwn(piece.set, k) || piece.del.includes(k))) {
          delete piece.set[k];
          piece.del = piece.del.filter((x) => x !== k);
          inflight.delete(k);
          dropped.push(k);
          refuse(k);
          if (!Object.keys(piece.set).length && !piece.del.length) break;
          continue;
        }
        const rest = { set: {}, del: [] };
        for (const p of pieces.slice(i)) {
          Object.assign(rest.set, p.set);
          rest.del.push(...p.del);
        }
        return { rest, error: e, dropped };
      }
    }
  }
  return { rest: null, error: null, dropped };
}

// flushAccountStore sends what has changed. What the core refuses or never
// receives is kept and retried with the next batch; a single value it names
// as out of bounds is set aside so the rest still saves.
export function flushAccountStore() {
  clearTimeout(timer);
  timer = null;
  if (!writer || dirty.size === 0) return flushing || Promise.resolve();
  const run = async () => {
    if (flushing) await flushing.catch(() => {});
    if (!writer) return;
    const batch = takeBatch();
    if (!batch.del.length && !Object.keys(batch.set).length) return;
    pageStoreStats.batches++;
    const { rest, error } = await sendBatch(writer.write, batch.set, batch.del);
    if (!rest) {
      failures = 0;
      full = false;
      return;
    }
    putBack(rest);
    if (error?.code === "page-value-bounds") {
      // The table's totals: sending the same again cannot help. Kept, said
      // once, and tried again with the next change.
      if (!full) {
        full = true;
        for (const fn of fullHooks) {
          try {
            fn();
          } catch (e) {
            console.error("page store: full hook", e);
          }
        }
      }
      throw error;
    }
    // Kept, and tried again later: sooner after one failure, at most every
    // half minute while the core keeps refusing (the App Lock gate is shut).
    failures++;
    if (opened) retry(Math.min(30000, FLUSH_MAX_MS * 2 ** (failures - 1)));
    throw error;
  };
  const p = run().finally(() => {
    if (flushing === p) flushing = null;
  });
  flushing = p;
  return p;
}

// flushOnHide sends what is pending as the page goes away (pagehide,
// beforeunload). A small batch rides a keepalive request, which outlives the
// page; one the browser would not carry that way, or one sent while the key
// may not go, is put back, and an ordinary request is tried for it (it lands
// if the page lives on, as a page kept in the back-forward cache does).
export function flushOnHide() {
  if (!writer || dirty.size === 0) return;
  clearTimeout(timer);
  timer = null;
  const peek = {};
  const peekDel = [];
  for (const [k, v] of dirty) v === null ? peekDel.push(k) : (peek[k] = v);
  if (!writer.writeNow || batchBytes(peek, peekDel) > KEEPALIVE_MAX_BYTES) {
    flushAccountStore().catch(() => {});
    return;
  }
  const batch = takeBatch();
  pageStoreStats.batches++;
  const back = () => {
    putBack(batch);
    if (opened) schedule();
  };
  try {
    Promise.resolve(writer.writeNow(batch.set, batch.del)).then(() => landed(batch), back);
  } catch {
    back();
  }
}

let failures = 0;
function retry(ms) {
  clearTimeout(timer);
  timer = setTimeout(() => flushAccountStore().catch(() => {}), ms);
}

function schedule(ms = FLUSH_MS) {
  if (!firstDirtyAt) firstDirtyAt = Date.now();
  const wait = Math.max(0, Math.min(ms, firstDirtyAt + FLUSH_MAX_MS - Date.now()));
  clearTimeout(timer);
  timer = setTimeout(() => flushAccountStore().catch(() => {}), wait);
}

function change(k, v) {
  if (!opened) {
    // No account's value is kept before it is unlocked, and nothing written
    // then may overwrite what the unlock brings back.
    return;
  }
  pageStoreStats.sets++;
  dirty.set(k, v);
  schedule();
}

// acct: the account's values, read and written synchronously. Before unlock
// it is empty and ignores writes. setItem returns false for a value the core
// could not keep (over VALUE_MAX_BYTES): this page holds it, nothing saves
// it, and onRefused is told.
export const acct = {
  getItem(k) {
    const v = mem.get(String(k));
    return v === undefined ? null : v;
  },
  setItem(k, v) {
    k = String(k);
    v = String(v);
    if (!opened) return false;
    if (!fits(v)) {
      mem.set(k, v);
      dirty.delete(k);
      refuse(k);
      return false;
    }
    refused.delete(k);
    if (mem.get(k) === v) return true;
    mem.set(k, v);
    change(k, v);
    return true;
  },
  removeItem(k) {
    k = String(k);
    refused.delete(k);
    if (!opened || !mem.has(k)) return;
    mem.delete(k);
    change(k, null);
  },
  keys() {
    return [...mem.keys()];
  },
  get ready() {
    return opened;
  },
};

// onAccountOpen runs fn each time an account's values arrive (now, if they
// already have). Modules that read their values at import read them again
// here. Returns an unsubscribe.
export function onAccountOpen(fn) {
  openHooks.add(fn);
  if (opened) fn();
  return () => openHooks.delete(fn);
}

// onAccountChange runs fn(keys) when another page of this account changed
// those values and this page's copy has taken the change. Returns an
// unsubscribe.
export function onAccountChange(fn) {
  changeHooks.add(fn);
  return () => changeHooks.delete(fn);
}

// ---- merging two versions of one value ----

const parse = (v) => {
  try {
    return JSON.parse(v);
  } catch {
    return undefined;
  }
};
const isObj = (x) => !!x && typeof x === "object" && !Array.isArray(x);
const same = (a, b) => a === b || JSON.stringify(a) === JSON.stringify(b);
// stamp: when an entry was made, if it says (at, ts, updatedAt, or a bare
// epoch-ms number as lastRead keeps); else -1.
const stamp = (x) => {
  if (isObj(x)) for (const f of ["at", "ts", "updatedAt"]) if (Number.isFinite(x[f])) return x[f];
  return -1;
};
const idOf = (x) => (isObj(x) ? (x.sendId ?? x.id ?? null) : null);

// mergeLegacy: the core's version of a value and page storage's, as one. Both
// JSON objects: field by field, a field only one side has is kept, and on a
// field both have the core's side wins unless stamps are compared and the
// other's entry is newer. Both arrays of entries with ids: the union, the
// core's entry winning a shared id. Anything else: the core's.
export function mergeLegacy(core, legacy, useStamps) {
  if (core === undefined || core === null) return legacy;
  const c = parse(core);
  const l = parse(legacy);
  if (isObj(c) && isObj(l)) {
    const out = { ...l, ...c };
    if (useStamps) for (const f of Object.keys(c)) if (Object.hasOwn(l, f) && stamp(l[f]) > stamp(c[f])) out[f] = l[f];
    return JSON.stringify(out);
  }
  if (Array.isArray(c) && Array.isArray(l) && [...c, ...l].every((x) => idOf(x) !== null)) {
    const ids = new Set(c.map(idOf));
    return JSON.stringify([...c, ...l.filter((x) => !ids.has(idOf(x)))]);
  }
  return core;
}

// DRAFT_PREFIXES: what is still carried once a device has migrated. A draft
// only fills a composer the person can see, so a value planted in page
// storage before unlock can do nothing there unseen.
const DRAFT_PREFIXES = ["concord.draft.", "concord.compose."];

// migrateLegacy works out what older builds left in page storage, as values
// to write to the core. It deletes nothing: the caller deletes the keys once
// the core has the values. Returns { set: {key: value}, carried: [keys to
// delete then] }.
//
// The first time on a device (no MIGRATED marker) every localStorage key not
// on the device allowlist is carried, merged with what the core holds under
// the same name (mergeLegacy, stamps compared). After that, page storage is
// whatever anyone who could open the page before unlock wrote there: only a
// draft is carried, as plain text, and only where the core has none; every
// other key is deleted unread. (A setting changed while an older build ran
// is lost: said in the release notes.)
//
// A value over the core's bound is neither carried nor deleted: it stays in
// page storage, and onRefused is told.
export function migrateLegacy(values, local = globalThis.localStorage, session = globalThis.sessionStorage) {
  const set = {};
  const carried = [];
  try {
    const first = local?.getItem(MIGRATED) !== "1";
    for (const k of keysOf(local || { length: 0 })) {
      if (Object.hasOwn(DEVICE_LOCAL, k)) continue;
      const v = local.getItem(k);
      const keepable = v != null && /^[\x21-\x7e]{1,200}$/.test(k);
      if (keepable && !fits(v) && (first || DRAFT_PREFIXES.some((p) => k.startsWith(p)))) {
        refuse(k);
        continue;
      }
      carried.push(k);
      if (!keepable) continue; // a name the core cannot keep
      if (first) {
        const merged = mergeLegacy(values.get(k), v, true);
        if (merged !== values.get(k)) set[k] = merged;
      } else if (DRAFT_PREFIXES.some((p) => k.startsWith(p)) && !values.has(k) && v) {
        set[k] = v;
      }
    }
  } catch {
    /* storage blocked: nothing to carry */
  }
  try {
    // Older builds kept these in the tab's session; nothing of them is worth
    // carrying, and nothing of them may stay.
    session?.removeItem("concord.pendingLink");
    session?.removeItem("concord.leftCall");
  } catch {
    /* storage blocked */
  }
  return { set, carried };
}

// carryLegacy writes what migrateLegacy found to the core and, only once it
// has all of it, deletes the old keys and marks the device. If the write
// fails, page storage is left as it was for the next unlock. A value the core
// names as out of bounds stays in page storage too.
async function carryLegacy(io, set, carried, local = globalThis.localStorage) {
  const { rest, dropped } = await sendBatch(io.write, set, []);
  if (rest) return false;
  try {
    for (const k of carried) if (!dropped.includes(k)) local.removeItem(k);
    local.setItem(MIGRATED, "1");
  } catch {
    /* storage blocked */
  }
  return true;
}

// ---- other pages of the account ----

// applyRemoteValues takes a batch another page of this account wrote, as the
// core announced it ({origin, set, del}; origin is the writing page's id, and
// self this page's). A value this page has not changed takes the other's. One
// it has changed and not yet saved (or is saving) is merged: for a JSON
// object, this page's own changes since the last value it knew are laid over
// the other's, and the result is saved again; for anything else this page's
// value stands and is saved again, so the last writer wins.
export function applyRemoteValues(change, self) {
  if (!opened || !change || change.origin === self) return;
  const changed = [];
  const incoming = new Map();
  for (const [k, v] of Object.entries(change.set || {})) incoming.set(k, String(v));
  for (const k of change.del || []) incoming.set(k, null);
  for (const [k, theirs] of incoming) {
    const pending = dirty.has(k) ? dirty.get(k) : inflight.has(k) ? inflight.get(k) : undefined;
    const known = base.has(k) ? base.get(k) : null;
    if (theirs === null) base.delete(k);
    else base.set(k, theirs);
    if (pending === undefined) {
      if (refused.has(k)) continue; // this page's own copy, which nothing could save, stays
      if ((mem.get(k) ?? null) === theirs) continue;
      if (theirs === null) mem.delete(k);
      else mem.set(k, theirs);
      changed.push(k);
      continue;
    }
    let mine = pending;
    const b = parse(known ?? "{}");
    const m = parse(pending ?? "null");
    const t = parse(theirs ?? "null");
    if (isObj(b) && isObj(m) && isObj(t)) {
      const out = { ...t };
      for (const f of new Set([...Object.keys(b), ...Object.keys(m)])) {
        if (!Object.hasOwn(m, f)) {
          if (Object.hasOwn(b, f)) delete out[f];
        } else if (!Object.hasOwn(b, f) || !same(b[f], m[f])) out[f] = m[f];
      }
      mine = JSON.stringify(out);
      if (mine !== mem.get(k)) changed.push(k);
      mem.set(k, mine);
    }
    dirty.set(k, mine);
    schedule();
  }
  if (!changed.length) return;
  for (const fn of changeHooks) {
    try {
      fn(changed);
    } catch (e) {
      console.error("page store: change hook", e);
    }
  }
}

// applyRemoteSnapshot takes the core's whole set as read again (after the
// event stream was down, when announcements may have been missed), as one
// change from nobody in particular.
export function applyRemoteSnapshot(values) {
  if (!opened || !values) return;
  const set = {};
  const del = [];
  for (const [k, v] of Object.entries(values)) if (base.get(k) !== String(v)) set[k] = String(v);
  for (const k of base.keys()) if (!Object.hasOwn(values, k)) del.push(k);
  if (Object.keys(set).length || del.length) applyRemoteValues({ origin: "", set, del }, null);
}

let hideHooked = false;
let cryptoKey = null; // Promise<CryptoKey|null> while an account is open

// pageCryptoKey is the AES-GCM key the page seals what it keeps in IndexedDB
// under (lib/memerecipe.js): derived in the core from the account's data key
// and released only to its unlocked session. null while no account is open.
export function pageCryptoKey() {
  return opened ? cryptoKey : null;
}

function importKey(raw) {
  const b64 = String(raw || "");
  if (!b64 || !globalThis.crypto?.subtle) return null;
  const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
  if (bytes.length !== 32) return null;
  return crypto.subtle.importKey("raw", bytes, "AES-GCM", false, ["encrypt", "decrypt"]);
}

// openAccountStore reads the unlocked account's values from the core,
// carries old page storage over, and runs the open hooks. `io` is
// { read(), write(set, del), writeNow(set, del), key() }.
export async function openAccountStore(io) {
  const raw = (await io.read()) || {};
  const values = new Map(Object.entries(raw).map(([k, v]) => [k, String(v)]));
  base = new Map(values);
  writer = io;
  const { set, carried } = migrateLegacy(values);
  // This session sees the carried values whether or not the core takes them
  // now; page storage keeps them until it has.
  for (const [k, v] of Object.entries(set)) values.set(k, v);
  mem = values;
  cryptoKey = io.key
    ? Promise.resolve()
        .then(() => io.key())
        .then(importKey)
        .catch(() => null)
    : Promise.resolve(null);
  opened = true;
  if (carried.length) await carryLegacy(io, set, carried).catch(() => false);
  if (!hideHooked && typeof addEventListener === "function") {
    hideHooked = true;
    // beforeunload as well as pagehide: a navigation away can drop the event
    // stream before pagehide runs, and api.js then holds the key until the
    // core proves itself again, which a page on its way out cannot wait for.
    // beforeunload comes first, while the key may still go.
    addEventListener("beforeunload", flushOnHide);
    addEventListener("pagehide", flushOnHide);
    // Hidden is not gone: the page lives on, so the ordinary request, which
    // keeps what it could not send.
    addEventListener("visibilitychange", () => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") flushAccountStore().catch(() => {});
    });
  }
  for (const fn of openHooks) {
    try {
      fn();
    } catch (e) {
      console.error("page store: open hook", e);
    }
  }
}

// closeAccountStore sends what is pending and forgets the account's values:
// the session is ending (sign-out, a lock that ends it).
export async function closeAccountStore() {
  if (opened) await flushAccountStore().catch(() => {});
  opened = false;
  writer = null;
  cryptoKey = null;
  failures = 0;
  mem = new Map();
  base = new Map();
  dirty.clear();
  inflight.clear();
  refused.clear();
  full = false;
}
