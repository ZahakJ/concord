// attachments.js — parsing and caching for encrypted attachment tokens.
// Mirrors the token format defined in internal/app/attach.go:
//
//   ![image](concord://attach/v1/<blobID>/<keys>/<subtype>/<w>x<h>)
//
// The token's charset survives the markdown escape-first pipeline, but we
// extract tokens from the PLAIN message content before rendering, so markdown
// never sees them.
import { api } from "./api.js";
import { saveImage } from "./savefile.js";
import { parsePoll } from "./polls.js";
import { stripFallback } from "./largefile.js";

// v1 and v2 in one pattern. v2 appends the composer's per-image options —
// a flag bitmask (1 = spoiler), a filename and a description — and is only
// emitted when one of them is actually set, so ordinary images stay v1 and
// keep rendering on peers running an older build.
export const ATTACH_RE =
  /!\[image\]\(concord:\/\/attach\/v1\/([0-9a-f]{64})\/([A-Za-z0-9_-]{75})\/(png|jpeg|gif|webp)\/(\d{1,5})x(\d{1,5})\)|!\[image\]\(concord:\/\/attach\/v2\/([0-9a-f]{64})\/([A-Za-z0-9_-]{75})\/(png|jpeg|gif|webp)\/(\d{1,5})x(\d{1,5})\/(\d{1,3})\/([A-Za-z0-9_-]*)\/([A-Za-z0-9_-]*)\)/g;

export const ATTACH_SPOILER = 1;
// Bit 1: this picture is a link card's thumbnail (lib/linkcard.js). A peer that
// predates the bit reads only bit 0 and shows an ordinary picture with its
// caption, which is the card's fallback on purpose.
export const ATTACH_CARD = 2;

// File tokens: [file](concord://file/v1/<blobID>/<keys>/<size>/<mimeB64url>/<nameB64url>)
// and the large file (internal/filecrypt), groups 6-12:
// [file](concord://file/v2/<fileID>/<key>/<size>/<plainHash>/<mimeB64url>/<nameB64url>/<extrasB64url>)
export const FILE_RE =
  /\[file\]\(concord:\/\/file\/v1\/([0-9a-f]{64})\/([A-Za-z0-9_-]{75})\/(\d{1,9})\/([A-Za-z0-9_-]+)\/([A-Za-z0-9_-]*)\)|\[file\]\(concord:\/\/file\/v2\/([0-9a-f]{64})\/([A-Za-z0-9_-]{43})\/([1-9][0-9]{0,11})\/([0-9a-f]{64})\/([A-Za-z0-9_-]+)\/([A-Za-z0-9_-]*)\/([A-Za-z0-9_-]*)\)/g;

const ANY_RE = new RegExp(`${ATTACH_RE.source}|${FILE_RE.source}`, "g");

function b64urlDecode(s) {
  if (!s) return "";
  try {
    return decodeURIComponent(escape(atob(s.replace(/-/g, "+").replace(/_/g, "/"))));
  } catch {
    return "";
  }
}

// A picture's preview (internal/app/imagescale.go) rides right after its
// token as an [lp] rider, the token every release since v0.61 removes from a
// body and draws nothing from:
//
//   [lp](concord://lp/v1/<base64url of [{"pv":"<full id>","i":{"b":"<id>","k":"<keys>","t":"jpeg"}}]>)
//
// Older builds show the full picture and nothing else. Here the preview is
// fetched first (Attachment.svelte). Everything in it is checked to the same
// shapes a token's fields have; anything else is no preview.
//
// parsePreviews maps a full picture's blob id to its preview
// {blobId, keys, subtype}, from the riders in a body (riderRefs, below).
export function parsePreviews(content) {
  const out = new Map();
  for (const r of riderRefs(content)) {
    if (!HEX64.test(r.pv || "") || out.has(r.pv)) continue;
    const b = riderBlob(r.i, ["jpeg", "png"]);
    if (!b || b.blobId === r.pv) continue;
    out.set(r.pv, b);
  }
  return out;
}

