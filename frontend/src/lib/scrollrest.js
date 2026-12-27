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

// Resolves once `el` has been still for `quiet` ms with no touch on it.
// `signal` (an AbortSignal) gives up early and resolves too: the caller
// re-checks whether the insert is still wanted.
export function atRest(el, { quiet = 150, signal } = {}) {
  return new Promise((resolve) => {
    if (!el) return resolve();
    let touching = false;
    let timer = 0;
    const done = () => {
      clearTimeout(timer);
      el.removeEventListener("scroll", restart);
      el.removeEventListener("touchstart", down);
      el.removeEventListener("touchend", up);
      el.removeEventListener("touchcancel", up);
      el.removeEventListener("scrollend", restart);
      signal?.removeEventListener("abort", done);
      resolve();
    };
    function restart() {
      clearTimeout(timer);
      if (!touching) timer = setTimeout(done, quiet);
    }
    function down() {
      touching = true;
      clearTimeout(timer);
    }
    function up() {
      touching = false;
      restart();
    }
    el.addEventListener("scroll", restart, { passive: true });
    el.addEventListener("scrollend", restart, { passive: true });
    el.addEventListener("touchstart", down, { passive: true });
    el.addEventListener("touchend", up, { passive: true });
    el.addEventListener("touchcancel", up, { passive: true });
    signal?.addEventListener("abort", done);
    restart();
  });
}
