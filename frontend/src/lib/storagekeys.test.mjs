// storagekeys.test.mjs — what the page may keep in the browser's storage, and
// that nothing can install a service worker (docs/PERSONAL-INVITES.md 12.5).
//
// Every read or write of localStorage or sessionStorage in the frontend must
// name a key on the device allowlist (lib/pagestore.js DEVICE_LOCAL,
// DEVICE_SESSION). Anything of an account's goes through `acct` instead, to
// the sealed store in the core. A new key that is not on the list fails here,
// which is the point: adding one is a decision about what anyone at this
// computer may read before unlock.
//
// Run: node src/lib/storagekeys.test.mjs
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync, existsSync } from "node:fs";
import { join, relative } from "node:path";
import { DEVICE_LOCAL, DEVICE_SESSION } from "./pagestore.js";

const root = new URL("../..", import.meta.url).pathname; // frontend/
const src = join(root, "src");

function walk(dir, out = []) {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) walk(p, out);
    else if (/\.(js|mjs|svelte|ts)$/.test(name) && !/\.test\.mjs$/.test(name)) out.push(p);
  }
  return out;
}

// Files allowed to hand page storage on, or to pass a key held in a variable,
// and the keys they may use. Each is checked against the allowlist too.
const INDIRECT = {
  "src/lib/passnudge.js": ["concord.passSeenAt", "concord.bioUnlocks"],
  "src/ComposerDock.svelte": ["concord.kbH.portrait", "concord.kbH.landscape"],
  "src/lib/dock.js": ["concord.kbH.portrait", "concord.kbH.landscape"],
};
// Template keys: the static prefix, and the file that may build it.
const TEMPLATES = { "src/lib/state.svelte.js": ["concord.look."] };

// Keys a module adds to the allowlist itself (allowDeviceKey), resolved from
// its own constants: the core's key, which only lib/api.js may name.
const REGISTERED = new Set();
const REGISTRANTS = {};
const allowed = (store, k) => (store === "sessionStorage" ? Object.hasOwn(DEVICE_SESSION, k) : Object.hasOwn(DEVICE_LOCAL, k) || REGISTERED.has(k));

const problems = [];
let calls = 0;
const files = walk(src);
for (const file of files) {
  const rel = relative(root, file);
  if (rel === "src/lib/pagestore.js") continue; // the allowlist itself, and the sweep
  const text = readFileSync(file, "utf8").replace(/^\s*\/\/.*$/gm, "");
  const consts = new Map();
  for (const m of text.matchAll(/const\s+([A-Za-z_$][\w$]*)\s*=\s*"([^"]*)"/g)) consts.set(m[1], m[2]);
  for (const m of text.matchAll(/allowDeviceKey\(\s*([A-Za-z_$][\w$]*)\s*,/g)) {
    if (consts.has(m[1])) {
      REGISTERED.add(consts.get(m[1]));
      (REGISTRANTS[rel] ||= []).push(consts.get(m[1]));
    }
  }

  for (const m of text.matchAll(/\b(localStorage|sessionStorage)\.(getItem|setItem|removeItem)\(\s*([^,)]+)/g)) {
    calls++;
    const [, store, , argRaw] = m;
    const arg = argRaw.trim();
    let key = null;
    if (/^"[^"]*"$/.test(arg) || /^'[^']*'$/.test(arg)) key = arg.slice(1, -1);
    else if (/^`[^`$]*`$/.test(arg)) key = arg.slice(1, -1);
    else if (/^`/.test(arg)) {
      const prefix = arg.slice(1, arg.indexOf("${"));
      const ok = (TEMPLATES[rel] || []).includes(prefix) && Object.keys(DEVICE_LOCAL).some((k) => k.startsWith(prefix));
      if (!ok) problems.push(`${rel}: ${store} key built from a template, ${arg}`);
      continue;
    } else if (consts.has(arg)) key = consts.get(arg);
    else {
      if (!INDIRECT[rel]) problems.push(`${rel}: ${store} key held in a variable (${arg}) the test cannot read`);
      continue;
    }
    if (!allowed(store, key)) problems.push(`${rel}: ${store} key "${key}" is not on the device allowlist`);
  }

  // Walking the storage (key(i), length) belongs to the sweep alone, and the
  // bare object may only be handed to the modules listed in INDIRECT.
  for (const m of text.matchAll(/\b(localStorage|sessionStorage)\b(?!\.(getItem|setItem|removeItem)\()/g)) {
    const before = text.slice(Math.max(0, m.index - 7), m.index);
    if (before.endsWith("typeof ")) continue;
    if (!INDIRECT[rel]) problems.push(`${rel}: ${m[1]} used other than through getItem/setItem/removeItem`);
  }

  if (/\bindexedDB\b/.test(text) && rel !== "src/lib/memerecipe.js") problems.push(`${rel}: IndexedDB outside memerecipe.js`);
  if (/\b(caches\.open|openDatabase\(|document\.cookie)/.test(text)) problems.push(`${rel}: another kind of page storage`);
  if (/serviceWorker/.test(text)) problems.push(`${rel}: mentions serviceWorker`);
}
for (const [rel, keys] of Object.entries(INDIRECT)) {
  for (const k of keys) if (!allowed("localStorage", k)) problems.push(`${rel}: indirect key "${k}" is not on the allowlist`);
}
// IndexedDB holds only sealed records.
const meme = readFileSync(join(src, "lib/memerecipe.js"), "utf8");
assert.ok(/os\.put\(row\)/.test(meme) && /sealRecord/.test(meme), "memerecipe.js stores sealed records only");
assert.ok(!/os\.put\(rec\)/.test(meme), "memerecipe.js stores a recipe in the clear");

assert.ok(calls > 20, `the scan found only ${calls} storage calls: the pattern has gone stale`);
assert.deepEqual(problems, [], "page storage outside the allowlist:\n  " + problems.join("\n  "));

// No service worker, ever, on this origin: none registered in the source, the
// public files or a built bundle, and the CSP lets no worker in but this
// origin's own files (lib/voiceseat.js's beat). The listener refuses any
// service-worker script fetch on top (main_web.go noServiceWorker).
const html = readFileSync(join(root, "index.html"), "utf8");
assert.ok(!/serviceWorker/.test(html), "index.html mentions serviceWorker");
for (const dir of ["public", "dist"]) {
  const d = join(root, dir);
  if (!existsSync(d)) continue;
  for (const f of walk(d).concat(readdirSync(d).filter((n) => /\.(js|html)$/.test(n)).map((n) => join(d, n)))) {
    if (!/\.(js|mjs|html)$/.test(f)) continue;
    const t = readFileSync(f, "utf8");
    assert.ok(!/serviceWorker\s*\.\s*register|navigator\.serviceWorker/.test(t), `${relative(root, f)} registers a service worker`);
  }
}
const csp = /http-equiv="Content-Security-Policy"\s+content="([^"]+)"/.exec(html)[1];
const workerSrc = csp
  .split(";")
  .map((d) => d.trim().split(/\s+/))
  .find(([k]) => k === "worker-src");
assert.deepEqual(workerSrc, ["worker-src", "'self'", "blob:"], "workers from this origin and the beat's Blob worker only: no data:, no other origin (a service worker cannot come from blob:)");

console.log(`storagekeys: ok (${calls} storage calls, ${files.length} files)`);