// parseAttachTokens returns inline IMAGE tokens
// [{blobId, keys, subtype, w, h, spoiler, name, desc, preview}]. v1 tokens
// fill the group 1-5 slots and v2 the 6-13 ones, so which alternative matched
// is simply which half is defined. preview is the picture's preview, or null.
export function parseAttachTokens(content) {
  const out = [];
  const previews = content.includes("[lp](") ? parsePreviews(content) : null;
  const pv = (id) => previews?.get(id) || null;
  for (const m of content.matchAll(ATTACH_RE)) {
    if (m[1]) {
      out.push({ blobId: m[1], keys: m[2], subtype: m[3], w: +m[4], h: +m[5], spoiler: false, card: false, name: "", desc: "", preview: pv(m[1]) });
    } else {
      const flags = +m[11] || 0;
      out.push({
        preview: pv(m[6]),
        blobId: m[6],
        keys: m[7],
        subtype: m[8],
        w: +m[9],
        h: +m[10],
        spoiler: (flags & ATTACH_SPOILER) !== 0,
        card: (flags & ATTACH_CARD) !== 0,
        name: displayFileName(b64urlDecode(m[12])),
        desc: b64urlDecode(m[13]),
      });
    }
  }
  return out;
}

// displayFileName is a file name fit to show. Bidirectional control characters
// are removed: a right-to-left override in "photo (1) \u202Egnp.exe" draws the
// name as "photo (1) exe.png", so a program wore a picture's extension on
// every screen it was shown on. Nobody needs one in a file name, and a name
// that renders the way its bytes read is the only kind a reader can check.
const BIDI_CONTROLS = /[\u061C\u200E\u200F\u202A-\u202E\u2066-\u2069]/g;
export function displayFileName(name) {
  return String(name || "").replace(BIDI_CONTROLS, "");
}

// Riders: what the core puts right after a token about the thing the token
// names (internal/app/poster.go). They travel as the retired link-preview
// rider, the one token every release since v0.61 strips from a body and draws
// nothing from:
//
//   [lp](concord://lp/v1/<base64url of a JSON array of objects>)
//
// riderRefs returns those objects. Each kind of entry is told by its key and
// checked to the same shapes a token's fields have before anything uses it.
const RIDER_RE = /\[lp\]\(concord:\/\/lp\/v1\/([A-Za-z0-9_-]{1,1024})\)/g;
const HEX64 = /^[0-9a-f]{64}$/;
const KEYS75 = /^[A-Za-z0-9_-]{75}$/;
function riderRefs(content) {
  const out = [];
  if (!String(content || "").includes("[lp](")) return out;
  for (const m of String(content).matchAll(RIDER_RE)) {
    let refs;
    try {
      refs = JSON.parse(b64urlDecode(m[1]));
    } catch {
      continue;
    }
    if (Array.isArray(refs)) out.push(...refs.slice(0, 8).filter((r) => r && typeof r === "object"));
  }
  return out;
}

// riderBlob: the {blobId, keys, subtype} a rider entry's "i" names, or null.
function riderBlob(i, types) {
  if (!i || !HEX64.test(i.b || "") || !KEYS75.test(i.k || "") || !types.includes(i.t)) return null;
  return { blobId: i.b, keys: i.k, subtype: i.t };
}

const dim = (n) => (Number.isInteger(n) && n > 0 && n <= 99999 ? n : 0);

// parsePosters maps a video's blob id to its poster
// {blobId, keys, subtype, w, h, durMs}: the frame the sender drew, and the
// size and length the sender measured.
export function parsePosters(content) {
  const out = new Map();
  for (const r of riderRefs(content)) {
    if (!HEX64.test(r.po || "") || out.has(r.po)) continue;
    const b = riderBlob(r.i, ["jpeg", "png", "webp"]);
    if (!b || b.blobId === r.po) continue;
    const d = Number.isInteger(r.d) && r.d > 0 && r.d <= 1e11 ? r.d : 0;
    out.set(r.po, { ...b, w: dim(r.w), h: dim(r.h), durMs: d });
  }
  return out;
}

