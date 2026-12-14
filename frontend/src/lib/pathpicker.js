// pathpicker.js — the import wizard's path picker, the parts that are not
// drawing: which rows a filter leaves, how a row reads, where the keyboard
// goes, and the short list of places an export was last picked from.
//
// Plain JS, no Svelte: the node tests import it.

import { numLocale } from "./numerals.js";
import { fmtBytes } from "./chronicle.js";

// Rows a filter leaves. Hidden rows only when asked for, or when the filter
// itself starts with a dot (someone typing ".config" means it). Exports first
// among the folders: they are what this picker is for.
export function visibleEntries(entries, filter = "", showHidden = false) {
  const q = String(filter || "").trim().toLowerCase();
  const wantHidden = showHidden || q.startsWith(".");
  const rows = (entries || []).filter(
    (e) => (wantHidden || !e.hidden) && (!q || e.name.toLowerCase().includes(q)),
  );
  return rows.sort((a, b) => {
    if (a.dir !== b.dir) return a.dir ? -1 : 1;
    if (!!a.export !== !!b.export) return a.export ? -1 : 1;
    return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" });
  });
}

// The quiet line under a row's name: for a folder what is in it, for a file
// its size.
export function rowDetail(e) {
  if (!e) return "";
  if (!e.dir) return fmtBytes(e.size);
  if (e.items == null) return "Folder";
  if (e.items === 0) return "Empty";
  return `${e.items}${e.more ? "+" : ""} ${e.items === 1 && !e.more ? "item" : "items"}`;
}

// When a row last changed, the way a file manager says it: a time today, a
// day this year, a date otherwise.
export function rowDate(sec, now = Date.now()) {
  if (!sec) return "";
  const d = new Date(sec * 1000);
  const n = new Date(now);
  if (d.toDateString() === n.toDateString()) {
    return d.toLocaleTimeString(numLocale(), { hour: "numeric", minute: "2-digit" });
  }
  const opts =
    d.getFullYear() === n.getFullYear()
      ? { month: "short", day: "numeric" }
      : { month: "short", day: "numeric", year: "numeric" };
  return d.toLocaleDateString(numLocale(), opts);
}

// Whether a row can be the answer: an export folder, any folder, or a .json
// file. Other files are listed (they help someone find their way) but cannot
// be chosen.
export function choosable(e) {
  return !!e && (e.dir || /\.json$/i.test(e.name));
}

// The keyboard: arrows move, Home/End jump, PageUp/PageDown move by a page,
// and the cursor never leaves the list. Returns the new index, or null for a
// key this does not handle.
export function moveCursor(key, i, n, page = 10) {
  if (n <= 0) return null;
  const at = i < 0 ? -1 : Math.min(i, n - 1);
  switch (key) {
    case "ArrowDown":
      return Math.min(at + 1, n - 1);
    case "ArrowUp":
      return at <= 0 ? 0 : at - 1;
    case "Home":
      return 0;
    case "End":
      return n - 1;
    case "PageDown":
      return Math.min(Math.max(at, 0) + page, n - 1);
    case "PageUp":
      return Math.max(at - page, 0);
  }
  return null;
}

// Type-ahead: the first row after the cursor whose name starts with what was
// typed, wrapping round. -1 when none does.
export function typeAhead(rows, from, prefix) {
  const p = String(prefix || "").toLowerCase();
  if (!p || !rows?.length) return -1;
  for (let k = 1; k <= rows.length; k++) {
    const j = (Math.max(from, -1) + k) % rows.length;
    if (rows[j].name.toLowerCase().startsWith(p)) return j;
  }
  return -1;
}

// Breadcrumbs that fit: the first, an ellipsis, and the last few. The middle
// ones are still one click away in the ellipsis's menu.
export function fitCrumbs(crumbs, keep = 3) {
  const c = crumbs || [];
  if (c.length <= keep + 1) return { head: c, hidden: [], tail: [] };
  return { head: c.slice(0, 1), hidden: c.slice(1, c.length - keep), tail: c.slice(c.length - keep) };
}

// The last name of a path, for a row or a card title.
export function baseName(p) {
  const s = String(p || "").replace(/[\\/]+$/, "");
  const i = Math.max(s.lastIndexOf("/"), s.lastIndexOf("\\"));
  return i < 0 ? s : s.slice(i + 1) || s;
}

// The folder a path is in.
export function parentOf(p) {
  const s = String(p || "").replace(/[\\/]+$/, "");
  const i = Math.max(s.lastIndexOf("/"), s.lastIndexOf("\\"));
  if (i < 0) return "";
  if (i === 0) return s[0];
  return s.slice(0, i);
}

// A path with the home folder shown as ~, for reading; the real path is what
// is sent.
export function homeRel(p, home) {
  const s = String(p || "");
  if (!home || !s.startsWith(home)) return s;
  const rest = s.slice(home.length);
  if (rest === "") return "~";
  return rest[0] === "/" || rest[0] === "\\" ? `~${rest}` : s;
}

// ---- recent ----
//
// Kept in the account's sealed store (pagestore.js acct), not page storage:
// a folder's path can name a community, and page storage is readable before
// unlock.
export const RECENT_KEY = "concord.importRecent";
export const RECENT_MAX = 5;

export function readRecent(store) {
  try {
    const v = JSON.parse(store?.getItem(RECENT_KEY) || "[]");
    return Array.isArray(v)
      ? v.filter((r) => r && typeof r.path === "string" && r.path).slice(0, RECENT_MAX)
      : [];
  } catch {
    return [];
  }
}

// noteRecent puts a path at the front, once, and keeps the list short.
export function noteRecent(store, path, file = false, now = Date.now()) {
  const p = String(path || "").trim();
  if (!p || !store) return readRecent(store);
  const list = [{ path: p, file: !!file, at: now }, ...readRecent(store).filter((r) => r.path !== p)].slice(
    0,
    RECENT_MAX,
  );
  store.setItem(RECENT_KEY, JSON.stringify(list));
  return list;
}

// The folder a chooser should open in: the last one used, or the folder the
// last file was in.
export function lastFolder(recent) {
  const r = recent?.[0];
  if (!r) return "";
  return r.file ? parentOf(r.path) : r.path;
}
