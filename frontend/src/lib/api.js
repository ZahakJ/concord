// api.js is the frontend's single door to the Go backend. It works with three
// transports, chosen automatically:
//
//   - Wails desktop: calls the bindings Wails injects at window.go.main.App.*
//     and subscribes to events via window.runtime.EventsOn.
//   - Browser-served: POSTs to /rpc and streams events from /events (SSE).
//   - Mobile (Capacitor): same HTTP/SSE surface, but served by the in-process
//     Go core on a loopback port with a bearer token — the shell calls
//     configureTransport() with both before the app mounts.
//
// The rest of the UI is transport-agnostic — it only ever calls api.* and on().

import { setLazyGate } from "./lazygate.js";
import { showKeyChanged } from "./launch.js";
import { allowDeviceKey } from "./pagestore.js";
import { endHeldShares } from "./sharein.js";

// Mobile transport configuration. Empty base/token means the desktop behavior
// (relative URLs, no auth) — the webview origin IS the API origin there.
let apiBase = "";
let apiToken = ""; // read only inside the key's door, below

// clientID names this page in the backend's background-pacing vote. One node
// can have several UIs attached — two browser tabs, a phone, the desktop
// window — and the core must only settle to its slow cadence when ALL of them
// are hidden, so each has to be distinguishable. The same id rides the /events
// query string, which is what gives the backend a lifetime to hang it on: the
// stream ending is how a CLOSED client is told apart from a merely hidden one.
// Per page load, not persisted — a reloaded tab is a new client, and the old
// one's stream has already ended.
export const clientID =
  typeof crypto !== "undefined" && crypto.randomUUID
    ? crypto.randomUUID()
    : `c${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`;

// The id this page holds a call seat under (internal/bridge/voicelife.go), ""
// on the native shell, which joins as nobody in particular (see joinVoice).
export const seatID = () => (isNativeShell() ? "" : clientID);

// actionId is a fresh id for one user action on a message (see editMessage).
export const actionId = () =>
  typeof crypto !== "undefined" && crypto.randomUUID
    ? crypto.randomUUID()
    : `a${Date.now().toString(36)}${Math.random().toString(36).slice(2, 12)}`;

// The large-file endpoints, on the same origin as /rpc (or the mobile core's
// loopback port). The ingest needs the bearer token; the read endpoint is
// opened by its ticket alone, so a media element can load it.
export const fileIngestURL = (ticket) => `${apiBase}/files/ingest?t=${encodeURIComponent(ticket)}`;
export const fileReadURL = (ticket) => `${apiBase}/files/read?t=${encodeURIComponent(ticket)}`;

// configureTransport points the HTTP/SSE transport at the mobile core's
// loopback server. Must be called before the first api.* call.
export function configureTransport({ baseURL, authToken }) {
  apiBase = baseURL || "";
  apiToken = authToken || "";
}

function wailsBindings() {
  return typeof window !== "undefined" && window.go && window.go.main
    ? window.go.main.App
    : null;
}

const isWails = () => wailsBindings() !== null;

// isNativeShell: running inside the Capacitor app, where the Go core lives in
// the same process and outlives the webview. It matters for anything hung on
// page teardown: a phone fires pagehide when the screen turns off, which is
// emphatically not "this session is over".
const isNativeShell = () =>
  typeof window !== "undefined" && !!window.Capacitor;

// ---- transport health ------------------------------------------------------
//
// A dead core is otherwise completely invisible. Every green dot, every peer
// count and every member row in the UI is drawn from the last state we were
// told about, so when the process behind the page dies the app carries on
// looking perfectly healthy — and the only thing that gives it away is a send
// failing with the browser's own "Failed to fetch".
//
// The HTTP transport is the only one that can know (a Wails binding call has no
// network under it), so it reports here and lib/state.svelte.js turns it into
// the reconnecting bar. Recovery needs no polling of its own: the EventSource
// redials by itself and its `open` says we're back.
let transportUp = true;
const healthWatchers = new Set();

export function onTransportHealth(cb) {
  healthWatchers.add(cb);
  cb(transportUp);
  return () => healthWatchers.delete(cb);
}

// beforeSend: told the channel of every message about to be handed to the
// core, whoever sends it (the composer, a poll, a doodle, a forward). The
// outbox uses it to end a link message's wait for its card first, so that
// message is stored before anything sent after it (lib/cardgate.js).
let beforeSend = null;
export function onBeforeSend(cb) {
  beforeSend = cb;
}
function sending(channelID) {
  try {
    beforeSend?.(channelID);
  } catch {
    /* never stop a send */
  }
}

function reportTransport(up) {
  if (up === transportUp) return;
  transportUp = up;
  for (const cb of [...healthWatchers]) cb(up);
}

// probeCore asks the core a trivial question with a deadline, and reports a
// core that does not answer as down.
//
// A core that has crashed is noticed by itself: the socket refuses, fetch
// rejects, the event stream errors. A core that has HUNG is not. Its sockets
// stay open, the event stream simply goes quiet, and nothing ever fails — so
// in a call the mesh to everybody else dropped within seconds while the stage
// said "Voice connected" and "Waiting for others to join…" with the clock
// running: it told the user the others had left, when the one who had dropped
// out of the room was them. Two misses in a row, so one slow answer on a busy
// machine is not an outage. Wails calls have no network under them and are
// not probed.
let probeMisses = 0;
export async function probeCore(timeoutMs = 6000) {
  if (wailsBindings() || typeof fetch !== "function") return true;
  if (keyHeld || keyGone) return false; // proveCore is already asking, or the key is dead
  // The question is /hello, which needs no key: a probe that carried it would
  // hand it to anything that had taken the port since the last answer.
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), timeoutMs);
  const a = await helloAnswer(ac.signal);
  clearTimeout(timer);
  if (a === "ours") {
    probeMisses = 0;
    reportTransport(true);
    return true;
  }
  if (a === "other" || a === "none") {
    // Something answers without proving it holds this page's key. Where the
    // key can go stale, the key is held from here and proveCore decides:
    // a wrong proof is a stale key, while "none" (a 404 from /hello) only
    // waits, since it disproves nothing. This build refuses to start with a
    // key too short for /hello, so no core of ours answers 404; counting
    // that as alive would let anything on the port answer 404 and be sent
    // the key by the next call. Without a key to hold (a dev server), or on
    // the native shells, whose core lives in this process, it is still ours.
    if (holdKey()) return false;
    probeMisses = 0;
    reportTransport(true);
    return true;
  }
  if (++probeMisses >= 2) {
    reportTransport(false);
    holdKey();
  }
  return false;
}

// The one error the UI should never print verbatim.
export function offlineError() {
  const err = new Error("Concord isn't responding — trying to reconnect");
  err.offline = true;
  return err;
}

const call = (name, ...args) => callUpload(null, name, ...args);

// callUpload is call() that tells watch.onUpload how much of the request has
// gone out, 0 to 1, and that watch.signal (an AbortSignal) ends. A picture is
// megabytes and the core may be on the far side of a slow line, where a send
// with no progress looks the same as a stuck one. In the desktop shell nothing
// is uploaded: onUpload is never told anything, and there is nothing to end.
async function callUpload(watch, name, ...args) {
  const b = wailsBindings();
  if (b && typeof b[name] === "function") {
    return b[name](...args);
  }
  // Browser transport. Not a word with the key until whatever answers on the
  // port has shown it holds the key too (keyFetch).
  let res;
  try {
    res = await keyFetch("/rpc", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ method: name, args }),
      ...watch,
    });
  } catch (e) {
    // Ended from here, which says nothing about the core.
    if (watch?.signal?.aborted) throw new Error("cancelled");
    // The port has been shown not to hold the key: the stale-key screen is
    // up, and this call has nothing to say to it.
    if (e?.keyRefused) return new Promise(() => {});
    // fetch only rejects when the request never reached anything — a refused
    // connection, a dropped socket, DNS. That is the core being gone, not this
    // particular call failing.
    reportTransport(false);
    holdKey();
    throw offlineError();
  }
  reportTransport(true);
  if (res.status === 401 && keyCanGoStale()) {
    // The core no longer takes this page's key: it restarted with a new one.
    // Nothing this call could say is worth a red toast on a screen that is
    // about to change; leave it pending.
    staleKey();
    return new Promise(() => {});
  }
  if (!res.ok) throw new Error(`rpc ${name}: HTTP ${res.status}`);
  const body = await res.json();
  if (body.error) {
    const err = new Error(body.error);
    // The core's machine-readable outcome (internal/bridge CodedError). The
    // UI branches on this, never on the wording of the sentence.
    if (body.code) err.code = body.code;
    if (body.detail !== undefined) err.detail = body.detail;
    if (body.code === "locked") {
      // The page is about to reload onto the lock screen. Settling this call
      // would only put a red toast or an unhandled rejection on a screen that
      // is going away; leaving it pending lets the reload take it.
      sessionEnded();
      return new Promise(() => {});
    }
    throw err;
  }
  return body.result;
}

// The session went away underneath a window that is still showing the app.
//
// There is one way this happens that is not the user's doing: the account
// unlinks this device from somewhere else, the node erases its own keystore and
// database, and drops the session. The window carries on displaying every
// channel, every message and a working composer over an account that no longer
// exists here — a fossil. Watched live: unlink a second device and thirty
// seconds later it was still showing the guild list, the member panel and the
// composer, with nothing on screen and two "identity is locked" lines in a
// console nobody has open.
//
// Every call goes through here, so this is the one place that can notice. But
// "locked" is not "unlinked": a core that crashed, updated itself or was
// restarted by the OS comes back locked too, with every byte intact. This used
// to treat any locked reply as the unlink and told people their identity,
// guilds and messages had been erased — after a plain restart — steering them
// toward the re-link and start-over flows that really would destroy data. So
// the core is asked why (SessionState), and Login says THAT. The reason
// survives the reload in sessionStorage just long enough to be shown; where you
// were survives in lastPlace (lib/state.svelte.js), so unlocking puts you back.
let bouncing = false;
async function sessionEnded() {
  if (bouncing) return;
  bouncing = true;
  let reason = "restarted";
  try {
    const res = await keyFetch("/rpc", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ method: "SessionState", args: [] }),
    });
    const body = await res.json();
    if (body.result?.reason) reason = body.result.reason;
  } catch {
    /* can't ask: "restarted" is the claim that destroys nothing if wrong */
  }
  try {
    sessionStorage.setItem("concord.sessionEnded", reason);
  } catch {
    /* private mode: the reload is still right, it just arrives unexplained */
  }
  // Shares from other apps still waiting for a tap name files and point at
  // them. After an unlink, an erase or a sign-out nobody here owns them; the
  // native side would otherwise offer them to the next account at its first
  // load (ShareIntake's held file outlives the page and the core).
  await endHeldShares(reason, globalThis.window?.Capacitor?.Plugins?.ConcordCore);
  location.reload();
}

