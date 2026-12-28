// largefile.js — the large-file card's state machine and the small pieces
// around it (internal/app/largefile.go, filexfer.go). Pure: the component
// feeds it what the core reported and renders what it answers, so every state
// the card can be in is a unit test (largefile.test.mjs).

// The composer's split, as the core draws it: the one-piece path takes up to
// 25 MiB (attach.go maxFilePlain), the large path one byte more up to 8 GiB
// (MaxDirectFileSize).
export const LARGE_MIN = 25 * 1024 * 1024 + 1;
export const LARGE_MAX = 8 * 1024 * 1024 * 1024;
const CHUNK = 1024 * 1024;

export const isLargeFile = (size) => size >= LARGE_MIN && size <= LARGE_MAX;

// fetchCall names the api call that starts a large file's download: a tap
// (Download, Resume) is downloadLargeFile; the card going on by itself is
// resumeLargeFile, which the core does not count as the person's ask.
export const fetchCall = (auto) => (auto ? "resumeLargeFile" : "downloadLargeFile");

// limitLabel says how large a file can be sent from here, given the core's
// LargeFileLimit (what the device can hold now): never more than that, never
// past LARGE_MAX, and never under the 25 MB a file goes in one piece. Not
// known yet (or the core could not say): "" and no number is promised.
export function limitLabel(limit) {
  const n = Number(limit);
  if (limit == null || !Number.isFinite(n)) return "";
  if (n >= LARGE_MAX) return `${LARGE_MAX / 1024 ** 3} GB`;
  const v = Math.max(n, LARGE_MIN - 1);
  if (v >= 1024 ** 3) return `${(Math.floor((v / 1024 ** 3) * 10) / 10).toFixed(1)} GB`;
  return `${Math.floor(v / 1024 ** 2)} MB`;
}

// limitsLine says how large a file can be sent from here, given the core's
// LargeFileLimits ({any, video}): a video, or audio the cleaner rewrites
// (internal/app cleanedTwice), is on disk twice while its clean copy is
// made, so its figure can be lower, and it is named only when it is. lead opens the line ("Any file", "Files"). Not known yet: "".
export function limitsLine(limits, lead = "Any file") {
  const any = limitLabel(limits?.any);
  if (!any) return "";
  const video = limitLabel(limits?.video);
  return video && video !== any ? `${lead} up to ${any}, videos and audio up to ${video}` : `${lead} up to ${any}`;
}

// The line a large-file message carries after its token for builds that do
// not know the token (they show it as text). Builds that do drop it.
export const FALLBACK_LINE = "Large file. Update Concord to open it.";

const V2_TOKEN = String.raw`\[file\]\(concord:\/\/file\/v2\/[^)\s]{1,4096}\)`;
const FALLBACK_RE = new RegExp(`(${V2_TOKEN})\\n${FALLBACK_LINE.replace(/\./g, "\\.")}(?=\\n|$)`, "g");

// stripFallback removes the old-peer line where it follows a v2 token.
export function stripFallback(text) {
  const s = String(text || "");
  // A large-file message is a token and a line; a body this long is not one,
  // and the pattern reads it once for every token in it.
  if (s.length > 64000) return s;
  return s.replace(FALLBACK_RE, "$1");
}

export function fmtSize(n) {
  if (!(n > 0)) return "";
  if (n >= 1024 ** 3) return `${(n / 1024 ** 3).toFixed(1)} GB`;
  if (n >= 1024 ** 2) return `${Math.round(n / 1024 ** 2)} MB`;
  return `${Math.max(1, Math.round(n / 1024))} KB`;
}

export function fmtRate(bps) {
  if (!(bps > 0)) return "";
  if (bps >= 1024 ** 3) return `${(bps / 1024 ** 3).toFixed(1)} GB/s`;
  if (bps >= 1024 ** 2) return `${Math.round(bps / 1024 ** 2)} MB/s`;
  return `${Math.max(1, Math.round(bps / 1024))} KB/s`;
}

export function fmtEta(sec) {
  if (!Number.isFinite(sec) || sec < 1) return "";
  if (sec < 60) return `${Math.round(sec)} s left`;
  if (sec < 3600) return `${Math.round(sec / 60)} min left`;
  const h = Math.floor(sec / 3600);
  const m = Math.round((sec - h * 3600) / 60);
  return m ? `${h} h ${m} min left` : `${h} h left`;
}

// rateMeter turns (bytes so far, time) samples into a smoothed rate. One
// sample is no rate; a count that goes backwards (a new download) restarts it.
export function rateMeter(alpha = 0.35) {
  let last = null;
  let ema = 0;
  return {
    push(bytes, tMs) {
      if (last && bytes < last.bytes) {
        last = { bytes, tMs };
        ema = 0;
        return;
      }
      if (last && tMs > last.tMs) {
        const r = ((bytes - last.bytes) * 1000) / (tMs - last.tMs);
        ema = ema ? alpha * r + (1 - alpha) * ema : r;
      }
      last = { bytes, tMs };
    },
    rate: () => ema,
    reset() {
      last = null;
      ema = 0;
    },
  };
}

