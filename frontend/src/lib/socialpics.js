// Pictures of the Social screen: the core hands over the bytes, the page shows
// them as blob URLs and loads nothing from anywhere else.
//
// A contact's picture is read from their store against a daily allowance, so
// one already held is not asked for again, and one nobody is waiting for any
// more is not asked for at all. Two at a time: a browser opens few
// connections, and the rest of the app needs some.

const TYPES = new Set(["image/jpeg", "image/png"]);

export function makePictures({
  atOnce = 2,
  keepBytes = 64 << 20,
  makeURL = (blob) => URL.createObjectURL(blob),
  dropURL = (url) => URL.revokeObjectURL(url),
} = {}) {
  const held = new Map(); // key → entry, least lately used first
  const queue = [];
  let running = 0;
  let bytes = 0;

  function blobOf(res) {
    if (!TYPES.has(res?.type)) throw new Error("not a picture");
    const raw = atob(res.data || "");
    const out = new Uint8Array(raw.length);
    for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
    return new Blob([out], { type: res.type });
  }

  function trim() {
    for (const [key, e] of held) {
      if (bytes <= keepBytes) return;
      if (e.waiters.size || !e.url) continue;
      drop(key, e);
    }
  }

  function drop(key, e) {
    held.delete(key);
    if (e.url) {
      bytes -= e.size;
      dropURL(e.url);
    }
  }

  function pump() {
    while (running < atOnce && queue.length) {
      const [key, e] = queue.shift();
      if (held.get(key) !== e || e.url) continue;
      running++;
      e.fetch()
        .then((res) => {
          const blob = blobOf(res);
          if (held.get(key) !== e) return;
          e.url = makeURL(blob);
          e.size = blob.size;
          bytes += blob.size;
          for (const w of e.waiters) w(e.url);
          trim();
        })
        .catch((err) => {
          if (held.get(key) !== e) return;
          held.delete(key); // the next to ask tries again
          for (const w of e.waiters) w("", err);
        })
        .finally(() => {
          running--;
          pump();
        });
    }
  }

  return {
    // load calls done(url) once the picture is there, or done("", err). It
    // returns what the caller does when it no longer shows the picture.
    load(key, fetch, done) {
      let e = held.get(key);
      if (e) held.delete(key);
      else {
        e = { fetch, url: "", size: 0, waiters: new Set() };
        queue.push([key, e]);
      }
      held.set(key, e);
      e.waiters.add(done);
      if (e.url) done(e.url);
      pump();
      return () => {
        e.waiters.delete(done);
        // Not fetched and not wanted: forget it, so it is never asked for.
        if (!e.waiters.size && !e.url && held.get(key) === e) {
          const i = queue.findIndex((q) => q[1] === e);
          if (i >= 0) {
            queue.splice(i, 1);
            held.delete(key);
          }
        }
        trim();
      };
    },
    // forget drops the pictures of an erased post: every key that starts so.
    forget(prefix) {
      for (const [key, e] of held) if (key.startsWith(prefix)) drop(key, e);
    },
  };
}

export const pictures = makePictures();
