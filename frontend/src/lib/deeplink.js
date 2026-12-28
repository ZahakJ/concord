// deeplink.js — concord:// URL handling. Three shapes:
//   concord://link?c=<code>     device linking; the QR encodes this so the OS
//                               camera can open the app directly, and the
//                               in-app scanner/paste box accept it or the raw code
//   concord://channel?id=<id>   open a conversation; this is what a message
//                               notification's tap carries
//   concord://open?c=<id>       the older shape of the same link. Both reach
//                               the page only when Concord itself sent them
//                               (the Android shell's OpenGate), are parsed
//                               strictly by lib/openlink.js and only open.
// Reached via the Capacitor runtime global (like biometric.js) so the
// web/desktop bundle carries no Capacitor dependency.

import { S, jumpToChannel, signOut } from "./state.svelte.js";
import { api } from "./api.js";
import { conversationFromURL, isConversationLink } from "./openlink.js";
import { joinCodeFromURL, peekInvite } from "./invitetext.js";

// linkCodeFrom extracts a link code from scanned/pasted text: a concord://link
// URL or a raw CL1… code. Returns "" when it's neither.
export function linkCodeFrom(text) {
  const t = (text || "").trim();
  if (!t) return "";
  if (/^concord:\/\/link/i.test(t)) {
    try {
      // URL() mangles custom schemes in some WebViews — parse the query by hand.
      const q = t.split("?")[1] || "";
      const m = /(?:^|&)c=([^&]+)/.exec(q);
      if (m) return decodeURIComponent(m[1]);
    } catch {
      /* fall through */
    }
    return "";
  }
  return t;
}

// linkURLFor wraps a raw link code as the deep-link URL the QR encodes.
export function linkURLFor(code) {
  return `concord://link?c=${encodeURIComponent(code)}`;
}

// A concord://channel link that arrived before the session was up. App.svelte
// drains this once start() finishes.
let pendingChannel = "";
export function consumePendingChannel() {
  const c = pendingChannel;
  pendingChannel = "";
  return c;
}

function handleURL(url) {
  const u = url || "";

  // A tapped message notification. Landing the user in the conversation they
  // were just told about is the whole point of the notification; without this
  // the tap dropped them wherever they last were.
  if (isConversationLink(u)) {
    // Only opens, and only one of his own conversations: a malformed link, or
    // an id that names none of them, does nothing at all (no toast, no screen).
    const id = conversationFromURL(u);
    // Arrives during cold start too, before the node has loaded the guild list —
    // jumpToChannel can only work once we're ready, so hold it for App.svelte.
    if (id) {
      if (S.ready) jumpToChannel(id).catch(() => {});
      else pendingChannel = id;
    }
    return;
  }

  // A contact link (docs/CONTACT-LINKS.md). Opening one shows whose it is
  // and sends nothing; the request takes its own press.
  const contact = contactCodeFromURL(u);
  if (contact) {
    openContactCode(contact);
    return;
  }

  // An invite, personal (PERSONAL-INVITES 4.3) or a guild's. Opening one
  // does nothing a person did not choose: it fills in the Join dialog, and
  // joining (then, for a personal one, linking) each take their own press.
  const join = joinCodeFromURL(u);
  if (join) {
    openJoinCode(join);
    return;
  }

  const code = /^concord:\/\/link/i.test(u) ? linkCodeFrom(u) : "";
  if (!code) return;
  // Stash for the Login screen; it consumes this via $effect. Already signed in
  // means re-linking would have to sign out first — which is a decision, so ask
  // instead of firing a toast that vanishes and throwing the code away (the
  // user would have to go back to the other device and generate a fresh one).
  if (S.ready) {
    S.modal = {
      kind: "confirm",
      title: "Link this device to another account?",
      body: "This device is already set up. Linking signs it out first — messages stay on the devices that already have them.",
      confirmLabel: "Sign out and link",
      onConfirm: async () => {
        S.modal = null;
        await signOut();
        // The code survives the reload in the core's memory, never in page
        // storage (docs/PERSONAL-INVITES.md 12.5); Login picks it up.
        await api.holdLinkCode(code).catch(() => {
          /* the user can still paste the code by hand */
        });
        location.reload();
      },
    };
    return;
  }
  S.pendingLinkCode = code;
}

// openJoinCode puts an invite in front of the person: the Join
// dialog once signed in, or the first-run screen's note before that. It
// never replaces a dialog that is open (any web page can fire the scheme):
// the invite waits behind it, and App opens it once nothing is open.
export function openJoinCode(code) {
  if (!code) return;
  // A link to a guild this device is already in asks nothing. Android hands
  // the page the link the app was first opened with on every later start, so
  // without this the Join sheet came back, "You're already in this guild",
  // each time the app was opened after joining from it.
  if (S.ready && code.startsWith("CI1") && alreadyIn(code)) return;
  // The same invite already waiting, or already open: once is enough.
  if (S.pendingJoinCode === code || (S.modal?.kind === "join" && S.modal.code === code)) return;
  if (S.ready && !S.modal) S.modal = { kind: "join", code };
  else S.pendingJoinCode = code;
}

function alreadyIn(code) {
  const id = peekInvite(code)?.id;
  return !!id && S.guilds.some((g) => g.id === id && !g.evicted);
}

// contactCodeFromURL is the CC1 code of a concord://contact link, or "".
export function contactCodeFromURL(url) {
  const m = /^concord:\/\/contact\?(?:.*&)?c=(CC1[A-Za-z0-9_-]{60,1197})(?:[&#]|$)/i.exec((url || "").trim());
  return m ? m[1] : "";
}

// openContactCode shows a contact link's preview, never over a dialog that is
// open: it waits behind it, like a personal invite.
export function openContactCode(code) {
  if (!code) return;
  if (S.ready && !S.modal) S.modal = { kind: "contactOpen", code };
  else S.pendingContactCode = code;
}

// takeHeldJoin asks the core for a join link the operating system handed
// it (the desktop's scheme handler, main_web.go), once.
export async function takeHeldJoin() {
  try {
    openJoinCode(await api.takeJoinCode());
  } catch {
    /* an older core, or not answering yet */
  }
  try {
    openContactCode(await api.takeContactCode());
  } catch {
    /* an older core */
  }
}

// Restore a link code held across the sign-out reload above.
async function resumeStashedLink() {
  try {
    const code = await api.takeLinkCode();
    if (code && !S.ready) S.pendingLinkCode = code;
  } catch {
    /* the core is not answering yet, or the gate is shut: nothing to resume */
  }
}

// initDeepLinks wires the Capacitor App plugin: the cold-start launch URL and
// warm-start appUrlOpen events. The stashed-link resume runs everywhere,
// including the desktop shell, since the sign-out reload is the same there.
export async function initDeepLinks() {
  resumeStashedLink();
  takeHeldJoin();
  // Before sign-in no event stream is listening for "join-link" (App wires
  // that after login), so a link opened while the first-run or unlock screen
  // is up is taken when the window comes forward, which the desktop shell
  // does for every link it is handed.
  if (typeof window !== "undefined") {
    const takeIfOut = () => {
      if (!S.ready && document.visibilityState !== "hidden") takeHeldJoin();
    };
    window.addEventListener("focus", takeIfOut);
    document.addEventListener("visibilitychange", takeIfOut);
  }
  const app = window.Capacitor?.Plugins?.App;
  if (!app) return;
  try {
    const launch = await app.getLaunchUrl();
    if (launch?.url) handleURL(launch.url);
  } catch {
    /* plugin without getLaunchUrl — fine */
  }
  app.addListener("appUrlOpen", (ev) => handleURL(ev?.url));
}
