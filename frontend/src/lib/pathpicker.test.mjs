// Run with: node src/lib/pathpicker.test.mjs
import assert from "node:assert/strict";
import {
  visibleEntries,
  rowDetail,
  rowDate,
  choosable,
  moveCursor,
  typeAhead,
  fitCrumbs,
  baseName,
  parentOf,
  homeRel,
  readRecent,
  noteRecent,
  lastFolder,
  RECENT_MAX,
} from "./pathpicker.js";

const E = [
  { name: "notes.txt", dir: false, size: 12 },
  { name: ".cache", dir: true, hidden: true },
  { name: "zeta", dir: true, items: 3 },
  { name: "My Export", dir: true, export: true, items: 40, json: 38 },
  { name: "Alpha", dir: true, items: 0 },
  { name: "Guild - general [123456789012345678].json", dir: false, size: 2048, export: true },
  { name: "folder10", dir: true },
  { name: "folder9", dir: true },
];

// Folders first, exports first among them, natural order, hidden left out.
assert.deepEqual(
  visibleEntries(E).map((e) => e.name),
  ["My Export", "Alpha", "folder9", "folder10", "zeta", "Guild - general [123456789012345678].json", "notes.txt"],
);
assert.ok(visibleEntries(E, "", true).some((e) => e.name === ".cache"));
assert.deepEqual(visibleEntries(E, ".ca").map((e) => e.name), [".cache"]);
assert.deepEqual(visibleEntries(E, "EXP").map((e) => e.name), ["My Export"]);
assert.deepEqual(visibleEntries(null), []);

assert.equal(rowDetail(E[3]), "40 items");
assert.equal(rowDetail(E[4]), "Empty");
assert.equal(rowDetail({ dir: true, items: 1 }), "1 item");
assert.equal(rowDetail({ dir: true, items: 2048, more: true, json: 5 }), "2048+ items");
assert.equal(rowDetail({ dir: true }), "Folder");
assert.equal(rowDetail(E[5]), "2 KB");

const now = new Date(2026, 11, 13, 15, 0).getTime();
assert.match(rowDate(new Date(2026, 11, 13, 9, 5).getTime() / 1000, now), /9/);
assert.doesNotMatch(rowDate(new Date(2026, 2, 1).getTime() / 1000, now), /2026/);
assert.match(rowDate(new Date(2024, 2, 1).getTime() / 1000, now), /2024/);
assert.equal(rowDate(0), "");

assert.ok(choosable(E[3]) && choosable(E[5]) && !choosable(E[0]) && !choosable(null));

assert.equal(moveCursor("ArrowDown", -1, 5), 0);
assert.equal(moveCursor("ArrowDown", 4, 5), 4);
assert.equal(moveCursor("ArrowUp", 0, 5), 0);
assert.equal(moveCursor("ArrowUp", 3, 5), 2);
assert.equal(moveCursor("End", 0, 5), 4);
assert.equal(moveCursor("Home", 3, 5), 0);
assert.equal(moveCursor("PageDown", 0, 50), 10);
assert.equal(moveCursor("PageUp", 3, 50), 0);
assert.equal(moveCursor("x", 0, 5), null);
assert.equal(moveCursor("ArrowDown", 0, 0), null);

const rows = visibleEntries(E);
assert.equal(typeAhead(rows, -1, "f"), 2);
assert.equal(typeAhead(rows, 2, "f"), 3);
assert.equal(typeAhead(rows, 3, "f"), 2); // wraps
assert.equal(typeAhead(rows, 0, "q"), -1);

const crumbs = ["Home", "a", "b", "c", "d", "e"].map((n) => ({ name: n, path: "/" + n }));
const fit = fitCrumbs(crumbs);
assert.deepEqual(fit.head.map((c) => c.name), ["Home"]);
assert.deepEqual(fit.hidden.map((c) => c.name), ["a", "b"]);
assert.deepEqual(fit.tail.map((c) => c.name), ["c", "d", "e"]);
assert.deepEqual(fitCrumbs(crumbs.slice(0, 3)).hidden, []);

assert.equal(baseName("/home/a/My Export/"), "My Export");
assert.equal(baseName("C:\\Users\\a\\x.json"), "x.json");
assert.equal(parentOf("/home/a/x.json"), "/home/a");
assert.equal(parentOf("/x"), "/");
assert.equal(homeRel("/home/a/Downloads", "/home/a"), "~/Downloads");
assert.equal(homeRel("/home/a", "/home/a"), "~");
assert.equal(homeRel("/home/ab", "/home/a"), "/home/ab");
assert.equal(homeRel("/mnt/x", "/home/a"), "/mnt/x");

// Recent: newest first, once each, bounded, and garbage in the store is
// survived rather than thrown on.
const mem = new Map();
const store = { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => mem.set(k, v) };
assert.deepEqual(readRecent(store), []);
noteRecent(store, "/a", false, 1);
noteRecent(store, "/b/x.json", true, 2);
let list = noteRecent(store, "/a", false, 3);
assert.deepEqual(list.map((r) => r.path), ["/a", "/b/x.json"]);
for (let i = 0; i < 10; i++) list = noteRecent(store, "/p" + i);
assert.equal(list.length, RECENT_MAX);
assert.equal(lastFolder(readRecent(store)), "/p9");
noteRecent(store, "/b/x.json", true);
assert.equal(lastFolder(readRecent(store)), "/b");
mem.set("concord.importRecent", "{not json");
assert.deepEqual(readRecent(store), []);
mem.set("concord.importRecent", JSON.stringify([{ path: 5 }, null, { path: "/ok" }]));
assert.deepEqual(readRecent(store).map((r) => r.path), ["/ok"]);
assert.equal(lastFolder([]), "");

console.log("pathpicker: ok");
