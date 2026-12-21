// sharein.js — the page's half of the Android share sheet.
//
// MainActivity hands the page one "shareIn" event per share. Text arrives as
// `text`; pictures and videos arrive as `files`, plus `skipped` for anything
// the native side refused. A file up to SHARE_MAX_BYTES is a copy the native
// side made in the app's private cache (the original content:// URI is
// readable only by the activity, and only for a while): the page fetches it
// through Capacitor's local file route, stages it with the composer's
// attachFile — the same door a picked or dropped file uses — and then asks
// the native side to delete the copy. A larger one never becomes a copy: the
// native side streams it from the URI into the core's large-file store and
// hands the page the staged file's id (`staged`), which the composer holds
// like any large file it staged itself.
//
// Everything here is pure, so the rules can be tested without a phone.

import { LARGE_MAX, fmtSize } from "./largefile.js";

// The largest file handed over as a private copy: Composer.svelte's
// MAX_FILE_BYTES and ShareIntake.MAX_BYTES. Anything larger arrives staged.
export const SHARE_MAX_BYTES = 25 * 1024 * 1024;
// The largest file a share or a pick can carry at all (ShareIntake.LARGE_MAX).
export const SHARE_LARGE_MAX = LARGE_MAX;

// A staged file's id, as the core's ingest answered it (randomHandle).
const STAGED_ID = /^[A-Za-z0-9_-]{8,128}$/;
const ROUTES = new Set(["asis", "clean", "held"]);

const MEDIA = /^(image|video)\//;

// A token for a share held for a tap (ShareIntake.deferred).
const DEFERRED_ID = /^[A-Za-z0-9_-]{8,64}$/;

// A conversation's channel id, as the native side kept it for a held share
// (ShareIntake.placeDeferred).
const CHANNEL_ID = /^[A-Za-z0-9_-]{1,128}$/;

// parseShare reads an event into { text, files, skipped }, dropping anything
// malformed. A file entry must name a path or a staged id, and a media type
// the composer can stage; anything else is reported as skipped rather than
// vanishing. A staged entry comes out as { staged, route, name, type, size }.
export function parseShare(ev) {
  const out = { text: "", files: [], skipped: [] };
  if (!ev || typeof ev !== "object") return out;
  if (typeof ev.text === "string") out.text = ev.text.trim();
  for (const f of Array.isArray(ev.files) ? ev.files : []) {
    if (!f || typeof f !== "object") continue;
    const type = typeof f.type === "string" ? f.type : "";
    const name = typeof f.name === "string" && f.name.trim() ? f.name.trim() : "shared";
    const size = Number(f.size) || 0;
    // Over what another app may have sealed with no tap: held, unread, for
    // the person's tap on its chip (Composer.attachDeferred).
    if (typeof f.deferred === "string") {
      if (!DEFERRED_ID.test(f.deferred)) continue;
      if (!MEDIA.test(type)) {
        out.skipped.push({ name, reason: "type" });
        continue;
      }
      const held = { deferred: f.deferred, name, type, size: Math.max(0, size) };
      // Where its chip was when the app went, if it had one.
      if (typeof f.channel === "string" && CHANNEL_ID.test(f.channel)) held.channel = f.channel;
      out.files.push(held);
      continue;
    }
    if (typeof f.staged === "string" && STAGED_ID.test(f.staged)) {
      if (!MEDIA.test(type) || !(size > SHARE_MAX_BYTES) || size > SHARE_LARGE_MAX) {
        out.skipped.push({ name, reason: MEDIA.test(type) ? "size" : "type", staged: f.staged });
        continue;
      }
      out.files.push({ staged: f.staged, route: ROUTES.has(f.route) ? f.route : "held", name, type, size });
      continue;
    }
    if (typeof f.path !== "string" || !f.path) continue;
    if (!MEDIA.test(type)) {
      out.skipped.push({ name, reason: "type", path: f.path });
      continue;
    }
    if (size > SHARE_MAX_BYTES) {
      out.skipped.push({ name, reason: "size", path: f.path });
      continue;
    }
    out.files.push({ path: f.path, name, type, size });
  }
  for (const s of Array.isArray(ev.skipped) ? ev.skipped : []) {
    if (!s || typeof s !== "object") continue;
    out.skipped.push({ name: typeof s.name === "string" ? s.name : "", reason: String(s.reason || "unreadable") });
  }
  return out;
}

