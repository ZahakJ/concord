// chips.js — what the phone composer's chips and the photo grid's badges say.
//
// Everything staged for the next message is a chip above the field, in the
// order it was added, whatever brought it (the grid, Android's picker, a
// paste, a share, a GIF). A photo staged from the grid also wears a numbered
// badge in the grid; the number is its place among the grid's own picks, so
// the grid and the chips never disagree about order. No DOM here: the words
// and the numbers, tested in chips.test.mjs.

// chipKind: "image", "video" or "file" for a staged item (Composer's
// `pending` entry: { isImage, isVideo, name, ... }).
export function chipKind(p) {
  if (p?.isImage) return "image";
  if (p?.isVideo) return "video";
  return "file";
}

// fileExt: the extension a file chip shows under its glyph, upper case and at
// most five letters ("PDF", "DOCX"); "" when the name has none worth showing.
export function fileExt(name) {
  const m = /\.([A-Za-z0-9]{1,5})$/.exec(String(name || ""));
  return m ? m[1].toUpperCase() : "";
}

// fmtDuration: a video's length the way a player shows it: 0:07, 4:32,
// 1:02:09. Nothing for an unknown or zero length.
export function fmtDuration(ms) {
  const t = Math.round(Number(ms) / 1000);
  if (!Number.isFinite(t) || t <= 0) return "";
  const h = Math.floor(t / 3600);
  const m = Math.floor((t % 3600) / 60);
  const s = String(t % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${s}` : `${m}:${s}`;
}

const NOUN = { image: "Photo", video: "Video", file: "File" };

// chipLabel: the chip's accessible name. i is 0-based.
export function chipLabel(p, i, n) {
  const kind = chipKind(p);
  const name = kind === "file" && p?.name ? `, ${p.name}` : "";
  return `${NOUN[kind]} ${i + 1} of ${n}${name}, attached. Double-tap for options.`;
}

// removeLabel: the chip's cross.
export function removeLabel(p, i) {
  return `Remove ${NOUN[chipKind(p)].toLowerCase()} ${i + 1}`;
}

// countLabel: "3 / 10" beside the first chip once there are two or more.
export function countLabel(n, max) {
  return n >= 2 ? `${n} / ${max}` : "";
}

// gridBadges: handle -> badge number, for the entries of `items` that came
// from the grid (handleOf returns their handle, or nothing for the rest).
// `items` is the staged list in order, with any picks still being staged at
// its end, so a tapped cell is numbered at once.
export function gridBadges(items, handleOf) {
  const out = new Map();
  let k = 0;
  for (const it of items || []) {
    const h = handleOf(it);
    if (!h || out.has(h)) continue;
    out.set(h, ++k);
  }
  return out;
}

const MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];

// cellLabel: a grid cell's accessible name. Never a file name: the page is
// not given one. `taken` is ms since the epoch (0 when unknown), `number`
// the badge (0 when not selected), `selected` how many grid picks there are.
export function cellLabel(item, number, selected, now = Date.now()) {
  const parts = [item?.kind === "video" ? "Video" : "Photo"];
  if (item?.kind === "video") {
    const d = fmtDuration(item.durMs);
    if (d) parts.push(d);
  }
  const t = Number(item?.taken) || 0;
  if (t > 0) {
    const d = new Date(t);
    const year = d.getFullYear() !== new Date(now).getFullYear() ? ` ${d.getFullYear()}` : "";
    parts.push(`${d.getDate()} ${MONTHS[d.getMonth()]}${year}`);
  }
  parts.push(number > 0 ? `${number} of ${selected} selected` : "not selected");
  return parts.join(", ");
}

// atLimit: no more may be staged for this message.
export const atLimit = (n, max) => n >= max;
