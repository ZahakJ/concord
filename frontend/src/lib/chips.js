// chips.js — what the phone composer's chips say.
//
// Everything staged for the next message is a chip above the field, in the
// order it was added, whatever brought it (Android's photo picker in the
// panel or its full picker, a paste, a share, a GIF). No DOM here: the words
// and the numbers, tested in chips.test.mjs.

import { stageState } from "./stageload.js";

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

// deferredSize: a held share's size the way its chip says it ("3.2 GB",
// "740 MB"), or "" when the provider did not say.
export function deferredSize(p) {
  const n = Number(p?.bytes) || 0;
  return n >= 1024 ** 3 ? `${(n / 1024 ** 3).toFixed(1)} GB` : n > 0 ? `${Math.round(n / 1024 ** 2)} MB` : "";
}

// deferredLine: what a share held for a tap says on its chip (another app
// shared more than may be sealed without the person; ShareIntake).
export function deferredLine(p) {
  const size = deferredSize(p);
  return `${p?.name || "file"}${size ? `, ${size}` : ""}: tap to attach`;
}

// nameParts splits a file name for a middle ellipsis drawn by the layout:
// `head` gives way (it is the part CSS cuts with an ellipsis) and `tail`,
// the extension and the few characters before it, always shows, so a cut
// name still says what kind of file it is and which one ("IMG_2024…0042.mp4").
// A short name is all head.
export function nameParts(name) {
  const chars = [...String(name || "")];
  if (chars.length <= 12) return { head: chars.join(""), tail: "" };
  const s = chars.join("");
  const dot = s.lastIndexOf(".");
  const extLen = dot > 0 && s.length - dot <= 8 ? [...s.slice(dot)].length : 0;
  const keep = extLen + 4;
  return { head: chars.slice(0, chars.length - keep).join(""), tail: chars.slice(chars.length - keep).join("") };
}

// chipLabel: the chip's accessible name. i is 0-based.
export function chipLabel(p, i, n) {
  if (p?.ls?.deferred) return deferredLine(p);
  const kind = chipKind(p);
  const name = kind === "file" && p?.name ? `, ${p.name}` : "";
  const st = stageState(p);
  if (st === "failed") return `${NOUN[kind]} ${i + 1} of ${n}${name}, couldn't be read. Double-tap to try again.`;
  if (st === "loading") return `${NOUN[kind]} ${i + 1} of ${n}${name}, being read.`;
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

// atLimit: no more may be staged for this message.
export const atLimit = (n, max) => n >= max;
