// layoutdiag.js — what the page measured, every time the screen it has moved.
//
// The keyboard-over-composer bug was "fixed" three times on emulators and
// came back on the owner's Samsung each time. This records, on every inset or
// viewport change, the numbers that decide where the composer sits: what the
// native bridge pushed (its own log, window.__saLog, has the raw Android
// insets), the window and visual viewport, the device pixel ratio, the
// safe-area env() values, the orientation, the Interface scale's zoom, and
// what padding the shell and the composer actually wear. The device, Android,
// One UI and WebView versions come once from the native side. The last few
// dozen samples are kept for Settings → Connection → Stats & diagnostics,
// whose Copy button hands them over. No message, name or address is in it.

const MAX = 40;
const log = [];
let device = null;
let installed = false;

function px(v) {
  const n = parseFloat(v);
  return Number.isFinite(n) ? Math.round(n * 100) / 100 : null;
}

function probe(expr) {
  const el = document.createElement("div");
  el.style.cssText = `position:absolute;visibility:hidden;pointer-events:none;padding-top:${expr};`;
  document.body.appendChild(el);
  const v = getComputedStyle(el).paddingTop;
  el.remove();
  return px(v);
}

// One sample of the page's own numbers.
export function sampleLayout(why) {
  const doc = document.documentElement;
  const st = doc.style;
  const vv = window.visualViewport;
  const shell = document.querySelector(".mshell");
  const composer = document.querySelector(".composer-wrap");
  const sheet = document.querySelector(".wn");
  const rect = (el) => {
    if (!el) return null;
    const r = el.getBoundingClientRect();
    return { l: px(r.left), t: px(r.top), w: px(r.width), h: px(r.height), b: px(r.bottom) };
  };
  const pushed = (window.__saLog || []).at(-1) || null;
  return {
    t: Date.now(),
    why,
    zoom: Number(st.getPropertyValue("--ui-zoom")) || 1,
    inner: { w: window.innerWidth, h: window.innerHeight },
    client: { w: doc.clientWidth, h: doc.clientHeight },
    screen: { w: window.screen.width, h: window.screen.height },
    vv: vv ? { w: px(vv.width), h: px(vv.height), top: px(vv.offsetTop), left: px(vv.offsetLeft), scale: px(vv.scale) } : null,
    dpr: px(window.devicePixelRatio),
    orientation: window.screen.orientation?.type || "",
    env: {
      top: probe("env(safe-area-inset-top, 0px)"),
      bottom: probe("env(safe-area-inset-bottom, 0px)"),
      left: probe("env(safe-area-inset-left, 0px)"),
      right: probe("env(safe-area-inset-right, 0px)"),
    },
    // Written values are layout px (divided by the zoom, lib/kbinset.js).
    written: {
      kb: px(st.getPropertyValue("--kb")),
      kbInset: px(st.getPropertyValue("--kb-inset")),
      saTop: px(st.getPropertyValue("--sa-top")),
      saBottom: px(st.getPropertyValue("--sa-bottom")),
    },
    // What is actually on screen: the shell's keyboard padding, and where the
    // composer and a What's-new sheet sit, in screen px.
    shellPadBottom: shell ? px(getComputedStyle(shell).paddingBottom) : null,
    composer: rect(composer),
    sheet: rect(sheet),
    native: pushed,
  };
}

export function noteLayout(why) {
  if (typeof document === "undefined" || !document.body) return;
  try {
    log.push(sampleLayout(why));
    if (log.length > MAX) log.shift();
  } catch {
    /* diagnostics only */
  }
}

// Recorded on every change the page can hear, at most once a frame.
export function installLayoutDiag() {
  if (installed || typeof window === "undefined") return;
  installed = true;
  let queued = "";
  const later = (why) => {
    if (queued) return;
    queued = why;
    requestAnimationFrame(() => {
      const w = queued;
      queued = "";
      noteLayout(w);
    });
  };
  window.addEventListener("resize", () => later("resize"));
  window.visualViewport?.addEventListener("resize", () => later("viewport"));
  window.screen.orientation?.addEventListener?.("change", () => later("orientation"));
  window.addEventListener("concord:insets", () => later("insets"));
  const core = window.Capacitor?.Plugins?.ConcordCore;
  if (core?.displayInfo) {
    core
      .displayInfo()
      .then((d) => (device = d || null))
      .catch(() => {});
  }
  later("start");
}

// Everything, for the Copy button.
export function displayDiagnostics() {
  return { device, ua: typeof navigator !== "undefined" ? navigator.userAgent : "", samples: log.slice(), now: sampleLayout("copy") };
}