// parseFileTokens returns FILE tokens [{blobId, keys, size, mime, name, v}].
// A large file (v: 2) adds plainHash and extras ({d, w, h, p} when the token
// carries them); its blobId is the file id and keys its 43-character key.
export function parseFileTokens(content) {
  const out = [];
  let posters = null;
  for (const m of content.matchAll(FILE_RE)) {
    if (m[1]) {
      const mime = b64urlDecode(m[4]);
      if (mime.startsWith("video/")) posters ||= parsePosters(content);
      out.push({
        blobId: m[1],
        keys: m[2],
        size: +m[3],
        mime,
        name: displayFileName(b64urlDecode(m[5])) || "file",
        poster: posters?.get(m[1]) || null,
        v: 1,
      });
    } else {
      // The extras (poster, duration, size) are not read here: the page
      // shows only what the core has checked (filecrypt.ParseToken; G1 S6),
      // which it hands over when they are used. raw is the token as the
      // message carries it, what the core's large-file calls take.
      out.push({
        blobId: m[6],
        keys: m[7],
        size: +m[8],
        plainHash: m[9],
        mime: b64urlDecode(m[10]),
        name: displayFileName(b64urlDecode(m[11])) || "file",
        hasExtras: !!m[12],
        raw: m[0],
        v: 2,
      });
    }
  }
  return out;
}

// stripAttachTokens removes all attachment tokens (what's left is the caption).
export function stripAttachTokens(content) {
  return content.replace(ANY_RE, "").trim();
}

// hasAttachment: cheap check for preview snippets (replies, pins, notifications).
export function hasAttachment(content) {
  ANY_RE.lastIndex = 0;
  return ANY_RE.test(content);
}

// previewText: body with tokens replaced by a readable placeholder.
export function previewText(content) {
  content = stripFallback(content);
  const poll = parsePoll(content);
  if (poll) return `📊 ${poll.q || "Poll"}`;
  const stripped = stripAttachTokens(content);
  if (!hasAttachment(content)) return content;
  // Reset lastIndex: these are global (/g) regexes, and .test() advances it —
  // leaving it non-zero would make a later matchAll() (parseAttachTokens etc.)
  // start mid-string and silently drop early tokens.
  FILE_RE.lastIndex = 0;
  ATTACH_RE.lastIndex = 0;
  const glyph = FILE_RE.test(content) && !ATTACH_RE.test(content) ? "📎" : "🖼";
  FILE_RE.lastIndex = 0;
  ATTACH_RE.lastIndex = 0;
  const label = glyph === "📎" ? "file" : "image";
  return stripped ? `${glyph} ${stripped}` : `${glyph} ${label}`;
}

// Decrypted data-URL cache. 5 MB data URLs are memory-heavy, so keep few.
const CACHE_MAX = 30;
const cache = new Map(); // blobId -> Promise<dataURL>
// The same entries once they have resolved, so a reader that must not wait
// (a gallery tile) can ask "is it already here?" without starting a fetch.
const settled = new Map(); // blobId -> dataURL

export function loadAttachment(channelId, tok) {
  let p = cache.get(tok.blobId);
  if (!p) {
    p = api.fetchAttachment(channelId, tok.blobId, tok.keys, tok.subtype).then(
      (src) => {
        if (cache.get(tok.blobId) === p) {
          settled.set(tok.blobId, src);
          for (const fn of cachedListeners) fn(tok.blobId);
        }
        return src;
      },
      (err) => {
        cache.delete(tok.blobId); // don't cache failures; Retry refetches
        throw err;
      },
    );
    cache.set(tok.blobId, p);
    if (cache.size > CACHE_MAX) {
      const oldest = cache.keys().next().value;
      cache.delete(oldest);
      settled.delete(oldest);
    }
  }
  return p;
}

