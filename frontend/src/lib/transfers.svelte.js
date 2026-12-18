// transfers.svelte.js — what large files are moving, for the cards and the
// transfers strip. One poll of the core (LargeTransfers) feeds everything on
// screen: quick while something moves, slow while nothing does, and off
// while no card or strip is mounted.
import { api, fileIngestURL, keyHeaders } from "./api.js";
import { rateMeter } from "./largefile.js";

const CHUNK = 1024 * 1024;
const FAST_MS = 1000;
const SLOW_MS = 5000;

// T.list is the core's list as last read, each entry with `rate` added
// (bytes a second, smoothed here); T.byId the same keyed by direction and
// file id ("down:<id>", "up:<id>"). T.preparing holds the composer's
// ingests in progress, keyed by their local id: {name, size, pct}.
export const T = $state({ list: [], byId: {}, preparing: {} });

const meters = new Map();
let users = 0;
let timer = null;
let inflight = false;

async function poll() {
  if (inflight) return;
  inflight = true;
  let list = [];
  try {
    list = (await api.largeTransfers()) || [];
  } catch {
    list = [];
  } finally {
    inflight = false;
  }
  const now = Date.now();
  const byId = {};
  const seen = new Set();
  for (const t of list) {
    const key = `${t.dir}:${t.fileId}`;
    seen.add(key);
    let m = meters.get(key);
    if (!m) meters.set(key, (m = rateMeter()));
    m.push(t.dir === "up" ? t.sent || 0 : (t.have || 0) * CHUNK, now);
    t.rate = m.rate();
    byId[key] = t;
  }
  for (const k of [...meters.keys()]) if (!seen.has(k)) meters.delete(k);
  T.list = list;
  T.byId = byId;
  schedule(list.length ? FAST_MS : SLOW_MS);
}

function schedule(ms) {
  clearTimeout(timer);
  timer = users > 0 ? setTimeout(poll, ms) : null;
}

// useTransfers keeps the poll running while the caller is mounted; the
// returned function stops it (call it from the component's teardown).
export function useTransfers() {
  users++;
  if (users === 1) poll();
  return () => {
    users = Math.max(0, users - 1);
    if (!users) {
      clearTimeout(timer);
      timer = null;
    }
  };
}

// nudge reads the core now, after something was started or stopped.
export function nudge() {
  if (users > 0) {
    clearTimeout(timer);
    poll();
  }
}

// ---- sending ----

// stageLarge streams file to the core's ingest endpoint, which seals it as
// it arrives (nothing large is held in page memory, nothing is base64). It
// answers at once with the live record the composer's chip shows:
//   {pct, stagedId, route, err, done}
// pct climbs to 100 while the core prepares the file; done settles to the
// staged file ({id, size, route}) or rejects with the core's refusal.
// abort() stops it and drops what was staged.
export function stageLarge(file, name) {
  const rec = $state({ pct: 0, stagedId: "", route: "", err: "", done: null, abort: () => {} });
  let xhr = null;
  let aborted = false;
  rec.done = (async () => {
    const ticket = await api.beginFileIngest(file.size, file.type || "application/octet-stream", name);
    if (aborted) throw new Error("cancelled");
    const auth = await keyHeaders(); // waits while the key is held (api.js)
    if (aborted) throw new Error("cancelled");
    const res = await new Promise((resolve, reject) => {
      xhr = new XMLHttpRequest();
      xhr.open("POST", fileIngestURL(ticket));
      for (const [k, v] of Object.entries(auth)) xhr.setRequestHeader(k, v);
      xhr.setRequestHeader("Content-Type", "application/octet-stream");
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable && e.total > 0) rec.pct = Math.min(99, (100 * e.loaded) / e.total);
      };
      xhr.onload = () => {
        if (xhr.status === 200) {
          try {
            resolve(JSON.parse(xhr.responseText));
          } catch {
            reject(new Error("the core's answer was not understood"));
          }
        } else reject(new Error((xhr.responseText || `error ${xhr.status}`).trim()));
      };
      xhr.onerror = () => reject(new Error("couldn't reach the core"));
      xhr.onabort = () => reject(new Error("cancelled"));
      xhr.send(file);
    });
    rec.pct = 100;
    rec.stagedId = res.id;
    rec.route = res.route;
    if (aborted) {
      api.discardStagedFile(res.id).catch(() => {});
      throw new Error("cancelled");
    }
    return res;
  })();
  rec.done.catch((e) => {
    rec.err = String(e?.message || e);
  });
  rec.abort = () => {
    aborted = true;
    xhr?.abort();
    if (rec.stagedId) api.discardStagedFile(rec.stagedId).catch(() => {});
  };
  return rec;
}
