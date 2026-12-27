// scrollrest.js — waiting for a scroller to stop, for engines that cannot
// hold the reader's place by themselves.
//
// Chromium and Firefox keep the row under the reader still when content is
// added above it (CSS scroll anchoring, overflow-anchor). WebKit, the engine
// of every iPhone browser and of the app inside Pocket, has none, so the feed
// holds the place itself by writing scrollTop after an older page goes in.
// Written during a fling, that write stops the momentum dead or fights it,
// and the conversation shudders. So on such an engine an older page is
// fetched early but put in only when the scroller is at rest: no scroll
// event for `quiet` ms and no finger down (a held finger sends no scroll
// events but is about to move).

//
// WebKit counts even where it parses overflow-anchor (the 26.x test builds
// report it): the shudder was seen there, on an iPhone, and a page that waits
// for rest costs a reader nothing. Every iOS browser is WebKit, whatever its
// name; desktop Chromium, Edge and Android say "Chrome" or "Android".
export const noScrollAnchor = () => {
  if (typeof navigator === "undefined") return false;
  const ua = navigator.userAgent || "";
  const webkit = /AppleWebKit/.test(ua) && !/Chrome|Chromium|Edg\/|Android/.test(ua);
  const anchors = typeof CSS !== "undefined" && typeof CSS.supports === "function" && CSS.supports("overflow-anchor", "auto");
  return webkit || !anchors;
};

// Fingers on the screen, counted from the first moment this module loads, so
// a finger that went down before a wait began still holds it.
let fingers = 0;
if (typeof document !== "undefined") {
  const opt = { passive: true, capture: true };
  document.addEventListener("touchstart", (e) => (fingers = e.touches.length), opt);
  document.addEventListener("touchend", (e) => (fingers = e.touches.length), opt);
  document.addEventListener("touchcancel", (e) => (fingers = e.touches.length), opt);
}

// Resolves once `el` has been still for `quiet` ms with no touch on it.
// `signal` (an AbortSignal) gives up early and resolves too: the caller
// re-checks whether the insert is still wanted.
export function atRest(el, { quiet = 150, signal } = {}) {
  return new Promise((resolve) => {
    if (!el) return resolve();
    let timer = 0;
    const done = () => {
      clearTimeout(timer);
      clearInterval(poll);
      el.removeEventListener("scroll", restart);
      el.removeEventListener("scrollend", restart);
      document.removeEventListener("touchend", restart, true);
      document.removeEventListener("touchcancel", restart, true);
      signal?.removeEventListener("abort", done);
      resolve();
    };
    // Quiet for `quiet` ms with no finger down. A finger held still sends no
    // events, so a slow poll notices when it lifts wherever it lifts.
    function restart() {
      clearTimeout(timer);
      timer = 0;
      if (fingers === 0) timer = setTimeout(() => (fingers === 0 ? done() : restart()), quiet);
    }
    const poll = setInterval(() => {
      if (fingers === 0 && !timer) restart();
    }, quiet);
    el.addEventListener("scroll", restart, { passive: true });
    el.addEventListener("scrollend", restart, { passive: true });
    document.addEventListener("touchend", restart, true);
    document.addEventListener("touchcancel", restart, true);
    signal?.addEventListener("abort", done);
    restart();
  });
}