// leaveVoiceOnUnload tells the backend we're gone while the page is being torn
// down. An ordinary fetch is cancelled mid-flight at that point; a keepalive
// fetch is the one request the browser promises to finish. Without it the Go
// node keeps announcing our presence every few seconds after the tab has
// closed, so everyone else holds a connection to a client that isn't there.
//
// This used to bail out whenever a bearer token was set, on the reasoning that
// sendBeacon cannot carry headers and only the mobile shell sets a token. Both
// halves were wrong. The shipped browser build sets one too — main.js hands
// browserToken() to configureTransport, so every desktop-browser session has
// one — which meant the guard skipped the beacon on exactly the platform whose
// tabs get closed, and the bug this function exists to prevent was the normal
// case. And headers are not the constraint any more: fetch's keepalive does
// what sendBeacon does and carries an Authorization header while doing it.
//
// Belt and braces on the far side of this: internal/bridge/voice.go stops the
// heartbeat when the client that started the call stops streaming, and
// lib/state.svelte.js expires a roster entry whose heartbeat went quiet. This
// is the fastest of the three and the least trustworthy — it never runs when a
// process is killed — so all three exist.
// pageLeavesCalls: whether a page going away leaves its call here. Not on the
// native shells or the desktop shell (see leaveVoiceOnUnload).
export const pageLeavesCalls = () => !isWails() && !isNativeShell();

export function leaveVoiceOnUnload(channelID) {
  // The native shells are excluded for a reason that has nothing to do with
  // tokens: on a phone, pagehide fires when the screen turns off, and the call
  // is meant to survive that (there is a whole microphone foreground service
  // keeping it alive). Leaving there would hang up every time a pocket
  // darkened. Wails has no page teardown to speak of.
  if (!channelID || isWails() || isNativeShell() || typeof fetch !== "function") return false;
  // keyFetch sends a keepalive request at once or not at all: a page going
  // away cannot wait for /hello. While the key is held the goodbye is
  // dropped (the core's own heartbeat expiry ends the seat), except in the
  // first HOLD_GRACE of a hold, which a reload's own dropped stream starts.
  if (!goodbyeMayGo()) return false;
  try {
    keyFetch("/rpc", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      // "unload": this goodbye is a page going away, not End call. A 1:1 on
      // the other side holds the call briefly for a reload to rejoin.
      // The client id: a page whose call was moved to another window has no
      // call left to leave, and the node ignores it rather than leaving the
      // call under the window that has it.
      body: JSON.stringify({ method: "LeaveVoice", args: [channelID, "unload", clientID] }),
      keepalive: true,
    }).catch(() => {});
    return true;
  } catch {
    return false;
  }
}

// stampFor puts the channel's disappearing timer on what is sent. It is
// installed by lib/ephemeral.svelte.js, which owns the timers and already
// imports this file, so a hook rather than an import; until then, nothing.
let stampFor = (_channelId, content) => content;
export function setSendStamp(fn) {
  stampFor = fn;
}

// callBeforeUnload sends one call that must outlive the page (a reload, a
// closed tab): keepalive lets the browser finish it after the page is gone.
// It resolves when the core took it and rejects when it did not, was not
// sent (the key may not go, keyFetch) or never arrived, so the caller can
// keep what it carried. In the desktop shell the page is not going anywhere
// the core is not, and the call is an ordinary one.
function callBeforeUnload(name, ...args) {
  if (wailsBindings()) return call(name, ...args);
  return keyFetch("/rpc", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    keepalive: true,
    body: JSON.stringify({ method: name, args }),
  })
    .then((res) => (res.ok ? res.json() : Promise.reject(new Error(`HTTP ${res.status}`))))
    .then((body) => {
      if (body?.error) throw new Error(body.error);
      return body?.result;
    });
}

