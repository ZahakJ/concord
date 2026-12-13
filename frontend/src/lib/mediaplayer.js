// mediaplayer.js — the pure half of the video and audio players
// (VideoAttachment.svelte, AudioAttachment.svelte): time labels, the speed
// ladder, what a key does, and how far the buffer reaches. No DOM, so every
// rule here is a unit test (mediaplayer.test.mjs).

// fmtTime: 0:07, 1:05, 1:02:03. Anything that is not a finite, non-negative
// number reads as 0:00 (a WebM from a recorder reports Infinity until it has
// been seeked to its end).
export function fmtTime(t) {
  if (!Number.isFinite(t) || t < 0) return "0:00";
  const s = Math.floor(t);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const ss = String(s % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${ss}` : `${m}:${ss}`;
}

// The speeds a press on the speed control walks through, in order.
export const SPEEDS = [1, 1.25, 1.5, 2, 0.75];

export function nextSpeed(cur) {
  const i = SPEEDS.indexOf(cur);
  return SPEEDS[(i + 1) % SPEEDS.length];
}

// speedLabel: "1×", "1.25×", "0.75×".
export const speedLabel = (r) => `${r}×`;

// SEEK_STEP is what an arrow key moves, in seconds; VOLUME_STEP an up or
// down arrow, out of 1.
export const SEEK_STEP = 5;
export const VOLUME_STEP = 0.1;

// keyAction maps a key on a focused player to what it does, or "" for a key
// the player leaves alone (Tab, and anything with a modifier, which belongs
// to the app's own shortcuts). Space and k play or pause, the arrows seek
// and change the volume, m mutes, f goes full screen.
export function keyAction(e) {
  if (!e || e.ctrlKey || e.metaKey || e.altKey) return "";
  switch (e.key) {
    case " ":
    case "Spacebar":
    case "k":
    case "K":
      return "toggle";
    case "ArrowLeft":
      return "back";
    case "ArrowRight":
      return "forward";
    case "ArrowUp":
      return "louder";
    case "ArrowDown":
      return "quieter";
    case "m":
    case "M":
      return "mute";
    case "f":
    case "F":
      return "fullscreen";
    case "Home":
      return "start";
    case "End":
      return "end";
  }
  return "";
}

// clamp01 keeps a fraction inside [0, 1]; NaN is 0.
export const clamp01 = (x) => (x > 0 ? (x < 1 ? x : 1) : 0);

// bufferedEnd is how far the buffered range that holds t reaches, or t when
// none does: the bar draws what the next moments of playback can use, not
// some island of data further on. ranges is a TimeRanges-like object.
export function bufferedEnd(ranges, t) {
  const n = ranges?.length || 0;
  for (let i = 0; i < n; i++) {
    const a = ranges.start(i);
    const b = ranges.end(i);
    if (t >= a - 0.25 && t <= b) return b;
  }
  return t;
}

// seekFraction is where a pointer at clientX sits on a track spanning
// [left, left + width], as a fraction.
export function seekFraction(clientX, left, width) {
  if (!(width > 0)) return 0;
  return clamp01((clientX - left) / width);
}

// IDLE_MS: how long the pointer may rest on a playing video before its
// controls fade.
export const IDLE_MS = 2500;
