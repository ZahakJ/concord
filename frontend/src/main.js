// First: page storage is swept to its allowlist before any other module runs
// (lib/pagesweep.js).
import "./lib/pagesweep.js";
// The one writer of --kb and the --sa-* insets, registered before anything can
// report them (lib/kbinset.js).
import "./lib/kbinset.js";
import { mount } from "svelte";
import "./app.css";
import App from "./App.svelte";
import { configureTransport, reopenEvents, storedKey, storeKey } from "./lib/api.js";
import { appRendered, installResume } from "./lib/resume.js";
import { themePacksReady } from "./lib/state.svelte.js";
import { loadAnimatedEmoji } from "./lib/markdown.js";
import { emojiFallback } from "./lib/anemoji.js";
import { installInputMode } from "./lib/inputmode.js";
import { installLayoutDiag } from "./lib/layoutdiag.js";
import { tradeLaunchCode, showLaunchSpent } from "./lib/launch.js";

// Focus rings answer the keyboard, not the mouse (lib/inputmode.js).
installInputMode();

// Which emoji have an animated version is needed by the FIRST message that
// renders, and the answer must not arrive later: markup that changes once the
// manifest lands re-renders every message body. Kick it off before mount and
// let it lose the race harmlessly — an emoji that misses it simply stays still.
loadAnimatedEmoji();

// A Twemoji file that is missing falls back to the character itself. This was
// an inline onerror= on each <img>, which the page's CSP blocks, so it never
// ran and left a broken image. Error events don't bubble; capture does.
window.addEventListener(
  "error",
  (e) => {
    const t = e.target;
    if (!(t instanceof HTMLImageElement)) return;
    // A missing animation goes back to the still that loaded (anemoji.js),
    // not to the character. Reaction pills (remoji-img) too.
    const how = emojiFallback(t);
    if (how === "still") {
      delete t.dataset.anim;
      delete t.dataset.playing;
      t.setAttribute("src", t.dataset.still);
    } else if (how === "text") {
      // A reaction pill's picture is Svelte's to remove: replacing it here
      // would leave a stray character when the pill redraws. The pill
      // listens for this and draws the character itself.
      if (t.classList.contains("remoji-img")) t.dispatchEvent(new CustomEvent("emojifail", { bubbles: true }));
      else t.replaceWith(t.alt);
    }
  },
  true,
);

// The browser build's bearer token (main_web.go). The binary never hands it
// out directly: the URL it opens (and the one its launch socket hands out, see
// .github/CONTRIBUTING.md) carries a single-use launch code, ?c=, which this trades
// once for the token over POST /launch (lib/launch.js). The token then lives
// in localStorage so a reload, or a second tab the user opens by hand, still
// authenticates. localStorage is the right place precisely because the threat
// this token exists for is ANOTHER LOCAL PROCESS curling 127.0.0.1, which
// cannot read this origin's storage. ?t= (a token outright) is still read:
// the dev scripts and the test harness pin a token and open with it.
// Resolves to LAUNCH_SPENT when someone else redeemed this page's code first.
const LAUNCH_SPENT = Symbol("launch code spent");
let launchFresh = ""; // the command that prints a new code, when there is one
async function browserToken() {
  let token = "";
  try {
    const url = new URL(window.location.href);
    const code = url.searchParams.get("c") || "";
    token = url.searchParams.get("t") || "";
    // Strip both from the address bar first, so neither stays in history,
    // bookmarks or a screenshot of the window, whatever the trade does.
    url.searchParams.delete("c");
    url.searchParams.delete("t");
    history.replaceState(null, "", url.pathname + url.search + url.hash);
    if (code && !token) {
      const r = await tradeLaunchCode(code);
      if (r.spent) {
        // The server has changed the token, so the stored one is dead too.
        storeKey("");
        launchFresh = r.fresh || "";
        return LAUNCH_SPENT;
      }
      token = r.token || "";
    }
    if (token) storeKey(token);
    else token = storedKey();
  } catch {
    /* file:// or a locked-down storage policy: fall through unauthenticated
       and let the API surface the 401 rather than failing silently here. */
  }
  return token;
}

// On mobile (Capacitor), the Go core runs in-process behind a loopback port
// with a bearer token; the native ConcordCore plugin boots it and hands both
// over. Desktop/browser mounts immediately — the page origin IS the API.
async function boot() {
  // A chosen theme pack has to be in force BEFORE the first paint, or the app
  // appears in the default palette and repaints itself a frame later — which is
  // the one thing a person who picked a palette will notice. Started here, at
  // the top of boot, so it runs alongside the core handshake below rather than
  // after it; a session with no pack resolves immediately and pays nothing.
  const packs = themePacksReady();
  const cap = typeof window !== "undefined" ? window.Capacitor : null;
  // Stamp the platform on <html> the instant the bundle runs — BEFORE the native
  // inset bridge pushes anything, and independently of whether it ever does. On
  // Android the app draws edge-to-edge (insetsHandling:"disable") and env(safe-
  // area-inset-*) reports 0, so if the native --sa-* push fails to land — a plugin
  // that didn't register, a document swap the re-push missed, any OEM timing — the
  // top bar renders under the status bar with nothing to catch it. This attribute
  // lets app.css floor the top a fixed amount on Android with no native help at
  // all; the bridge, when it works, still refines the exact value via max(). This
  // is the belt that does not depend on the suspenders.
  if (cap?.getPlatform) {
    try {
      document.documentElement.dataset.platform = cap.getPlatform();
    } catch {
      /* older Capacitor without getPlatform — the native push is the only path */
    }
  }
  // The Linux desktop shell (Wails over WebKitGTK; the only build with the
  // Wails runtime injected). app.css drops backdrop blurs and overlay
  // entrances under it, because there it may be compositing in software.
  if (typeof window !== "undefined" && window.runtime && typeof window.runtime.EventsOn === "function") {
    document.documentElement.dataset.shell = "desktop";
  }
  if (cap?.Plugins?.ConcordCore) {
    const { port, token } = await cap.Plugins.ConcordCore.start();
    configureTransport({ baseURL: `http://127.0.0.1:${port}`, authToken: token });
  } else {
    // Browser build: same origin, but the RPC surface now wants the token the
    // binary handed us. Empty is tolerated so a dev server still mounts.
    const token = await browserToken();
    if (token === LAUNCH_SPENT) {
      showLaunchSpent(document, launchFresh);
      return null;
    }
    configureTransport({ baseURL: "", authToken: token });
  }
  await packs;
  const mounted = mount(App, { target: document.getElementById("app") });
  // On a phone, record every inset and viewport change for the display
  // diagnostics (lib/layoutdiag.js).
  if (cap?.Plugins?.ConcordCore) installLayoutDiag();
  return mounted;
}

const app = boot();

// A page the phone froze comes back with a dead event stream, or with nothing
// rendered at all; lib/resume.js deals with both. "Nothing rendered" only
// counts once boot has finished one way or the other: a phone's core can take
// a while to start, and that is not a page to throw away.
let booted = false;
app.finally(() => (booted = true)).catch(() => {});
installResume({ reopen: reopenEvents, rendered: () => !booted || appRendered() });

export default app;