// cachedAttachment is the decrypted picture this renderer already holds for a
// blob, or "". It never fetches: the gallery's tiles draw only what the feed
// or the viewer has already opened, and a placeholder otherwise.
// It answers for that blob only, never with a preview someone named for it:
// which preview stands for a picture is a claim of the message that carries
// it, and another member can post the same picture's token with a rider of
// their own. A preview is cached under its own blob id (notePreview), and a
// caller holding a token asks for the preview that token names
// (cachedPicture), so one message's rider never draws another's picture.
export function cachedAttachment(blobId) {
  return (blobId && (settled.get(blobId) || settledPreview.get(blobId))) || "";
}

// cachedPicture is what this renderer holds for one parsed image token: the
// full picture, else the preview this token's own rider names.
export function cachedPicture(tok) {
  if (!tok) return "";
  return settled.get(tok.blobId) || (tok.preview ? settledPreview.get(tok.preview.blobId) : "") || "";
}

// notePreview records a decrypted preview under its own blob id. A blob id
// names the ciphertext and its keys must open it, so the entry is that blob's
// content whoever names it.
const settledPreview = new Map(); // preview blobId -> preview dataURL
export function notePreview(previewId, src) {
  if (!previewId || !src) return;
  settledPreview.set(previewId, src);
  if (settledPreview.size > CACHE_MAX) settledPreview.delete(settledPreview.keys().next().value);
  for (const fn of cachedListeners) fn(previewId);
}

// onAttachmentCached calls fn(blobId) each time a picture lands in the cache,
// so a tile mounted before the feed finished decrypting it can draw it then.
// Returns the unsubscribe.
const cachedListeners = new Set();
export function onAttachmentCached(fn) {
  cachedListeners.add(fn);
  return () => cachedListeners.delete(fn);
}

// forgetAttachments drops from the cache the decrypted pictures a message
// showed, its images and its link card's picture, when it is deleted or
// disappears. Returns how many entries went. Another message showing the same
// picture decrypts it again from this device's store.
export function forgetAttachments(content) {
  if (!content) return 0;
  let n = 0;
  const drop = (id) => {
    settled.delete(id);
    return cache.delete(id);
  };
  for (const t of parseAttachTokens(content)) {
    if (drop(t.blobId)) n++;
    if (t.preview) settledPreview.delete(t.preview.blobId);
  }
  return n;
}

// For tests: whether a blob's picture is cached, and a way to cache one
// without the core.
export const attachmentCached = (blobId) => cache.has(blobId);
export function primeAttachmentCache(blobId, dataURL) {
  cache.set(blobId, Promise.resolve(dataURL));
  settled.set(blobId, dataURL);
}

// ---- "why isn't this here?" ------------------------------------------------

// midTrunc shortens a file name from the MIDDLE, keeping its start and its
// extension: "cutting-guide-lon…workshop.txt". A name cut at the end loses the
// one part that says what kind of file it is, and two staged files that share
// a long prefix ("report-2026-final-v2.pdf", "report-2026-final-v3.pdf") end
// up reading the same. `max` counts characters (code points), ellipsis
// included; a name that fits is returned whole.
export function midTrunc(name, max = 32) {
  const chars = [...String(name || "")];
  if (chars.length <= max || max < 8) return chars.join("");
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 && name.length - dot <= 8 ? [...name.slice(dot)] : [];
  // The tail keeps the extension plus as much of the name before it as fits
  // in two fifths of the room; the head takes the rest.
  const tail = Math.max(ext.length + 4, Math.round((max - 1) * 0.4));
  const head = max - 1 - tail;
  return chars.slice(0, head).join("") + "…" + chars.slice(chars.length - tail).join("");
}

// fileLabel is a file card's second line: "TXT · 13 B", or the size alone
// when the name has no extension worth naming.
export function fileLabel(name, bytes) {
  const n = String(name || "");
  const ext = n.includes(".") ? n.split(".").pop().slice(0, 5).toUpperCase() : "";
  const size = fmtBytes(bytes);
  return ext && size ? `${ext} · ${size}` : ext || size;
}

