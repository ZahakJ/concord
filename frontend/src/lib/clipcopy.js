// clipcopy.js: put plain text on the clipboard from a tap.
//
// The async API (navigator.clipboard.writeText) is the way where it exists.
// Where it does not (a page that is not a secure context) the old
// execCommand("copy") is the only way, and it is only allowed inside the
// tap's own task, so it runs there, synchronously.
//
// When writeText refuses, the fallback runs a microtask later, outside the
// tap, and Safari usually refuses that too. So a refusal is remembered: the
// next tap tries execCommand first, inside the tap, and only then writeText.

// makeCopier(legacy, clipboard) → copyText(text): Promise<boolean>.
//   legacy     (text) → boolean, the synchronous execCommand copy
//   clipboard  () → the async clipboard object, or nothing
export function makeCopier(legacy, clipboard = () => globalThis.navigator?.clipboard) {
  let refused = false;
  return function copyText(text) {
    const cb = clipboard();
    const api = typeof cb?.writeText === "function";
    if ((refused || !api) && legacy(text)) return Promise.resolve(true);
    if (!api) return Promise.resolve(false);
    return cb.writeText(text).then(
      () => {
        refused = false;
        return true;
      },
      () => {
        refused = true;
        return legacy(text);
      },
    );
  };
}

// legacyCopy(text): execCommand("copy") through an off-screen textarea.
export function legacyCopy(text) {
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.setAttribute("readonly", "");
  ta.style.cssText = "position:fixed;top:0;left:0;opacity:0;font-size:16px";
  document.body.appendChild(ta);
  ta.select();
  ta.setSelectionRange(0, text.length);
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  ta.remove();
  return ok;
}

export const copyText = makeCopier(legacyCopy);