export const api = {
  // The account's page values, sealed in the core (lib/pagestore.js).
  pageValues: () => call("PageValues"),
  // clientID names the writing page, so the core's announcement of the
  // change (the "page-values" event) is left alone by this page.
  writePageValues: (set, del) => call("WritePageValues", set, del, clientID),
  writePageValuesNow: (set, del) => callBeforeUnload("WritePageValues", set, del, clientID),
  // Whether the message an outbox row's id stands for has gone out.
  sentOnce: (channelID, sendID, withFiles = false) => call("SentOnce", channelID, sendID, withFiles),
  // Who sends a waiting outbox row: claimed in the core, atomically across
  // the account's open pages (lib/outbox.svelte.js). Resolves to the table.
  claimSends: (claim = [], release = [], all = false) => call("ClaimSends", clientID, claim, release, all),
  claimSendsNow: (release = [], all = false) => callBeforeUnload("ClaimSends", clientID, [], release, all),
  pageKey: () => call("PageKey"),
  // A device-link code from a deep link, held in the core's memory until the
  // login screen takes it (lib/deeplink.js).
  holdLinkCode: (code) => call("HoldLinkCode", code),
  takeLinkCode: () => call("TakeLinkCode"),
  getBootstrap: () => call("GetBootstrap"),
  setBootstrap: (addrs) => call("SetBootstrap", addrs),
  setBootstrapLive: (addrs) => call("SetBootstrapLive", addrs),
  getPublicDht: () => call("GetPublicDHT"),
  setPublicDht: (on) => call("SetPublicDHT", on),
  // "Carry my own calls through this computer": { available, on }.
  getMediaRelay: () => call("GetMediaRelay"),
  setMediaRelay: (on) => call("SetMediaRelay", on),
  // The local call log (internal/calllog): on by default, sanitized in the core.
  getCallLog: () => call("GetCallLog"),
  setCallLog: (on) => call("SetCallLog", on),
  clearCallLog: () => call("ClearCallLog"),
  logCallEvent: (kind, fields) => call("LogCallEvent", kind, fields || {}),
  getListenPort: () => call("GetListenPort"),
  setListenPort: (port) => call("SetListenPort", port),
  session: () => call("Session"),
  networkStatus: () => call("NetworkStatus"),
  mediaSupport: () => call("MediaSupport"),
  reachability: () => call("ReachabilityStatus"),
  nudge: () => call("Nudge"),
  // Off-grid links (internal/transport, bridge/offgrid.go).
  offGrid: () => call("OffGrid"),
  setLinkEnabled: (name, on) => call("SetLinkEnabled", name, on),
  exportLink: (name) => call("ExportLink", name),
  importLinkPack: (b64) => call("ImportLinkPack", b64),
  // Whether anyone is looking at THIS page; the backend votes across every
  // attached client. See lib/visibility.js and internal/bridge/visibility.go.
  setClientVisible: (visible) => call("SetClientVisible", clientID, visible),
  registerPush: (platform, token) => call("RegisterPush", platform, token),
  linkOffer: () => call("LinkOffer"),
  cancelLinkOffer: () => call("CancelLinkOffer"),
  // The issuer's side of the confirm step: {prompt: {id, deviceName, sas,
  // secondsLeft}?, used?, expired?, oldDevice?}, and the owner's answer.
  linkStatus: () => call("LinkStatus"),
  confirmLink: (id, yes) => call("ConfirmLink", id, yes),
  // The new device's side: {sas, deviceName, seconds} once the other device
  // is asking its owner, null before.
  linkWaiting: () => call("LinkWaiting"),
  // confirm: the fingerprint of the account the user agreed may replace the
  // one on this device (see Login's replace step); "" for none.
  // confirm and typed: the replace question's ticket and the word typed there.
  redeemLinkCode: (code, passphrase, confirm = "", typed = "") => call("RedeemLinkCode", code, passphrase, confirm, typed),
  logout: () => call("Logout"),
  hasIdentity: () => call("HasIdentity"),
  strandedData: () => call("StrandedData"),
  beginStartOver: () => call("BeginStartOver"),
  resetIdentity: (ticket, typed) => call("ResetIdentity", ticket, typed),
  // The phrase is the account; the core wants the passphrase again first.
  revealMnemonic: (passphrase) => call("RevealMnemonic", passphrase),
  changePassphrase: (current, next) => call("ChangePassphrase", current, next),
  sessionState: () => call("SessionState"),
  // App Lock (phone): {enrolled, on}. The gate itself is the core's; only the
  // fingerprint, natively, opens it.
  appLock: () => call("AppLock"),
  setAppLock: (on) => call("SetAppLock", !!on),
  lockedAccount: () => call("LockedAccount"),
  checkRecoveryPhrase: (phrase) => call("CheckRecoveryPhrase", phrase),
  restoreFromMnemonic: (phrase, passphrase, confirm = "", typed = "") =>
    call("RestoreFromMnemonic", phrase, passphrase, confirm, typed),
  // The restore screen's rendezvous field (before unlock): what to prefill it
  // with, and saving what was typed (addresses, or an invite's rendezvous list).
  getRestoreRendezvous: () => call("GetRestoreRendezvous"),
  // Where the rendezvous in use came from: { builtIn, builtInHosts, fromBuild }.
  getRendezvousSource: () => call("GetRendezvousSource"),
  setRendezvousInput: (text) => call("SetRendezvousInput", text),
  // A name for a restored account until its real profile comes back; never an
  // edit, so the real profile still wins (see Login.svelte's naming step).
  setProvisionalName: (name) => call("SetProvisionalName", name),
  restoreOverExisting: (phrase, passphrase, confirm = "", typed = "") =>
    call("RestoreOverExisting", phrase, passphrase, confirm, typed),
  login: (passphrase) => call("Login", passphrase),
  identity: () => call("Identity"),
  // Lean: without the custom emoji pictures (guildEmoji brings them). A core
  // from before 0.69.37 knows only Guilds, which carries them inline.
  guilds: () =>
    call("GuildsLean").catch((e) => {
      if (/unknown method/i.test(String(e?.message || e))) return call("Guilds");
      throw e;
    }),
  guildEmoji: (guildID) => call("GuildEmoji", guildID),
  createGuild: (name) => call("CreateGuild", name),
  notesDM: () => call("NotesDM"),
  startMeeting: () => call("StartMeeting"),
  // lifetimeHours picks how long the link (and the meeting room behind it)
  // lives, from the menu in internal/app/guild.go (meetingLifetimes — mirrored
  // by ModalMeeting's chips); 0 leaves it as it is. Calling this again for
  // the same meeting returns the SAME url with a new lifetime, so changing your
  // mind never kills a link you already sent.
  createGuestLink: (guildID, lifetimeHours = 0) => call("CreateGuestLink", guildID, lifetimeHours),
  meetingExpiry: (guildID) => call("MeetingExpiry", guildID),
  // Kill the meeting's guest link and end every guest visit at once; the next
  // createGuestLink mints a new one.
  revokeGuestLink: (guildID) => call("RevokeGuestLink", guildID),
  // Replace an event room's guest link (hosting device only); resolves to the
  // event with the new link on it.
  revokeEventGuestLink: (guildID, eventID) => call("RevokeEventGuestLink", guildID, eventID),
  // Whether guests see the last 30 messages on arrival (off by default).
  setGuestLinkHistory: (guildID, on) => call("SetGuestLinkHistory", guildID, !!on),
  guestLinkHistory: (guildID) => call("GuestLinkHistory", guildID),
  startDM: (fingerprint, afterLeave = false) =>
    afterLeave ? call("StartDMAfterLeave", fingerprint) : call("StartDM", fingerprint),
  createChannel: (guildID, name, type = "", category = "") =>
    call("CreateChannel", guildID, name, type, category),
  createCategory: (guildID, name) => call("CreateCategory", guildID, name),
  renameCategory: (guildID, categoryID, name) => call("RenameCategory", guildID, categoryID, name),
  setChannelLinks: (guildID, channelID, links) => call("SetChannelLinks", guildID, channelID, links),
  // Forum posts. tags are ids from the forum's own palette (max 5); an id the
  // forum does not define is an error, not a silent drop.
  createThread: (guildID, forumID, title, firstMessage, tags = []) =>
    call("CreateThread", guildID, forumID, title, firstMessage, tags),
  // forumBoard is the ONE call a forum board needs: the tag palette plus every
  // post with the metadata a card shows. Author, reply count and excerpt are
  // DERIVED from each post's own messages rather than carried on the channel
  // record — so a post whose history hasn't synced yet comes back with
  // authorFingerprint "" and created 0. Render that as a pending card; it is not
  // a post by nobody. Posts arrive pinned-first, then newest activity first;
  // re-sorting and filtering are yours to do client-side over this list.
  // Times (created, lastActivity) are UnixNano, matching channel.lastActivity.
  forumBoard: (guildID, forumID) => call("ForumBoard", guildID, forumID),
  // setForumTags replaces the whole palette (Manage Channels). A tag is
  // {id, name, color, emoji}: omit id on a new tag and one is minted for you —
  // the returned palette carries the ids. Keep the id when editing a tag, or
  // every post carrying it comes untagged. Limits: 20 tags per forum, name 1–24
  // characters, emoji ≤8, color a strict "#rrggbb" (validated, because it lands
  // in a CSS context). Deleting a tag leaves posts carrying its id; resolve an
  // unknown id to nothing.
  setForumTags: (guildID, forumID, tags) => call("SetForumTags", guildID, forumID, tags),
  setPostTags: (guildID, postID, tags) => call("SetPostTags", guildID, postID, tags),
  // Pinning needs Manage Messages; tagging and answering also accept the post's
  // own author, so gate the buttons on both (see guild.myPerms).
  setPostPinned: (guildID, postID, pinned) => call("SetPostPinned", guildID, postID, pinned),
  // Closing a post is moderation: every honest client refuses to send into it
  // AND drops anything that arrives for it, so a modified client can publish and
  // simply be ignored by everyone else.
  setPostLocked: (guildID, postID, locked) => call("SetPostLocked", guildID, postID, locked),
  // A forum's own artwork: a data URI, "preset:<id>", or "" to clear.
  setForumBanner: (guildID, forumID, banner) => call("SetForumBanner", guildID, forumID, banner),
  setChannelView: (guildID, channelID, view) => call("SetChannelView", guildID, channelID, view),
  setPostSolved: (guildID, postID, solved) => call("SetPostSolved", guildID, postID, solved),
  deleteChannel: (guildID, channelID) => call("DeleteChannel", guildID, channelID),
  deleteCategory: (guildID, categoryID) => call("DeleteCategory", guildID, categoryID),
  setGuildProfile: (guildID, name, icon, banner, description) =>
    call("SetGuildProfile", guildID, name, icon, banner, description),
  newDMInvite: () => call("NewDMInvite"),
  // Contact links (docs/CONTACT-LINKS.md).
  contactLinks: () => call("ContactLinks"),
  mintContactLink: (once, label) => call("MintContactLink", once, label),
  revokeContactLink: (id) => call("RevokeContactLink", id),
  renameContactLink: (id, label) => call("RenameContactLink", id, label),
  contactRequests: () => call("ContactRequests"),
  acceptContactRequest: (nonce) => call("AcceptContactRequest", nonce),
  declineContactRequest: (nonce, block) => call("DeclineContactRequest", nonce, block),
  previewContactLink: (text) => call("PreviewContactLink", text),
  sendContactRequest: (text, note) => call("SendContactRequest", text, note),
  contactAliases: () => call("ContactAliases"),
  setContactAlias: (fingerprint, alias) => call("SetContactAlias", fingerprint, alias),
  takeContactCode: () => call("TakeContactCode"),
  createGroupDM: (fingerprints) => call("CreateGroupDM", fingerprints),
  renameDM: (guildID, name) => call("RenameDM", guildID, name),
  setDMIcon: (guildID, dataURI) => call("SetDMIcon", guildID, dataURI),
  setRichPresence: (enabled) => call("SetRichPresence", enabled),
  richPresenceEnabled: () => call("RichPresenceEnabled"),
  mailboxRecords: () => call("MailboxRecords"),
  releaseMailboxRecord: (id) => call("ReleaseMailboxRecord", id),
  discardMailboxRecord: (id) => call("DiscardMailboxRecord", id),
  setMailboxRequirePQ: (on) => call("SetMailboxRequirePQ", on),
  mailboxRequirePQ: () => call("MailboxRequirePQ"),
  addCustomEmoji: (guildID, name, dataURI) => call("AddCustomEmoji", guildID, name, dataURI),
  removeCustomEmoji: (guildID, name) => call("RemoveCustomEmoji", guildID, name),
  // Guild GIF packs. The list is metadata only — each entry points at an
  // encrypted attachment blob, resolved through fetchAttachment like any image.
  // Searching it is a local filter in the picker: no query ever leaves the box.
  guildGifs: (guildID) => call("GuildGifs", guildID),
  addGuildGif: (guildID, name, tags, dataURL, w, h) =>
    call("AddGuildGif", guildID, name, tags, dataURL, w, h),
  removeGuildGif: (guildID, id) => call("RemoveGuildGif", guildID, id),
  sendGuildGif: (channelID, gifID, replyTo = "") => {
    sending(channelID);
    return call("SendGuildGif", channelID, gifID, replyTo, stampFor(channelID, ""));
  },
  // Tenor search, proxied through the user's own rendezvous. Note what is NOT
  // here: any way to get a URL. A result carries opaque handles, and both the
  // thumbnail and the full image come back from gifSearchMedia as inline data
  // URLs — so the browser never opens a connection to Google, which is the only
  // reason this feature is worth having. Do not "optimize" a handle into an
  // <img src>; that would silently undo the whole thing.
  gifSearchStatus: () => call("GifSearchStatus"),
  searchGifs: (query, pos = "") => call("SearchGifs", query, pos),
  gifSearchMedia: (ref, full = false) => call("GifSearchMedia", ref, full),
  sendSearchedGif: (channelID, ref, replyTo = "", w = 0, h = 0) => {
    sending(channelID);
    return call("SendSearchedGif", channelID, ref, replyTo, w, h, stampFor(channelID, ""));
  },
  saveSearchedGif: (guildID, name, tags, ref, w = 0, h = 0) =>
    call("SaveSearchedGif", guildID, name, tags, ref, w, h),
  // Guild calendar events. Times are UTC Unix seconds (endUnix 0 = no stated
  // end); rsvp state is "going" | "maybe" | "no" | "" (clear your answer).
  // locationChannelId ties the event to one of the guild's OWN channels (Join
  // then navigates there instead of minting a meeting room; location stays as
  // the display label). "" keeps the location free text / external.
  // The ICS calls return RFC 5545 text to hand to the user's own calendar app
  // as a downloaded file — the format, never a vendor.
  createEvent: (guildID, title, details, startUnix, endUnix = 0, location = "", locationChannelId = "", repeat = "", repeatUntil = 0) =>
    call("CreateEvent", guildID, title, details, startUnix, endUnix, location, locationChannelId, repeat, repeatUntil),
  updateEvent: (guildID, eventID, title, details, startUnix, endUnix = 0, location = "", locationChannelId = "", repeat = "", repeatUntil = 0) =>
    call("UpdateEvent", guildID, eventID, title, details, startUnix, endUnix, location, locationChannelId, repeat, repeatUntil),
  deleteEvent: (guildID, eventID) => call("DeleteEvent", guildID, eventID),
  events: (guildID) => call("Events", guildID),
  rsvpEvent: (guildID, eventID, state) => call("RSVPEvent", guildID, eventID, state),
  eventICS: (guildID, eventID) => call("EventICS", guildID, eventID),
  eventsICS: (guildID) => call("EventsICS", guildID),
  // Guest access on an event: openEventGuests mints (or returns — the URL is
  // stable) a disposable meeting room and its browser-guest link, which lands
  // on the event record as guestUrl/guestHost. autoAdmit false = guests knock.
  // Revoke works only on the account that opened it (the room lives there).
  openEventGuests: (guildID, eventID, autoAdmit = false) =>
    call("OpenEventGuests", guildID, eventID, autoAdmit),
  revokeEventGuests: (guildID, eventID) => call("RevokeEventGuests", guildID, eventID),
  // One-tap Join for members: redeems the event's memberCode (a real invite
  // into the meeting room, no knock) or returns the room if already joined.
  joinEventRoom: (guildID, eventID) => call("JoinEventRoom", guildID, eventID),
  // Public booking page (Settings › Bookings). cfg is { enabled, blurb,
  // slotMinutes, horizonDays, windows: [{weekday, startMin, endMin}] } —
  // weekday 0 = Sunday, minutes counted from local midnight. The token/URL is
  // minted host-side; cancelBooking keys by the booking's calendar event id.
  bookingSettings: () => call("BookingSettings"),
  setBookingConfig: (cfg) => call("SetBookingConfig", cfg),
  cancelBooking: (eventID) => call("CancelBooking", eventID),
  setChannelMeta: (guildID, channelID, type, category, position, topic = "") =>
    call("SetChannelMeta", guildID, channelID, type, category, position, topic),
  renameChannel: (guildID, channelID, name) => call("RenameChannel", guildID, channelID, name),
  renameGuild: (guildID, name) => call("RenameGuild", guildID, name),
  leaveGuild: (guildID) => call("LeaveGuild", guildID),
  markRead: (channelID, atMs) => call("MarkRead", channelID, atMs),
  markReadLatest: (channelIDs) => call("MarkReadLatest", channelIDs),
  readState: () => call("ReadState"),
  hideMessage: (channelID, messageID) => call("HideMessage", channelID, messageID),
  hiddenMessages: (channelID) => call("HiddenMessages", channelID),
  unhideMessage: (channelID, messageID) => call("UnhideMessage", channelID, messageID),
  // Pins and archive state — this account's own devices only, never sent to anyone.
  chatPrefs: () => call("ChatPrefs"),
  setChatTimer: (chatID, secs) => call("SetChatTimer", chatID, secs),
  setChatPinned: (chatID, pinned) => call("SetChatPinned", chatID, pinned),
  setChatArchived: (chatID, archived) => call("SetChatArchived", chatID, archived),
  setGuildArchived: (guildID, archived) => call("SetGuildArchived", guildID, archived),
  setChatPinOrder: (chatIDs) => call("SetChatPinOrder", chatIDs),
  appVersion: () => call("AppVersion"),
  // Saved messages (bookmarks) — device-local, never on any wire.
  bookmarkMessage: (id, channelId) => call("BookmarkMessage", id, channelId),
  unbookmarkMessage: (id) => call("UnbookmarkMessage", id),
  savedMessages: () => call("SavedMessages"),
  savedMessageIDs: () => call("SavedMessageIDs"),
  canSelfUpdate: () => call("CanSelfUpdate"),
  updateChannel: () => call("UpdateChannel"),
  setUpdateChannel: (ch) => call("SetUpdateChannel", ch),
  checkBackToStable: () => call("CheckBackToStable"),
  backToStable: () => call("BackToStable"),
  applyUpdate: () => call("ApplyUpdate"),
  cancelUpdate: () => call("CancelUpdate"),
  updateState: () => call("UpdateState"),
  restartApp: () => call("RestartApp"),
  setGames: (games) => call("SetGames", games),
  searchGames: (query) => call("SearchGames", query),
  // The user's own meme templates, kept in the data directory (memepack).
  userMemes: () => call("UserMemes"),
  userMemeImage: (file) => call("UserMemeImage", file),
  importMemes: (files) => call("ImportMemes", files),
  removeUserMemes: () => call("RemoveUserMemes"),
  deleteMessage: (channelID, messageID) => call("DeleteMessage", channelID, messageID),
  // `dir` is what the edit says about the TARGET's base direction: "rtl",
  // "ltr", "auto" to go back to per-line, or "" to leave it alone.
  // Each user action (an edit, a reaction, a pin) carries an id of its own,
  // the same on any retry of that one action, so the core sends and applies
  // it once: a reaction or a pin applied twice would undo itself.
  editMessage: (channelID, messageID, content, dir = "", sendId = actionId()) =>
    call("EditMessage", channelID, messageID, content, dir, sendId),
  expireMessage: (channelID, messageID) => call("ExpireMessage", channelID, messageID),
  guildInsights: (guildID) => call("GuildInsights", guildID),
  guildStats: (guildID) => call("GuildStats", guildID),
  propsTally: (guildID) => call("PropsTally", guildID),
  networkStats: () => call("NetworkStats"),
  linkedDevices: () => call("LinkedDevices"),
  // A contact's devices for their details (never a notice): { count, added }.
  contactDevices: (fingerprint) => call("ContactDevices", fingerprint),
  unlinkDevice: (deviceKey) => call("UnlinkDevice", deviceKey),
  signalCall: (channelID, action, target = "", dest = "") =>
    call("SignalCall", channelID, action, target, dest),
  cancelPendingMember: (guildID, fingerprint) => call("CancelPendingMember", guildID, fingerprint),
  emptyTrash: (guildID = "") => call("EmptyTrash", guildID),
  blockUser: (fingerprint) => call("BlockUser", fingerprint),
  unblockUser: (fingerprint) => call("UnblockUser", fingerprint),
  blockedUsers: () => call("BlockedUsers"),
  messageRequests: () => call("MessageRequests"),
  acceptMessageRequest: (fingerprint) => call("AcceptMessageRequest", fingerprint),
  declineMessageRequest: (fingerprint, block = false) =>
    call("DeclineMessageRequest", fingerprint, block),
  receipts: (channelId) => call("Receipts", channelId),
  readReceiptsEnabled: () => call("ReadReceiptsEnabled"),
  setReadReceiptsEnabled: (on) => call("SetReadReceiptsEnabled", on),
  typingEnabled: () => call("TypingEnabled"),
  setTypingEnabled: (on) => call("SetTypingEnabled", on),
  // The two off-device search switches. These are backend prefs, not
  // localStorage ones, precisely because the request they gate is made by the
  // backend — see internal/app/offdevice.go. Reading them is how the two search
  // UIs know to offer the switch instead of silently returning nothing.
  gameSearchEnabled: () => call("GameSearchEnabled"),
  setGameSearchEnabled: (on) => call("SetGameSearchEnabled", on),
  gifSearchEnabled: () => call("GifSearchEnabled"),
  setGifSearchEnabled: (on) => call("SetGifSearchEnabled", on),
  // Erasing this device, in two calls on purpose: beginWipe destroys nothing
  // and hands back a one-shot ticket plus the phrase that must be typed, and
  // confirmWipe spends the ticket whether or not it matched. See
  // internal/bridge/wipe.go for why one call would have been wrong.
  beginWipe: () => call("BeginWipe"),
  confirmWipe: (ticket, typed) => call("ConfirmWipe", ticket, typed),
  toggleReaction: (channelID, messageID, emoji, sendId = actionId()) =>
    call("ToggleReaction", channelID, messageID, emoji, sendId),
  inviteCode: (guildID) => call("InviteCode", guildID),
  inviteLink: (guildID) => call("InviteLink", guildID),
  joinViaInvite: (code) => call("JoinViaInvite", code),
  messages: (channelID) => call("Messages", channelID),
  messagesBefore: (channelID, beforeISO, limit) => call("MessagesBefore", channelID, beforeISO, limit),
  unreadCounts: (sinceISO) => call("UnreadCounts", sinceISO),
  unreadMessages: (sinceISO) => call("UnreadMessages", sinceISO),
  // dir is the author's explicit base direction: "rtl", "ltr", or "" for the
  // per-line heuristic every message used before the composer could override
  // it. Bounded again on the Go side (domain.ValidDir), so this is a hint, not
  // a trust boundary.
  // sendId is the outbox row's own id for this message, the same on every
  // attempt: the core derives the message id from it, so a retry of a send
  // that did go out returns that message instead of sending a second one.
  sendMessage: (channelID, content, replyTo = "", dir = "", sendId = "") => {
    sending(channelID);
    return call("SendMessage", channelID, stampFor(channelID, content), replyTo, dir, sendId);
  },
  sendCallNotice: (channelID, kind, content) => {
    sending(channelID);
    return call("SendCallNotice", channelID, kind, content);
  },
  // A call record for this device only — "ended:<secs>" or "missed:<fpr>".
  noteCall: (channelID, content) => call("NoteCall", channelID, content),
  // Send-later queue, held by the Go service so it fires without this window.
  // fireAtUnix is unix SECONDS (the JS side otherwise speaks epoch ms).
  scheduleSend: (channelID, content, replyTo, fireAtUnix) =>
    call("ScheduleSend", channelID, content, replyTo, fireAtUnix),
  cancelScheduledSend: (id) => call("CancelScheduledSend", id),
  scheduledSends: () => call("ScheduledSends"),
  // Resolves to the new blob's id — the meme editor keys its local render
  // recipe by it. Everything else ignores the return.
  // text rides in the SAME message as the picture: a caption, and the
  // channel's disappearing timer (stampFor).
  // sendId, as for sendMessage, makes a retry the same message.
  // watch.onUpload(0..1) hears how much of the file has reached the core, and
  // watch.signal ends the upload; the sends below that carry a file take it too.
  sendAttachment: (channelID, dataURL, w, h, replyTo = "", spoiler = false, name = "", desc = "", text = "", dir = "", sendId = "", watch = null) => {
    sending(channelID);
    return callUpload(watch, "SendAttachment", channelID, dataURL, w, h, replyTo, spoiler, name, desc, stampFor(channelID, text), dir, sendId);
  },
  // "Send original": the same, without scaling the picture down. Its
  // metadata is removed all the same.
  sendOriginalAttachment: (channelID, dataURL, w, h, replyTo = "", spoiler = false, name = "", desc = "", text = "", dir = "", sendId = "", watch = null) => {
    sending(channelID);
    return callUpload(watch, "SendOriginalAttachment", channelID, dataURL, w, h, replyTo, spoiler, name, desc, stampFor(channelID, text), dir, sendId);
  },
  // Re-point one of your own image messages at a freshly sealed picture, in
  // place. Also resolves to the new blob id. NOT sendAttachment + delete: that
  // leaves a tombstone where the original was.
  editAttachment: (channelID, messageID, dataURL, w, h) =>
    call("EditAttachment", channelID, messageID, dataURL, w, h),
  fetchAttachment: (channelID, blobID, keys, subtype) =>
    call("FetchAttachment", channelID, blobID, keys, subtype),
  sendFile: (channelID, dataURL, filename, replyTo = "", text = "", dir = "", sendId = "", watch = null) => {
    sending(channelID);
    return callUpload(watch, "SendFile", channelID, dataURL, filename, replyTo, stampFor(channelID, text), dir, sendId);
  },
  // A video with its poster frame (lib/poster.js): mode is "clean", "asis" or
  // "droptext", the poster a JPEG data URL, w×h and durMs what the renderer
  // measured.
  sendVideo: (channelID, dataURL, filename, replyTo = "", text = "", dir = "", mode = "clean", poster = "", w = 0, h = 0, durMs = 0, sendId = "", watch = null) => {
    sending(channelID);
    return callUpload(watch, "SendVideo", channelID, dataURL, filename, replyTo, stampFor(channelID, text), dir, mode, poster, w, h, durMs, sendId);
  },
  // A video or HEIC photo the core could not clean, after the person chose to
  // send it as it is (lib/mediastrip.js).
  sendFileAsIs: (channelID, dataURL, filename, replyTo = "", text = "", dir = "", sendId = "", watch = null) => {
    sending(channelID);
    return callUpload(watch, "SendFileAsIs", channelID, dataURL, filename, replyTo, stampFor(channelID, text), dir, sendId);
  },
  // A video whose subtitle and text tracks the person chose to have
  // removed ("Remove and send", lib/mediastrip.js).
  sendFileWithoutText: (channelID, dataURL, filename, replyTo = "", text = "", dir = "", sendId = "", watch = null) => {
    sending(channelID);
    return callUpload(watch, "SendFileWithoutText", channelID, dataURL, filename, replyTo, stampFor(channelID, text), dir, sendId);
  },
  // A voice message the composer recorded. Ogg or WebM audio goes as it
  // is; anything else (MP4 from WebKit) is cleaned as SendFile cleans it.
  sendVoiceClip: (channelID, dataURL, filename) => {
    sending(channelID);
    return call("SendVoiceClip", channelID, dataURL, filename);
  },
  // Resolves as SendFile would hold or send this file, without sending it:
  // rejects with the same refusal. Dialogs ask before creating a post.
  checkFile: (dataURL) => call("CheckFile", dataURL),
  // Resolves true when SendFile would send a file starting with these bytes
  // (base64, lib/attachopts.js fileHead) unchanged, without asking.
  fileGoesAsIs: (headB64) => call("FileGoesAsIs", headB64),
  fetchFile: (channelID, blobID, keys, mime) =>
    call("FetchFile", channelID, blobID, keys, mime),
  // ---- large files (internal/app/largefile.go, filexfer.go) ----
  // Sending: a ticket for the ingest endpoint (fileIngestURL), the body
  // streamed there, then the staged file sent (mode "clean", "asis" or
  // "droptext") or discarded.
  beginFileIngest: (size, mime, name) => call("BeginFileIngest", size, mime, name),
  sendStagedFile: (channelID, stagedID, mode = "clean", text = "", replyTo = "", dir = "", sendId = "") => {
    sending(channelID);
    return call("SendStagedFile", channelID, stagedID, mode, stampFor(channelID, text), replyTo, dir, sendId);
  },
  discardStagedFile: (stagedID) => call("DiscardStagedFile", stagedID),
  // ---- albums (internal/app/album.go) ----
  // Several attachments and one caption as ONE message. Each small one is
  // prepared first (cleaned and sealed, not sent; refused as sendAttachment or
  // sendFile would refuse it) and resolves to its id; sendAlbum then sends
  // the parts ({prepared: id} or {staged: id, mode}) in order with the text
  // under them, and resolves to the message's id.
  prepareAttachment: (item, watch = null) => callUpload(watch, "PrepareAttachment", item),
  discardPreparedAttachment: (id) => call("DiscardPreparedAttachment", id),
  sendAlbum: (channelID, parts, text = "", replyTo = "", dir = "", sendId = "") => {
    sending(channelID);
    return call("SendAlbum", channelID, parts, stampFor(channelID, text), replyTo, dir, sendId);
  },
  // Receiving: a read ticket (fileReadURL) for save and playback, and the
  // download's controls. status is {held, complete, downloading, have, chunks, size}.
  fileReadTicket: (channelID, token) => call("FileReadTicket", channelID, token),
  downloadLargeFile: (channelID, token) => call("DownloadLargeFile", channelID, token),
  // The card going on by itself (the sender back online): not a tap, so the
  // core holds it to the space kept for large files unless the person
  // tapped for this file before.
  resumeLargeFile: (channelID, token) => call("ResumeLargeFile", channelID, token),
  // The largest file this device could send now, in bytes (never more than
  // it can hold beside what it keeps free).
  largeFileLimit: () => call("LargeFileLimit"),
  // The same, as {any, video}: a file stored once, and a video, which is on
  // disk twice while its clean copy is made.
  largeFileLimits: () => call("LargeFileLimits"),
  largeFileStatus: (token) => call("LargeFileStatus", token),
  pauseLargeFile: (token) => call("PauseLargeFile", token),
  removeLargeFile: (token) => call("RemoveLargeFile", token),
  // Everything moving: [{fileId, dir: "down"|"up", name, size, have, chunks, to: [fingerprints]}].
  largeTransfers: () => call("LargeTransfers"),
  // Desktop: the native "save as" dialog, then the core writes the file.
  // Resolves to the path written, or "" if the person backed out.
  saveLargeFile: (channelID, token, name) => call("SaveLargeFile", channelID, token, name),
  // Whether saveLargeFile has a native dialog to open (the desktop window).
  canSaveLargeFile: () => call("CanSaveLargeFile"),
  // Whether this device's connection is billed (the shell's SetMetered).
  connectionMetered: () => call("ConnectionMetered"),
  // Sender side only, at send time: the card for one link of a message this
  // device is sending (internal/app/linkcard.go). Readers never fetch anything
  // for a card; it travels inside the message.
  linkCard: (url, withThumb = true) => call("LinkCard", url, withThumb),
  // The conversation's gallery (lib/gallery.js): one page of tab 1 (photos
  // and videos) or tab 2 (files), newest first. Resolves to { items, next }.
  mediaPage: (channelID, tab, cursor = "", limit = 120) => call("MediaPage", channelID, tab, cursor, limit),
  // The same toward the present: items newer than cursor, oldest first.
  mediaNewer: (channelID, tab, cursor, limit = 120) => call("MediaNewer", channelID, tab, cursor, limit),
  // Where a picture shown in the feed sits in the gallery: { item, cursor },
  // or {} when the gallery does not list it. An archived message is named by
  // its source id (archiveID) instead of a message id.
  mediaFind: (channelID, messageID, archiveID, blobID) => call("MediaFind", channelID, messageID, archiveID, blobID),
  mediaCounts: (channelID) => call("MediaCounts", channelID),
  // Make sure an item's blob is on this device. Resolves to "local",
  // "fetched", or "metered" (nothing fetched: billed connection, not asked).
  ensureMedia: (channelID, blobID, allowMetered = false) => call("EnsureMedia", channelID, blobID, allowMetered),
  // The attach menu's "Recent" strip: up to 12 gallery items from every
  // conversation, newest first. Resolves to an array of gallery items.
  recentMedia: (limit = 12) => call("RecentMedia", limit),
  checkForUpdate: () => call("CheckForUpdate"),
  checkPeerUpdate: () => call("CheckPeerUpdate"),
  applyPeerUpdate: () => call("ApplyPeerUpdate"),
  members: (guildID) => call("Members", guildID),
  historyDiagnostics: () => call("HistoryDiagnostics"),
  linkDiagnostics: (limit = 0) => call("LinkDiagnostics", limit),
  removeMember: (guildID, fingerprint, reason = "") => call("RemoveMember", guildID, fingerprint, reason),
  readmitMember: (guildID, fingerprint) => call("ReadmitMember", guildID, fingerprint),
  removedMembers: (guildID) => call("RemovedMembers", guildID),
  resolveSync: (guildID) => call("ResolveSync", guildID),
  removeSeatDevice: (guildID, index, key) => call("RemoveSeatDevice", guildID, index, key),
  dismissSeatNotices: (guildID) => call("DismissSeatNotices", guildID),
  setNickname: (guildID, nick) => call("SetNickname", guildID, nick),
  setMemberNickname: (guildID, fpr, nick) => call("SetMemberNickname", guildID, fpr, nick),
  addMember: (guildID, fpr) => call("AddMember", guildID, fpr),
  purgeMessages: (channelID, n) => call("PurgeMessages", channelID, n),
  roles: (guildID) => call("Roles", guildID),
  upsertRole: (guildID, roleID, name, color, perms, position) =>
    call("UpsertRole", guildID, roleID, name, color, perms, position),
  deleteRole: (guildID, roleID) => call("DeleteRole", guildID, roleID),
  assignRole: (guildID, fingerprint, roleID, add) =>
    call("AssignRole", guildID, fingerprint, roleID, add),
  transferOwnership: (guildID, fingerprint) => call("TransferOwnership", guildID, fingerprint),
  setHeir: (guildID, fingerprint) => call("SetHeir", guildID, fingerprint),
  clearHeir: (guildID) => call("ClearHeir", guildID),
  claimOwnership: (guildID) => call("ClaimOwnership", guildID),
  banMember: (guildID, fingerprint, reason = "") => call("BanMember", guildID, fingerprint, reason),
  unbanMember: (guildID, fingerprint) => call("UnbanMember", guildID, fingerprint),
  muteMember: (guildID, fingerprint, minutes, reason = "") =>
    call("MuteMember", guildID, fingerprint, minutes, reason),
  setSlowMode: (guildID, channelID, seconds) => call("SetSlowMode", guildID, channelID, seconds),
  // Channel access (app/chanaccess.go). channelAccess answers who the record
  // adds up to; a preview record (JSON) answers what saving it would do.
  channelAccess: (guildID, channelID, preview = null) =>
    call("ChannelAccess", guildID, channelID, preview ? JSON.stringify(preview) : ""),
  // Who may read the channel: its member list (the guild's, when open).
  channelMembers: (guildID, channelID) => call("ChannelMembers", guildID, channelID),
  setChannelAccess: (guildID, channelID, acl) => call("SetChannelAccess", guildID, channelID, JSON.stringify(acl)),
  markBot: (guildID, fingerprint, bot) => call("MarkBot", guildID, fingerprint, bot),
  // Bot access (docs/BOT-ACCESS.md §5): the guild's bot rule as folded, and
  // signing a new one against the version read. override signs although some
  // members were last seen on a version that cannot read what it seals.
  botAccess: (guildID) => call("BotAccess", guildID),
  setBotAccess: (guildID, record, baseVersion, override = false) =>
    call("SetBotAccess", guildID, JSON.stringify(record), baseVersion, override),
  botInviteCode: (guildID) => call("BotInviteCode", guildID),
  // Agents: an AI bot with its own account. agentInvite starts a pairing (a
  // one-time code and the pairing DM's id); agentPending is null until the
  // agent has joined it.
  agentInvite: () => call("AgentInvite"),
  cancelAgentInvite: (guildID) => call("CancelAgentInvite", guildID),
  agentPending: (guildID) => call("AgentPending", guildID),
  approveAgent: (guildID, fingerprint) => call("ApproveAgent", guildID, fingerprint),
  agents: () => call("Agents"),
  // Asks the agent to join a guild; membership shows later in agents().guilds.
  agentJoin: (fingerprint, guildID) => call("AgentJoin", fingerprint, guildID),
  // mode: "off" | "owner" | "anyone"
  setAgentChannel: (fingerprint, channelID, mode) => call("SetAgentChannel", fingerprint, channelID, mode),
  revokeAgent: (fingerprint) => call("RevokeAgent", fingerprint),
  confirmHeld: (guildID, channelID) => call("ConfirmHeld", guildID, channelID),
  discardHeld: (guildID, channelID) => call("DiscardHeld", guildID, channelID),
  resolveOwnerConflict: (guildID) => call("ResolveOwnerConflict", guildID),
  // Retention: "" as channelID sets the guild-wide policy; 0 seconds = keep
  // everything. Enforced locally by each client (see ModalRetention).
  // Empty channelID exports the whole guild. Reads the store, so it is the
  // entire history rather than what the view has loaded.
  exportMarkdown: (guildID, channelID) => call("ExportMarkdown", guildID, channelID),
  exportArchive: (passphrase, withAttachments) => call("ExportArchive", passphrase, withAttachments),
  importArchive: (dataB64, passphrase) => call("ImportArchive", dataB64, passphrase),
  // A chronicle is a guild's bulk history archive: signed by the owner, carried
  // as a small index that every member holds, with the pages themselves fetched
  // from whoever has them only when somebody scrolls that far back.
  // chronicleMessages resolves to { messages, metered } — metered:true means the
  // page was not cached and the connection is billed by the byte, so nothing was
  // fetched; call again with allowMetered to override.
  attachChronicle: (guildID, manifestB64, chunksB64) => call("AttachChronicle", guildID, manifestB64, chunksB64),
  chronicleInfo: (guildID) => call("ChronicleInfo", guildID),
  // The Discord bridge (docs/DISCORD-BRIDGE.md 9.3, 9.4).
  bridgePolicy: (guildID) => call("BridgePolicy", guildID, "discord"),
  bridgeStatus: (guildID) => call("BridgeStatus", guildID),
  setBridgePolicy: (guildID, policy) => call("SetBridgePolicy", guildID, JSON.stringify(policy)),
  setBridgeState: (guildID, state) => call("SetBridgeState", guildID, state),
  endBridgeMirror: (guildID) => call("EndBridgeMirror", guildID),
  moveRecord: (guildID) => call("MoveRecord", guildID),
  archiveCursors: (guildID) => call("ArchiveCursors", guildID),
  setBridgeAuto: (guildID, auto) => call("SetBridgeAuto", guildID, auto),
  recheckBridgeRoom: (guildID, channelID, days) => call("RecheckBridgeRoom", guildID, channelID, days),
  adoptBridgeRoom: (guildID, remote, mirror) => call("AdoptBridgeRoom", guildID, remote, !!mirror),
  // Connecting Discord from the wizard (docs/DISCORD-BRIDGE.md 9.2, as built
  // in S8). The bridge runs as a child of this app; the token goes to it and
  // is never answered back. Replies are { ok, error, probe, rooms, last4 }.
  discordHostStatus: (guildID) => call("DiscordHostStatus", guildID),
  discordHostBegin: (guildID) => call("DiscordHostBegin", guildID),
  discordHostCheck: (guildID, token) => call("DiscordHostCheck", guildID, token),
  discordHostServers: (guildID) => call("DiscordHostServers", guildID),
  discordHostRooms: (guildID, space) => call("DiscordHostRooms", guildID, space),
  discordHostKeep: (guildID) => call("DiscordHostKeep", guildID),
  discordHostConnect: (guildID, input) => call("DiscordHostConnect", guildID, JSON.stringify(input)),
  discordConnectLine: (guildID, line) => call("DiscordConnectLine", guildID, line),
  discordConnectRemote: (guildID, line, input) => call("DiscordConnectRemote", guildID, line, JSON.stringify(input)),
  chronicleMessages: (guildID, channelID, beforeNano, limit, allowMetered) =>
    call("ChronicleMessages", guildID, channelID, beforeNano, limit, allowMetered),
  // chronicleMessagesAfter: the page after a point, in reading order, for
  // reading on below a jump into the archive.
  chronicleMessagesAfter: (guildID, channelID, afterNano, limit, allowMetered) =>
    call("ChronicleMessagesAfter", guildID, channelID, afterNano, limit, allowMetered),
  setChroniclePinned: (guildID, pinned) => call("SetChroniclePinned", guildID, pinned),
  // Importing a chat export (a directory of per-channel JSON files) into a guild
  // as a chronicle. scanChatExport reads the directory ONCE and returns the size
  // report; estimateChatImport is pure arithmetic over that scan, so it is the
  // one to call on every slider drag. The policy object is
  // { fromNano, toNano, excludeChannels[], maxAttachmentBytes, includeImages,
  //   includeVideo, includeOther, includeReactions, includeEmoji, source,
  //   description } — an omitted field means false, so an empty policy imports
  // text only. importChatExport is owner-only, resolves to a JOB ID rather than
  // waiting (a real import runs for minutes), reports itself on the
  // "chronicle-import" event, and is read back with chronicleImportStatus("").
  // Nothing is ever fetched from the network: media the export did not bring
  // along is imported as a placeholder line naming the file and its size.
  // canChooseFolder is false on every shell without a native window to hang a
  // dialog on (the browser build, phones), where the wizard asks for a typed
  // path instead. chooseFolder resolves to "" when the dialog was dismissed.
  // The import wizard's picker (internal/pathpick): what chooser this shell
  // has, opening it (only ever from a click), and the in-app browser's
  // listing, which names things and never reads them.
  importPicker: () => call("ImportPicker"),
  chooseImportPath: (folder, start = "") => call("ChooseImportPath", !!folder, start || ""),
  browseDir: (path = "", hidden = false) => call("BrowseDir", path || "", !!hidden),
  canChooseFolder: () => call("CanChooseFolder"),
  chooseFolder: (title = "") => call("ChooseFolder", title),
  scanChatExport: (dir) => call("ScanChatExport", dir),
  estimateChatImport: (dir, policy) => call("EstimateChatImport", dir, policy),
  importChatExport: (guildID, dir, policy) => call("ImportChatExport", guildID, dir, policy),
  chronicleImportStatus: (jobID) => call("ChronicleImportStatus", jobID),
  setRetention: (guildID, channelID, seconds) => call("SetRetention", guildID, channelID, seconds),
  guildDoor: (guildID) => call("GuildDoor", guildID),
  setGuildDoor: (guildID, door) => call("SetGuildDoor", guildID, door),
  doorTakeAdmitFromRoles: (guildID) => call("DoorTakeAdmitFromRoles", guildID),
  doorOriginalGone: () => call("DoorOriginalGone"),
  takeJoinCode: () => call("TakeJoinCode"),
  personalInviteDismiss: (guildID, iid) => call("PersonalInviteDismiss", guildID, iid),
  guildRetention: (guildID) => call("GuildRetention", guildID),
  unmuteMember: (guildID, fingerprint) => call("UnmuteMember", guildID, fingerprint),
  bans: (guildID) => call("Bans", guildID),
  // governanceLog resolves to { entries, total }. Entries are newest first,
  // paged by position in the canonical replay order (offset counts back from the
  // newest), because that order is the one every peer agrees on and the `at`
  // timestamps are author clocks that can disagree. Each entry carries
  // `verified` (the signature checks out here, on this machine) and `applied`
  // (the replay was willing to act on it) — they are different questions and the
  // panel must not conflate them.
  governanceLog: (guildID, offset, limit) => call("GovernanceLog", guildID, offset, limit),
  // inbox resolves to { entries, readAt, unread }. Entries are newest first,
  // across every guild and DM, paged with beforeNano (0 = newest).
  //
  // `words` is this device's alert-word list, passed in on every call. It is
  // deliberately NOT stored in the core: the words live in this device's own
  // settings, the matching happens where the messages already are, and nothing
  // writes them to a disk or a wire. That is the whole privacy argument for the
  // feature, so do not "tidy" it into backend state.
  inbox: (words, beforeNano = 0, limit = 50, unreadOnly = false) =>
    call("Inbox", words, beforeNano, limit, unreadOnly),
  markInboxRead: (atMs) => call("MarkInboxRead", atMs),
  contacts: () => call("Contacts"),
  // clientID rides along so the node can bound the call by this page's own
  // /events stream: when the tab is gone the heartbeat stops, whether or not
  // the goodbye in leaveVoiceOnUnload ever got out. See voicelife.go.
  //
  // Withheld on the native shell, for the same reason the goodbye is: there the
  // core outlives the webview on purpose. Android destroys the Activity while
  // the microphone foreground service keeps the call running, so that stream
  // ending means the screen went off, not that anybody hung up.
  //
  // take moves a call another page of this node holds to this one; without
  // it the core refuses that with the code "held-elsewhere".
  joinVoice: (channelID, take = false) => call("JoinVoice", channelID, seatID(), take),
  leaveVoice: (channelID, reason = "") => call("LeaveVoice", channelID, reason, seatID()),
  // Ask this account's other devices to hand over a call this one is taking
  // ("Switch here"): the one in it leaves (app/calltake.go).
  takeCall: (channelID) => call("TakeCall", channelID),
  // The call this node holds for another open window, or "" (voicelife.go).
  voiceHeldElsewhere: () => call("VoiceHeldElsewhere", seatID()),
  // Which page holds each call this node is in: {seats: {channelId: clientId}}.
  voiceSeats: () => call("VoiceSeats"),
  // This page is still here, every few seconds while it holds a call. The
  // answer is the rooms it still holds; a page that stops beating for about
  // fifteen seconds (frozen, discarded) loses its call. See voicelife.go.
  // It also says how many media connections the page has in that call, which
  // the node puts in its presence: what tells a node with a page behind it
  // from one that only sits in the room.
  voiceBeat: (links) => call("VoiceBeat", seatID(), links),
  // Who the node has heard in every voice room lately, for a page that has
  // just loaded (bridge/voiceseen.go).
  voiceRosters: () => call("VoiceRosters"),
  // Names this run of the core; it changes when the core restarts in place.
  bootId: () => call("BootID"),
  relaySignal: (toPeerID, data) => call("RelaySignal", toPeerID, data),
  // Peeks (lib/peekroom.svelte.js, app/voicepeek.go). peekVoice starts or
  // renews this node's peek at a room and must be called again within five
  // seconds; the room's peek signals go to this page.
  peekVoice: (channelID) => call("PeekVoice", channelID, seatID()),
  unpeekVoice: (channelID) => call("UnpeekVoice", channelID, seatID()),
  // What this page shares for peeks in its call ("s", "c", "sc", "") and the
  // fingerprints it is serving, for the room's heartbeat.
  setVoicePeekState: (channelID, live, eyes) => call("SetVoicePeekState", channelID, live, eyes),
  callIceServers: () => call("CallIceServers"),
  // One more ICE server for the connection to peerID: a member's own call
  // media relay, reached through the libp2p connection. null when there is none.
  callRelayFor: (channelID, peerID) => call("CallRelayFor", channelID, peerID),
  messageVersions: (channelID, messageID) => call("MessageVersions", channelID, messageID),
  revealDeleted: (channelID, messageID) => call("RevealDeleted", channelID, messageID),
  sendTyping: (channelID) => call("SendTyping", channelID),
  stopTyping: (channelID) => call("StopTyping", channelID),
  // birthday ("MM-DD" — never a year) rides at the END of the positional list.
  // Leave it undefined to keep the stored value: the bridge reads the short
  // arity as "don't touch", so callers patching other fields can't silently
  // wipe it (the games-wipe lesson). Pass "" to actually clear it.
  setProfile: (name, status, emoji, color, avatar, banner = "", presence = "", bio = "", color2 = "", frame = "", effect = "", style = "", birthday) =>
    birthday === undefined
      ? call("SetProfile", name, status, emoji, color, avatar, banner, presence, bio, color2, frame, effect, style)
      : call("SetProfile", name, status, emoji, color, avatar, banner, presence, bio, color2, frame, effect, style, birthday),
  // Moments: guild-scoped stories, text-on-a-banner scene (no video — see
  // internal/app/story.go). guildIds fans one signed record out to several
  // guilds; preset is EITHER a "preset:<id>" reference OR a whole raster image
  // data URI (png/jpeg/gif/webp, at most 250KB — story.go's scene gate); the
  // caption is at most 300 BYTES (the server counts bytes, not characters).
  // markStorySeen is strictly local — there are no view receipts, nothing
  // leaves this device. deleteStory retracts one of your OWN stories
  // everywhere it was posted.
  postStory: (guildIds, preset, caption) => call("PostStory", guildIds, preset, caption),
  guildStories: (guildID) => call("GuildStories", guildID),
  markStorySeen: (storyID) => call("MarkStorySeen", storyID),
  deleteStory: (storyID) => call("DeleteStory", storyID),
  verifyFingerprint: (fingerprint) => call("VerifyFingerprint", fingerprint),
  pinMessage: (channelID, messageID, sendId = actionId()) => call("PinMessage", channelID, messageID, sendId),
  // Channel panels (docs/CHANNEL-PANELS.md). Items and settings go as JSON
  // text; no revision ever comes back from the page.
  channelPanels: (channelID) => call("ChannelPanels", channelID),
  dashboardPanels: (channelID) => call("DashboardPanels", channelID),
  panel: (channelID, panelID) => call("Panel", channelID, panelID),
  panelCreate: (channelID, title) => call("PanelCreate", channelID, title),
  panelConfigure: (channelID, panelID, settings) => call("PanelConfigure", channelID, panelID, JSON.stringify(settings)),
  panelAddItem: (channelID, panelID, item) => call("PanelAddItem", channelID, panelID, JSON.stringify(item)),
  panelUpdateItem: (channelID, panelID, slot, item) => call("PanelUpdateItem", channelID, panelID, slot, JSON.stringify(item)),
  panelPush: (channelID, panelID, slot, kind, data) => call("PanelPush", channelID, panelID, slot, kind, JSON.stringify(data)),
  panelRemoveItem: (channelID, panelID, author, slot) => call("PanelRemoveItem", channelID, panelID, author, slot),
  panelItemVersions: (channelID, panelID, author, slot) => call("PanelItemVersions", channelID, panelID, author, slot),
  searchMessages: (query, from = "", inChannel = "") =>
    call("SearchMessages", query, from, inChannel),
  // The archive is a separate store and a separate pass — see SearchChronicle.
  searchChronicle: (guildID, query) => call("SearchChronicle", guildID, query),
  // Brings up to n archive pages this device lacks (one is usual): "search the
  // rest" in the search panel, a page a call so it can show progress and stop.
  chronicleFetchPages: (guildID, n = 1) => call("ChronicleFetchPages", guildID, n),
  // The archived messages the source had pinned in this channel, newest first.
  chroniclePins: (guildID, channelID) => call("ChroniclePins", guildID, channelID),
  // Archive links (docs/MIGRATION-DISCORD.md 2): a member claims an archived
  // author, the owner confirms by hand, and every member sees the link with
  // the basis he recorded.
  searchChronicleFrom: (guildID, query, fromMe) => call("SearchChronicleFrom", guildID, query, !!fromMe),
  chronicleAuthors: (guildID, query = "", limit = 200) => call("ChronicleAuthors", guildID, query, limit),
  // Each archived author's message count and span, over the pages this
  // device holds; complete says whether that is all of them.
  chronicleAuthorStats: (guildID) => call("ChronicleAuthorStats", guildID),
  chronicleLinks: (guildID) => call("ChronicleLinks", guildID),
  chronicleLinkClaim: (guildID, chronicleID, author, discordName) =>
    call("ChronicleLinkClaim", guildID, chronicleID, author, discordName),
  chronicleLinkMine: (guildID) => call("ChronicleLinkMine", guildID),
  chronicleLinkWithdraw: (guildID, claimID) => call("ChronicleLinkWithdraw", guildID, claimID),
  personalInvites: () => call("PersonalInvites"),
  personalInviteAccept: (guildID, iid) => call("PersonalInviteAccept", guildID, iid),
  personalInviteDecline: (guildID, iid) => call("PersonalInviteDecline", guildID, iid),
  chronicleLinkQueue: (guildID) => call("ChronicleLinkQueue", guildID),
  // A claim is named by its member's fingerprint and its id together.
  chronicleLinkConfirm: (guildID, member, claimID, basis, pastedText = "", messageLink = "") =>
    call("ChronicleLinkConfirm", guildID, member, claimID, basis, pastedText, messageLink),
  chronicleLinkDecline: (guildID, member, claimID) => call("ChronicleLinkDecline", guildID, member, claimID),
  chronicleLinkRemove: (guildID, author) => call("ChronicleLinkRemove", guildID, author),
  // People and the register (MIGRATION-DISCORD 2.18).
  chroniclePeople: (guildID) => call("ChroniclePeople", guildID),
  chroniclePortraits: (guildID, authors) => call("ChroniclePortraits", guildID, authors),
  // Personal links the owner hands out himself (PERSONAL-INVITES 13).
  invitesMintFor: (guildID, author) => call("InvitesMintFor", guildID, [author]),
  invitesMintAll: (guildID) => call("InvitesMintAll", guildID),
  invitesWhyNot: (guildID, author) => call("InvitesWhyNot", guildID, author),
  invitesNewLink: (guildID, author, unlink) => call("InvitesNewLink", guildID, author, !!unlink),
  invitesRevoke: (guildID, iid, remove) => call("InvitesRevoke", guildID, iid, !!remove),
  invitesConfirmCode: (guildID, iid, member, code) => call("InvitesConfirmCode", guildID, iid, member, code),
  chronicleNameHistory: (guildID, author) => call("ChronicleNameHistory", guildID, author),
  chronicleRegisterCheck: (guildID) => call("ChronicleRegisterCheck", guildID),
  chronicleClosedNames: (guildID) => call("ChronicleClosedNames", guildID),
  chronicleCustodyHold: (guildID, authors) => call("ChronicleCustodyHold", guildID, authors),
  chronicleMyOffers: (guildID) => call("ChronicleMyOffers", guildID),
  chronicleOfferAccept: (guildID, pid) => call("ChronicleOfferAccept", guildID, pid),
  chronicleOfferDecline: (guildID, pid) => call("ChronicleOfferDecline", guildID, pid),
  chronicleOwnerOffers: (guildID) => call("ChronicleOwnerOffers", guildID),
  chronicleOfferGive: (guildID, author, member) => call("ChronicleOfferGive", guildID, author, member),
  chronicleOfferInvite: (guildID, author) => call("ChronicleOfferInvite", guildID, author),
  chronicleOfferTakeBack: (guildID, author) => call("ChronicleOfferTakeBack", guildID, author),
  chronicleOfferMove: (guildID, author, member) => call("ChronicleOfferMove", guildID, author, member),
  chronicleOfferRestore: (guildID, author) => call("ChronicleOfferRestore", guildID, author),
  chronicleCustodyRelease: (guildID, authors) => call("ChronicleCustodyRelease", guildID, authors),
  chronicleCustodyMode: (guildID, mode) => call("ChronicleCustodyMode", guildID, mode),
  // Links one asker and declines the others, in one edition.
  chronicleLinkPick: (guildID, member, claimID, basis, pastedText = "", messageLink = "") =>
    call("ChronicleLinkPick", guildID, member, claimID, basis, pastedText, messageLink),
  chronicleLinkCheckedBatch: (guildID) => call("ChronicleLinkCheckedBatch", guildID),
  chronicleLinkSettle: (guildID) => call("ChronicleLinkSettle", guildID),
  chronicleLinkReconsent: (guildID, author) => call("ChronicleLinkReconsent", guildID, author),
  // The mirror's authors (docs/DISCORD-BRIDGE.md 8.5, 15).
  mirrorAuthors: (guildID) => call("MirrorAuthors", guildID),
  nameClash: (guildID, fingerprint, name) => call("NameClash", guildID, fingerprint, name),
  profileNameClash: (name) => call("ProfileNameClash", name),
  mirrorAuthorsApply: (guildID) => call("MirrorAuthorsApply", guildID),
  mirrorRehome: (guildID, apply) => call("MirrorRehome", guildID, !!apply),
  // Slice 3: Use this name and picture, confirmed before and after; no Undo.
  chronicleLinkAttachPictures: (guildID) => call("ChronicleLinkAttachPictures", guildID),
  chronicleLinkLookPreview: (guildID, author) => call("ChronicleLinkLookPreview", guildID, author),
  // pictureHash is the preview's: the core refuses a picture other than the one shown.
  // This device's past profile pictures; they never leave it.
  pastPictures: () => call("PastPictures"),
  usePastPicture: (id) => call("UsePastPicture", id),
  forgetPastPicture: (id) => call("ForgetPastPicture", id),
  chronicleLocateExport: (guildID, dir) => call("ChronicleLocateExport", guildID, dir),
  chronicleLocatedExport: (guildID) => call("ChronicleLocatedExport", guildID),
  chronicleExportAdopt: (guildID) => call("ChronicleExportAdopt", guildID),
};