// fmtBytes renders a byte count the way an attachment card labels one.
export function fmtBytes(n) {
  if (!(n > 0)) return "";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

// unavailableNote turns a failed blob fetch into the sentence a reader can act
// on. A blob lives only on the peers that have held it, so "not found" is not
// a broken link — it is "nobody holding these bytes can be reached right now",
// which is a wait, not a loss. `who` is {name, self}: name the sender when we
// know them, because "wait for Amina" is a far better instruction than "wait".
//
// It deliberately does NOT consult the member roster's online flag. A peer that
// dies without closing its connections keeps its row marked online for the best
// part of a minute, so "they're online, try again" was routinely printed about
// somebody whose process had already exited. What we DO know for certain is the
// thing the fetch just proved: everyone reachable was asked, and nobody had it.
export function unavailableNote(err, who = {}) {
  const msg = String(err?.message || err || "");
  if (!/not found/.test(msg)) return "Couldn't load this one";
  const { name = "", self = false } = who;
  if (self) return "this device doesn't have the file any more, and nobody else reachable does";
  if (name) return `${name} isn't reachable right now — it'll load when they're back`;
  return "nobody who has it is reachable right now — it'll load when they're back";
}

// placeholderName: what to call an attachment that will not load.
//
// A spoiler is deliberately anonymous. Marking one is a promise that the
// surprise survives until the reader asks for it, and a file called
// THE-KILLER-IS-THE-BUTLER.png printed across a placeholder breaks that promise
// more completely than showing the picture would have — the cover is exactly
// the state in which the reader is still looking.
export function placeholderName(tok) {
  if (tok?.spoiler) return "Spoiler";
  return tok?.name || "";
}

// arrived reports whether `now` contains a fingerprint `prev` did not — i.e.
// whether somebody JOINED rather than left.
export function arrived(prev, now) {
  if (!prev) return false;
  for (const fp of now) if (!prev.has(fp)) return true;
  return false;
}

// How long a failed attachment waits before another roster refresh is allowed
// to make it try again. One doomed fetch costs a round of peer requests, so a
// channel full of broken pictures must not be able to turn a flapping guild
// into a fetch storm.
export const RETRY_COOLDOWN_MS = 20000;

// worthRetrying: should this roster refresh make a failed attachment try again?
//
// Watching for an arrival alone is not enough, and the reason is worth writing
// down: a peer that is killed rather than closed keeps its connections — and so
// its "online" row — for up to a minute. A peer that dies and comes back inside
// that window is therefore never observed to have left, its fingerprint never
// leaves the set, and an arrival never happens. So an arrival retries at once,
// and any other refresh retries once the cooldown has passed. `prev` is null on
// the very first observation, when nothing has changed yet.
export function worthRetrying(prev, now, sinceLastTry) {
  if (prev === null || prev === undefined) return false;
  if (arrived(prev, now)) return true;
  return sinceLastTry >= RETRY_COOLDOWN_MS;
}

// ---- image clipboard/save helpers (right-click menu on images) ------------

// copyImageToClipboard puts an image (any src the webview can draw) on the
// system clipboard as a real PNG — pasteable inside Concord or in any other
// app — the "Copy Image" a browser or an image viewer offers.
export async function copyImageToClipboard(src) {
  const img = new Image();
  await new Promise((res, rej) => {
    img.onload = res;
    img.onerror = rej;
    img.src = src;
  });
  const c = document.createElement("canvas");
  c.width = img.naturalWidth;
  c.height = img.naturalHeight;
  c.getContext("2d").drawImage(img, 0, 0);
  const blob = await new Promise((res) => c.toBlob(res, "image/png"));
  await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
}

// saveImageSrc hands an image src to the user. See lib/savefile.js for why
// this is not simply an <a download>: on Android that is a silent no-op, and
// "Save Image" was doing nothing at all there.
export function saveImageSrc(src, name = "concord-image.png") {
  return saveImage(src, name);
}
