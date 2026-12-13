// poster.js — the frame a video shows before it plays.
//
// The sender's renderer draws it from the video it is about to send and the
// core seals it beside the video (internal/app/poster.go), so a reader sees
// a real frame and the clip's length without fetching the clip at all.
//
// "The first frame" of a phone video is very often black (a fade in, the
// lens cap of a shutter, a screen recording's first blank frame), so the
// first GOOD frame is taken: a few moments are tried in order and the first
// that is neither near-black nor near-flat wins, falling back to the
// brightest seen.

// The moments tried, in seconds, capped by the clip's length.
export const POSTER_TIMES = [0, 0.5, 1, 2, 3.5];
// The poster's long edge in pixels and its JPEG quality. The core refuses one
// over 1920 on a side or 512 KiB (poster.go).
export const POSTER_EDGE = 960;
export const POSTER_QUALITY = 0.78;

// frameStats: mean luma and its standard deviation (both 0..1) of RGBA pixels.
export function frameStats(rgba) {
  const n = Math.floor(rgba.length / 4);
  if (!n) return { mean: 0, sd: 0 };
  let sum = 0;
  let sq = 0;
  for (let i = 0; i < n; i++) {
    const y = (0.2126 * rgba[i * 4] + 0.7152 * rgba[i * 4 + 1] + 0.0722 * rgba[i * 4 + 2]) / 255;
    sum += y;
    sq += y * y;
  }
  const mean = sum / n;
  return { mean, sd: Math.sqrt(Math.max(0, sq / n - mean * mean)) };
}

// goodFrame: neither near-black nor a flat field of one colour.
export const goodFrame = ({ mean, sd }) => mean > 0.08 && mean < 0.97 && sd > 0.04;

// posterTimes: the moments to try for a clip of this length.
export function posterTimes(duration) {
  if (!Number.isFinite(duration) || duration <= 0) return [0];
  const last = Math.max(0, duration - 0.05);
  const out = [];
  for (const t of POSTER_TIMES) {
    const c = Math.min(t, last);
    if (!out.includes(c)) out.push(c);
  }
  return out;
}

// posterSize fits w×h inside POSTER_EDGE.
export function posterSize(w, h, edge = POSTER_EDGE) {
  if (!(w > 0 && h > 0)) return { w: 0, h: 0 };
  const k = Math.min(1, edge / Math.max(w, h));
  return { w: Math.max(1, Math.round(w * k)), h: Math.max(1, Math.round(h * k)) };
}

// makePoster draws a poster for a video Blob/File. Resolves to
// {dataUrl, w, h, durMs} (w×h being the video's own size) or null when this
// renderer cannot play the video. Never rejects, and gives up after timeoutMs:
// a poster is a nicety, and the send never waits on one.
export async function makePoster(file, { timeoutMs = 8000 } = {}) {
  if (typeof document === "undefined" || !file) return null;
  const url = URL.createObjectURL(file);
  const v = document.createElement("video");
  v.muted = true;
  v.playsInline = true;
  v.preload = "auto";
  v.src = url;
  const until = Date.now() + timeoutMs;
  const wait = (ev) =>
    new Promise((res, rej) => {
      const left = until - Date.now();
      if (left <= 0) return rej(new Error("timeout"));
      const t = setTimeout(() => rej(new Error("timeout")), left);
      v.addEventListener(ev, () => (clearTimeout(t), res()), { once: true });
      v.addEventListener("error", () => (clearTimeout(t), rej(new Error("error"))), { once: true });
    });
  try {
    await wait("loadeddata");
    const W = v.videoWidth;
    const H = v.videoHeight;
    if (!W || !H) return null;
    const size = posterSize(W, H);
    const c = document.createElement("canvas");
    c.width = size.w;
    c.height = size.h;
    const g = c.getContext("2d", { willReadFrequently: true });
    const probe = document.createElement("canvas");
    probe.width = 48;
    probe.height = 27;
    const pg = probe.getContext("2d", { willReadFrequently: true });
    let best = null;
    for (const t of posterTimes(v.duration)) {
      if (Math.abs(v.currentTime - t) > 0.01) {
        v.currentTime = t;
        await wait("seeked");
      }
      pg.drawImage(v, 0, 0, probe.width, probe.height);
      const st = frameStats(pg.getImageData(0, 0, probe.width, probe.height).data);
      if (!best || st.mean > best.st.mean) {
        g.drawImage(v, 0, 0, size.w, size.h);
        best = { st, dataUrl: c.toDataURL("image/jpeg", POSTER_QUALITY) };
      }
      if (goodFrame(st)) {
        g.drawImage(v, 0, 0, size.w, size.h);
        best = { st, dataUrl: c.toDataURL("image/jpeg", POSTER_QUALITY) };
        break;
      }
    }
    const durMs = Number.isFinite(v.duration) ? Math.round(v.duration * 1000) : 0;
    return best ? { dataUrl: best.dataUrl, w: W, h: H, durMs } : null;
  } catch {
    return null;
  } finally {
    v.removeAttribute("src");
    v.load();
    URL.revokeObjectURL(url);
  }
}
