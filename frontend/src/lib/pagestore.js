// pagestore.js — what the page keeps, and where (docs/PERSONAL-INVITES.md
// 12.5, stage S1).
//
// The browser's own storage (localStorage, sessionStorage, IndexedDB) belongs
// to the origin, and the origin is served before anyone unlocks. Whoever can
// open the page can read that storage with the browser's own tools, with no
// passphrase at all. So nothing of an account's lives there any more.
//
//   - Device values stay in page storage: where a floating window was parked,
//     the sound volume, the look of the login screen. They are a FIXED
//     ALLOWLIST (DEVICE_LOCAL, DEVICE_SESSION below), each value a number or
//     one of a fixed set of words, never used as markup, style, a URL or code.
//     Anything else found in page storage is deleted when the page loads
//     (sweepPageStorage), so one session cannot plant something another runs.
//
//   - Account values — drafts, failed sends, this account's settings — live in
//     the account's sealed store in the core (internal/store/pagevalues.go),
//     read once at unlock (openAccountStore) and written back in batches.
//     `acct` is their synchronous face: a Map the page reads and writes as it
//     did localStorage, flushed to the core a moment after the last change, so
//     typing costs a Map write and nothing else.
//
// Values from page storage written by older builds are carried into the
// sealed store at the first unlock and deleted (migrateLegacy). The device
// remembers that it has done this (MIGRATED), and from then on the sweep
// deletes such values at load instead of keeping them for the next unlock.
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

// What older builds kept in page storage that is the account's. Carried into
// the sealed store once, then deleted. The same names are used there.
const LEGACY_EXACT = new Set([
  "concord.prefs",
  "concord.notifs",
  "concord.mutes",
  "concord.alertWords",
  "concord.rail",
  "concord.mru",
  "concord.lastRead",
  "concord.hiddenMessages",
  "concord.lastPlace",
  "concord.updateDismissed",
  "concord.outbox",
  "concord.outbox.claims",
  "concord.reminders",
  "concord.scheduled",
  "concord.disappear",
  "concord.calllock",
  "concord.fxPlayed",
  "concord.emojiRecent",
  "concord.emojiTone",
  "concord.soundshelf",
  "concord.guildOpened",
  "concord.eventRadar.fired",
  "concord.eventRadar.seen",
  "heirNudgeDismissed",
]);
const LEGACY_PREFIX = ["concord.draft.", "concord.compose.", "concord.board.", "setup:"];
export function isLegacyAccountKey(k) {
  return LEGACY_EXACT.has(k) || LEGACY_PREFIX.some((p) => k.startsWith(p));
}

function keysOf(st) {
  const out = [];
  for (let i = 0; i < st.length; i++) {
    const k = st.key(i);
    if (k != null) out.push(k);
  }
  return out;
}

// sweepPageStorage deletes everything in page storage that is not on the
// allowlist with a value of the allowed shape. Until this device has carried
// its old values over (MIGRATED), those are left for the first unlock.
// Returns the deleted keys, for the tests.
export function sweepPageStorage(local = globalThis.localStorage, session = globalThis.sessionStorage) {
  const gone = [];
  const sweep = (st, allow, keepLegacy) => {
    if (!st) return;
    for (const k of keysOf(st)) {
      const ok = Object.hasOwn(allow, k) && allow[k](String(st.getItem(k)));
      if (ok || (keepLegacy && isLegacyAccountKey(k))) continue;
      st.removeItem(k);
      gone.push(k);
    }
  };
  try {
    sweep(local, DEVICE_LOCAL, local?.getItem(MIGRATED) !== "1");
  } catch {
    /* storage blocked: nothing to sweep */
  }
  try {
    sweep(session, DEVICE_SESSION, false);
  } catch {
    /* storage blocked */
  }
  return gone;
}

// ---- the account's values ----

const FLUSH_MS = 300;
const FLUSH_MAX_MS = 2000;

let mem = new Map();
let opened = false;
let writer = null; // { write(set, del), writeNow(set, del) }
const dirty = new Map(); // key -> value, or null for a delete
let timer = null;
let firstDirtyAt = 0;
let flushing = null;
const openHooks = new Set();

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
  }
  dirty.clear();
  firstDirtyAt = 0;
  return { set, del };
}