// Rounded, but 100 only when complete.
const pctOf = (have, chunks) => (chunks > 0 ? Math.min(have >= chunks ? 100 : 99, Math.round((100 * have) / chunks)) : 0);

// cardView is what the card shows. input:
//   size, name, senderName   the token's size and name; the sender's display name
//   own                      this device sent it
//   st                       LargeFileStatus: {held, complete, downloading, have, chunks}
//   rate                     bytes a second, from rateMeter
//   err                      the last refusal or failure, as the core said it
//   senderOnline             whether the sender is connected now
//   upload                   for own files: {pct, rate, to} while a member pulls it
//   preparing                for own files being staged: percent sealed
//   shownPct                 the highest percent shown so far (the card never goes back)
// It answers {phase, line, pct, actions, cta}.
export function cardView(input) {
  const { size = 0, senderName = "", own = false, st = null, rate = 0, upload = null, preparing = null } = input;
  const err = String(input.err || "");
  const who = senderName || "the sender";
  const total = fmtSize(size);
  const shown = input.shownPct || 0;
  const v = (phase, line, actions, pct = 0, cta = "") => ({ phase, line, actions, pct: Math.max(pct, phase === "idle" ? 0 : shown), cta });

  if (preparing !== null && preparing !== undefined) {
    return v("preparing", `Preparing ${Math.floor(preparing)}%`, ["cancel"], Math.floor(preparing));
  }
  if (/newer Concord/.test(err)) return v("newer", "Needs a newer Concord", []);
  if (/not enough room/.test(err)) {
    const why = err.replace(/^.*not enough room for this file:\s*/, "");
    return v("noroom", why || "Not enough room on this device", ["download"]);
  }

  if (own) {
    if (upload && upload.pct >= 100) return v("delivered", `Delivered to ${upload.to || "them"}`, ["save"], 100);
    if (upload && upload.pct > 0) {
      const left = upload.rate > 0 ? ((100 - upload.pct) / 100) * size / upload.rate : Infinity;
      const parts = [`Sending to ${upload.to || "them"}`, `${upload.pct}%`, fmtRate(upload.rate), fmtEta(left)].filter(Boolean);
      return v("sending", parts.join(", "), ["save"], upload.pct);
    }
    return v("shared", `${total} · Shared`, ["save"], 100);
  }

  const have = st?.have || 0;
  const chunks = st?.chunks || Math.ceil(size / CHUNK) || 1;
  const pct = pctOf(have, chunks);
  if (st?.complete) return v("ready", `${total} · Downloaded`, ["save", "remove"], 100);
  if (st?.downloading) {
    if (!have && !(pct > 0)) return v("connecting", `Finding ${senderName ? `${senderName}'s` : "a"} copy…`, ["cancel"]);
    const left = rate > 0 ? ((chunks - have) * CHUNK) / rate : Infinity;
    const line = [`${Math.max(pct, shown)}%`, fmtRate(rate), fmtEta(left)].filter(Boolean).join(" · ");
    return v("downloading", line, ["pause", "cancel"], pct);
  }
  if (/unavailable|not available|not found/.test(err)) {
    if (input.senderOnline === false) {
      return v("waiting", `${senderName ? `${senderName}'s` : "The sender's"} device is offline. This will download when it is back`, ["cancel"], pct);
    }
    return v("unavailable", "No one online has it right now", ["download"], pct);
  }
  if (err) return v("error", err.replace(/^app:\s*/, ""), ["download"], pct);
  if (st?.held && have > 0) return v("paused", `Paused at ${Math.max(pct, shown)}%`, ["resume", "cancel"], pct);
  void who;
  return v("idle", total, ["download"], 0, `Download ${total}`);
}

// saveName is the name a file is saved under: the token's name is the
// sender's choice, so only its last path element, without control or
// direction characters or leading dots, at most 200 bytes with its extension
// kept.
export function saveName(name) {
  let n = String(name || "");
  n = n.split(/[/\\]/).pop();
  // C0, DEL, C1, and the bidirectional controls that can disguise an
  // extension ("evil‮txt.exe").
  n = n.replace(/[\u0000-\u001f\u007f-\u009f‎‏‪-‮⁦-⁩]/g, "");
  n = n.trim().replace(/^\.+/, "").trim();
  if (!n || n === "." || n === "..") return "file";
  if (n.length > 200) {
    const dot = n.lastIndexOf(".");
    const ext = dot > 0 && n.length - dot <= 16 ? n.slice(dot) : "";
    n = n.slice(0, 200 - ext.length) + ext;
  }
  return n;
}

// The size over which a download on a billed connection asks first.
export const METERED_ASK_BYTES = 50 * 1024 * 1024;

// needsMeteredAsk: on a metered connection, the first download over the
// threshold in a session asks ("1.8 GB on mobile data?"); `asked` remembers
// the answer for the session.
export function needsMeteredAsk({ metered, size, asked }) {
  return !!metered && size >= METERED_ASK_BYTES && !asked.has("session");
}
