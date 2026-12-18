// The key goes out through one door: the block headed "the key's one door" at
// the end of lib/api.js. That door waits for /hello's proof while the key is
// held (see holdKey). Any other code that put the key in a request would skip
// the wait and could hand it to whatever holds the core's port. This test
// fails if any such code appears, and if a dynamic import escapes the lazy
// gate (lib/lazygate.js, vite.config.js).
import { readFileSync, readdirSync, existsSync } from "node:fs";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import assert from "node:assert/strict";

const SRC = fileURLToPath(new URL("..", import.meta.url));
const ROOT = join(SRC, "..");
const files = (dir) =>
  readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory() ? files(join(dir, e.name)) : /\.(js|mjs|svelte)$/.test(e.name) && !/\.test\.mjs$/.test(e.name) ? [join(dir, e.name)] : [],
  );
// Code without its comments, which may talk about the key freely.
const code = (text) =>
  text
    .replace(/\/\*[\s\S]*?\*\//g, "")
    .split("\n")
    .map((l) => l.replace(/(^|[^:"'`\\])\/\/.*$/, "$1"))
    .join("\n");

const KEYISH = [
  [/\bapiToken\b/, "the key itself"],
  [/Authorization/, "an Authorization header"],
  [/Bearer\s/, "a bearer credential"],
  [/concord\.apiToken/, "the stored key"],
  [/[?&]token=/, "a ?token= address"],
  [/\.set\(\s*["'`]token["'`]/, "a token query parameter"],
  [/\bKEY_STORE\b/, "the stored key"],
];

const API = join(SRC, "lib", "api.js");
for (const f of files(SRC)) {
  if (f === API) continue;
  const c = code(readFileSync(f, "utf8"));
  for (const [re, what] of KEYISH) assert.ok(!re.test(c), `${relative(SRC, f)} handles ${what}; only the door in lib/api.js may`);
}

const api = code(readFileSync(API, "utf8"));
const at = api.indexOf("const KEY_STORE");
assert.ok(at > 0 && /the key's one door/.test(readFileSync(API, "utf8")), "lib/api.js has no key door");
const outside = api.slice(0, at);
const door = api.slice(at);
// Outside the door the key may be set (configureTransport) and declared, and nothing else.
const outsideUses = outside.split("\n").filter((l) => /\bapiToken\b/.test(l));
assert.deepEqual(
  outsideUses.map((l) => l.trim()),
  ['let apiToken = "";', 'apiToken = authToken || "";'],
  "lib/api.js reads the key outside its door",
);
for (const [re, what] of KEYISH.slice(1)) assert.ok(!re.test(outside), `lib/api.js handles ${what} outside its door`);
// Inside, the key goes out in exactly two places, each behind keyMayGo().
const bearer = door.split("\n").filter((l) => /Bearer\s/.test(l));
assert.equal(bearer.length, 1, "one Authorization header, in keyAuthNow");
assert.match(bearer[0], /const keyAuthNow = \(may\) => \(may && apiToken/, "the Authorization header is not behind its may-go flag");
// ...and every use of it says which rule lets the key go: keyMayGo(), or the
// goodbye's goodbyeMayGo().
for (const m of api.matchAll(/keyAuthNow\(([^)]*\)?)\)/g)) {
  if (m[1] === "may") continue;
  assert.ok(m[1] === "keyMayGo()" || m[1] === "goodbyeMayGo()", `keyAuthNow(${m[1]}): the key goes out under no rule`);
}
const ev = door.slice(door.indexOf("function eventsURL"));
assert.match(ev.slice(0, ev.indexOf('qs.set("token"')), /if \(!keyMayGo\(\)\) return ""/, "the ?token= address is not behind keyMayGo()");
assert.equal((door.match(/\.set\(\s*"token"/g) || []).length, 1, "one ?token= address, in eventsURL");
const keyHeadersFn = door.slice(door.indexOf("export async function keyHeaders"), door.indexOf("function keyFetch"));
assert.match(keyHeadersFn, /await keyProof\(\)/, "keyHeaders does not wait for the proof");

// Every lazy import is gated. The plugin must be in the build...
assert.match(readFileSync(join(ROOT, "vite.config.js"), "utf8"), /plugins:\s*\[[^\]]*lazyGate\(\)/, "vite.config.js does not gate dynamic imports");
// Nor does any other code come from the port at run time: a worker script,
// a service worker or importScripts would run as this origin outside the gate.
for (const f of files(SRC)) {
  const c = code(readFileSync(f, "utf8"));
  assert.ok(!/new\s+(Shared)?Worker\s*\(\s*new\s+URL/.test(c), `${relative(SRC, f)} starts a worker from a file of the port; build it from a Blob`);
  assert.ok(!/serviceWorker\s*\.\s*register|importScripts\s*\(/.test(c), `${relative(SRC, f)} loads a script from the port at run time`);
}
// ...and, when there is a build to look at, no import() in it escaped: each is
// the body of an arrow handed to the gate, directly or through Vite's preload
// wrapper.
// `--dist` (the release path, after vite build) insists on a build: a check
// that silently skips is no check.
const dist = join(ROOT, "dist", "assets");
if (process.argv.includes("--dist")) assert.ok(existsSync(dist), "keydoor --dist: no build in dist/assets to check");
if (existsSync(dist)) {
  for (const f of readdirSync(dist).filter((n) => n.endsWith(".js"))) {
    const js = readFileSync(join(dist, f), "utf8");
    for (const m of js.matchAll(/\bimport\(/g)) {
      const before = js.slice(Math.max(0, m.index - 60), m.index);
      assert.match(before, /globalThis\.__concordLazyGate\(\(\)=>([\w$]+\(\(\)=>)?$/, `${f}: an import() outside the lazy gate: …${before}import(`);
    }
  }
}
console.log("keydoor: ok");