// heldBack reads the native side's answer to heldShares, asked once when the
// page loads: { files } still readable, each held for a tap again, and the
// names of { expired } shares whose read grant did not outlive the process.
// `seen` holds the tokens this page already has a chip for (a share taken in
// the same moment can arrive both ways); those are not offered twice.
export function heldBack(r, seen = new Set()) {
  const share = parseShare({ files: Array.isArray(r?.files) ? r.files : [] });
  const files = share.files.filter((f) => f.deferred && !seen.has(f.deferred));
  const expired = [];
  for (const e of Array.isArray(r?.expired) ? r.expired : []) {
    if (e && typeof e === "object") expired.push(typeof e.name === "string" && e.name.trim() ? e.name.trim() : "");
  }
  return { files, expired };
}

// chipHome says which conversation a held share's chip goes back into: the
// one it was attached in (its `channel`, kept by the native side), while this
// account still has that conversation; otherwise the open one, as for a share
// that has just arrived. `away` is true when that is not the open one, and
// `where` names the conversation for the line that says where it went.
export function chipHome(file, activeId, guilds) {
  const find = (id) => {
    for (const g of Array.isArray(guilds) ? guilds : []) {
      const c = (g?.channels || []).find((x) => x?.id === id);
      if (c) return { g, c };
    }
    return null;
  };
  const own = file?.channel ? find(file.channel) : null;
  const channel = own ? file.channel : activeId;
  const at = own || find(activeId);
  const where = !at ? "" : at.g.kind === "dm" ? at.g.name || "a conversation" : `${at.g.name} › #${at.c.name}`;
  return { channel, away: channel !== activeId, where };
}

// The reasons a session ends (api.js sessionEnded, Login's endedReason) after
// which the shares held for a tap belong to nobody: the device was unlinked
// or erased, or the account signed out. "1" is what older builds stored for
// unlinked. A restart or an update keeps them: the same account comes back.
const ENDS_HELD = new Set(["unlinked", "unlinked-not-erased", "unlinked-replaced", "wiped", "signed-out", "1"]);

// endHeldShares forgets every held share on the native side, in memory and on
// disk, when the session ended for one of those reasons. Never throws and
// never waits long: the page reloads onto the lock screen whatever happens.
export async function endHeldShares(reason, core) {
  if (!ENDS_HELD.has(reason)) return;
  try {
    // Bounded: a bridge that never answers must not keep the page from
    // reloading.
    await Promise.race([core?.clearHeldShares?.(), new Promise((r) => setTimeout(r, 1500))]);
  } catch {
    /* an old native side, or none: nothing held to clear */
  }
}

// expiredNote says, once, that a share waiting for a tap was lost when
// Concord was closed: Android lets an app read what was shared to it only
// while the screen that took the share lives, so it has to be shared again.
export function expiredNote(names) {
  if (!names?.length) return "";
  const named = names.filter(Boolean);
  if (names.length === 1 && named.length === 1) return `${named[0]} was not attached before Concord closed, and can no longer be read. Share it again to attach it.`;
  return `${names.length === 1 ? "A shared file was" : `${names.length} shared files were`} not attached before Concord closed, and can no longer be read. Share again to attach.`;
}

// fileSrc turns a native path into a URL the page can fetch. Capacitor's own
// convertFileSrc when it is there; the same shape by hand when it is not.
export function fileSrc(path, cap) {
  if (cap?.convertFileSrc) return cap.convertFileSrc(path);
  return `${typeof location !== "undefined" ? location.origin : ""}/_capacitor_file_${path}`;
}

// skippedNote says, in one line, what of a share did not make it — or "" when
// everything did. The reasons are the native side's and this file's own.
export function skippedNote(skipped) {
  if (!skipped?.length) return "";
  const by = { size: 0, type: 0, count: 0, room: 0, unreadable: 0 };
  for (const s of skipped) by[s.reason in by ? s.reason : "unreadable"]++;
  const parts = [];
  const n = (k, one, many) => (by[k] === 1 ? one : `${by[k]} ${many}`);
  if (by.size) parts.push(`${n("size", "1 file", "files")} over ${fmtSize(SHARE_LARGE_MAX)}`);
  if (by.type) parts.push(`${n("type", "1 file", "files")} not a picture or video`);
  if (by.room) parts.push(`${n("room", "1 file", "files")} too big for the space left on this phone`);
  if (by.count) parts.push(`${n("count", "1 more", "more")} past the 10-item limit`);
  if (by.unreadable) parts.push(`${n("unreadable", "1 file", "files")} couldn't be read`);
  return `Not attached: ${parts.join(", ")}`;
}