// Shared SSE connection for the browser transport. EventSource can't set
// headers, so the mobile token rides a query parameter instead.
//
// Every subscription is kept in `streamListeners` as well as on the live
// EventSource, so the stream can be replaced wholesale (reopenEvents) without
// any subscriber noticing. That replacement is the cure for a phone: iOS
// freezes a page that is not on screen, and the socket under its EventSource
// dies with it, often without an `error`. Back on screen the EventSource still
// says OPEN and simply never hears anything again, so the chat stays exactly
// as it was when the user left. Nothing on the wire can tell this page so; the
// page has to notice it was away (lib/resume.js) and redial.
let eventSource = null;
let streamOpens = 0;
const streamListeners = new Map(); // event name -> Set of listeners
const reopenWatchers = new Set();
const firstOpenWatchers = new Set();

function sse() {
  if (!eventSource) {
    const url = eventsURL();
    if (!url) return { addEventListener() {}, removeEventListener() {}, close() {}, readyState: 2 };
    const es = new EventSource(url);
    eventSource = es;
    for (const [name, set] of streamListeners) for (const l of set) es.addEventListener(name, l);
    // An EventSource redials on its own after a dropped connection, and the
    // backend enters a reconnecting client into the visibility vote as
    // VISIBLE — the fail-safe direction, since being wrong there only costs a
    // node that stays eager slightly too long. Correct it straight away if
    // this page is in fact hidden; a visible page needs no call, because
    // visible is already what the backend assumed.
    es.addEventListener("open", () => {
      if (es !== eventSource) return;
      reportTransport(true);
      if (typeof document !== "undefined" && document.hidden) {
        call("SetClientVisible", clientID, false).catch(() => {});
      }
      // Any open after the first is a stream that was down for a while, and
      // the backend does not replay what it said meanwhile: whatever arrived
      // in that gap reached this page only if someone fetches it.
      if (streamOpens++ > 0) for (const cb of [...reopenWatchers]) cb();
      // The first open has a gap of its own: the page fetched what it shows
      // before it dialled the stream (onStreamFirstOpen).
      else for (const cb of [...firstOpenWatchers]) cb();
    });
    // EventSource redials on its own schedule; `error` fires on every failed
    // attempt, so this is also the heartbeat that keeps the bar up while the
    // core is down, and `open` above is what takes it away again.
    es.addEventListener("error", () => {
      if (es !== eventSource) return;
      reportTransport(false);
      // An EventSource left to itself redials with the key in its address:
      // to whatever binds the port next, if the core is gone. Hold the key
      // and let proveCore decide when to dial again.
      if (holdKey()) return;
      // ...except when it gives up. An EventSource redials only after a
      // dropped or refused connection; an HTTP error answer (a proxy's 502
      // while the core restarts, a 503 from a core still starting) closes it
      // for good, and the page carried on with a stream that would never
      // speak again: sends went out, nothing came in, and only a reload
      // brought the chat back. A closed stream is redialled here, with
      // backoff, and its `open` is a reopen like any other (a new core run
      // reloads the page; anything else catches up).
      if (es.readyState === 2) redialSoon();
    });
  }
  return eventSource;
}

