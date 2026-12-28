// kbinset.js — the one writer of the keyboard and safe-area insets.
//
// The keyboard's height reaches the page from two places: the Android bridge
// (MainActivity pushes --kb and the --sa-* insets; App.svelte pulls the same
// values on mount and resume) and, in a browser, visualViewport (Composer's
// --kb-inset). Each used to write <html>'s style the moment it heard a value,
// so a burst of pushes during one keyboard slide was a burst of style writes,
// and every one re-padded the shell (.mshell pads by --kb), woke ComposerDock's
// observer and re-laid the conversation out.
//
// Everything now goes through here. Values are collected and written at most
// once per animation frame, only those that changed, so a keyboard opening is
// one re-pad rather than as many as there were reports of it. read() answers
// with the latest value, written or still pending, so a reader never acts on
// a value that is about to be replaced.

// THE UI SCALE. Every value reported here is in CSS px of the SCREEN: the
// native bridge's dp, and visualViewport's numbers, neither of which the page
// zoom touches. But the Interface scale is CSS zoom on <html>, and a length
// written under a zoomed root is multiplied by it: at 85% the shell's
// keyboard padding was 85% of the keyboard, and the composer sat under the
// rest of it (the owner's phone, 0.69.38). So the writer is handed screen px
// and writes layout px, value / zoom, and writes them all again when the
// zoom changes (setZoom). read() answers in screen px, as it was handed them.
export const ZOOMED = new Set([
  "--kb",
  "--kb-inset",
  "--sa-top",
  "--sa-bottom",
  "--sa-left",
  "--sa-right",
  "--sa-bars-top",
  "--sa-floor-top",
]);

export function makeInsetWriter({ style, raf, onKb = null, onWrite = null, zoom = 1 }) {
  const pending = new Map();
  const raw = new Map(); // name -> screen-px string as handed in
  let z = zoom > 0 ? zoom : 1;
  let queued = false;
  let writes = 0;
  // A value written before this writer existed (the bridge writes straight
  // onto the style until the page has loaded this module) was written raw.
  for (const name of ZOOMED) {
    const v = style.getPropertyValue(name) || "";
    if (v) raw.set(name, v);
  }
  const layout = (name, v) => {
    if (!ZOOMED.has(name) || z === 1) return v;
    const n = parseFloat(v);
    if (!Number.isFinite(n) || !/px$/.test(v.trim())) return v;
    return `${Math.round((n / z) * 100) / 100}px`;
  };
  const current = (name) => (pending.has(name) ? pending.get(name) : raw.has(name) ? raw.get(name) : style.getPropertyValue(name) || "");

  function flush() {
    queued = false;
    let kbMoved = false;
    const before = writes;
    for (const [name, value] of pending) {
      raw.set(name, value);
      const out = layout(name, value);
      if ((style.getPropertyValue(name) || "") === out) continue;
      style.setProperty(name, out);
      writes++;
      if (name === "--kb") kbMoved = true;
    }
    pending.clear();
    if (kbMoved && onKb) onKb(parseFloat(raw.get("--kb")) || 0);
    if (writes > before && onWrite) onWrite();
  }

  // set({ "--kb": "300px", ... }): queue the values for the next frame.
  function set(vars) {
    for (const [name, value] of Object.entries(vars)) {
      const v = String(value);
      if (current(name) === v && (style.getPropertyValue(name) || "") === layout(name, v)) continue;
      pending.set(name, v);
    }
    if (pending.size && !queued) {
      queued = true;
      raf(flush);
    }
  }

  // The zoom moved: every held value is written again in the new layout px,
  // now, so the padding and the zoom change in the same frame.
  function setZoom(next) {
    const nz = Number(next) > 0 ? Number(next) : 1;
    if (nz === z) return;
    z = nz;
    for (const [name, v] of raw) {
      if (pending.has(name)) continue;
      const out = layout(name, v);
      if ((style.getPropertyValue(name) || "") !== out) {
        style.setProperty(name, out);
        writes++;
      }
    }
    if (pending.size) flush();
    else if (onWrite) onWrite();
  }

  // A value that no longer applies (its one writer went away): forgotten,
  // so a later zoom change does not write it back.
  function clear(name) {
    pending.delete(name);
    raw.delete(name);
    style.removeProperty?.(name);
  }

  return {
    set,
    clear,
    setZoom,
    zoom: () => z,
    read: (name) => parseFloat(current(name)) || 0,
    flush,
    writes: () => writes,
  };
}

const doc = typeof document !== "undefined" ? document.documentElement : null;
// The keyboard leaves too little height for the conversation's header, its
// feed and the composer (a phone in landscape): the page marks it, and the
// wide layout lets the header go while the keyboard is up (App.svelte).
const markTight = (kb) => {
  if (!doc) return;
  if (kb > 0 && innerHeight - kb < 240) doc.dataset.kbTight = "1";
  else delete doc.dataset.kbTight;
};
export const insets = doc
  ? makeInsetWriter({
      style: doc.style,
      raf: (f) => requestAnimationFrame(f),
      onKb: markTight,
      // The display diagnostics take a sample after each write (lib/layoutdiag.js).
      onWrite: () => window.dispatchEvent(new Event("concord:insets")),
    })
  : makeInsetWriter({ style: { getPropertyValue: () => "", setProperty() {} }, raf: (f) => f() });

// The bridge's entry point: MainActivity's pushed script hands its values here
// when the page has loaded this module, and writes them itself before that.
if (typeof window !== "undefined") window.__concordInsets = (vars) => insets.set(vars);
