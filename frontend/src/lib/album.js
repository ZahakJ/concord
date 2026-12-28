// album.js — several attachments and their caption as one message
// (internal/app/album.go). The pure parts, so they can be tested.

// ALBUM_MAX is the most attachments one message holds: the core's
// maxAlbumParts, which a Go test holds this to. One body keeps at most 64
// blobs with it (store.BlobRefsPerBody); a part names at most two (a picture
// and its preview, a video and its poster), and four are left for the
// caption's link previews: (64 - 4) / 2.
export const ALBUM_MAX = 30;

// albumPart: the part a core refusal names ("… (album part 2)"), from 0, or
// -1 when it names none.
export function albumPart(err) {
  const m = String(err?.message ?? err ?? "").match(/\(album part (\d+)\)/);
  return m ? Number(m[1]) - 1 : -1;
}

// withoutParts: an album row's attachments and readied parts with the parts at
// `out` left out, for "Send without it". null when nothing would be left to
// send, or nothing would be left out.
export function withoutParts(atts, parts, out) {
  if (!Array.isArray(atts)) return null;
  const gone = new Set((out || []).filter((i) => i >= 0 && i < atts.length));
  if (!gone.size || gone.size === atts.length) return null;
  const keep = (_, j) => !gone.has(j);
  return {
    atts: atts.filter(keep),
    // By index over atts: parts may be shorter, and a hole must stay a hole.
    parts: atts.map((_, j) => parts?.[j] ?? null).filter(keep),
    dropped: atts.filter((_, j) => gone.has(j)),
    droppedParts: atts.map((_, j) => parts?.[j] ?? null).filter((part, j) => part && gone.has(j)),
  };
}

// attsOf: a pending row's attachments, whether it holds one or an album.
export const attsOf = (entry) => (entry?.kind === "album" ? entry.atts || [] : entry?.att ? [entry.att] : []);

// partState: where attachment i of a pending row has got to.
//   "waiting"  its turn has not come
//   "sending"  it is on its way to the core
//   "sent"     the core has it, cleaned and sealed; the message goes once all are
//   "failed"   it did not go; the row says why and offers Retry
//   "unsent"   the row stopped before its turn: nothing is wrong with it, and
//              nothing is on its way
// now is the row's progress ({at, pct}, lib/outbox.svelte.js).
export function partState(entry, i, now) {
  if (entry.parts?.[i]) return "sent";
  if (entry.failedParts?.includes(i)) return "failed";
  if (entry.kind === "att") return entry.state === "failed" ? "failed" : "sending";
  if (entry.state !== "failed" && now?.at === i) return "sending";
  // A large file's upload starts in the composer and does not wait its turn.
  const a = entry.atts?.[i];
  if (a?.large && !a.ls?.err && a.ls?.pct > 0) return a.ls.pct >= 100 ? "sent" : "sending";
  return entry.state === "failed" ? "unsent" : "waiting";
}

// partPct: how much of attachment i has gone, 0 to 100. 0 when not known.
export function partPct(entry, i, now) {
  const a = attsOf(entry)[i];
  if (a?.large) return Math.floor(a.ls?.pct || 0);
  return now?.at === i ? now.pct || 0 : 0;
}

// sendingLine: what a pending row says of itself while it is on its way.
export function sendingLine(entry, now) {
  const n = entry.kind === "album" ? entry.atts?.length || 0 : 0;
  if (n < 2) return "Sending…";
  let sent = 0;
  for (let i = 0; i < n; i++) if (partState(entry, i, now) === "sent") sent++;
  return sent === n ? "Sending…" : `Sending, ${sent} of ${n} done`;
}

// failedLine: how many of an album's files did not go, or "" for a row whose
// error is about the whole message.
export function failedLine(entry) {
  const n = entry.atts?.length || 0;
  const f = entry.failedParts?.length || 0;
  return n > 1 && f ? `${f} of ${n} didn't go.` : "";
}

const NOUN = (a) => (a?.isImage ? "Picture" : a?.isVideo ? "Video" : "File");
const SAY = { waiting: "waiting", sending: "sending", sent: "sent", failed: "not sent", unsent: "not sent" };

// partLabel: one attachment and its state, for a screen reader.
export function partLabel(entry, i, now) {
  const atts = attsOf(entry);
  const st = partState(entry, i, now);
  const pct = st === "sending" ? partPct(entry, i, now) : 0;
  const which = atts.length > 1 ? ` ${i + 1} of ${atts.length}` : "";
  return `${NOUN(atts[i])}${which}, ${SAY[st]}${pct > 0 && pct < 100 ? ` ${pct}%` : ""}`;
}