// ---- the key is not sent to whatever answers next ----
//
// While the core is down, anything on this machine may bind its port, and a
// tab that kept retrying with its bearer key would hand the key to whatever
// answered first: full access to the account, mnemonic included. So once a
// connection fails, the tab holds its key: the event stream is closed rather
// than left to redial with the key in its address, calls wait, and the page
// asks the port a key-less question instead, POST /hello with a fresh random
// nonce. Only a server holding the same key can answer it with
// HMAC-SHA256(key, label || nonce) (internal/httpapi/hello.go). When the
// answer checks out the key goes out again and the stream is redialled; an
// answer that does not is a core with another key, or not a core at all, and
// either way it is the stale-key path below, which never sends the key.
let keyHeld = false;
let provenWaiters = [];
const HELLO_LABEL = "concord-hello-v1\0";
const canHoldKey = () => keyCanGoStale() && hasKey() && !keyGone && !!globalThis.crypto?.subtle;
function holdKey() {
  if (keyHeld) return true;
  if (!canHoldKey()) return false;
  heldAt = performance.now();
  keyHeld = true;
  clearTimeout(redialTimer);
  redialTimer = null;
  const es = eventSource;
  eventSource = null;
  es?.close();
  proveCore();
  return true;
}
// A page being reloaded sees its event stream fail while it is still
// visible, before pagehide, so the key is held by the time it sends its
// goodbye (leaveVoiceOnUnload); refused, the other side of a 1:1 heard
// nothing and the reloaded page rang instead of offering Rejoin. So that one
// keepalive request may still carry the key within HOLD_GRACE of the hold
// starting (goodbyeMayGo). That is the window for the reviewer to weigh: a
// process that takes the port within 1.5 s of the core going, while the page
// is being closed in a call, is sent the key. Nothing else is: calls, the
// stream and lazy code wait from the first moment, as before.
const HOLD_GRACE = 1500;
let heldAt = 0;
// keyProof resolves true once the port has proved it holds the key, false
// once it has been shown not to; at once when the key is not held.
function keyProof() {
  if (keyGone) return Promise.resolve(false);
  if (!keyHeld) return Promise.resolve(true);
  return new Promise((resolve) => provenWaiters.push(resolve));
}
const hex = (buf) => [...new Uint8Array(buf)].map((b) => b.toString(16).padStart(2, "0")).join("");
// helloAnswer asks the port POST /hello: "ours" when the answer proves the
// key, "other" when something answered without proving it, "none" when it
// declined to offer a proof (404: a core whose pinned key is too short for
// /hello, internal/httpapi/hello.go), "down" when nothing answered (or a
// proxy said the core is not there yet).
async function helloAnswer(signal) {
  const nonce = hex(crypto.getRandomValues(new Uint8Array(24)));
  let r;
  try {
    r = await fetch(`${apiBase}/hello`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ nonce }),
      cache: "no-store",
      signal,
    });
  } catch {
    return "down";
  }
  if (r.status === 502 || r.status === 503 || r.status === 504) return "down"; // a proxy over a core still starting
  if (r.status === 404) return "none";
  let proof = "";
  try {
    proof = (await r.json())?.proof || "";
  } catch {
    if (signal?.aborted) return "down"; // the answer was too slow, not wrong
    /* not a core */
  }
  if (!globalThis.crypto?.subtle) return "other";
  return proof === (await helloProof(nonce)) ? "ours" : "other";
}
async function proveCore() {
  let wait = 500;
  for (;;) {
    const a = await helloAnswer();
    if (a === "ours") break;
    // "down" and "none" (no proof offered) wait; only a wrong proof is final.
    if (a === "other") {
      staleKey();
      return;
    }
    await new Promise((r) => setTimeout(r, wait));
    wait = Math.min(wait * 2, 4000);
  }
  keyHeld = false;
  probeMisses = 0;
  const w = provenWaiters;
  provenWaiters = [];
  for (const resolve of w) resolve(true);
  sse(); // its `open` takes the bar away and is a reopen like any other
}