function putBack(batch) {
  for (const [k, v] of Object.entries(batch.set)) if (!dirty.has(k)) dirty.set(k, v);
  for (const k of batch.del) if (!dirty.has(k)) dirty.set(k, null);
}

// flushAccountStore sends what has changed. A batch the core refuses or never
// receives is kept and retried with the next one.
export function flushAccountStore() {
  clearTimeout(timer);
  timer = null;
  if (!writer || dirty.size === 0) return flushing || Promise.resolve();
  const run = async () => {
    if (flushing) await flushing.catch(() => {});
    const batch = takeBatch();
    if (!batch.del.length && !Object.keys(batch.set).length) return;
    pageStoreStats.batches++;
    try {
      await writer.write(batch.set, batch.del);
      failures = 0;
    } catch (e) {
      // Kept, and tried again later: sooner after one failure, at most every
      // half minute while the core keeps refusing (the App Lock gate is shut).
      putBack(batch);
      failures++;
      if (opened) retry(Math.min(30000, FLUSH_MAX_MS * 2 ** (failures - 1)));
      throw e;
    }
  };
  const p = run().finally(() => {
    if (flushing === p) flushing = null;
  });
  flushing = p;
  return p;
}

// flushOnHide sends what is pending without waiting: the page is going away
// (a reload, a closed tab, a phone putting it in the background).
export function flushOnHide() {
  if (!writer || dirty.size === 0) return;
  clearTimeout(timer);
  timer = null;
  const batch = takeBatch();
  pageStoreStats.batches++;
  try {
    writer.writeNow(batch.set, batch.del);
  } catch {
    putBack(batch);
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
    // Nothing of an account's can be kept before it is unlocked, and nothing
    // written then may overwrite what the unlock brings back.
    return;
  }
  pageStoreStats.sets++;
  dirty.set(k, v);
  schedule();
}

// acct: the account's values, read and written synchronously. Before unlock
// it is empty and ignores writes.
export const acct = {
  getItem(k) {
    const v = mem.get(String(k));
    return v === undefined ? null : v;
  },
  setItem(k, v) {
    k = String(k);
    v = String(v);
    if (!opened || mem.get(k) === v) return;
    mem.set(k, v);
    change(k, v);
  },
  removeItem(k) {
    k = String(k);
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

// migrateLegacy carries what older builds kept in page storage into the
// account's values, once per device, and deletes it from page storage. A
// value the sealed store already holds wins: it is the newer one.
export function migrateLegacy(values, local = globalThis.localStorage, session = globalThis.sessionStorage) {
  const moved = {};
  try {
    if (!local || local.getItem(MIGRATED) === "1") return moved;
    for (const k of keysOf(local)) {
      if (!isLegacyAccountKey(k)) continue;
      const v = local.getItem(k);
      if (v != null && !values.has(k)) moved[k] = v;
      local.removeItem(k);
    }
    local.setItem(MIGRATED, "1");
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
  return moved;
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
  writer = io;
  const moved = migrateLegacy(values);
  for (const [k, v] of Object.entries(moved)) values.set(k, v);
  mem = values;
  cryptoKey = io.key
    ? Promise.resolve()
        .then(() => io.key())
        .then(importKey)
        .catch(() => null)
    : Promise.resolve(null);
  opened = true;
  for (const [k, v] of Object.entries(moved)) dirty.set(k, v);
  if (dirty.size) await flushAccountStore().catch(() => {});
  if (!hideHooked && typeof addEventListener === "function") {
    hideHooked = true;
    // beforeunload as well as pagehide: a navigation away can drop the event
    // stream before pagehide runs, and api.js then holds the key until the
    // core proves itself again, which a page on its way out cannot wait for.
    // beforeunload comes first, while the key may still go.
    addEventListener("beforeunload", flushOnHide);
    addEventListener("pagehide", flushOnHide);
    addEventListener("visibilitychange", () => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") flushOnHide();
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
  dirty.clear();
}
