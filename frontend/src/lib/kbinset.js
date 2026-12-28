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

export function makeInsetWriter({ style, raf, onKb = null }) {
  const pending = new Map();
  let queued = false;
  let writes = 0;
  const current = (name) => (pending.has(name) ? pending.get(name) : style.getPropertyValue(name) || "");

  function flush() {
    queued = false;
    let kbMoved = false;
    for (const [name, value] of pending) {
      if ((style.getPropertyValue(name) || "") === value) continue;
      style.setProperty(name, value);
      writes++;
      if (name === "--kb") kbMoved = true;
    }
    pending.clear();
    if (kbMoved && onKb) onKb(parseFloat(style.getPropertyValue("--kb")) || 0);
  }

  // set({ "--kb": "300px", ... }): queue the values for the next frame.
  function set(vars) {
    for (const [name, value] of Object.entries(vars)) {
      const v = String(value);
      if (current(name) === v) continue;
      pending.set(name, v);
    }
    if (pending.size && !queued) {
      queued = true;
      raf(flush);
    }
  }

  return {
    set,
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
  ? makeInsetWriter({ style: doc.style, raf: (f) => requestAnimationFrame(f), onKb: markTight })
  : makeInsetWriter({ style: { getPropertyValue: () => "", setProperty() {} }, raf: (f) => f() });

// The bridge's entry point: MainActivity's pushed script hands its values here
// when the page has loaded this module, and writes them itself before that.
if (typeof window !== "undefined") window.__concordInsets = (vars) => insets.set(vars);