// ---- a key that stopped working ----
//
// A browser tab holds the core's bearer key (main.js). A core started again
// without a pinned key makes a new one, and every tab still open then gets
// 401 on /rpc and an /events stream that closes at once: before this, the
// stream was redialled for ever under the reconnecting bar, and only a
// reload rescued the tab, if a launch had stored a fresh key meanwhile.
//
// So a 401 is not "the network is down". If another tab (the window the
// launcher opened) has already stored a newer key, this tab reloads onto it.
// If not, it stops dialling and says plainly what happened, and it comes back
// by itself the moment a newer key lands in storage. The native shells get
// their key from the shell, not from storage, and are left alone.
let keyGone = false;
const keyCanGoStale = () => !isNativeShell() && !apiBase && typeof window !== "undefined";
function staleKey() {
  if (keyGone) return;
  const newer = storedKey();
  if (newer && !isOurKey(newer)) {
    keyGone = true;
    location.reload();
    return;
  }
  keyGone = true;
  const w = provenWaiters;
  provenWaiters = [];
  for (const resolve of w) resolve(false);
  clearTimeout(redialTimer);
  redialTimer = null;
  const es = eventSource;
  eventSource = null;
  es?.close();
  reportTransport(true); // not a connection problem: the bar goes
  onNewerKey(() => location.reload());
  showKeyChanged(document); // a static import: lazy code is refused from here on
}
// Whether a closed stream was closed for its key: one cheap call that needs
// no session, only the key.
async function streamRefused() {
  if (!keyCanGoStale()) return false;
  try {
    const r = await keyFetch("/rpc", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ method: "BootID", args: [] }),
    });
    return r.status === 401;
  } catch {
    return false;
  }
}

let redialTimer = null;
let redialDelay = 0;
function redialSoon() {
  if (redialTimer || keyGone) return;
  redialDelay = Math.min(redialDelay ? redialDelay * 2 : 1000, 15000);
  redialTimer = setTimeout(async () => {
    redialTimer = null;
    if (!eventSource || eventSource.readyState !== 2) return;
    if (await streamRefused()) return staleKey();
    if (!eventSource || eventSource.readyState !== 2 || keyGone) return;
    const old = eventSource;
    eventSource = null;
    const es = sse();
    old.close();
    es.addEventListener("open", () => (redialDelay = 0), { once: true });
  }, redialDelay);
}

// onStreamReopen calls cb every time the event stream comes back after the
// first connect: the moment to fetch what was said while it was down.
export function onStreamReopen(cb) {
  reopenWatchers.add(cb);
  return () => reopenWatchers.delete(cb);
}

// onStreamFirstOpen calls cb when this page's event stream opens for the
// first time. A page loads what it shows (the open channel, the rail) and only
// then subscribes, which dials the stream; whatever happened between the two
// fetches and the open was said to no stream at all.
export function onStreamFirstOpen(cb) {
  firstOpenWatchers.add(cb);
  return () => firstOpenWatchers.delete(cb);
}

// reopenEvents drops the event stream and dials a fresh one, whatever state
// the old one claims to be in. Its `open` fires onStreamReopen. No-op where
// events do not ride SSE (the desktop shell) or nothing has subscribed yet.
export function reopenEvents() {
  if (!eventSource) return;
  const old = eventSource;
  eventSource = null;
  sse(); // the new stream is up before the old one is let go: the backend
  // counts this page's streams, and it is never at zero in between
  old.close();
}

// on subscribes to a backend event and returns an unsubscribe function.
// The desktop app streams events over the Wails runtime (window.runtime, which
// is injected even when the Go method bindings aren't); the browser build uses
// SSE. We probe window.runtime directly rather than via isWails() because the
// desktop build ships without the window.go.* bindings (RPC goes over HTTP).
export function on(event, handler) {
  const rt = typeof window !== "undefined" ? window.runtime : null;
  if (rt && typeof rt.EventsOn === "function") return rt.EventsOn(event, handler);
  const listener = (e) => {
    let data = null;
    try {
      data = e.data ? JSON.parse(e.data) : null;
    } catch {
      data = null;
    }
    handler(data);
  };
  if (!streamListeners.has(event)) streamListeners.set(event, new Set());
  streamListeners.get(event).add(listener);
  if (!keyHeld) sse().addEventListener(event, listener);
  return () => {
    streamListeners.get(event)?.delete(listener);
    eventSource?.removeEventListener(event, listener);
  };
}

// ---- the key's one door ----
//
// Every request that carries the key is made here and nowhere else in the
// frontend (keydoor.test.mjs fails the build otherwise): the Authorization
// header, the event stream's ?token=, and the stored copy. While the key is
// held (holdKey) nothing leaves with it until /hello has proved that what
// answers on the port holds the key too, and once the port has been shown
// not to hold it (staleKey) nothing leaves with it at all. The same rule
// gates the page's lazy code (lib/lazygate.js): a chunk fetched from
// whatever holds the port would run inside this page, next to the key.
const KEY_STORE = "concord.apiToken";
// The stored key is on page storage's device allowlist (lib/pagestore.js):
// a bearer token the page only ever sends back to the core, never interprets.
allowDeviceKey(KEY_STORE, (v) => /^[A-Za-z0-9._~-]{1,256}$/.test(v));

function keyRefusedError() {
  const err = offlineError();
  err.keyRefused = true;
  return err;
}

// keyMayGo: whether a request may carry the key this instant.
const keyMayGo = () => !keyHeld && !keyGone;
const hasKey = () => apiToken !== "";
const isOurKey = (k) => k === apiToken;

// keyHeaders resolves to the headers that carry the key, waiting while it is
// held, and rejects (keyRefused) once the port has been shown not to hold it.
export async function keyHeaders() {
  for (;;) {
    if (keyMayGo()) return keyAuthNow(keyMayGo());
    if (!(await keyProof())) throw keyRefusedError();
  }
}
// goodbyeMayGo: keyMayGo, or a hold younger than HOLD_GRACE (see heldAt).
const goodbyeMayGo = () => keyMayGo() || (keyHeld && !keyGone && performance.now() - heldAt < HOLD_GRACE);
// keyAuthNow: the header that carries the key, given that it may go (always
// called as keyAuthNow(keyMayGo()) or, for the goodbye, goodbyeMayGo()).
const keyAuthNow = (may) => (may && apiToken ? { Authorization: `Bearer ${apiToken}` } : {});

// uploadFetch is fetch(url, req) for a body worth watching: fetch cannot say
// how much of a request has gone out, XMLHttpRequest can. Only what call()
// reads of a Response is answered. Like fetch, it rejects only when nothing
// answered.
function uploadFetch(url, { method, headers, body, signal }, onUpload) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) return reject(new TypeError("Failed to fetch"));
    const xhr = new XMLHttpRequest();
    xhr.open(method, url);
    for (const [k, v] of Object.entries(headers || {})) xhr.setRequestHeader(k, v);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && e.total > 0) onUpload(e.loaded / e.total);
    };
    xhr.onload = () =>
      resolve({
        ok: xhr.status >= 200 && xhr.status < 300,
        status: xhr.status,
        json: async () => JSON.parse(xhr.responseText),
      });
    xhr.onerror = xhr.onabort = () => reject(new TypeError("Failed to fetch"));
    // Ending it saves the rest of the upload. Once all of it has gone there is
    // nothing to save, and the answer names what the core made of it.
    let gone = false;
    xhr.upload.onload = () => (gone = true);
    signal?.addEventListener("abort", () => gone || xhr.abort(), { once: true });
    xhr.send(body);
  });
}

// keyFetch is fetch(apiBase + path) with the key. When the key may go, the
// request starts in this same turn: a page going away (a keepalive goodbye
// from pagehide) is gone before a later microtask would send it. While the
// key is held it waits, except a keepalive request, which is refused.
function keyFetch(path, { onUpload = null, signal, ...init } = {}) {
  const send = (auth) => {
    const req = { ...init, headers: { ...init.headers, ...auth } };
    if (onUpload && typeof XMLHttpRequest === "function") return uploadFetch(`${apiBase}${path}`, { ...req, signal }, onUpload);
    return fetch(`${apiBase}${path}`, req);
  };
  if (keyMayGo()) return send(keyAuthNow(keyMayGo()));
  if (init.keepalive) return goodbyeMayGo() ? send(keyAuthNow(goodbyeMayGo())) : Promise.reject(keyRefusedError());
  return keyHeaders().then(send);
}

// eventsURL is the event stream's address with the key in it (EventSource
// cannot set headers), or "" while the key may not go.
function eventsURL() {
  if (!keyMayGo()) return "";
  const qs = new URLSearchParams();
  if (apiToken) qs.set("token", apiToken);
  qs.set("client", clientID);
  return `${apiBase}/events?${qs}`;
}

async function helloProof(nonce) {
  const key = await crypto.subtle.importKey("raw", new TextEncoder().encode(apiToken), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  return hex(await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(HELLO_LABEL + nonce)));
}

// The browser build keeps its key in this origin's storage (main.js).
export function storedKey() {
  try {
    return localStorage.getItem(KEY_STORE) || "";
  } catch {
    return "";
  }
}
export function storeKey(key) {
  if (key) localStorage.setItem(KEY_STORE, key);
  else localStorage.removeItem(KEY_STORE);
}
function onNewerKey(cb) {
  window.addEventListener("storage", (e) => {
    if (e.key === KEY_STORE && e.newValue && !isOurKey(e.newValue)) cb();
  });
}

setLazyGate(() => (keyMayGo() ? null : keyProof().then((ok) => {
  if (!ok) throw new Error("lazy code refused: the port does not hold this page's key");
})));
