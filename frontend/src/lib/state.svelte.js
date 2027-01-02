// state.svelte.js — Concord's shared UI state (Svelte 5 runes) and the actions
// that mutate it. Components import { S, ... } and read/mutate S's properties;
// api.js stays the only transport layer underneath.
import { gridShown, setTimeline } from "./dashview.svelte.js";
import { insets } from "./kbinset.js";
import { PHONE_QUERY } from "./phonequery.js";
import { releasePhonePick } from "./phonepick.js";
import { tick, untrack } from "svelte";
import { buildForward, canJump } from "./forward.js";
import { closeGuildSwitcher } from "./guildswitch.svelte.js";
import { MOM } from "./momentsunseen.svelte.js";
import { api, clientID, on, onStreamFirstOpen, onStreamReopen, onTransportHealth, probeCore, seatID } from "./api.js";
import { authorName } from "./mirror.js";
import { closedMeetings } from "./meetinglife.js";
import { notify, retract, wantsPermissionPrompt, trayPosts, asksLazily, sendNativePolicy } from "./notify.js";
import { createPolicySync } from "./nativepolicy.js";
import { draftIn, noteDraft } from "./drafts.svelte.js";
import { mentionsSelf } from "./mention.js";
import { clampAccent, resolveAccent } from "./guildaccent.js";
import { matchedWord as matchedAlertWord, normalize as normalizeAlertWords } from "./alertwords.js";
import {
  awayLongEnough,
  guildLastSeen,
  buildDigest,
  worthShowing,
  digestKeys,
  allVisited,
  applyCleared,
  pruneCleared,
} from "./digest.js";
import {
  playVoiceJoin,
  playVoiceLeave,
  playMention,
  playDM,
  playMessage,
  playSfxTrigger,
  playNope,
  playDone,
  playArrive,
  playMuteOn,
  playMuteOff,
  playDeafenOn,
  playDeafenOff,
  playShareStart,
  playCallDropped,
} from "./sounds.js";

// Per-sender soundboard rate limit (last accepted press, ms). Module-local:
// nothing else needs to react to it.
const sfxLast = {};
// The received-message sound's gate (lib/notifs.js chimeGate).
const chimeGateState = {};
import { micReason } from "./devices.js";
import { PERM, has } from "./perms.js";
import { plur } from "./plural.js";
import { fmtCount, archiveEndsEarly } from "./chronicle.js";
import { confirmedForMe, linkedFace, liveNoticeSeed, LIVE_NOTICE_KEY } from "./chronlink.js";
import { hash32 } from "./hash32.js";
import { raisedFor } from "./syncflag.js";
import { keepStable } from "./stable.js";
export { humanError, slowModeWait, SLOW_MODE_ERR } from "./errors.js";
import { humanError } from "./errors.js";
import { isGameToken } from "./games.js";
import { plainSnippet } from "./snippet.js";
import { typistsAfter } from "./typing.js";
import { landsOnWelcome } from "./firstrun.js";
import { isPersonDM, listedNotesCopy } from "./notes.js";
import { momentsPlaylist } from "./moments.js";
import { insertBySent, compareSent } from "./feedorder.js";
import { forgetAttachments } from "./attachments.js";
import { createFeedCache, reconcileFeed } from "./feedcache.js";
import { dropMessage, withHidden, HIDE_TITLE, HIDE_BODY } from "./hidden.js";
import { formatClock } from "./clockfmt.js";
import { localeFor, setEasternDigits } from "./numerals.js";
import { watchReceipts } from "./receipts.svelte.js";
import { isBlankText } from "./compose.js";
import { arrange, canPin, movePin, chatIdOf, isArchived, isGuildArchived, guildKinds, unsetLevel } from "./chatlist.js";
import { pinnedChannels, canPinChannel, movePinned } from "./channelpins.js";
import { isReading, readThrough, attention, addressedToYou, mergeUnreadChunk } from "./readstate.js";
import {
  step as callStep,
  isRinging,
  declineBlob,
  parseDecline,
  callPreview,
  sharersOf,
  ghostsToReap,
  ownDeviceHolds,
  ownDevicePlacedCall,
  callerOf,
  oneDevicePerPerson,
  lingeringDevices,
  FAILED_DROP_MS,
  shunDelay,
} from "./callflow.js";
import { startCallClock } from "./calltimer.svelte.js";
import {
  LEVELS as NOTIF_LEVELS,
  normalize as normalizeNotifs,
  migrateMutes,
  resolve as resolveNotif,
  setChannel as setChannelNotif,
  setGuild as setGuildNotif,
  setDefault as setDefaultNotif,
  directPick,
  muteTap,
  wantsAlert,
  chimeFor,
  chimeGate,
  showsBadge,
} from "./notifs.js";
import { reducedMotion, motionMode, onOsMotionChange } from "./motion.js";
import { armFx } from "./fxtoken.js";
import { customEmojiTable } from "./customemoji.js";
import { own, put } from "./lookup.js";
import {
  onPeekSignal,
  notePeekPresence,
  notePeekJoin,
  notePeekLeave,
  peekOnLock,
  syncPeekState,
} from "./peekroom.js";
import { ANIMATED_PACKS, groundOf, migratePrefs, packIdOrDefault } from "./packs.js";
import { applySpeakRing } from "./speakring.js";
import { runBackfill } from "./coverbackfill.js";
import { mentionTable } from "./nameguard.js";
import { repeatOf } from "./toastrepeat.js";
import {
  acct,
  onAccountOpen,
  onAccountChange,
  onRefused,
  onStoreFull,
  openAccountStore,
  closeAccountStore,
  applyRemoteValues,
  applyRemoteSnapshot,
  DEVICE_LOCAL,
} from "./pagestore.js";

// The account's prefs are sealed in the core and arrive at unlock
// (adoptAccountValues below). Until then the page wears the look the last
// session left on this device (rememberLook): theme, pack, density, motion,
// shape, font and scale, each one of a fixed set of words or a number.
const LOOK = { theme: "theme", themePack: "pack", density: "density", motion: "motion", shape: "shape", font: "font", uiScale: "scale" };
function deviceLook() {
  const out = {};
  for (const [pref, k] of Object.entries(LOOK)) {
    try {
      const v = localStorage.getItem(`concord.look.${k}`);
      if (v != null && DEVICE_LOCAL[`concord.look.${k}`](v)) out[pref] = pref === "uiScale" ? Number(v) : v;
    } catch {
      /* storage blocked: the default look */
    }
  }
  return out;
}
function rememberLook() {
  for (const [pref, k] of Object.entries(LOOK)) {
    const key = `concord.look.${k}`;
    const v = S.prefs[pref];
    try {
      if (v != null && v !== "" && DEVICE_LOCAL[key](String(v))) localStorage.setItem(`concord.look.${k}`, String(v));
      else localStorage.removeItem(`concord.look.${k}`);
    } catch {
      /* storage blocked: the login screen keeps the default look */
    }
  }
}
const BOOT_PREFS = migratePrefs(deviceLook());

// pinvWaitTick: bumped when a personal invite starts waiting for its host,
// so the channel list reads the waiting invites at once (ChannelList.svelte).
export const pinvWaitTick = $state({ n: 0 });

// pinvAnswered: personal invites answered on this page, by iid. The consent
// sheet marks one as it is answered, so its nudge goes with the sheet rather
// than with the next read of the invites (ChannelList.svelte).
export const pinvAnswered = $state({});

export const S = $state({
  ready: false,
  identity: { peerId: "", fingerprint: "", displayName: "" },
  displayName: "",
  guilds: [],
  activeGuildId: "",
  // The guild the side chrome still shows for the one frame of a guild switch
  // in which the feed paints first; "" the rest of the time (chromeGuildId).
  chromeHold: "",
  activeChannelId: "",
  messages: [], // the active channel's messages, oldest first
  // Messages this device has handed to the core but has not seen come back.
  // Kept OUT of `messages` on purpose: that array is what the backend says
  // exists, and everything that reads it — dedupe by id, backfill, the trim at
  // MAX_LOADED_ROWS, pin and reply lookups — is entitled to assume every entry
  // is a real stored message with a real id. See lib/outbox.svelte.js.
  outbox: [],
  members: [],
  membersFor: "", // the guild S.members was fetched for: it lags a guild switch
  // Who may read the active channel, when it is restricted:
  // { channelId, fprs: Set } from api.channelMembers, else null (everyone in
  // the guild). channelMembers() below is what a member list reads.
  channelSeers: null,
  roles: [], // active guild's roles (highest position first)
  contacts: [],
  blocked: [], // account fingerprints you've blocked
  // Set when a message has arrived that the user would have been told about if
  // the OS grant existed. Drives the one-line rationale bar in App.svelte; see
  // offerNotifications below for why it is not simply an OS prompt.
  notifyAsk: false,
  // Message IDs this device has been asked to stop drawing (Report -> Hide).
  // Device-local and reversible: the rows stay in the store and in every other
  // copy of the guild, exactly as with a block. Loaded below from localStorage.
  hiddenMessages: [],
  // Bumped when the new-guild setup card latches or retires, so MessageList
  // can hide the empty-channel hero without polling localStorage.
  setupRev: 0,
  // Message requests: DM invites from strangers the backend deliberately has
  // NOT redeemed ([{ from, fromName, code, at }]). Until one is accepted the
  // sender has learned nothing about us — see internal/app/request.go.
  requests: [],
  // Contact requests: people who used one of your contact links
  // (docs/CONTACT-LINKS.md), waiting for Accept. And the aliases you gave
  // people, shown on your screens only.
  contactRequests: [],
  pendingContactCode: "",
  aliases: {},
  // Pinned/archived DMs: { [chatId]: { p, k, pa, a, aa } } from the backend.
  chatPrefs: {},

  replyingTo: null, // message being replied to
  editing: null, // message being edited (Message.svelte owns the draft)
  pickerTarget: null, // "composer" | message object (shared emoji picker)
  // Floating profile card: { fingerprint, rect } where rect is the anchor's
  // viewport box. Opened by hovering/clicking a mention or a member row.
  profilePopover: null,
  modal: null,
  // The chat's picture viewer (FeedViewer.svelte), null when closed:
  // { channelId, messageId, archiveId, frames, at, walk }.
  viewer: null,
  // Panels we drilled through to reach S.modal, so Back can walk out the way
  // it came in (see openPanel/backPanel).
  modalStack: [], // { kind, ... }
  // The join threshold: { title, leaving? } while an event's meeting room is
  // being entered — JoinVeil.svelte renders it above everything, and the
  // joiner lands in the room mid-fade instead of context-jumping.
  joinVeil: null,
  hiddenIds: {}, // message ids hidden with "Delete for me" (id -> true), for reply lines
  toasts: [], // [{ id, kind, text }] — kind: "info" | "success" | "error"
  quickSwitcher: false,
  // Raised by the command palette's "Set status" action; ChannelList consumes
  // it and opens the status popover anchored to the self row.
  statusPopRequest: false,

  // Mobile shell: a coarse pointer or narrow viewport gets the drawer-based
  // MobileShell instead of the desktop 4-column grid. drawerOpen = the left
  // nav drawer (guild rail + channels); membersOpen = the right member sheet.
  isMobile: detectMobile(),
  drawerOpen: false,
  membersOpen: false,
  // The id of a forum post whose panel is playing its exit. Set by closePost();
  // the shells key the fold animation off it. "" the rest of the time.
  postFolding: "",
  // narrow: still the desktop grid, but the chat column has been squeezed by
  // the two side panels until its own toolbars no longer fit. Between the
  // mobile breakpoint and this one the chat column is only ~350–550px wide,
  // which is where the composer's icon row and the header's action row have to
  // fold away instead of eating the content they sit beside.
  narrow: detectNarrow(),
  // cramped: too little room for the member panel beside the chat at all. See
  // detectCramped.
  cramped: detectCramped(),

  // Connectivity for the connection pill: { peers, bootstrapReached,
  // hasBootstrap, outOfSyncGuilds }, refreshed on presence events + a slow poll.
  // null until the first fetch (login).
  netStatus: null,
  // offline: the local core stopped answering. Distinct from having no peers —
  // this is the process behind the window being gone, which every status dot in
  // the app would otherwise keep reporting as fine, because they all render the
  // last thing it said before it died.
  offline: false,

  // feedLoading: a channel switch is fetching history (drives the skeleton —
  // without it the OLD channel's rows linger under the new header).
  feedLoading: false,
  // loadingOlder / feedReachedStart: scroll-up pagination state. The initial
  // load is only the recent window; older rows are paged in on demand.
  loadingOlder: false,
  feedReachedStart: false,
  // historyError: the last history fetch for the open channel failed —
  // { msg, older } where `older` says it was a page of scrollback rather than
  // the channel's first page. A failed first page used to leave an empty feed,
  // which drew the brand-new-channel welcome ("Say hi") over a channel that
  // has history: the reader was told it was empty.
  historyError: null,
  // The imported archive that sits ABOVE live history. `chronicle` is the
  // active guild's index (null when it has none); the rest is the same
  // scroll-up pagination as loadingOlder/feedReachedStart, one channel at a
  // time, and is reset by every channel switch.
  //
  // archiveWaiting is not an error state either: the page above exists, but
  // no member who holds it is connected right now. The feed says so in place
  // and asks again when a member connects (the "presence" event bumps
  // archiveRetry); nothing polls.
  chronicle: null,
  // The active guild's Discord bridge: { policy, status } or null
  // (docs/DISCORD-BRIDGE.md 9.4). Refreshed with the archive.
  bridge: null,
  // The archive's links by author index, the viewer's own claims, and (for
  // the owner) the pending claims to confirm: refreshChronLinks.
  chronLinks: {},
  chronMine: [],
  // Names offered to this account (blind offers, MIGRATION-DISCORD 2.19).
  chronOffers: [],
  chronQueue: [],
  // Names the register closes to this account's request (MIGRATION-DISCORD
  // 2.18), by author index: their cards have nothing to press.
  chronClosed: {},
  chronExpired: [],
  // Each archived author's message count and span, for the old name's card
  // (loadChronStats): { archive, complete, authors: { [index]: { messages,
  // first, last } } }, or null before the first card opens.
  chronStats: null,
  // The one-time line for members linked before links drew the live
  // profile (chronlink.js liveNoticeSeed): the account's note on this device.
  chronLiveNotice: "",
  // How many archive cards are open inline in the feed. While any is, the
  // feed does not re-pin itself to the newest message: a card opened near the
  // bottom grows its row, and the re-pin would push the card's top out of view.
  archiveCardHold: 0,
  // A running chat-export import, and the outcome of the last one. Both live
  // out here rather than inside the wizard because the job is asynchronous and
  // the wizard is closable while it runs: whoever started an import gets the
  // completion toast whether or not the dialog is still on screen.
  chronImport: null,
  chronImportDone: null,
  archiveRows: [],
  archiveLoading: false,
  archiveReachedStart: false,
  archiveWaiting: false,
  archiveRetry: 0,
  // archiveNewerGap: the archive rows on screen are a window opened at a
  // point in the middle (jumpToArchived), and later archived messages sit
  // between them and the live history.
  archiveNewerGap: false,
  // restarting: a self-update restart is in flight; the app shows a full-bleed
  // "right back" curtain so the outgoing version is never visible mid-swap.
  restarting: false,
  // unread[channelId] = { count, mentions } — counts survive refresh via the
  // localStorage last-read map (recomputed on load).
  unread: {},
  // Bumped whenever an unread count moves in place (bumpUnread).
  unreadTick: 0,
  // How loud each channel and guild is allowed to be (see lib/notifs.js).
  // Seeded from the old per-channel mute list so an upgrade is silent about
  // itself — a channel you'd muted comes back as "Nothing", which is the same
  // thing under a name that leaves room for "only @mentions".
  notifs: migrateMutes(normalizeNotifs(loadJSON("concord.notifs", null)), loadJSON("concord.mutes", {})),
  // Words that ping you like your own name. DEVICE-LOCAL, and that is the
  // feature: this list is the one thing a hosted app cannot offer without
  // learning what you are watching for. It is passed to the inbox query as an
  // argument and never stored by the core (see lib/alertwords.js).
  alertWords: normalizeAlertWords(loadJSON("concord.alertWords", [])),
  // The activity inbox: everything that concerns you, across every guild and
  // DM. Filled by refreshInbox() from a local query — nothing about it travels.
  inbox: { entries: [], unread: 0, readAt: 0, loading: false },
  // "Since you were away", one entry per guild, drawn at the top of the Inbox.
  // SNAPSHOTS taken when you came back, not derivations: the numbers are about
  // that moment, and reading the first message would otherwise start
  // dismantling the summary of what you came back to.
  catchUps: [],
  // Guild-rail layout: device-local ordering and folders (see lib/rail.js). An
  // array of { t:"g", id } / { t:"f", id, name, color, open,
  // ids }. Reconciled against the live guild list on render.
  rail: loadJSON("concord.rail", []),
  // MRU trail of channel ids, newest first (cap 15). The command palette's
  // empty-query "Jump to" is this list: the Ctrl+K muscle memory is "bounce
  // back to where I just was", not "the first six channels of whichever guild
  // sorts first".
  recentChannels: loadJSON("concord.mru", []),
  readAnchor: "", // ISO time we'd last read the active channel (for the "new" line)

  // The two off-device search switches. Unlike everything in `prefs` below,
  // these live in the BACKEND (internal/app/offdevice.go) — the request they
  // gate is made by the Go process, so a value kept only in localStorage would
  // guard nothing. Mirrored here so the Privacy panel and the two search UIs
  // read the same answer and a flip in one is visible in the other at once.
  // The values here are only what the UI assumes before login; onLogin replaces
  // them with what the backend actually holds.
  offDevice: { gameSearch: false, gifSearch: true },

  // Privacy + appearance prefs. sendLinkCards: when true, YOUR device
  // fetches the page of a link you send (once, when you send it), which shows
  // that site your IP and that someone is linking to it. Readers never fetch
  // anything. null means "not chosen yet", which lib/linkcard.js SEND_DEFAULT
  // decides (off, ask on the first link, or on). (The old key, linkPreviews,
  // meant the opposite — a receiver-side fetch — so it is deliberately not
  // reused: someone who had opted in to that must not silently start fetching
  // on send. sendLinkPreviews is not reused either: it was saved as false
  // before anyone was asked; see CARD_PREF in lib/linkcard.js.)
  // theme: "dark" | "light" | "system"; density: "compact" | "cozy" | "comfortable";
  // accent: a preset hex, or "" to follow the profile color (the old behavior).
  // Spread over defaults so prefs saved before a key existed still get it.
  prefs: {
    sendLinkCards: null,
    // Which sidebar categories are folded, keyed by category id. Device-local:
    // which parts of a sidebar you keep shut is a reading preference, and
    // syncing it would be one member deciding what everyone else's sidebar
    // looks like.
    collapsedCats: {},
    // Game box art defaults OFF for the same reason. A profile card carrying a
    // game collection would otherwise load images straight from Valve's CDN the
    // moment you opened it — no click, no prompt — telling Valve your IP and
    // when you were online. The generated gradient covers are the fallback and
    // were designed to stand on their own, so off costs nothing but the art.
    gameCovers: false,
    // What an OS notification shows: "nothing" | "name" | "full"
    // (lib/notifprivacy.js). Device-local; anything else reads as "nothing".
    notifyShows: "nothing",
    showDeleted: false, // off = deleted messages vanish; on = leave a faint marker
    // "Not now" on the notification rationale bar. Sticky, because the whole
    // point of asking late is to ask once; Settings -> Notifications is where
    // someone who changes their mind turns it on.
    notifyAskDeclined: false,
    // Set when an account is CREATED on this device and cleared the moment its
    // recovery phrase has been verified — or simply looked at again in
    // Settings. Its only job is to keep the nudge banner up until then: the
    // hold-the-door step at signup can be walked past with a page reload, and
    // an account whose only key exists on one device and nowhere else is one
    // hard drive away from gone. Device-local on purpose; a device that was
    // LINKED rather than created never sets it, because the phrase for that
    // account is already written down somewhere else.
    backupPending: false,
    // Set while the signup's "save your recovery phrase" step is on screen and
    // cleared when it is finished. The core is already unlocked by then, so a
    // reload used to skip the step for good; while this is set App.svelte
    // sends an open session back through Login to finish it.
    backupGate: false,
    // Set the one time this install is told that its Web Audio reaches nothing
    // (WebKitGTK with no GStreamer audio plugins: a context that reports
    // "running" and never renders a sample). One notice, ever — the fix is a
    // package to install, and repeating it every launch would be nagging about
    // something the person has already been told. The same sentence stays
    // permanently on Settings › Notifications & sounds for whenever they get
    // round to it.
    audioDeadNoticed: false,
    hideCallIp: false, // on = force call media through TURN (hide IP from peers)
    // on (the default) = a call never asks a public STUN server for this
    // device's address, only the rendezvous's own servers (lib/callice.js)
    noThirdPartyIce: true,
    peekScreen: true, // members outside a call may peek at our screen share
    peekCamera: false, // ...and at our camera (off by default)
    peekHover: true, // resting on a live voice channel opens its preview card
    // A device and an account that never chose follow the system's light or
    // dark. Settings saved before this default changed kept "dark" with them
    // (accountPrefs below), so nobody's look flips under them.
    theme: "system",
    // The speaking ring, on this device (lib/speakring.js): "" for the
    // presence green or a #rrggbb, and glow | solid | pulse.
    speakColor: "",
    speakStyle: "glow",
    accent: "",
    // A soft blip when a message lands in the channel already on screen. OFF:
    // a chime for something you are looking at is a notification nobody asked
    // for, and it is only right for the person who deliberately turns it on.
    soundOnArrive: false,
    // A tick on every message you send. OFF: the plane animation already says
    // it went, and a sound on the most frequent action in the app grates.
    soundOnSend: false,
    themePack: "", // curated full-palette skin ("" = default palette)
    // Stackable visual effect, drawn over the app on top of whatever pack is
    // active (lib/themefx.js for the catalogue, FxOverlay.svelte for the
    // layer). A separate axis from themePack on purpose: any effect composes
    // with any pack. "" = none, which is also what it stays as on a phone
    // until someone turns it on THERE — prefs are device-local, so a laptop
    // running snow never starts a phone animating on battery.
    themeFx: "",
    // The specular pass on an animated pack — the band of light that crosses
    // the window on top of everything else (aurora's curtain, prism's bar, the
    // CRT roll, a heat wave, ice glinting). It is the part of a live backdrop
    // that travels OVER your text rather than sitting behind it, and it is the
    // one part some people want gone while keeping the pack's colour and its
    // scenery moving. Off by default: an effect that crosses what you are
    // reading is something you ask for (lib/packs.js migratePrefs turns the
    // old default off once). See applyAppearance for the stamp and the "shine
    // off" block in app.css for what it drops.
    themeShine: false,
    // Shape/typeface overrides. "" = follow the active theme pack, which now
    // carries a corner radius and a UI face of its own, not just colors.
    shape: "",
    font: "",
    density: "cozy",
    // Whole-UI scale, 0.8..1.5. The Wails webview has no browser chrome to
    // zoom with, so this is the only recourse when 13px UI text is too small.
    // Ctrl+= / Ctrl+- / Ctrl+0 step it; a slider lives in Appearance.
    uiScale: 1,
    clock: "system", // "system" | "12" | "24" — timestamp hour format
    // Eastern Arabic digits (٠١٢٣) in the times, dates and counts the app
    // prints; never in what people write. lib/numerals.js.
    easternDigits: false,
    memberPanel: true, // show the right-hand member panel (toggle with Ctrl+U)
    // Chosen call hardware (see lib/devices.js). "" = whatever the OS picked,
    // which is also what a stored id falls back to when that device is gone.
    micId: "",
    speakerId: "",
    cameraId: "",
    // Where a screen share's sound comes from when the platform won't supply
    // it (on Linux, a PulseAudio/PipeWire "Monitor of …" input).
    shareAudioId: "",
    // Call audio knobs. The defaults are exactly "what the browser does on its
    // own", so an untouched install sounds the same as it always has.
    outputVolume: 1, // master playback level for a call, 0..1
    micGain: 1, // mic boost/trim, 0.25..4
    micGate: 0, // noise gate threshold, 0 = off
    // Spectral noise reduction level id ("" = off; see lib/denoise.js). Off by
    // default: it reprocesses your voice, which should be a choice you make.
    micNr: "",
    // Push-to-talk: the mic opens only while pttBind is held (see lib/keybind.js
    // for the binding shape, and lib/shortcuts.js for the hold). Off by default
    // — open mic is what people expect until they say otherwise.
    pushToTalk: false,
    pttBind: null,
    // Opus target, bits/s. 64k is a real step up from the browser's ~32k
    // default and still modest on a mesh where you send one copy per peer.
    voiceBitrate: 64000,
    echoCancel: true,
    noiseSuppress: true,
    autoGain: true,
    // The composer's formatting bar (Aa, + → Formatting, Ctrl+Shift+F). Off:
    // the box stays one quiet line until someone asks for every mark in view,
    // and then it stays that way on this device.
    formatBar: false,
  },

  typingList: [], // [{ from, label, timer }]

  voice: null, // { mesh, channelId }
  // Why the current call has no STUN server and no relay to connect through,
  // in words for the person, or "" when it has one (lib/callice.js).
  callNoServers: "",
  joiningVoice: "", // channelId we're mid-join on (before S.voice is set)
  // The full call view is a layer, not a place. Joining a voice channel puts
  // you in the room; it does not steal the channel you were reading. Opening
  // the stage is a second click (the channel again, or yourself under it).
  // callStageChat is the side pane of that layer, not a stacked strip.
  callStage: false,
  callStageChat: false,
  callStageFrom: "", // channel to restore when the stage is put away
  // Call lock (see voice.go, and the block around toggleCallLock below):
  //   callLocks    channelId -> true while the call is locked
  //   callLockBy   channelId -> the fingerprint that locked it, so the pill can
  //                say WHO. It comes off the MLS-authenticated sender of the
  //                lock signal, never out of the message body.
  //   callAdmitted channelId -> [fingerprints] allowed in without knocking:
  //                whoever was inside when the lock went on, plus everyone
  //                admitted since. This is what makes the lock a door rather
  //                than a suggestion — see the join gate in the presence
  //                handler.
  //   callKnocks   channelId -> [fingerprints] of people waiting at it.
  callLocks: {},
  callLockBy: {},
  callAdmitted: {},
  callKnocks: {},
  // A locked room turned us away and made us a knocker instead. Distinct from
  // being kicked (moderatedVoice), which the copy must keep distinct too.
  turnedAway: "",
  knocking: "", // a locked channelId we're waiting to be admitted to
  // A moderator moved or disconnected us; App.svelte acts on it and clears it.
  // { action: "move"|"disconnect", by, channelId?, name? }
  moderatedVoice: null,
  // Someone asked us to join their call: { channelId, from, where }.
  callInvite: null,
  admittedJoin: "", // set when admitted → App.svelte joins for real
  // fingerprint -> { muted, deafened } for people in calls. Mute is local to
  // each client (a disabled track), so the only way anyone else can know is if
  // we say so — see publishVoiceState.
  voiceStates: {},
  // The mesh's peers (voiceMeshIds) and the ones the stage shows
  // (voiceParticipants): one device per person (refreshParticipants).
  voiceMeshIds: [],
  voiceParticipants: [],
  // Shown peer -> how many devices of that person are in the room, for those
  // whose second device stayed past a switch (lingeringDevices).
  voiceDeviceCount: {},
  // Names of this account's devices by peer id, for "In call on <device>".
  ownDeviceNames: {},
  // A call this page held that another of our devices took over ("Switch
  // here" there): { channelId, by }. App.svelte hands it over.
  callTaken: null,
  voiceSpeaking: [],
  talking: false, // push-to-talk key is down right now (drives the mic button)
  voicePeerFpr: {},
  // Peeks (lib/peekroom.js). peek: this page's one watch of a room it is not
  // in, { channelId, kind, target, fingerprint, nonce, tier, mode, state,
  // stream, speaking }; null when it watches nothing. voicePeekers: per room,
  // the nodes heard peeking at it, peerId -> { fingerprint, ts, since, gone }.
  peek: null,
  voicePeekers: {},
  // Where the card's picture was when Watch was pressed, for the viewer to
  // grow out of ({ x, y, w, h }), or null.
  peekFrom: null,
  // How each connection in the call we're in is actually doing, keyed by peer
  // id: { state: "connecting"|"connected"|"reconnecting"|"failed", media }.
  // Fed by VoiceMesh's watchdog (lib/voice.js). Before this existed the stage
  // rendered a deadlocked call and a healthy one identically.
  voicePeerStatus: {},
  // voiceRosters: guild-wide "who is in each voice channel", built from gossip
  // presence heartbeats so the sidebar shows call participants without joining.
  // Shape: { channelId: { peerId: { fingerprint, ts } } }.
  voiceRosters: {},
  // peers currently screen-sharing, keyed by peerId (surfaced as a share icon).
  voiceSharing: {},
  // Each DM call as this side sees it — ringing, incoming, active, ended — by
  // channel id. The machine and why it exists: lib/callflow.js.
  calls: {},
  // Which page of this node holds each call it is in, { channelId: clientId }
  // (internal/bridge/voicelife.go). A call held by another page is "in a call
  // on another device" here: it does not ring, and it can be taken here.
  voiceSeats: {},
  // A DM call that ended on its own (declined, rang out, the other side hung
  // up): the channel App.svelte should leave. App owns the mesh.
  callEnd: "",
  muted: false,
  // Why we have no microphone in THIS call, as a getUserMedia error name, or ""
  // when we have one. A call you joined without a mic is a normal call with one
  // thing missing, not a broken call: the roster has you, you hear everyone,
  // and the mic control says what happened and offers to try again.
  micError: "",
  micRetrying: false,
  deafened: false, // we've silenced all incoming call audio (implies mic muted)
  peerVolumes: {}, // peerId -> 0..1 local playback gain (absent = full)
  sharing: false, // we are screen-sharing
  cameraOn: false, // our camera is on
  // videoTiles: [{ key, peerId, kind, self }] — one per live video source
  // (camera/screen, ours or a peer's). Streams live in the non-reactive
  // videoStreams map below; this array just drives which <video> tiles render.
  videoTiles: [],

  searchQuery: "",
  searchResults: null, // null = closed, [] = no hits
  searchChips: [], // parsed operator chips [{key, raw, label}] shown above results
  searchTerms: [], // free-text terms, for match highlighting in results
  searchLoading: false, // a search round-trip is in flight
  // What the panel says instead of pretending to work: a query too short to run
  // and with no operator in it is not a search, and a spinner is a lie about it.
  searchHint: "",
  // The archive pass: { hits, searched, total, truncated } or null. Separate
  // from searchResults because it comes from a different store with different
  // coverage, and the panel has to be able to say so — see SearchChronicle.
  searchArchive: null,
  searchArchiveLoading: false,
  // A channel whose ARCHIVE the reader has asked to be taken to (a hit in the
  // search panel's archived section). MessageList consumes it by scrolling to
  // the top, where the existing backwards paging takes over and walks into the
  // imported history — the seam is the destination, not a particular line.
  jumpToArchive: "",
  showPins: false,


  // newBelow: messages arrived while the user was scrolled up reading history
  // (we deliberately do NOT yank the feed to the bottom in that case).
  newBelow: false,

  // update: an available app update {available, current, latest, url, notes},
  // or null. Drives the "Download" banner. Dismissal is per-version.
  update: null,

  // contextMenu: right-click menu {x, y, items} or null.
  contextMenu: null,

  // keySurfaces: how many open surfaces have claimed the printable keys.
  // See keySurface() below — this is the number typeToFocus consults.
  keySurfaces: 0,

  // pendingLinkCode: a device-link code that arrived via a concord:// deep
  // link (OS camera scanned the QR). The Login screen consumes it.
  pendingLinkCode: "",
  // pendingJoinCode: a personal invite from a concord://join link that
  // arrived before the session was up (lib/deeplink.js). App opens the Join
  // dialog with it once ready; the first-run screen says the invite is there.
  pendingJoinCode: "",
  // nameAfterInvite: this account was made on the first-run screen of an
  // invite, which asks no name. If the persona's name never arrives (the
  // invite failed, or the person answered No), App asks for one.
  nameAfterInvite: false,
});


// The guild on screen. Asked by every row of the feed, several times each,
// so the answer is kept until the guild list or the selection changes rather
// than found by walking the list on every call (each walk also made every
// asker depend on every guild's id). Keyed on the list's length too: a guild
// pushed onto the same array is a change.
let agMemo = { list: null, len: -1, id: null, g: null };
export const activeGuild = () => {
  const list = S.guilds;
  const id = S.activeGuildId;
  const len = list.length;
  if (agMemo.list === list && agMemo.len === len && agMemo.id === id && (!agMemo.g || agMemo.g.id === id)) return agMemo.g;
  const g = list.find((x) => x.id === id) || null;
  agMemo = { list, len, id, g };
  return g;
};
export const activeChannel = () =>
  activeGuild()?.channels.find((c) => c.id === S.activeChannelId) || null;
// Your own member row, synthesized from the identity when the roster doesn't
// have it. S.members only exists inside a guild, so without this your own
// profile card comes up empty in a DM or in Notes — and yours is the one card
// that's reachable from anywhere, via the footer.
export function selfMember() {
  const i = S.identity || {};
  return {
    fingerprint: i.fingerprint,
    name: S.displayName || i.name || "",
    username: "",
    status: i.status || "",
    emoji: i.emoji || "",
    color: i.color || "",
    color2: i.color2 || "",
    avatar: i.avatar || "",
    banner: i.banner || "",
    presence: i.presence || "",
    bio: i.bio || "",
    frame: i.frame || "",
    effect: i.effect || "",
    style: i.style || "",
    activity: i.activity || null,
    games: i.games || [],
    isSelf: true,
    online: true,
    verified: true,
    roleIds: [],
    perms: 0,
  };
}
export const memberByFpr = (fpr) =>
  S.members.find((m) => m.fingerprint === fpr) ||
  (fpr && fpr === S.identity?.fingerprint ? selfMember() : undefined);

// ---- voice video streams (camera + screenshare) ----
// MediaStreams are held outside the reactive store (a $state proxy corrupts
// them); S.videoTiles mirrors the keys+meta to drive rendering. Each video
// source (a peer's camera, a peer's screen, our own preview) is one tile keyed
// uniquely, so a peer can show camera AND screen at once.
const videoStreams = new Map(); // key -> MediaStream
const videoMetaMap = new Map(); // key -> { peerId, kind, self }

export function getVideoStream(key) {
  return videoStreams.get(key) || null;
}

export function setVideoStream(key, stream, meta = {}) {
  if (stream) {
    // Someone's screen going up is the one thing in a call that changes what
    // you should be LOOKING at, and it arrived in silence. Only for other
    // people's shares, and only on the transition — the kind can arrive after
    // the stream does, so a re-emit that only fills the label in must not
    // chime a second time.
    if (meta.kind === "screen" && !meta.self && videoMetaMap.get(key)?.kind !== "screen") {
      playShareStart();
    }
    videoStreams.set(key, stream);
    videoMetaMap.set(key, meta);
  } else {
    videoStreams.delete(key);
    videoMetaMap.delete(key);
  }
  S.videoTiles = [...videoStreams.keys()].map((k) => ({ key: k, ...videoMetaMap.get(k) }));
  // Sidebar "LIVE — click to watch": a remote SCREEN share, not a camera.
  S.voiceSharing = sharersOf(videoMetaMap.values());
}

export function clearVideoStreams() {
  videoStreams.clear();
  videoMetaMap.clear();
  S.videoTiles = [];
  S.voiceSharing = {};
}

// faceFor: the same fallback chain nameFor walks, for the rest of the face.
//
// nameFor already knows that the active guild's roster is not the only place a
// person can be known from — it falls through to the learned contact profile —
// and every surface that draws an AVATAR was reaching for `memberByFpr` alone.
// That is the roster of the guild you happen to be standing in, so a
// cross-guild surface (the Inbox is cross-guild by definition) drew half its
// people in their real colours and the other half as grey initials, with the
// missing avatar visible on screen behind the dialog.
//
// The last rung is a colour derived from the NAME, so somebody this device has
// never learned a profile for still gets their own plate rather than sharing
// the default accent with everyone else in that position.
export function faceFor(fpr, frozenName = "") {
  const mem = memberByFpr(fpr);
  const con = fpr ? S.contacts.find((c) => c.fingerprint === fpr) : null;
  const name = nameFor(fpr, frozenName);
  return {
    name,
    emoji: mem?.emoji || con?.emoji || "",
    image: mem?.avatar || con?.avatar || "",
    // A member's face is the one the member list draws: their own colour,
    // or none (Avatar's own plate). Tinting a member by their name drew
    // Bashir green on his old messages and teal beside them in the list.
    color: mem ? mem.color || "" : con?.color || tintFor(name),
  };
}

// personByFpr: someone's card data wherever they are known, not only in the
// guild that happens to be open. A face in the DM list or a call belongs to a
// person who need not be in the active guild's roster (Notes open, another
// guild open), and the profile card used to refuse to open for them. The
// roster row wins; then a contact's learned profile and what the person's DM
// carries; the rest of the card's fields are empty, not missing.
export function personByFpr(fpr) {
  const mem = memberByFpr(fpr);
  if (mem || !fpr) return mem;
  const con = S.contacts.find((c) => c.fingerprint === fpr);
  const dm = S.guilds.find((g) => g.kind === "dm" && g.dmPeer === fpr);
  return {
    fingerprint: fpr,
    name: nameFor(fpr, dm?.name || ""),
    username: "",
    status: "",
    emoji: con?.emoji || "",
    color: con?.color || "",
    avatar: con?.avatar || dm?.dmPeerAvatar || "",
    banner: "",
    presence: dm?.dmPeerPresence || "",
    bio: "",
    activity: null,
    games: [],
    roleIds: [],
    perms: 0,
    isSelf: false,
    online: !!dm?.dmPeerOnline,
    verified: !!con?.verified,
  };
}

// tintFor: a stable plate colour for a name nobody has a profile for.
//
// Deterministic (the same person is the same colour on every device and in
// every session) and bounded to a lightness the initials stay readable on —
// Avatar prints them in --accent-fg, so the plate has to stay dark enough for
// that in both themes rather than wandering into pale yellow.
export function tintFor(name) {
  if (!name) return "";
  return `hsl(${hash32(name) % 360} 42% 38%)`;
}

// nameFor: the single source of truth for a peer's display name — the current
// learned member name (same as the member list), falling back to a message's
// self-asserted name, then a short fingerprint. Keeps chat and roster in sync.
export function nameFor(fpr, frozenName = "") {
  // A browser guest has no account to look up — their name rides in the
  // fingerprint slot ("guest:Alice"). One branch here labels them everywhere:
  // sidebar, call roster, video tiles.
  if (isGuestFpr(fpr)) return `${guestName(fpr)} (guest)`;
  // YOU. Your own linked devices resolve to your own account fingerprint, and
  // every other source here is about OTHER people: the member roster only has a
  // row for you inside a guild you're currently viewing, and the contact list
  // and profile cache never hold one at all (learnProfile refuses a self row so
  // a peer echoing a stale copy can't rename you). So your phone in a voice room
  // fell all the way through to a fingerprint stub. Answer it first instead.
  if (fpr && fpr === S.identity.fingerprint) return S.displayName || memberByFpr(fpr)?.name || "You";
  // Fall back beyond the active guild's roster to the contact's learned profile
  // name, so people show their display name in contact/add/block lists (and any
  // guild they're not a current member of) instead of a cryptic fingerprint.
  // An alias you gave them is your name for them, on your screens only.
  if (fpr && S.aliases[fpr]) return S.aliases[fpr];
  return (
    memberByFpr(fpr)?.name ||
    (fpr && S.contacts.find((c) => c.fingerprint === fpr)?.name) ||
    frozenName ||
    (fpr ? fpr.slice(0, 9) : "?")
  );
}

// customEmojiMap: {name -> imageDataURI} for the active guild's custom emoji.
//
// One shared table, kept the same object while its content is (keepStable):
// every guild-updated event replaces S.guilds, and a fresh-but-equal map per
// call re-rendered the body of every message on screen each time.
const stableEmoji = keepStable();
const emojiTable = $derived.by(() => {
  return stableEmoji(customEmojiTable(guildEmoji(activeGuild())));
});

// A guild's custom emoji with their pictures. Guilds carries the names and a
// tag (emojiTag) only: the pictures were 12 MB on one guild, sent and parsed
// again on every guild-updated. They are fetched once per tag and kept here.
const emojiCache = $state({}); // guildId -> { tag, list }
const emojiAsked = {}; // guildId -> the tag a fetch is in flight for
export function guildEmoji(g) {
  // An older core sends the pictures inline and no tag.
  if (!g?.emojiTag) return g?.emoji?.length && g.emoji[0]?.image !== undefined ? g.emoji : [];
  if (!g.id) return [];
  const have = emojiCache[g.id];
  if (have?.tag === g.emojiTag) return have.list;
  if (emojiAsked[g.id] !== g.emojiTag) {
    const id = g.id;
    const tag = g.emojiTag;
    emojiAsked[id] = tag;
    api
      .guildEmoji(id)
      .then((list) => {
        emojiCache[id] = { tag, list: list || [] };
      })
      .catch(() => {})
      .finally(() => {
        if (emojiAsked[id] === tag) delete emojiAsked[id];
      });
  }
  return have?.list || [];
}
export function customEmojiMap() {
  return emojiTable;
}

// mentionNames: every member's @name for the renderer, plus @everyone/@here,
// with the viewer's own marked. Shared and identity-stable for the same reason
// as the emoji table — S.members is replaced on every presence flap, and a
// presence flap does not rename anybody.
const stableNames = keepStable();
const nameTable = $derived(
  stableNames([
    // @everyone / @here highlight for everyone (self:true so they stand out).
    { name: "everyone", self: true },
    { name: "here", self: true },
    ...mentionTable(S.members),
  ]),
);
export const mentionNames = () => nameTable;

// detectMobile reports whether to use the phone layout: a narrow screen, or a
// phone turned on its side (lib/phonequery.js). A coarse pointer alone is not
// enough: that once put a landscape tablet or a touchscreen laptop on the
// one-column phone shell with a desktop's worth of room around it.
// Re-evaluated on resize/orientation via the listener below.
//
// A media query, not innerWidth divided by the app's zoom like detectNarrow:
// every phone rule in the stylesheets is written as exactly this query, which
// cannot see that zoom, and the shell must flip at exactly the width the CSS
// does or the two disagree about which layout this is.
function detectMobile() {
  if (typeof window === "undefined") return false;
  return !!window.matchMedia?.(PHONE_QUERY)?.matches;
}

// detectNarrow reports the squeezed-desktop band. The number is measured, not
// picked: with both side columns at their defaults the chat column only clears
// ~600px — enough for the composer's nine icons and the header's seven controls
// — once the window passes 1150px.
//
// Divided by the app's own zoom, and NOT a media query, because a media query
// cannot see that zoom. `zoom` on <html> shrinks the layout space without
// touching the initial containing block, so at 150% in a 1440px window there
// are 960 layout pixels to work in and `matchMedia("(max-width: 1150px)")`
// still answers false. The window is not what got smaller; the room did.
function detectNarrow() {
  if (typeof window === "undefined") return false;
  // Read off the root's own stamp rather than S.prefs: this runs once during
  // module init, before S exists, to seed S.narrow itself. applyAppearance
  // writes --ui-zoom and then re-syncs, so the 1 on that first call is right.
  const zoom = Number(document.documentElement.style.getPropertyValue("--ui-zoom")) || 1;
  return window.innerWidth / zoom <= 1150;
}

// detectCramped: the member panel no longer fits beside a usable chat column.
// Same zoom-divided measure as detectNarrow, a step further down. Turning the
// app's own zoom up is what someone who needs bigger text does, and at 150% in
// a 1180px laptop window the four columns kept their widths and the composer's
// text box was left 12px wide, its placeholder drawn one letter per line. The
// panel stands aside below this width (the setting is not changed; it comes
// back when there is room), and the chat column gets what it freed.
function detectCramped() {
  if (typeof window === "undefined") return false;
  const zoom = Number(document.documentElement.style.getPropertyValue("--ui-zoom")) || 1;
  return window.innerWidth / zoom < 1000;
}

if (typeof window !== "undefined") {
  const sync = () => {
    const now = detectMobile();
    if (now !== S.isMobile) S.isMobile = now;
    const tight = detectNarrow();
    if (tight !== S.narrow) S.narrow = tight;
    const cramped = detectCramped();
    if (cramped !== S.cramped) S.cramped = cramped;
  };
  window.addEventListener("resize", sync);
  window.matchMedia?.("(orientation: portrait)")?.addEventListener?.("change", sync);
  // The pointer can change with no resize (a mouse plugged in, a 2-in-1 folded).
  window.matchMedia?.(PHONE_QUERY)?.addEventListener?.("change", sync);
}

// modalNav carries the direction of the last modal navigation to the panel
// that's about to mount: 1 = opened a sub-panel, -1 = went back to its parent,
// 0 = a fresh dialog. `lateral` is the third case — a step SIDEWAYS between two
// pages of one railed surface, where the dialog itself must not move at all.
// A plain object rather than reactive state because Modal.svelte reads it
// exactly once, at mount, to pick an entrance animation.
export const modalNav = { dir: 0, lateral: false };

// openPanel navigates INTO a sub-panel of the modal that's open now, so the
// back arrow returns there and the entrance slides the right way. The panel we
// were on is pushed onto S.modalStack: without a stack, a three-deep path
// (Settings › Privacy › Blocked) forgets its middle step and the second Back
// has nowhere to go.
export function openPanel(kind, from, extra = null) {
  modalNav.dir = 1;
  // A page drilled into from a phone tab's own page (You → Appearance) is a
  // pushed page over the tab bar, with the PageBar's Back as its one way out
  // (docs/SETTINGS-DESIGN.md, container rule); the tab's root keeps the bar.
  if (S.modal) S.modalStack = [...S.modalStack, S.modal];
  S.modal = { kind, from, ...(extra || {}) };
}

// switchPanel moves BETWEEN the pages of a railed surface — the settings rail,
// where every destination is a sibling rather than a rung.
//
// It replaces S.modal instead of pushing onto S.modalStack, and that is the
// whole difference: clicking six rail entries in a row must not leave six
// dialogs to walk back out of. `from` is carried across so a panel reached
// from somewhere else ("Connection" opened out of the reachability card) keeps
// offering the ‹ that returns there, no matter how far along the rail you have
// since wandered.
export function switchPanel(kind) {
  if (S.modal?.kind === kind) return;
  modalNav.dir = 0;
  modalNav.lateral = true;
  // `hub` travels sideways with you for the same reason `from` does: it is what
  // says this page is one of the guild hub's, and the guild panels are almost
  // all reachable from somewhere that is not the hub. Drop it on the first
  // lateral step and the second page loses its rail underneath the pointer.
  const { from, hub } = S.modal || {};
  S.modal = { kind, ...(from ? { from } : {}), ...(hub ? { hub } : {}) };
}

// openGuildHub is the front door to everything about one guild.
//
// On a desktop it opens the RAIL, landing on Overview: the rail is the hub, so
// a list of sixteen doors in front of it would be a menu in front of a menu —
// exactly what the settings redesign removed. On a phone there is no room for a
// rail and a sheet you can flick through is already the overview, so the
// drill-down list stays. `hub` is the stamp lib/guildnav.js reads to decide
// whether a panel wears the rail; it carries the guild id so a page cannot
// inherit the furniture of a guild you have since left.
export function openGuildHub() {
  const g = activeGuild();
  if (!g) return;
  modalNav.dir = 0;
  modalNav.lateral = false;
  S.modalStack = [];
  S.modal = S.isMobile ? { kind: "guildHub" } : { kind: "guildSettings", hub: g.id };
}

// openGuildPage opens one page of a guild's settings from outside the hub —
// the guild menu's Roles, Banned members, Guild emoji. On a desktop that is
// the rail, lit on that page, so the next errand (Members after Bans) is one
// click along it instead of close, reopen, drill in: the menu used to raise
// each of these as its own small dialog at its own width. A phone keeps the
// sheet it has always had.
export function openGuildPage(kind, g = activeGuild()) {
  if (!g) return;
  modalNav.dir = 0;
  modalNav.lateral = false;
  S.modalStack = [];
  S.modal = S.isMobile ? { kind } : { kind, hub: g.id };
}

// backPanel walks one step out, the way you came in.
export function backPanel() {
  modalNav.dir = -1;
  if (S.modalStack.length) {
    S.modal = S.modalStack[S.modalStack.length - 1];
    S.modalStack = S.modalStack.slice(0, -1);
  } else {
    // Opened with a plain `from` and no stack behind it (a panel reached
    // directly): fall back to that parent.
    S.modal = S.modal?.from ? { kind: S.modal.from } : null;
  }
}

// ---- persistence helpers (the account's values, sealed in the core) ----

function loadJSON(key, fallback) {
  try {
    return JSON.parse(acct.getItem(key)) ?? fallback;
  } catch {
    return fallback;
  }
}
function saveJSON(key, value) {
  acct.setItem(key, JSON.stringify(value));
}

const lastRead = loadJSON("concord.lastRead", {}); // channelId -> ISO time

// Restore the per-message hides (Report -> Hide). Assigned here rather than in
// the S literal because loadJSON is declared below it.
S.hiddenMessages = loadJSON("concord.hiddenMessages", []);

// Where you were: the guild open when the app last closed, and the channel you
// were reading in each guild. Device-local — this is a view preference, not
// account state, and the phone shouldn't jump because the desktop moved.
const lastPlace = loadJSON("concord.lastPlace", { guildId: "", channels: {} });
if (!lastPlace.channels) lastPlace.channels = {}; // tolerate an older/partial value

// The settings an account starts with; before unlock, worn under the device's
// look.
const PREF_DEFAULTS = { ...S.prefs };
S.prefs = { ...PREF_DEFAULTS, ...BOOT_PREFS.prefs };

// adoptAccountValues takes up the unlocked account's values (lib/pagestore.js):
// everything above that was read at import, when there was no account yet.
// The account's stored prefs. Every save writes the whole object, so one with
// keys but no theme predates the theme setting, when the look was dark; it
// stays dark rather than following the new "system" default.
function accountPrefs() {
  const raw = loadJSON("concord.prefs", {});
  if (raw && typeof raw === "object" && Object.keys(raw).length && !("theme" in raw)) raw.theme = "dark";
  return migratePrefs(raw);
}
function adoptAccountValues() {
  const p = accountPrefs();
  // The account's own settings over the defaults: the device's look was only
  // for the login screen, and is not carried into an account that never
  // chose it.
  S.prefs = { ...PREF_DEFAULTS, ...p.prefs };
  // Persist the migration, so the next build and any older one read the same
  // thing this one does.
  if (p.changed) saveJSON("concord.prefs", S.prefs);
  S.notifs = migrateMutes(normalizeNotifs(loadJSON("concord.notifs", null)), loadJSON("concord.mutes", {}));
  S.alertWords = normalizeAlertWords(loadJSON("concord.alertWords", []));
  S.rail = loadJSON("concord.rail", []);
  S.recentChannels = loadJSON("concord.mru", []);
  S.hiddenMessages = loadJSON("concord.hiddenMessages", []);
  for (const k of Object.keys(lastRead)) delete lastRead[k];
  Object.assign(lastRead, loadJSON("concord.lastRead", {}));
  // Another account's away summary is not this one's.
  for (const k of Object.keys(awayTrack)) delete awayTrack[k];
  S.catchUps = [];
  // Nor are the entries it cleared, or the place it left its Inbox at.
  clearedCache = null;
  inboxPlace = null;
  const place = loadJSON("concord.lastPlace", { guildId: "", channels: {} });
  lastPlace.guildId = place.guildId || "";
  lastPlace.dm = place.dm;
  lastPlace.channels = place.channels && typeof place.channels === "object" ? place.channels : {};
  restoreLocks();
  rememberLook();
  applyAppearance();
}
onAccountOpen(adoptAccountValues);

// Another page of this account changed some of these values (the core's
// "page-values" announcement, merged in lib/pagestore.js): take them up the
// same way the unlock did.
const ADOPT = {
  "concord.prefs": () => {
    S.prefs = { ...PREF_DEFAULTS, ...accountPrefs().prefs };
    rememberLook();
    applyAppearance();
  },
  "concord.notifs": () => {
    S.notifs = migrateMutes(normalizeNotifs(loadJSON("concord.notifs", null)), loadJSON("concord.mutes", {}));
  },
  "concord.alertWords": () => {
    S.alertWords = normalizeAlertWords(loadJSON("concord.alertWords", []));
  },
  "concord.rail": () => {
    S.rail = loadJSON("concord.rail", []);
  },
  "concord.hiddenMessages": () => {
    S.hiddenMessages = loadJSON("concord.hiddenMessages", []);
  },
  "concord.lastRead": () => {
    Object.assign(lastRead, loadJSON("concord.lastRead", {}));
  },
};
ADOPT["concord.mutes"] = ADOPT["concord.notifs"];
onAccountChange((keys) => {
  for (const fn of new Set(keys.map((k) => ADOPT[k]).filter(Boolean))) fn();
});

// The account's saved values are at the core's totals: nothing more is kept
// until something goes. Said once, until a save lands again.
onStoreFull(() => {
  flash("Drafts and settings can't be saved: this account's store is full. Send or delete some long drafts.", "error");
});

// A value the core cannot keep (over its bound): said once, for a draft, so
// nobody trusts a reload with it.
onRefused((k) => {
  if (k.startsWith("concord.draft.")) flash("This draft is too long to keep: it will be lost if the page reloads. Send it in parts, or attach it as a file.", "error");
});

function rememberPlace(guildId, channelId) {
  if (!guildId || !channelId) return;
  if (lastPlace.guildId === guildId && own(lastPlace.channels, guildId) === channelId) return;
  lastPlace.guildId = guildId;
  lastPlace.channels[guildId] = channelId;
  if (S.guilds.find((g) => g.id === guildId)?.kind === "dm") lastPlace.dm = guildId;
  saveJSON("concord.lastPlace", lastPlace);
}

// channelToResume: the channel to open when entering a guild — the one you were
// last reading there, falling back to its first channel. Voice channels are
// skipped: reopening one would look like an invitation to rejoin a call you
// aren't in, and its chat is reachable without that ambiguity.
function channelToResume(guild) {
  const saved = own(lastPlace.channels, guild.id);
  const ch = guild.channels.find((c) => c.id === saved);
  if (ch && ch.type !== "voice") return ch.id;
  return (guild.channels.find((c) => c.type !== "voice") || guild.channels[0]).id;
}
// Message ids already accounted for (unread bump + chime/notify), so the
// backend re-emitting a message (edit/reaction/pin/sync) doesn't double-count.
const countedMsgIds = new Set();

// markRead marks a channel read through a message: `through` is that
// message's own `sent` (see lib/readstate.js for the rule and for why it is
// never this device's clock). Without one — "Mark as read" from a menu or a
// key, on a channel whose rows are not loaded — the core marks through the
// newest message it holds there, which is the same thing by another route.
//
// The cursor is pushed to the backend, which fans it out to every other
// session and linked device (they get a "read-state" event), so reading here
// clears the badge everywhere. Its answer is the mark it actually holds (it
// caps marks too far ahead of its clock), and that is the one kept here.
export function markRead(channelId, through = "") {
  if (!channelId) return;
  if (own(S.unread, channelId)) {
    const u = { ...S.unread };
    delete u[channelId];
    S.unread = u;
  }
  const at = Date.parse(through);
  if (Number.isFinite(at)) {
    const local = own(lastRead, channelId) ? Date.parse(own(lastRead, channelId)) : 0;
    if (at > local) {
      lastRead[channelId] = new Date(at).toISOString();
      saveJSON("concord.lastRead", lastRead);
    }
    api
      .markRead(channelId, at)
      .then((held) => adoptMarks({ [channelId]: held }))
      .catch(() => {});
  } else {
    api
      .markReadLatest([channelId])
      .then(adoptMarks)
      .catch(() => {});
  }
  // Reading a channel retires the inbox entries it contained — that is the read
  // model, and the badge has to follow it or the bell keeps claiming a number
  // you just cleared by reading the thing. Coalesced, so scrolling a busy
  // channel asks for one rescan and not one per message.
  refreshInbox();
}

// adoptMarks takes the core's word for where channels are read through. It
// can be LOWER than what this page asked for — that is the cap on a mark from
// a fast clock doing its job — so it replaces rather than maxes.
function adoptMarks(held) {
  let changed = false;
  for (const [id, at] of Object.entries(held || {})) {
    if (typeof at !== "number" || at <= 0) continue;
    const iso = new Date(at).toISOString();
    if (own(lastRead, id) !== iso) {
      lastRead[id] = iso;
      changed = true;
    }
  }
  if (changed) saveJSON("concord.lastRead", lastRead);
}

// markAllRead clears unread across every channel (Shift+Esc).
export function markAllRead() {
  const ids = [];
  for (const g of S.guilds) for (const c of g.channels) ids.push(c.id);
  S.unread = {};
  api
    .markReadLatest(ids)
    .then(adoptMarks)
    .catch(() => {});
  refreshInbox();
}

// readingNow applies the read rule (lib/readstate.js) to the open channel with
// the live inputs. The message list counts as on screen unless something
// covers it: on a phone, Home parked over the conversation page; anywhere, the
// call stage without its chat pane; a dashboard channel's grid, which draws
// its panels in place of the list (the list is not mounted, and a feed that
// is not there would otherwise count as scrolled to its end).
export function readingNow() {
  const covered = S.isMobile ? S.drawerOpen : false;
  const staged = S.callStage && !S.callStageChat;
  const grid = gridShown(activeGuild()?.channels?.find((c) => c.id === S.activeChannelId));
  return isReading({
    open: !!S.activeChannelId,
    onScreen: !covered && !staged && !grid,
    hidden: typeof document !== "undefined" && document.hidden,
    focused: typeof document !== "undefined" && document.hasFocus(),
    mobile: !!S.isMobile,
    atBottom: feedNearBottom(),
  });
}

// syncReading marks the open channel read if it is being read and anything in
// it is past the mark. Called on every edge that can make the rule true: the
// window coming back or gaining focus, the phone pushing the conversation
// page, the feed reaching the bottom, a channel's history landing.
export function syncReading() {
  const id = S.activeChannelId;
  if (!id || !readingNow()) return;
  const through = readThrough(S.messages.filter((m) => m.channelId === id || !m.channelId));
  const behind = through && (!own(lastRead, id) || Date.parse(through) > Date.parse(own(lastRead, id)));
  if (behind || own(S.unread, id)) markRead(id, through);
}

// ---- notification levels ----
//
// The pure model lives in lib/notifs.js; this is the reactive skin over it.

// guildIdOf: which guild (or DM pseudo-guild) a channel belongs to, so a
// channel with no setting of its own can fall through to its guild's.
export function guildIdOf(channelId) {
  return S.guilds.find((g) => g.channels.some((c) => c.id === channelId))?.id || "";
}

// guildId is optional and purely an optimisation: the sidebar resolves a level
// for every channel on every render, and callers that already know the guild
// shouldn't pay for guildIdOf's scan to rediscover it.
export function notifLevel(channelId, guildId) {
  const gid = guildId ?? guildIdOf(channelId);
  return resolveNotif(S.notifs, channelId, gid, levelFallback(gid));
}

export function guildNotifLevel(guildId) {
  return own(S.notifs.guilds, guildId) || levelFallback(guildId);
}

const kindsById = $derived(guildKinds(S.guilds));

// An archived guild is silent by default: with no level chosen for it, it
// resolves to "Nothing" (no alerts, no badge). A mention or a reply still
// lands in the Inbox, which does not read the levels.
// Any other follows the default chosen in Settings for its kind.
function levelFallback(guildId) {
  return unsetLevel(S.notifs, S.chatPrefs, () => kindsById, guildId);
}

// isMuted keeps the old vocabulary for the places that only ever asked the
// yes/no question: greying a row, hiding a badge, skipping a chime.
export function isMuted(channelId, guildId) {
  return !showsBadge(notifLevel(channelId, guildId));
}

function saveNotifs(next) {
  S.notifs = next;
  saveJSON("concord.notifs", next);
  pushNativePolicy();
}

// The Android notifier posts DMs by itself while the page is in the background
// or gone, so it is told the levels and Do Not Disturb as they stand: when a
// level changes, when the status changes (from this device or another), and
// each time the page goes to the background. Never before the guild list and
// the identity have loaded (lib/nativepolicy.js).
const policySync = createPolicySync({
  read: () => untrack(() => ({ guilds: S.guilds, notifs: S.notifs, identity: S.identity })),
  send: (p) => asksLazily() && sendNativePolicy(p),
});
function pushNativePolicy() {
  policySync.push();
}
if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) pushNativePolicy();
  });
}
$effect.root(() => {
  $effect(() => {
    S.identity?.presence;
    S.identity?.fingerprint;
    policySync.identityChanged();
  });
});

// level = null puts the channel back to following its guild.
export function setChannelNotifs(channelId, level) {
  saveNotifs(setChannelNotif(S.notifs, channelId, level));
}

// A level picked on a direct message. Picking the one it falls back to clears
// its own, on every menu alike.
export function setDirectNotifs(channelId, guildId, level) {
  setChannelNotifs(channelId, directPick(level, guildNotifLevel(guildId)));
}

export function setGuildNotifs(guildId, level) {
  const ids = (S.guilds.find((g) => g.id === guildId)?.channels || []).map((c) => c.id);
  saveNotifs(setGuildNotif(S.notifs, guildId, level, ids, levelFallback(guildId)));
}

// which: "guilds" or "dms", the two defaults Settings offers.
export function setNotifDefault(which, level) {
  saveNotifs(setDefaultNotif(S.notifs, which, level));
}

// The one-click version, still on the bell icon in the channel list: silence,
// or hand the channel back to whatever its guild says. It clears rather than
// pinning "all", so unmuting a channel in a guild you'd set to @mentions-only
// returns it to @mentions-only rather than quietly making it the loud one.
// Where its guild is itself silent, "all" is pinned (lib/notifs.js muteTap).
export function toggleMute(channelId) {
  setChannelNotifs(channelId, muteTap(notifLevel(channelId), guildNotifLevel(guildIdOf(channelId))));
}

// clockOpts turns the clock pref into Intl options ({} = follow the locale).
// Reading S.prefs.clock makes any $derived/template that calls it reactive.
export function clockOpts() {
  // Read, not used: every time format spreads clockOpts, so this makes all of
  // them re-render when Eastern digits are switched (lib/numerals.js).
  void S.prefs.easternDigits;
  const c = S.prefs.clock;
  if (c === "12") return { hour12: true };
  if (c === "24") return { hour12: false };
  return {};
}

// fmtClock formats an ISO timestamp as H:MM honoring the clock pref. Shared by
// the feed, search, and scheduled views so the 12/24h choice is global.
//
// hour:"numeric" rather than "2-digit": a 24-hour clock pads itself anyway
// ("19:28"), while a 12-hour one loses a leading zero nobody writes — "7:28 PM",
// not "07:28 PM". That one character is also the difference between fitting the
// feed's hover gutter and wrapping the meridiem onto a second line, which made
// grouped rows change height under the cursor.
export function fmtClock(iso) {
  try {
    return formatClock(iso, S.prefs.clock, appLocale());
  } catch {
    return "";
  }
}

// appLocale is the locales argument for every Intl call that prints one of the
// app's own numbers: undefined (the reader's locale) unless Eastern digits are
// on. Reading S.prefs makes any $derived/template that calls it reactive; the
// plain libs read the same setting through numerals.js numLocale.
export function appLocale() {
  return localeFor(S.prefs.easternDigits === true);
}

// toggleMemberPanel flips the right-hand member panel (Ctrl/Cmd+U).
export function toggleMemberPanel() {
  setPref("memberPanel", !S.prefs.memberPanel);
}

// The sidebar (channel or DM list) put away to a slim gutter, or back. Desktop
// only: a phone shows one pane at a time. Device-local, like every pref.
export function toggleSidebar() {
  if (S.isMobile) return;
  setPref("sidebarHidden", !S.prefs.sidebarHidden);
}

// setPeerVolume sets one call participant's LOCAL playback gain (0..1) — silence
// or quiet just them, for you only. Nothing is sent to anyone; it's your own
// speakers. Volume 1 is the default, so it's dropped from the map.
export function setPeerVolume(peerId, vol) {
  const v = Math.max(0, Math.min(1, vol));
  const pv = { ...S.peerVolumes };
  if (v === 1) delete pv[peerId];
  else pv[peerId] = v;
  S.peerVolumes = pv;
  S.voice?.mesh.setPeerVolume(peerId, v);
}

// togglePeerMute flips a participant between silenced (0) and full (1) for you.
export function togglePeerMute(peerId) {
  setPeerVolume(peerId, own(S.peerVolumes, peerId) === 0 ? 1 : 0);
}

// markUnread rewinds a channel's read cursor to just before a message, so it
// (and everything after) shows as unread again, with the NEW divider restored.
export async function markUnread(channelId, msg) {
  if (!channelId || !msg) return;
  const before = new Date(new Date(msg.sent).getTime() - 1).toISOString();
  lastRead[channelId] = before;
  saveJSON("concord.lastRead", lastRead);
  // Only THIS channel's cursor moved — recount just it, not every channel.
  try {
    const u = await countChannelUnread(channelId);
    const next = { ...S.unread };
    if (u) next[channelId] = u;
    else delete next[channelId];
    S.unread = next;
  } catch {
    /* leave the existing badge as-is if the channel isn't readable now */
  }
  if (channelId === S.activeChannelId) S.readAnchor = before;
}

// ---- shared right-click context menu ----
// S.contextMenu = { x, y, items:[{label, icon?, danger?, onClick}|null] } | null
// opts (used by the mobile action-sheet presentation): `title` labels the
// sheet; `quick` = {emojis:[…], onPick(emoji)} renders a quick-reaction row.
export function openContextMenu(e, items, opts = {}) {
  e?.preventDefault?.();
  e?.stopPropagation?.();
  markMenuRow(opts.rowEl || e?.currentTarget || e?.target);
  // `actions` are the sheet's tile row — the handful of things a thumb reaches
  // for first. A pointer menu has no tile row, so there they are simply the
  // first items, and the caller never has to know which presentation it got.
  let actions = (opts.actions || []).filter(Boolean);
  if (actions.length && !S.isMobile) {
    items = [...actions, { sep: true }, ...items];
    actions = [];
  }
  S.contextMenu = { x: e?.clientX, y: e?.clientY, items: tidySeps(items.filter(Boolean)), ...opts, actions };
}

// ---- which row is this menu about? ----
//
// A right-click menu appears at the cursor and says nothing about what it
// belongs to: with rows the height of one line of text, "Delete" over a feed of
// near-identical messages is a genuine question of which one. So the row the
// menu was opened from wears a mark for as long as the menu is up.
//
// It is a DOM stamp rather than a piece of reactive state because the menu has
// thirty-one call sites and the mark is not any one surface's business — a row
// opts in by carrying `data-menu-row`, styles itself off `[data-menu-target]`,
// and needs no other change. Nothing else writes the attribute, so Svelte's
// re-renders leave it alone.
let markedRow = null;
function markMenuRow(from) {
  clearMenuRow();
  const row = from?.closest?.("[data-menu-row]");
  if (!row) return;
  row.setAttribute("data-menu-target", "");
  markedRow = row;
}
function clearMenuRow() {
  markedRow?.removeAttribute("data-menu-target");
  markedRow = null;
}

// Callers build menus as flat lists with permission-gated entries dropped by
// `&&`, so a separator can easily end up leading, trailing, or doubled once
// everything around it has been filtered out — a stray rule with nothing on one
// side of it. Collapse those here, once, rather than in every menu.
function tidySeps(items) {
  const out = [];
  for (const it of items) {
    if (!it.sep) {
      out.push(it);
      continue;
    }
    if (out.length && !out[out.length - 1].sep) out.push(it);
  }
  // A header with nothing under it is the same kind of orphan.
  while (out.length && (out[out.length - 1].sep || out[out.length - 1].header)) out.pop();
  return out;
}
export function closeContextMenu() {
  clearMenuRow();
  S.contextMenu = null;
}

// ---- surfaces that have claimed the keyboard ----
//
// `typeToFocus` is the rule that typing anywhere puts the caret in the message
// box. It is the right default and it has exactly one blind spot: a surface
// that is open on screen, is telling you to press a key, and is not an input.
//
// The soundboard is the proof. Its caption reads "press 1–6"; its chips are
// <button>s. Two window keydown handlers race — the board's plays the sound and
// calls preventDefault(), which does not stop propagation, so typeToFocus runs
// next, sees a <button> (not an INPUT/TEXTAREA), and focuses the composer. From
// the second digit on the target IS the textarea, the board's own handler bails
// by design, and you get one airhorn followed by "234" sitting in your message
// while the board is still on screen still saying "press 1–6".
//
// The fix is not another `if` in typeToFocus for the soundboard. It is the same
// shape as S.contextMenu: a surface declares that it owns the keys while it is
// open, and typeToFocus asks. A counter rather than a flag because these nest —
// a picker opened from inside a panel — and because a boolean would be turned
// off by whichever one closed first.
//
// Used as a Svelte action, so the lifetime is the element's and there is no
// balanced-call bookkeeping to get wrong:  <div use:keySurface> … </div>
export function keySurface(node, active = true) {
  let on = false;
  const set = (want) => {
    if (want === on) return;
    on = want;
    S.keySurfaces = Math.max(0, S.keySurfaces + (want ? 1 : -1));
  };
  set(!!active);
  return {
    update: (next) => set(!!next),
    destroy: () => set(false),
  };
}

// Dismissible layers — modals, sheets, popovers, menus, panels — all live on
// one stack in lib/navstack.svelte.js, which back and Escape pop from. This
// file used to keep a flat closer list of its own with the context menu and the
// profile card wired in front of it as fixed rungs, so those two closed before
// anything registered no matter which had been opened last.

// patchProfile writes one or two profile fields and carries every other one
// through untouched. SetProfile is all-or-nothing — it takes the whole profile
// — so anything a caller forgets to pass is not "left alone", it's erased.
// Everywhere that changes a single field goes through here for that reason.
export async function patchProfile(patch) {
  const id = S.identity;
  const f = (k) => patch[k] ?? id[k] ?? "";
  await api.setProfile(
    f("displayName"),
    f("status"),
    f("emoji"),
    f("color"),
    f("avatar"),
    f("banner"),
    f("presence"),
    f("bio"),
    f("color2"),
    f("frame"),
    f("effect"),
    id.style ? JSON.stringify(id.style) : "",
  );
  S.identity = await api.identity();
}

// openMoments plays a guild's moments from the first unseen one, or opens the
// composer when there are none to play.
export async function openMoments(guildId) {
  let stories = [];
  try {
    stories = (await api.guildStories(guildId)) || [];
  } catch {
    /* locked or transport down: offer to share instead of an error */
  }
  const { list, start } = momentsPlaylist(stories);
  S.modal = list.length ? { kind: "storyViewer", stories: list, start } : { kind: "storyCompose", guildId };
}

// guildMenuItems: everything you can do to a guild, in one list — so the rail's
// right-click, the header's "More" menu and the mobile sheet can never drift
// apart. Each entry is permission-gated the same way the backend gates the op:
// what you can't do, you don't see.
export function guildMenuItems(g) {
  if (!g || g.kind === "dm") return [];
  const canRoles = g.isOwner || has(g.myPerms, PERM.MANAGE_ROLES);
  return [
    g.canManage && {
      label: "Invite / add people",
      icon: "members",
      onClick: async () => (S.modal = { kind: "invite", code: await api.inviteCode(g.id), guildId: g.id }),
    },
    {
      label: "Mark as read",
      icon: "check",
      onClick: () => g.channels.forEach((c) => markRead(c.id)),
    },
    // Moments used to be a tray squatting at the top of the member list; they
    // belong to the guild, so they live in its menu. With nothing shared yet
    // the entry goes straight to sharing one.
    // Both, always: viewing them used to be the only way in once one existed,
    // so a second person could never share theirs.
    {
      label: own(MOM.unseen, g.id) ? `View moments · ${own(MOM.unseen, g.id)} new` : "View moments",
      icon: "imagetext",
      onClick: () => openMoments(g.id),
    },
    { label: "Share a moment", icon: "plus", onClick: () => (S.modal = { kind: "storyCompose", guildId: g.id }) },
    { label: "Stats & diagnostics", icon: "poll", onClick: () => (S.modal = { kind: "stats", guildId: g.id }) },
    // MIGRATION-DISCORD 2.2: a member finds the name they wrote under in the
    // imported archive and asks to be linked to it. Only where there is one.
    S.chronicle && S.activeGuildId === g.id && {
      label: "My old messages",
      icon: "link",
      onClick: () => (S.modal = { kind: "chronLink", guildId: g.id }),
    },
    { sep: true },
    // The guild-wide default every channel falls back to. Flat, with a tick on
    // the one in force — this menu has no submenus.
    { label: "Notifications", header: true },
    ...NOTIF_LEVELS.map((l) => ({
      label: l.label,
      icon: l.id === "none" ? "bellOff" : "bell",
      active: guildNotifLevel(g.id) === l.id,
      onClick: () => setGuildNotifs(g.id, l.id),
    })),
    { sep: true },
    { label: "Guild emoji", icon: "smile", onClick: () => openGuildPage("emoji", g) },
    g.isOwner && { label: "Rename guild", icon: "edit", onClick: () => (S.modal = { kind: "rename" }) },
    canRoles && { label: "Roles & permissions", icon: "spark", onClick: () => openGuildPage("roles", g) },
    g.canManage && { label: "Banned members", icon: "door", onClick: () => openGuildPage("bans", g) },
    { sep: true },
    archiveGuildItem(g),
    {
      label: leaveGuildLabel(g),
      icon: g.isOwner ? "trash" : "door",
      danger: true,
      onClick: () => confirmLeaveGuild(g),
    },
  ].filter(Boolean);
}

// archiveGuildItem: the one menu row that archives or unarchives a guild, for
// every menu that offers it (the guild's menu everywhere, the settings header).
export function archiveGuildItem(g) {
  const archived = isGuildArchived(S.chatPrefs, g?.id);
  return {
    label: archived ? "Unarchive guild" : "Archive guild",
    icon: "archive",
    onClick: () => setGuildArchived(g, !archived),
  };
}

// confirmLeaveGuild: leaving is destructive and irreversible for the owner, so
// it always goes through a confirm — wherever it's triggered from.
//
// It is the ONLY copy of this dialog. There were four: this one and three
// hand-copies, in the chat header, the guild hub and the phone shell. All three
// said the same flat sentence — "Its messages will be removed from this device"
// — to an owner deleting a guild and to a member leaving one, which is the
// question people actually want answered and the one the copy skipped. Two of
// them also emptied S.messages by hand instead of calling clearFeed(), so the
// pagination cursor and any imported archive from the guild you just left
// stayed live under the next guild you opened. A dialog that appears in four
// places is one dialog; the copies were three chances to be wrong.
// leaveGuildLabel / leaveGuildCopy: the words, in one place, so the menu row,
// the phone sheet, the hub's danger page and the confirm cannot disagree.
//
// "Delete guild" was the owner's label, in a section headed DANGER ZONE, and to
// anyone who has run a community that sentence means the guild is gone. It is
// not: it is a local unsubscribe. Every other member keeps their copy and the
// guild runs on — without an owner, which is the part that actually costs
// something and which the label never mentioned. Concord has no way to close a
// guild yet, so the label says what the button does instead of promising what
// the product cannot deliver.
export function leaveGuildLabel(g) {
  if (!g) return "Leave";
  if (g.kind === "dm" && (g.dmMembers ?? 2) <= 2) return "Close conversation";
  if (g.kind === "dm") return "Leave group";
  return g.isOwner ? "Leave and delete my copy" : "Leave guild";
}

export function leaveGuildCopy(g) {
  // A 1:1 conversation (Notes included) is only CLOSED, never destroyed: the
  // backend keeps membership, subscriptions and history, and messaging each
  // other brings it straight back. Saying "delete" there would be a lie.
  const closeDM = g?.kind === "dm" && (g.dmMembers ?? 2) <= 2;
  if (closeDM) {
    return {
      title: `Close "${g.name}"?`,
      body: "The conversation is hidden from your list — messaging each other brings it back.",
      confirmLabel: "Close",
    };
  }
  // Honest about what actually happens: removal is from THIS side and it
  // sticks — linked devices and old invites won't quietly re-add it. For an
  // owner, other members keep their copy, and nobody can admit or remove
  // anybody afterwards unless an heir was named first.
  return {
    title: `Leave "${g?.name || "this guild"}" and delete your copy?`,
    body: g?.isOwner
      ? "Its messages are removed from this device and it won't come back on its own. Other members keep their copy — but nobody will be able to add or remove members after you go."
      : "Its messages are removed from this device, and you won't be re-added automatically. Rejoining takes a new invite.",
    confirmLabel: g?.isOwner ? "Leave & delete" : "Leave",
  };
}

// leaveGuildNow performs it. Split out from the confirm because the hub's
// danger page raises its OWN ConfirmDialog inline — a page that swaps itself
// for a question and then, on Cancel, leaves you standing in the chat pane is
// not a page you can back out of.
export async function leaveGuildNow(g) {
  if (!g) return;
  const closeDM = g.kind === "dm" && (g.dmMembers ?? 2) <= 2;
  S.modal = null;
  S.modalStack = [];
  await api.leaveGuild(g.id);
  S.activeGuildId = "";
  S.activeChannelId = "";
  clearFeed();
  await refreshGuilds();
  // A real guild first. Every account now has a Notes self-DM from the moment
  // it exists, so "the first guild in the list" is Notes far more often than
  // not — and landing in your own scratchpad after leaving a community is not
  // where you were trying to go. Same rule the boot path uses when it picks
  // somewhere to open.
  const next = S.guilds.find((x) => x.kind !== "dm") || S.guilds[0];
  if (next) selectGuild(next.id);
  flash(closeDM ? "Conversation closed" : g.isOwner ? "Left and deleted your copy" : "Left guild");
}

export function confirmLeaveGuild(g) {
  if (!g) return;
  const copy = leaveGuildCopy(g);
  S.modal = { kind: "confirm", ...copy, onConfirm: () => leaveGuildNow(g) };
}

// commitRail persists the guild-rail layout (ordering + folders). Device-local.
export function commitRail(items) {
  S.rail = items;
  saveJSON("concord.rail", items);
}

// setPref updates a persisted privacy preference.
export function setPref(key, value) {
  S.prefs = { ...S.prefs, [key]: value };
  saveJSON("concord.prefs", S.prefs);
  if (Object.hasOwn(LOOK, key)) rememberLook();
  // Box art switched on: entries added while it was off have no cover yet.
  if (key === "gameCovers" && value) backfillGameCovers();
}

// backfillGameCovers looks up box art for your own collection's entries that
// were saved without it, and saves what it finds (lib/coverbackfill.js). Runs
// only while "Game box art" AND "Game title search" are both on: the lookup is
// a title search, so it is what the search switch discloses, through the same
// backend proxy. One run at a time; misses are remembered for a few days.
let coverRun = null;
const COVER_MISSES = "concord.gameCoverMisses";
export function backfillGameCovers() {
  if (coverRun) return coverRun;
  const wanted = () => !!S.prefs.gameCovers && !!S.offDevice.gameSearch;
  if (!wanted()) return Promise.resolve(0);
  coverRun = runBackfill({
    wanted,
    games: async () => (await api.identity())?.games || [],
    search: (name) => api.searchGames(name),
    loadMisses: () => loadJSON(COVER_MISSES, {}),
    saveMisses: (m) => saveJSON(COVER_MISSES, m),
    saveGames: async (next) => {
      await api.setGames(next);
      S.identity = await api.identity();
      refreshRightPanel().catch(() => {});
    },
    sleep: (ms) => new Promise((r) => setTimeout(r, ms)),
  })
    .catch(() => 0)
    .finally(() => (coverRun = null));
  return coverRun;
}

// refreshOffDeviceSearch pulls both backend-held search switches. Failures are
// swallowed on purpose: an older backend has neither method, and the panel is
// better off showing the shipped defaults than an error nobody can act on.
export async function refreshOffDeviceSearch() {
  const [game, gif] = await Promise.all([
    api.gameSearchEnabled().catch(() => S.offDevice.gameSearch),
    api.gifSearchEnabled().catch(() => S.offDevice.gifSearch),
  ]);
  S.offDevice = { gameSearch: !!game, gifSearch: !!gif };
}

// setOffDeviceSearch flips one switch, optimistically, and puts it back if the
// backend refuses — the same shape the other backend-held privacy switches use.
// key is "gameSearch" | "gifSearch".
export async function setOffDeviceSearch(key, on) {
  const was = S.offDevice[key];
  S.offDevice = { ...S.offDevice, [key]: on };
  try {
    if (key === "gameSearch") await api.setGameSearchEnabled(on);
    else await api.setGifSearchEnabled(on);
    if (key === "gameSearch" && on) backfillGameCovers();
  } catch (err) {
    S.offDevice = { ...S.offDevice, [key]: was };
    flash(err);
  }
}

// moveChannelToCategory reassigns a channel's category (preserving type/order/topic).
// The icon for a channel kind. Shared, because the sidebar and the chat header
// each used to carry their own copy of this and the header's had no case for
// voice — so opening a voice channel's chat showed it as a # channel.
// "thread" is a forum POST, which is a real channel with a parent — and it fell
// through to `hash`, so a phone's top bar announced a bug report as
// "# Voice drops after ~40 minutes on a flaky link". A post is not a text
// channel and does not appear in the channel list; the honest thing to say is
// that it lives in a forum, which is also what the back arrow beside it says.
// A text channel set to draw as a dashboard (lib/dashboard.js) has a glyph of
// its own, so the list says which channels are walls before you open one.
export const channelTypeIcon = (t, view = "") =>
  view === "dashboard" && (t || "text") === "text"
    ? "dashboard"
    : t === "voice"
    ? "speaker"
    : t === "announcement"
      ? "megaphone"
      : t === "forum" || t === "thread"
        ? "forum"
        : "hash";

// The channel kinds a channel can be turned into. Threads aren't here: a thread
// belongs to its forum and only makes sense inside it.
export const CHANNEL_TYPES = [
  { id: "text", label: "Text", icon: "hash" },
  { id: "voice", label: "Voice", icon: "speaker" },
  { id: "announcement", label: "Announcement", icon: "megaphone" },
  { id: "forum", label: "Forum", icon: "forum" },
];

// setChannelType converts a channel in place. Nothing is destroyed by this —
// messages stay where they are and a voice channel's chat is still reachable —
// so the two guards below are about not surprising anyone, and both are
// reversible by converting back.
export async function setChannelType(channel, type) {
  const current = channel.type || "text";
  if (type === current) return;

  // Pulling the floor out from under a live call: everyone in it would be
  // talking in a channel that no longer has a call.
  const inCall = Object.keys(own(S.voiceRosters, channel.id) || {}).length > 0 || S.voice?.channelId === channel.id;
  if (current === "voice" && inCall) {
    flash("There's a call in this channel right now — end it first", "error");
    return;
  }

  // A forum's threads are channels parented to it, and the sidebar only shows
  // threads under a forum. Convert the forum away and they're still there but
  // nowhere to be seen, which looks exactly like data loss unless we say so.
  const threads = (activeGuild()?.channels || []).filter((c) => c.parent === channel.id).length;
  const apply = async () => {
    try {
      await api.setChannelMeta(
        S.activeGuildId,
        channel.id,
        type,
        channel.category || "",
        channel.position || 0,
        channel.topic || "",
      );
      await refreshGuilds();
      flash(`#${channel.name} is now a ${type} channel`, "success");
    } catch (err) {
      flash(err);
    }
  };
  // Every conversion is confirmed, and the confirmation says what SURVIVES.
  // Turning a two-hundred-message text channel into a voice room was one
  // unannounced click in a menu, right beside Rename and Delete, and the
  // reassuring half — that nothing is thrown away — was written down only in
  // this comment where nobody could read it.
  const survives =
    current === "forum" && threads
      ? `Its ${threads} post${threads === 1 ? "" : "s"} and every message in them stay on disk, but the board is hidden until you turn it back into a forum.`
      : type === "voice"
        ? "Its messages stay, and the chat alongside the call is where you will find them."
        : current === "voice"
          ? "The chat that ran alongside the call becomes the channel, with every message still in it."
          : "Nothing is deleted — the same messages, read a different way. Converting back restores the old view.";
  S.modal = {
    kind: "confirm",
    title: `Turn #${channel.name} into a ${type} channel?`,
    body: survives,
    confirmLabel: "Convert",
    danger: false,
    onConfirm: () => {
      S.modal = null;
      apply();
    },
  };
}

export async function moveChannelToCategory(channel, categoryId) {
  try {
    await api.setChannelMeta(
      S.activeGuildId,
      channel.id,
      channel.type || "",
      categoryId,
      channel.position || 0,
      channel.topic || "",
    );
    await refreshGuilds();
  } catch (err) {
    flash(err);
  }
}

// reorderChannel places `channel` at display index `index` inside `categoryId`
// (an empty string = uncategorized), then renumbers that category's channels to
// sequential positions so the sidebar's position-sort renders exactly the
// dropped order. Positions/categories are applied to local state first (S is
// deeply reactive, so the list snaps into place immediately), then persisted —
// only rows whose category or position actually changed hit the API. On
// failure, refreshGuilds() restores the backend's truth.
export async function reorderChannel(channel, categoryId, index) {
  const g = S.guilds.find((x) => x.id === S.activeGuildId);
  if (!g) return;
  const inCat = (c) => (c.category || "") === categoryId;
  const byPos = (a, b) => (a.position || 0) - (b.position || 0);
  const before = g.channels.filter(inCat).sort(byPos).map((c) => c.id);
  const list = g.channels.filter((c) => inCat(c) && c.id !== channel.id).sort(byPos);
  list.splice(Math.max(0, Math.min(index, list.length)), 0, channel);
  // Dropped back into its own slot? The visible order is unchanged — skip the
  // renumbering writes entirely.
  if (before.join("\n") === list.map((c) => c.id).join("\n")) return;
  const moves = list
    .map((c, i) => ({ c, pos: i }))
    .filter(({ c, pos }) => (c.category || "") !== categoryId || (c.position || 0) !== pos);
  for (const { c, pos } of moves) {
    c.category = categoryId;
    c.position = pos;
  }
  try {
    for (const { c, pos } of moves) {
      await api.setChannelMeta(S.activeGuildId, c.id, c.type || "", categoryId, pos, c.topic || "");
    }
    await refreshGuilds();
  } catch (err) {
    flash(err);
    await refreshGuilds();
  }
}

// setChannelTopic updates a channel's topic (preserving type/category/order).
export async function setChannelTopic(channel, topic) {
  try {
    await api.setChannelMeta(
      S.activeGuildId,
      channel.id,
      channel.type || "",
      channel.category || "",
      channel.position || 0,
      topic,
    );
    await refreshGuilds();
  } catch (err) {
    flash(err);
  }
}

// In place, one key: S.unread is deep state, so only what reads THIS channel's
// entry re-runs — the one tile, the one row. Replacing the whole object (as
// this did) re-ran every guild's tally on the strip, the channel list and the
// palette for every message that arrived anywhere, which with a sidebar of
// guilds was most of the cost of a busy guild in the background.
// S.unreadTick is for the few readers that care that SOMETHING changed.
function bumpUnread(channelId, mention) {
  const cur = own(S.unread, channelId) || { count: 0, mentions: 0 };
  S.unread[channelId] = { count: cur.count + 1, mentions: cur.mentions + (mention ? 1 : 0) };
  S.unreadTick++;
}

// countChannelUnread tallies one channel's unread from its history and the
// last-read cursor. Returns null for "nothing unread".
async function countChannelUnread(channelId) {
  return tallyUnread((await api.messages(channelId)) || [], channelId);
}

// tallyUnread is countChannelUnread's arithmetic over rows already in hand.
function tallyUnread(msgs, channelId) {
  const since = own(lastRead, channelId) ? new Date(own(lastRead, channelId)) : null;
  let count = 0;
  let mentions = 0;
  for (const m of msgs) {
    // Match the live counter: normal messages from others count — and so do
    // relayed GUEST messages, which are real chat even though our own key signed
    // them (the host relays them; someone else said them).
    if (!countsAsChat(m) || m.deleted) continue;
    if (m.kind !== "guest" && m.sender === S.identity.fingerprint) continue;
    if (since && new Date(m.sent) <= since) continue;
    count++;
    if (isMentionOfSelf(m)) mentions++;
  }
  return count ? { count, mentions } : null;
}

// Recompute unread counts for every channel from persisted last-read marks —
// called once after login so a refresh doesn't wipe the badges. Applied
// per-channel as each count lands (never a wholesale S.unread swap at the
// end): live bumps arriving during the awaits must not be clobbered.
//
// Fast path: a single backend call counts unread per channel in SQL with NO
// decryption, so the common case (a read channel) costs nothing. Only channels
// the cheap count flags as non-empty are decrypted — and only to get the exact
// "from others" count and the mention tally, which need message content.
async function recomputeUnread() {
  const since = {};
  for (const g of S.guilds) {
    for (const c of g.channels) {
      if (c.id === S.activeChannelId && readingNow()) continue;
      put(since, c.id, own(lastRead, c.id) || "");
    }
  }
  let counts = null;
  try {
    counts = await api.unreadCounts(since);
  } catch {
    /* fall through to the per-channel path below */
  }
  // The channels whose cheap count needs its exact form (own lines out,
  // mentions counted): fetched together, a batch at a time, and only the rows
  // past each cursor — not each channel's whole newest page, one call per
  // channel, which after an unlock was most of the core's work for seconds.
  const refine = [];
  for (const g of S.guilds) {
    for (const c of g.channels) {
      if (c.id === S.activeChannelId && readingNow()) continue;
      // With a working cheap count, skip channels that have nothing past the
      // cursor without ever touching the DB's ciphertext.
      //
      // But `counts` is a snapshot taken before this loop, and every await in
      // it yields to the live message path: a badge bumpUnread lit AFTER the
      // snapshot must not be deleted on the snapshot's stale say-so. A channel
      // that currently shows a badge falls through to the fresh per-channel
      // count instead — authoritative either way, and the fast path still
      // covers the common case (read channel, no badge).
      if (counts && !own(counts, c.id) && !own(S.unread, c.id)) continue;
      refine.push(c.id);
    }
  }
  let batched = true;
  for (let i = 0; i < refine.length && batched; i += 40) {
    const chunk = refine.slice(i, i + 40);
    const ask = {};
    for (const id of chunk) put(ask, id, own(lastRead, id) || "");
    let rows;
    try {
      rows = (await api.unreadMessages(ask)) || {};
    } catch {
      batched = false; // an older core: the per-channel path below
      break;
    }
    S.unread = mergeUnreadChunk(S.unread, chunk, rows, tallyUnread);
  }
  if (batched) return;
  for (const id of refine) {
    try {
      const u = await countChannelUnread(id);
      const next = { ...S.unread };
      if (u) next[id] = u;
      else delete next[id];
      S.unread = next;
    } catch {
      /* channel unreadable right now — skip */
    }
  }
}

// syncReadState pulls the backend's account-wide read cursors (which include
// reads from other sessions and linked devices) and adopts them. The core's
// mark wins even when it is LOWER than this page's copy: a page whose clock ran
// fast stored marks hours ahead in localStorage, and merging newest-wins here
// would have restored the very marks the core repairs (readstate.go).
// ---- pinned and archived chats ----
// The records live in the backend (encrypted store, synced only between this
// account's own devices); the UI mirrors them and re-reads on the chat-prefs
// event. Ordering rules are in lib/chatlist.js.
async function syncChatPrefs() {
  try {
    S.chatPrefs = (await api.chatPrefs()) || {};
  } catch {
    /* backend without pins — the list just stays in activity order */
  }
}

export function chatId(dm) {
  return chatIdOf(dm);
}

export async function setChatPinned(dm, pinned) {
  const id = chatIdOf(dm);
  if (!id) return;
  if (pinned) {
    const can = canPin(dmList(), S.chatPrefs);
    if (!can.ok) return flash(can.message, "error");
  }
  try {
    await api.setChatPinned(id, pinned);
    await syncChatPrefs();
  } catch (e) {
    flash(e);
  }
}

export async function setChatArchived(dm, archived) {
  const id = chatIdOf(dm);
  if (!id) return;
  try {
    await api.setChatArchived(id, archived);
    await syncChatPrefs();
    if (archived) {
      // Say once what brings it back.
      flash("Archived. A new message brings it back unless the chat is muted.", "info", {
        label: "Undo",
        run: () => setChatArchived(dm, false),
      });
    }
  } catch (e) {
    flash(e);
  }
}

// Archiving a guild: it leaves the rail and its folder for the Archived entry
// at the end, and goes quiet. Only this account's devices know. Undo is one
// press on the toast, and Unarchive is in the same menu.
export async function setGuildArchived(g, archived) {
  if (!g?.id) return;
  try {
    await api.setGuildArchived(g.id, archived);
    await syncChatPrefs();
    flash(
      archived ? `${g.name} archived. Only you see this; it stays until you unarchive it.` : `${g.name} is back in your guilds.`,
      "info",
      { label: "Undo", run: () => setGuildArchived(g, !archived) },
    );
  } catch (e) {
    flash(e);
  }
}

export async function moveChatPin(dm, dir) {
  const ids = movePin(arrange(dmList(), S.chatPrefs).pinned, chatIdOf(dm), dir);
  try {
    await api.setChatPinOrder(ids);
    await syncChatPrefs();
  } catch (e) {
    flash(e);
  }
}

// ---- pinned guild channels (the sidebar's Pinned section) ----
// The same private record as a pinned chat, so the same home: the backend's
// encrypted store, synced only between this account's own devices over the
// Notes self-group. Never sent to anyone else, never in guild state.
export const channelPins = () => pinnedChannels(S.guilds, S.chatPrefs);

export async function setChannelPinned(channelId, pinned) {
  if (!channelId) return;
  if (pinned) {
    const can = canPinChannel(channelPins());
    if (!can.ok) return flash(can.message, "error");
  }
  try {
    await api.setChatPinned(channelId, pinned);
    await syncChatPrefs();
  } catch (e) {
    flash(e);
  }
}

// orderChannelPins: ids is the whole pinned list in its new order.
export async function orderChannelPins(ids) {
  if (!ids) return;
  try {
    await api.setChatPinOrder(ids);
    await syncChatPrefs();
  } catch (e) {
    flash(e);
  }
}

export const moveChannelPin = (channelId, dir) => orderChannelPins(movePinned(channelPins(), channelId, dir));

async function syncReadState() {
  try {
    adoptMarks((await api.readState()) || {});
  } catch {
    /* backend without read-state support — local cursors still work */
  }
}

// countsAsChat: a message a human said in the room — a normal message, or a
// browser guest's relayed one. System notices, call notices, reactions etc. are
// bookkeeping and never count, and neither does a bare game move: the board is
// one card that updates in place, so twenty turns are twenty messages on the
// wire and one thing to look at. A badge of 20 for a game two other people are
// playing is the badge lying about what is waiting for you.
export const countsAsChat = (m) => (m.kind === "" || m.kind === "guest") && !isGameToken(m.content);

// The oldest `sent` we have actually fetched for the active channel — the
// scroll-up pagination cursor (kept separate from S.messages so live inserts
// can't move it).
let feedOldest = "";
// Which filling of the feed a history fetch is for. The channel id alone is
// not enough: leave a channel and come back while its first page is still in
// flight, and the old answer matches the id again and lands on the new feed,
// with the cursor and the landing of a visit that is already over.
let feedSeq = 0;
// The rows of the last channels you were in, so going back to one paints in
// the same frame as the click (lib/feedcache.js). Memory only: a reload, a
// lock or a logout starts from the store again.
const feedCache = createFeedCache({ max: 30, rows: 200 });

// clearFeed empties everything scoped to "the channel currently on screen".
export function clearFeed() {
  feedSeq++;
  S.messages = [];
  feedOldest = "";
  clearArchive();
}

// ---- the imported archive above live history ----------------------------
//
// A guild's chronicle is a signed index every member holds; the pages behind it
// are fetched from whoever has them, only when somebody scrolls that far back.
// From the feed's point of view it is simply more history: the same cursor, the
// same "hold the reader's position" discipline as loadOlder, reached once live
// history has run out.

// archiveGen counts clears. A page asked for before the feed was cleared (a
// channel reopened while a page was in flight) must not land in the new
// feed: prepended above rows read after it, it put the archive's oldest page
// BELOW its newest, so the archive seemed to end years early and joined
// today's messages with no gap.
let archiveGen = 0;

function clearArchive() {
  archiveGen++;
  S.archiveRows = [];
  S.archiveLoading = false;
  S.archiveReachedStart = false;
  S.archiveWaiting = false;
  S.archiveNewerGap = false;
}

// refreshChronicle loads the active guild's archive index. Absence is the
// ordinary answer — most guilds have never imported anything — so a failure
// here is silent rather than a toast on every channel switch.
export async function refreshChronicle(guildID = S.activeGuildId) {
  if (!guildID) {
    S.chronicle = null;
    return;
  }
  let view = null;
  try {
    view = await api.chronicleInfo(guildID);
  } catch {
    view = null;
  }
  // Another guild was opened while this was in flight.
  if (S.activeGuildId !== guildID) return;
  S.chronicle = view && view.id ? view : null;
  refreshChronLinks(guildID);
  refreshBridge(guildID);
}

// refreshBridge loads the active guild's bridge policy and newest status,
// for the live chip, the read-only composer and the status page. A guild
// without a bridge is the ordinary answer, so failures are silent.
export async function refreshBridge(guildID = S.activeGuildId) {
  if (!guildID) {
    S.bridge = null;
    return;
  }
  let policy = null;
  let status = null;
  try {
    [policy, status] = await Promise.all([api.bridgePolicy(guildID), api.bridgeStatus(guildID)]);
  } catch {
    policy = null;
  }
  if (S.activeGuildId !== guildID) return;
  S.bridge = policy ? { policy, status: status || null } : null;
}

// refreshChronLinks loads the archive's links and the viewer's own claims
// (docs/MIGRATION-DISCORD.md 2.6), and the owner's queue. The rows and the
// card read these by author index, so a link confirmed, withdrawn or
// unlinked anywhere redraws every row without reloading a page.
// The guild S.chronMine was last read for: a confirmation is news only
// against a list read for the same guild.
let chronMineFor = "";
const chronAnnounced = new Set();

export async function refreshChronLinks(guildID = S.activeGuildId) {
  if (!guildID || !S.chronicle) {
    S.chronLinks = {};
    S.chronMine = [];
    S.chronQueue = [];
    S.chronExpired = [];
    S.chronClosed = {};
    S.chronOffers = [];
    return;
  }
  const isOwner = !!S.guilds.find((g) => g.id === guildID)?.isOwner;
  const [links, mine, queue, closed, offers] = await Promise.all([
    api.chronicleLinks(guildID).catch(() => null),
    api.chronicleLinkMine(guildID).catch(() => []),
    isOwner ? api.chronicleLinkQueue(guildID).catch(() => []) : Promise.resolve([]),
    api.chronicleClosedNames(guildID).catch(() => []),
    isOwner ? Promise.resolve([]) : api.chronicleMyOffers(guildID).catch(() => []),
  ]);
  if (S.activeGuildId !== guildID) return;
  S.chronOffers = offers || [];
  S.chronClosed = Object.fromEntries((closed || []).map((a) => [a, true]));
  const byAuthor = {};
  for (const l of links || []) byAuthor[l.author] = l;
  // A request of mine that the owner just confirmed: say so, once, where I
  // am. Nothing on screen changed for the member before: her rows turned
  // into her name somewhere up the feed, and only the owner was told.
  const me = S.identity?.fingerprint || "";
  if (me && chronMineFor === guildID) {
    for (const a of confirmedForMe(S.chronMine, links, me)) {
      // Once: the claim is spent a moment after the table lands, so a
      // refresh between the two still lists it as pending.
      const k = `${guildID}|${a.author}`;
      if (chronAnnounced.has(k)) continue;
      chronAnnounced.add(k);
      const g = S.guilds.find((x) => x.id === guildID);
      const owner = g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "The owner";
      flash(`${owner} linked ${a.name || "your old name"} to you. Those messages now show your name.`, "success", {
        label: "Show",
        run: () => (S.modal = { kind: "chronLink", guildId: guildID, author: a.author, name: a.name || "", avatar: "" }),
      });
    }
  }
  chronMineFor = guildID;
  S.chronLinks = byAuthor;
  if (acct.ready) {
    const seeded = liveNoticeSeed(acct.getItem(LIVE_NOTICE_KEY), guildID, links, S.identity?.fingerprint || "");
    if (seeded) acct.setItem(LIVE_NOTICE_KEY, seeded);
    S.chronLiveNotice = acct.getItem(LIVE_NOTICE_KEY) || "";
  }
  S.chronMine = mine || [];
  // The queue holds live requests; ones that went unanswered for 90 days
  // come flagged, shown apart for a few days and counted nowhere.
  S.chronQueue = (queue || []).filter((q) => !q.expired);
  S.chronExpired = (queue || []).filter((q) => q.expired);
  // Mirrored rows carry who they are drawn as, decided by the core from the
  // owner's table (DISCORD-BRIDGE 15.3): when it changes, the rows on screen
  // are fetched again in place.
  if (S.messages.some((m) => m.mirror)) catchUpChannel();
}


// loadChronStats reads the archive's per-author counts once a card wants
// them. Counted by the core over the pages this device holds; while that is
// not all of them it is read again on the next card, since pages arrive as
// the archive is read.
let chronStatsBusy = false;
export async function loadChronStats(guildID = S.activeGuildId) {
  if (!guildID || !S.chronicle || chronStatsBusy) return;
  const have = S.chronStats;
  if (have && have.archive === S.chronicle.id && have.complete) return;
  chronStatsBusy = true;
  try {
    const v = await api.chronicleAuthorStats(guildID);
    if (S.activeGuildId === guildID && v) S.chronStats = v;
  } catch {
    // The card simply says less.
  } finally {
    chronStatsBusy = false;
  }
}

// archiveFace is the face an archived row draws for its author (2.10): the
// archive's own, or, when the persona is linked and every client rule holds
// (the core's link.look), the member's live name in this guild (the nickname
// where one is set) and picture, with the archive's name kept beside it.
// Resolved here, at render time, from the member list and the member's
// profile: nothing about the face is stored with the link or the row, so a
// change of name, nickname or picture, or a member leaving, redraws every
// row at once.
export function archiveFace(authorIx, name, avatar) {
  const link = authorIx >= 0 ? S.chronLinks?.[authorIx] || null : null;
  if (link?.look) {
    const mem = memberByFpr(link.member);
    const f = faceFor(link.member);
    return linkedFace(link, { name, avatar }, { name: mem?.name || f.name, image: mem?.avatar || f.image || "", color: mem?.color || f.color });
  }
  return linkedFace(null, { name, avatar, color: tintFor(name || "?") }, null);
}

// archiveChannel is the archived channel whose history sits above the one on
// screen, matched on the mapping the import recorded. "" mapped means the
// import put it nowhere, and nothing should render.
export function archiveChannel() {
  const ch = S.activeChannelId;
  if (!ch || !S.chronicle) return null;
  return S.chronicle.channels?.find((c) => c.mapped === ch && c.messages > 0) || null;
}

// loadArchiveOlder pages the archive backwards from the oldest row on screen.
// Returns how many rows were prepended, so the feed can restore scroll by the
// exact height the content grew — the same contract loadOlder has.
//
// Pages are fetched as the reader scrolls, on any connection: a page is read
// because somebody scrolled to it, which is as explicit as asking gets. (The
// backend still refuses a billed connection unless told, hence the true.)
export async function loadArchiveOlder(onApply) {
  const guildID = S.activeGuildId;
  const chan = archiveChannel();
  if (!guildID || !chan || S.archiveLoading || S.archiveReachedStart) return 0;
  S.archiveLoading = true;
  const gen = archiveGen;
  let prepended = 0;
  try {
    // The cursor is the oldest row we hold; nothing yet means "start at the
    // newest", which the backend spells 0.
    const before = S.archiveRows.length ? S.archiveRows[0].nano : 0;
    const page = await api.chronicleMessages(guildID, chan.id, before, 100, true);
    if (gen !== archiveGen || S.activeGuildId !== guildID || archiveChannel()?.id !== chan.id) return 0;
    // Nobody connected holds this page. Not the end of history and not an
    // error: wait in place, and ask again when a member connects.
    // Rows may come WITH the flag: read up to a page nobody holds yet. They
    // are drawn, and the feed waits at the missing page; a short page here
    // is not the start of the archive.
    const waiting = !!page?.unavailable;
    S.archiveWaiting = waiting;
    if (waiting && !page?.messages?.length) return 0;
    const older = page?.messages || [];
    if (older.length === 0) {
      S.archiveReachedStart = true;
      return 0;
    }
    // Deduplicate on the way in. The cursor is a nanosecond that has been
    // through a JSON number, which loses a couple of hundred nanoseconds of
    // precision at present-day epochs — enough to hand back the row it was
    // taken from, never enough to skip one.
    const have = new Set(S.archiveRows.map((r) => r.id).filter(Boolean));
    const fresh = older.filter((r) => !r.id || !have.has(r.id));
    if (fresh.length) {
      onApply?.();
      S.archiveRows = [...fresh, ...S.archiveRows];
    }
    prepended = fresh.length;
    // The first page is the newest the archive can give. When it ends short
    // of the channel's last archived message (a page between could not be
    // read), the stretch below it is not loaded: say so with the "later
    // archived messages" line rather than join it to the live history.
    if (before === 0 && archiveEndsEarly(S.archiveRows, chan)) S.archiveNewerGap = true;
    // A short page is the end of this channel's archive. So is a full page that
    // was entirely a repeat, which is what a cursor that failed to advance
    // looks like.
    if (!waiting && (older.length < 100 || prepended === 0)) S.archiveReachedStart = true;
  } catch (err) {
    // One unreachable page must not look like the end of history: say so, and
    // let the reader try again by scrolling.
    if (gen === archiveGen) flash(err);
  } finally {
    // A clear while this page was in flight reset the flag already, and a
    // newer read may own it now.
    if (gen === archiveGen) S.archiveLoading = false;
  }
  return prepended;
}

// loadArchiveNewer reads on below a window jumpToArchived opened: the next
// page after the newest archive row on screen. Appended below the reader, so
// nothing on screen moves.
export async function loadArchiveNewer() {
  const guildID = S.activeGuildId;
  const chan = archiveChannel();
  if (!guildID || !chan || S.archiveLoading || !S.archiveNewerGap || !S.archiveRows.length) return 0;
  S.archiveLoading = true;
  const gen = archiveGen;
  try {
    const after = S.archiveRows[S.archiveRows.length - 1].nano;
    const page = await api.chronicleMessagesAfter(guildID, chan.id, after, 100, true);
    if (gen !== archiveGen || S.activeGuildId !== guildID || archiveChannel()?.id !== chan.id) return 0;
    // Nobody connected holds the next page: the button stays, and works once
    // its holder is back. Rows read before that page are drawn.
    const newer = page?.messages || [];
    const have = new Set(S.archiveRows.map((r) => r.id).filter(Boolean));
    const fresh = newer.filter((r) => !r.id || !have.has(r.id));
    if (fresh.length) S.archiveRows = [...S.archiveRows, ...fresh];
    if (page?.unavailable) return fresh.length;
    if (newer.length < 100 || fresh.length === 0) S.archiveNewerGap = false;
    return fresh.length;
  } catch (err) {
    if (gen === archiveGen) flash(err);
    return 0;
  } finally {
    if (gen === archiveGen) S.archiveLoading = false;
  }
}

// jumpToArchived opens an archived message where it sits in its channel's
// archive: a picture or file from the Media tab. The live history is paged to
// its start (the archive sits above it), and the archive is opened as a
// window ending at the message, with "Show later archived messages" below it
// to read on; scrolling up pages further back as usual.
export async function jumpToArchived(channelId, archiveId, nano) {
  if (channelId && channelId !== S.activeChannelId && !(await jumpToChannel(channelId))) {
    flash("You're not in that conversation");
    return false;
  }
  const ch = S.activeChannelId;
  for (let i = 0; i < 100 && S.feedLoading && S.activeChannelId === ch; i++) await sleep(50);
  jumping = true;
  cutRest?.();
  try {
    for (let p = 0; p < JUMP_MAX_PAGES && !S.feedReachedStart && !S.historyError; p++) {
      await loadOlder();
      if (S.activeChannelId !== ch) return false;
    }
    const chan = archiveChannel();
    const guildID = S.activeGuildId;
    if (!S.feedReachedStart || !chan || !guildID) {
      flash("Scroll up in the channel to reach that message", "info");
      return false;
    }
    if (!S.archiveRows.some((r) => r.id === archiveId)) {
      for (let i = 0; i < 100 && S.archiveLoading; i++) await sleep(50);
      // A microsecond past the message: the time crosses JSON as a double,
      // which keeps about a quarter of a microsecond at present-day epochs.
      const page = await api.chronicleMessages(guildID, chan.id, Number(nano) + 1000, 100, true);
      if (S.activeChannelId !== ch) return false;
      const rows = page?.messages || [];
      if (!rows.some((r) => r.id === archiveId)) {
        flash("That archived message isn't on this device yet", "info");
        return false;
      }
      S.archiveRows = rows;
      S.archiveReachedStart = rows.length < 100;
      S.archiveNewerGap = true;
    }
    await tick();
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
    return scrollToMessage(archiveId, true);
  } finally {
    jumping = false;
  }
}

// isMentionOfSelf answers "does this message address me?" — the same question
// the unread counter, the alert sound and the row highlight all ask, so they had
// better agree. Exported for the last of those: the renderer's own
// `.mention-self` class is close but not the same thing, since it also fires on
// an @everyone you typed yourself.
export function isMentionOfSelf(m) {
  return mentionsSelf(m, { self: S.identity.fingerprint, name: S.displayName, roles: myRoleNames });
}

// isAlertWordHit answers "does this message contain one of MY words?" — the
// device-local half of the mention treatment. It is a separate question from
// isMentionOfSelf on purpose: a mention is something the author aimed at you,
// and an alert word is something you asked to be told about. The row says which
// one happened, and your own messages never count as either.
export function alertWordIn(m) {
  if (!S.alertWords.length) return "";
  if (m.kind !== "" && m.kind !== "guest") return "";
  if (m.sender === S.identity.fingerprint) return "";
  // An unsigned copy from another member's history alerts nobody, as it
  // mentions nobody (lib/mention.js); the inbox leaves it out too.
  if (m.unverified) return "";
  return matchedAlertWord(m.content, S.alertWords);
}

// setAlertWords stores the list and nothing else does. It never reaches the
// core as state — the inbox query takes it as an argument on each call — so
// this write is the only place the list exists at rest, and it is this
// browser's own storage on this machine.
export function setAlertWords(words) {
  S.alertWords = normalizeAlertWords(words);
  saveJSON("concord.alertWords", S.alertWords);
  refreshInbox();
}

// ---- the activity inbox ----------------------------------------------------
//
// One query answers both things the UI needs: the list the panel shows and the
// number on the badge. It is a scan over the local store, so it is refreshed
// rather than maintained — there is no incremental state to get out of step
// with the messages, which is the failure mode a hand-kept mention counter has.
//
// The refresh is coalesced because a burst of arriving messages would otherwise
// ask for the same scan a dozen times in a second.
let inboxTimer = null;
export function refreshInbox({ soon = false } = {}) {
  if (!S.ready) return;
  clearTimeout(inboxTimer);
  inboxTimer = setTimeout(
    async () => {
      S.inbox = { ...S.inbox, loading: true };
      try {
        const page = await api.inbox(S.alertWords, 0, 50, false);
        // Entries cleared one by one on this device are no longer unread,
        // whatever the two timestamps say.
        const ids = pruneCleared(clearedIds(), page?.entries);
        if (page?.entries && ids.length !== clearedIds().length) saveCleared(ids);
        const seen = applyCleared(page?.entries, new Set(ids));
        S.inbox = {
          ...S.inbox,
          entries: seen.entries,
          unread: seen.unread,
          readAt: page?.readAt || 0,
          loading: false,
        };
        // The away summary's highlights come from these entries, and the inbox
        // lands after the counts do — so it picks them up now.
        captureCatchUps();
        settleCatchUps();
      } catch {
        // A failed refresh leaves the last answer on screen rather than
        // emptying the panel: an inbox that blanks itself when the core hiccups
        // reads as "nothing happened", which is the one thing it must not say.
        S.inbox = { ...S.inbox, loading: false };
      }
    },
    soon ? 0 : 1500,
  );
}

// markInboxRead clears the badge up to now. Local only — see ModalPrivacy: read
// state has never travelled to anyone but your own devices.
export async function markInboxRead() {
  const at = Date.now();
  try {
    await api.markInboxRead(at);
  } catch {
    /* the mark is a convenience; failing to move it loses nothing */
  }
  // Everything is read now; there is nothing left for the list to single out.
  saveCleared([]);
  S.inbox = {
    ...S.inbox,
    readAt: at,
    unread: 0,
    entries: S.inbox.entries.map((e) => ({ ...e, unread: false })),
  };
}

// ---- clearing one entry ----------------------------------------------------
//
// "I have dealt with this one", without reading its whole channel. The core's
// unread flag is two timestamps (the inbox mark and the channel's read mark)
// and cannot single out a message, so the cleared ids are kept here, in the
// account's own sealed store on this device. Bounded, and pruned to what the
// inbox still lists on every refresh (lib/digest.js).
let clearedCache = null;
function clearedIds() {
  if (clearedCache) return clearedCache;
  const v = loadJSON("concord.inboxCleared", []);
  clearedCache = Array.isArray(v) ? v.filter((x) => typeof x === "string") : [];
  return clearedCache;
}
function saveCleared(ids) {
  clearedCache = ids;
  saveJSON("concord.inboxCleared", ids);
}

// clearInboxEntry marks one entry dealt with: no longer unread here, and, in
// a guild with an away summary, visited (it and its channel, as landing on it
// would). Local only; nothing is sent.
export function clearInboxEntry(entry) {
  if (!entry?.messageId) return;
  if (!clearedIds().includes(entry.messageId)) saveCleared([...clearedIds(), entry.messageId]);
  const seen = applyCleared(S.inbox.entries, new Set(clearedIds()));
  S.inbox = { ...S.inbox, entries: seen.entries, unread: seen.unread };
  if (entry.guildId) {
    visitCatchUp(entry.guildId, `m:${entry.messageId}`);
    if (entry.channelId) visitCatchUp(entry.guildId, `c:${entry.channelId}`);
  }
}

// replyToInboxEntry answers an entry from the Inbox: a real reply to that
// message in its own channel, sent like any other. Answering it is dealing
// with it, so the entry is cleared. Throws what the send throws.
export async function replyToInboxEntry(entry, text) {
  const body = String(text || "").trim();
  if (!entry?.channelId || !entry?.messageId || !body) return false;
  await api.sendMessage(entry.channelId, body, entry.messageId);
  clearInboxEntry(entry);
  return true;
}

// ---- there and back --------------------------------------------------------
//
// Opening an entry goes to the message in its conversation. Back from there
// returns to the Inbox where it was left: same scroll position, same selected
// row. The place is remembered for this session only, and only while you are
// still in the conversation the Inbox sent you to; go anywhere else and Back
// means what it always did.
let inboxPlace = null; // { channelId, tab, scroll, sel, at }
const INBOX_PLACE_MS = 30 * 60_000;

// rememberInboxPlace is called by the Inbox as it sends you somewhere.
export function rememberInboxPlace(channelId, place) {
  inboxPlace = channelId ? { channelId, tab: S.modal?.tab === "inbox", at: Date.now(), ...place } : null;
}

// takeInboxPlace hands the Inbox the place to restore, once.
export function takeInboxPlace() {
  const p = S.modal?.restore || null;
  if (p && S.modal) S.modal = { ...S.modal, restore: null };
  return p;
}

function inboxPlaceLive() {
  if (!inboxPlace) return null;
  if (Date.now() - inboxPlace.at > INBOX_PLACE_MS || inboxPlace.channelId !== S.activeChannelId) {
    inboxPlace = null;
    return null;
  }
  return inboxPlace;
}

// returnToInbox is the Back step: true when it took you back to the Inbox.
export function returnToInbox() {
  const p = inboxPlaceLive();
  if (!p || S.modal) return false;
  inboxPlace = null;
  S.modalStack = [];
  // On a phone the Inbox is a tab's page, and the tab bar belongs to Home:
  // leave the conversation as well, or the page would stand over it bare.
  if (S.isMobile) S.drawerOpen = true;
  S.modal = p.tab && S.isMobile ? { kind: "inbox", tab: "inbox", restore: p } : { kind: "inbox", restore: p };
  refreshInbox({ soon: true });
  return true;
}

// openInbox shows the panel and refreshes it, because the reason someone opens
// it is to find out what they have missed. It rides the modal stack rather than
// being a place of its own: on a phone that makes it a sheet with the app's own
// physics, and on desktop a dialog, from one component.
//
// `tab` opens it as the phone's Inbox TAB: a page under the tab bar rather than
// a sheet over it (Modal.svelte reads the stamp; MobileShell lights the tab).
export function openInbox({ tab = false } = {}) {
  // Opened by hand from the conversation it sent you to: the same return.
  const restore = inboxPlaceLive();
  inboxPlace = null;
  S.modalStack = [];
  S.modal = tab ? { kind: "inbox", tab: "inbox", restore } : { kind: "inbox", restore };
  refreshInbox({ soon: true });
}

// jumpToInboxEntry lands on the message an entry names — the same land-and-flash
// path search and bookmarks use, so a jump from here behaves identically.
export async function jumpToInboxEntry(entry) {
  if (!entry?.channelId) return;
  S.modal = null;
  // On a phone the conversation may be the active one and still not on screen
  // (Home is showing over it). jumpToMessage only opens a channel it has to
  // switch to, so an entry in the channel you last had open used to land on
  // the channel list.
  if (S.isMobile) S.drawerOpen = false;
  await jumpToMessage(entry.channelId, entry.messageId);
}

// ---- since you were away ---------------------------------------------------
//
// A section at the top of the Inbox, one entry per guild you were away from
// long enough: what was aimed at you there, then where the unread is. It is the
// notifications surface's job, not one channel's, so it lives here and not in
// the feed. Everything is computed on this device from what it already has.
//
// Two phases, and the split is load-bearing. The MARKS have to be captured
// before anything opens a channel, because opening one moves them, and a
// summary computed after the fact would always find that you had just been
// here. The CONTENT is computed afterwards, because the unread counts and the
// inbox are not known until their own queries land. So capture takes the
// moment, settle fills it in.
//
// Session-only. What you visited or cleared is kept per guild until the app
// closes; nothing here is written down and nothing travels.
const awayTrack = {}; // guildId -> { sinceMs, atMs, marks, seen: Set, done }
let awaySeq = 0;

// captureCatchUps takes the read marks of every guild you have been away from
// long enough and is not already tracking. Called before anything that moves
// marks (selectChannel), and whenever the Inbox refreshes. A guild whose
// section was finished is tracked again only after you read in it since and
// then stayed away long enough a second time.
function captureCatchUps() {
  const now = Date.now();
  let added = false;
  for (const g of S.guilds) {
    if (!g || g.kind === "dm" || g.kind === "group") continue;
    const since = guildLastSeen(g, lastRead);
    if (!awayLongEnough(since, now)) continue;
    const t = own(awayTrack, g.id);
    if (t && !(t.done && since > t.atMs)) continue;
    // A copy of the marks as they were, so the counts are asked for against
    // the moment you came back rather than against whatever reading has done
    // since.
    const marks = {};
    for (const c of g.channels) put(marks, c.id, own(lastRead, c.id) || "");
    put(awayTrack, g.id, { sinceMs: since, atMs: now, marks, seen: new Set(), done: false });
    added = true;
  }
  if (added) queueMicrotask(settleCatchUps);
}

// settleCatchUps fills in (or refreshes) every live guild's summary: one count
// query for all of them, against the captured marks, then a digest each. Safe
// to call often; a later call supersedes an earlier one still in flight.
export async function settleCatchUps() {
  const live = Object.keys(awayTrack).filter((id) => !awayTrack[id].done);
  if (!live.length) {
    publishCatchUps();
    return;
  }
  const seq = ++awaySeq;
  const ask = {};
  for (const id of live) Object.assign(ask, awayTrack[id].marks);
  let counts = null;
  try {
    counts = (await api.unreadCounts(ask)) || {};
  } catch {
    return; // no counts, no summary: an empty one is worse than none
  }
  if (seq !== awaySeq) return;
  for (const id of live) {
    const t = own(awayTrack, id);
    const g = S.guilds.find((x) => x.id === id);
    if (!t || t.done || !g) continue;
    const mentions = {};
    for (const e of S.inbox.entries) {
      if (e.guildId !== id || e.at <= t.sinceMs) continue;
      put(mentions, e.channelId, (own(mentions, e.channelId) || 0) + 1);
    }
    const unread = {};
    for (const c of g.channels) {
      const n = own(counts, c.id) || 0;
      if (n > 0) unread[c.id] = { count: n, mentions: own(mentions, c.id) || 0 };
    }
    t.digest = buildDigest({
      guild: g,
      unread,
      entries: S.inbox.entries,
      sinceMs: t.sinceMs,
      nowMs: t.atMs,
      muted: (cid) => isMuted(cid, g.id),
    });
  }
  publishCatchUps();
}

// publishCatchUps turns the tracked guilds into what the Inbox draws, in the
// rail's guild order, with each one's visited keys folded in. A guild whose
// every listed item has been visited is finished here.
function publishCatchUps() {
  const out = [];
  for (const g of S.guilds) {
    const t = own(awayTrack, g.id);
    if (!t || t.done || !worthShowing(t.digest)) continue;
    if (allVisited(t.digest, t.seen)) {
      t.done = true;
      continue;
    }
    out.push({
      guildId: g.id,
      guildName: g.name,
      // When the summary was taken: the Inbox orders a guild's group by it.
      at: t.atMs,
      digest: t.digest,
      seen: digestKeys(t.digest).filter((k) => t.seen.has(k)),
    });
  }
  S.catchUps = out;
}

// visitCatchUp records that the summary took you somewhere ("m:" and a message
// id for a highlight, "c:" and a channel id for a channel). Going somewhere is
// using it, not finishing with it: the item is ticked and stays, and the
// guild's section goes by itself only once nothing on it is left to visit.
export function visitCatchUp(guildId, key) {
  const t = own(awayTrack, guildId);
  if (!t || t.done) return;
  t.seen.add(key);
  publishCatchUps();
}

// clearCatchUp puts one guild's section away; with no guild, all of them.
export function clearCatchUp(guildId = "") {
  for (const id of Object.keys(awayTrack)) {
    if (!guildId || id === guildId) awayTrack[id].done = true;
  }
  publishCatchUps();
}

// openCatchUpChannel: a channel chip. The Inbox closes and the channel opens,
// in whichever guild it is.
export async function openCatchUpChannel(guildId, channelId) {
  visitCatchUp(guildId, `c:${channelId}`);
  S.modal = null;
  await jumpToChannel(channelId);
}

// openCatchUpEntry: a highlight, landed on like any other Inbox row. Landing
// on it is also a visit to its channel: the Inbox draws no chip for a channel
// whose message is already a row, so this is how that channel gets visited.
export async function openCatchUpEntry(guildId, entry) {
  visitCatchUp(guildId, `m:${entry.messageId}`);
  if (entry.channelId) visitCatchUp(guildId, `c:${entry.channelId}`);
  await jumpToInboxEntry(entry);
}

// myRoleNames: the roles this account holds in the active guild. Roles are
// per-guild and S.roles only ever holds the guild you're looking at, so a
// mention of a role you hold elsewhere isn't seen here — the badge lands when
// you next open that guild, which is the same place its members list comes from.
function myRoleNames() {
  const mine = S.members.find((mm) => mm.isSelf)?.roleIds || [];
  return S.roles.filter((r) => mine.includes(r.id) && r.name).map((r) => r.name);
}

// mentionRefs: the role and #channel tables the renderer needs, for the guild
// currently on screen. Built here rather than in each component so the feed,
// embeds and announcements all resolve the same names to the same things —
// and derived ONCE for the whole app, because every message row asks for it and
// rebuilding two arrays per row per keystroke adds up on a long feed.
// Identity-stable too (keepStable): derived once is not enough when the
// inputs are replaced with equal copies on every refresh.
const stableRefs = keepStable();
const refTables = $derived.by(() => {
  const g = activeGuild();
  const mine = S.members.find((mm) => mm.isSelf)?.roleIds || [];
  return stableRefs({
    roles: S.roles
      .filter((r) => r.name)
      .map((r) => ({ name: r.name, color: r.color, self: mine.includes(r.id) })),
    // Voice channels are left out on purpose: clicking one would either do
    // nothing or drop you into a live call, and neither is what "#name" in a
    // sentence promises. They render as ordinary text.
    channels: (g?.channels || [])
      .filter((c) => c.name && c.type !== "voice")
      .map((c) => ({ id: c.id, name: c.name })),
  });
});
export const mentionRefs = () => refTables;

// guildUnread totals a guild's (or DM's) unread. `attention` is what a badge
// NUMBER shows — mentions in a guild, every message in a DM (lib/readstate.js)
// — and `count` is what a quiet unread dot shows.
export function guildUnread(g) {
  // An archived chat is quiet on the Messages tab and in the title. A new
  // message unmuted brings it back (resurfaceChat in the core), and its count
  // with it. One that arrives late (stamped before the archive) does not, and
  // is counted only inside Archived: archivedChatUnread.
  if (g.kind === "dm" && isArchived(S.chatPrefs, g)) return { count: 0, mentions: 0, attention: 0 };
  return unreadOf(g);
}

// archivedChatUnread is an archived chat's own unread count, for its row
// inside Archived and the Archived row: a plain number, never a badge. A
// muted channel counts nothing here either.
export function archivedChatUnread(g) {
  if (g.kind !== "dm" || !isArchived(S.chatPrefs, g)) return 0;
  return unreadOf(g).count;
}

function unreadOf(g) {
  let count = 0;
  let mentions = 0;
  let attn = 0;
  const dm = isPersonDM(g);
  for (const c of g.channels) {
    const u = own(S.unread, c.id);
    if (!u || isMuted(c.id, g.id)) continue;
    count += u.count;
    mentions += u.mentions;
    // A DM set to "Only @mentions" counts like a guild channel.
    attn += attention(u, addressedToYou(dm, notifLevel(c.id, g.id)));
  }
  return { count, mentions, attention: attn };
}

// ---- toasts ----
// A stack of { id, kind, text }, rendered by Toasts.svelte. Each toast owns
// its expiry timer (the old single-slot toast raced: an earlier flash's
// timeout would clear a later one). Errors linger a bit longer than info.

let toastSeq = 0;
const toastTimers = new Map(); // id -> timeout handle

// A toast that REPLACES its predecessor instead of stacking on it. `slot` is a
// stable name for a repeatable readout — zoom is the motivating one: it is a
// control you press repeatedly by nature, and three presses of Ctrl+= left
// three toasts on screen reading 110%, 120%, 130%, of which only the last was
// still true. A slot re-raises rather than piles up.
const toastSlots = new Map(); // slot -> id
export function flashSlot(slot, msg, kind = "info") {
  const prev = toastSlots.get(slot);
  if (prev !== undefined) dismissToast(prev);
  const id = flash(msg, kind);
  toastSlots.set(slot, id);
  return id;
}

// `action` ({label, run}) puts one button on the toast, for an Undo: it runs
// once, and the toast goes with it. A toast with a button stays a little
// longer, since it now asks to be read and reached.
export function flash(msg, kind = "info", action = null) {
  // Back-compat: flash(err) with an Error (or anything error-shaped) reads as
  // a failure without every existing call site having to opt in.
  if (kind === "info" && (msg instanceof Error || (typeof msg === "object" && msg?.message)))
    kind = "error";
  const text = humanError(msg);
  // The same toast again while it is up: that one stays, for its full time
  // from now (lib/toastrepeat.js), and nothing stacks or sounds twice.
  const again = repeatOf(S.toasts, kind, text, action);
  if (again) {
    clearTimeout(toastTimers.get(again.id));
    toastTimers.set(again.id, setTimeout(() => dismissToast(again.id), kind === "error" ? 5000 : 3000));
    return again.id;
  }
  const id = ++toastSeq;
  S.toasts.push({ id, kind, text, action, at: Date.now() });
  // Every failure and every confirmation in the app comes through here, which
  // is why the sound is wired here and not at a hundred call sites: one
  // decision, and the two of them arrive everywhere at once. "info" stays
  // silent — a toast that merely tells you something is not an answer to a
  // question you asked.
  if (kind === "error") playNope();
  else if (kind === "success") playDone();
  // Bound the backlog even if something flashes in a tight loop.
  while (S.toasts.length > 8) dismissToast(S.toasts[0].id);
  toastTimers.set(
    id,
    setTimeout(() => dismissToast(id), action ? 8000 : kind === "error" ? 5000 : 3000),
  );
  return id;
}

export function dismissToast(id) {
  clearTimeout(toastTimers.get(id));
  toastTimers.delete(id);
  for (const [slot, sid] of toastSlots) if (sid === id) toastSlots.delete(slot);
  const i = S.toasts.findIndex((t) => t.id === id);
  if (i !== -1) S.toasts.splice(i, 1);
}

// Intent-named sugar over flash(); prefer these at new call sites.
export const toastOk = (msg) => flash(msg, "success");
export const toastError = (msg) => flash(msg, "error");

// checkForUpdate asks the backend (once, at startup) whether a newer release is
// out, and surfaces the "Download" banner — unless the user already dismissed
// this exact version. Silent on any error (offline / rate-limited / dev build).
export async function checkForUpdate() {
  try {
    const u = await api.checkForUpdate();
    if (!u?.available) return;
    if (loadJSON("concord.updateDismissed", "") === u.latest) return;
    S.update = u;
  } catch {
    /* offline / rate-limited — no nag */
  }
}

// dismissUpdate hides the banner and remembers this version so it won't reappear
// until a newer one ships.
export function dismissUpdate() {
  if (S.update) saveJSON("concord.updateDismissed", S.update.latest);
  S.update = null;
}

// ---- feed scroll (MessageList registers its element) ----

let feedEl = null;
let readScrollTimer = 0;
export function registerFeed(el) {
  if (feedEl === el) return;
  feedEl?.removeEventListener("scroll", onFeedScrollRead);
  feedEl = el;
  // Reaching the newest messages is one of the edges that makes a channel
  // read (lib/readstate.js). Trailing and coarse: the rule only needs to be
  // asked once the reader stops.
  el?.addEventListener("scroll", onFeedScrollRead, { passive: true });
  // A list that has just come up (a dashboard switched to its timeline) may
  // be shorter than its window and never scroll: ask the rule once.
  if (el) onFeedScrollRead();
}
function onFeedScrollRead() {
  clearTimeout(readScrollTimer);
  readScrollTimer = setTimeout(syncReading, 250);
}

// focusFeed: put focus on the message list's roving tab stop.
//
// The feed sits ABOVE the composer in the DOM, so tabbing forward out of the
// composer skipped it entirely and landed in the Moments tray — the rows were
// reachable only by tabbing backwards, which is not something anyone discovers.
// The composer's last toolbar hands Tab here instead, so the feed comes next
// in the order a reader expects.
export function focusFeed() {
  const el =
    feedEl?.querySelector('[data-msg-id][tabindex="0"]') || feedEl?.querySelector("[data-msg-id]");
  if (!el) return false;
  el.focus({ preventScroll: true });
  return true;
}

// focusComposer: where focus goes home to.
//
// Every Escape rung in the app is careful about where focus lands and two were
// not: closing search left it on whatever header button the tab walk had
// reached (or on <body> if you never tabbed), and cancelling an edit left it on
// <body>. typeToFocus rescues both on the next printable key, but Tab, ↑ and
// Enter in between all went somewhere unexpected. The composer is the answer in
// both cases — it is where you were going anyway.
//
// Returns whether it found one: a forum board has no composer, and a caller
// that needs a fallback can ask.
export function focusComposer() {
  const el = document.querySelector("textarea.draft");
  if (!el) return false;
  // On the NEXT frame, not inside this event. Both callers run from an Escape
  // handler, and lib/shortcuts has its own Escape rung that blurs an empty
  // composer — focusing synchronously handed focus over and had it taken
  // straight back, which is how the first build of this still landed on <body>.
  requestAnimationFrame(() =>
    document.querySelector("textarea.draft")?.focus({ preventScroll: true }),
  );
  return true;
}

// The feed renders a WINDOW of its rows, so "find the row and scroll to it" can
// no longer be a querySelector: the row a search result or a reply-ref points at
// is very often a thousand rows outside the window and has no element at all.
// MessageList registers a way to bring one back — reveal(key) widens the window
// to include it and answers whether it could, and the callers below then look
// the element up on the next tick. Nothing else about their contract changes,
// including the synchronous true/false they hand back.
let feedReveal = null;
export function registerFeedReveal(fn) {
  feedReveal = fn;
  return () => {
    if (feedReveal === fn) feedReveal = null;
  };
}
// Wait for the row to actually be on screen. The window it belongs to has to
// render and lay out first, and how long that takes depends on how many rows the
// jump had to mount — a fixed two frames was enough when the jump was short and
// silently did nothing when it was not, leaving the reader parked wherever they
// were with no sign that anything had been asked for. fn returns false while it
// is still waiting.
function afterRender(fn, tries = 15) {
  requestAnimationFrame(() => {
    if (fn() === false && tries > 0) afterRender(fn, tries - 1);
  });
}
export function scrollSoon() {
  S.newBelow = false;
  // Tell the feed this is a deliberate return to the newest message, so it
  // renders the end of the thread rather than working it out from a scroll
  // position that is about to change.
  feedReveal?.("bottom");
  // Twice, a frame apart. The feed renders a window of its rows and measures
  // them as it goes, so the height it reports on the first frame after a jump is
  // still an estimate — pinning to it once left the reader a screenful short of
  // the newest message about one time in three.
  requestAnimationFrame(() => {
    if (feedEl) feedEl.scrollTop = feedEl.scrollHeight;
    requestAnimationFrame(() => {
      if (feedEl) feedEl.scrollTop = feedEl.scrollHeight;
    });
  });
}
// feedNearBottom: is the user effectively at the end of the thread? Used to
// decide between following new messages and leaving the reader alone.
export function feedNearBottom() {
  if (!feedEl) return true;
  return feedEl.scrollHeight - feedEl.scrollTop - feedEl.clientHeight < 120;
}

// ---- reading-position stash ----
// channelId -> the first visible message id when the reader left mid-scroll.
// Session-only on purpose: after a restart the NEW-divider/bottom landing is
// the right default again, and stale anchors would fight history growth.
const scrollStash = {};

function firstVisibleMsgId() {
  if (!feedEl) return "";
  const top = feedEl.getBoundingClientRect().top;
  for (const el of feedEl.querySelectorAll("[data-msg-id]")) {
    if (el.getBoundingClientRect().bottom > top + 8) return el.dataset.msgId || "";
  }
  return "";
}

// Instant, flash-free — unlike scrollToMessage this is not a "look here" jump,
// it's the reader's own place quietly coming back.
function restoreReadingPosition(id) {
  const anchor = own(scrollStash, id);
  if (!anchor) return false;
  delete scrollStash[id];
  if (!S.messages.some((m) => m.id === anchor)) return false;
  feedReveal?.(anchor);
  // Same settling problem as scrollToMessage, same answer: keep putting the row
  // back at the top until the window stops moving it.
  let prev = null;
  let steady = 0;
  afterRender(() => {
    const el = feedEl?.querySelector(`[data-msg-id="${CSS.escape(anchor)}"]`);
    if (!el) return false;
    const top = Math.round(el.getBoundingClientRect().top);
    steady = prev !== null && Math.abs(top - prev) <= 1 ? steady + 1 : 0;
    if (steady >= 2) return true;
    el.scrollIntoView({ block: "start" });
    prev = Math.round(el.getBoundingClientRect().top);
    return false;
  }, 24);
  return true;
}
// scrollToMessage: center the target row and flash-highlight it so the eye
// lands on it (shared by reply-ref clicks, pin jumps, and search results).
// The flash is restartable — jumping again (same row or another) clears any
// in-flight highlight and replays the animation from the start.
let flashTimer = null;
let flashEl = null;
function landOn(el, instant = false) {
  const reduceMotion = instant || reducedMotion();
  el.scrollIntoView({ block: "center", behavior: reduceMotion ? "auto" : "smooth" });
  clearTimeout(flashTimer);
  flashEl?.classList.remove("flash-highlight");
  void el.offsetWidth; // reflow so the CSS animation replays on re-add
  el.classList.add("flash-highlight");
  flashEl = el;
  flashTimer = setTimeout(() => {
    el.classList.remove("flash-highlight");
    if (flashEl === el) flashEl = null;
  }, 1200);
}
// flashChannel: the same land-and-flash treatment, aimed at a row in the
// channel list. Creating a channel now says so with a toast, but a toast in
// the corner does not answer "where did it go?" — the new row appears
// somewhere in a list of thirty, as often as not below the fold. This walks
// the eye from the toast to the row.
//
// Its own querySelector rather than landOn's, because landOn only ever looks
// inside the feed; the channel list is a different scroller entirely.
export function flashChannel(id) {
  if (!id) return false;
  const sel = `[data-ch-id="${CSS.escape(id)}"]`;
  afterRender(() => {
    const el = document.querySelector(sel);
    if (!el) return false;
    landOn(el);
    return true;
  });
  return true;
}

export function scrollToMessage(id, archived = false) {
  const sel = archived ? `[data-arc-id="${CSS.escape(id)}"]` : `[data-msg-id="${CSS.escape(id)}"]`;
  const el = feedEl?.querySelector(sel);
  if (el) {
    landOn(el);
    return true;
  }
  // Not rendered: it may still be loaded and simply outside the feed's window.
  // Asking the feed to bring it back answers both questions at once — false here
  // still means "that message isn't loaded yet", which is what callers report.
  if (!feedReveal?.(archived ? `arc:${id}` : id)) return false;
  // A jump into a part of the thread that was not rendered is not a smooth
  // scroll from where we are: the distance is a spacer, there is nothing in it
  // to scroll past, and gliding across it drags the window along behind and
  // loses the row again. It lands.
  //
  // And it lands more than once. The window mounts the rows, measures them, and
  // corrects the spacer above them from that measurement — which moves every row
  // it has just placed, by a screenful or more when the rows turned out shorter
  // than the estimate. Centring on the first frame the row exists therefore aims
  // at a layout that is about to change. So re-centre until the row stops
  // moving, and only then flash it.
  let prev = null;
  let steady = 0;
  afterRender(() => {
    const found = feedEl?.querySelector(sel);
    if (!found) return false;
    const top = Math.round(found.getBoundingClientRect().top);
    steady = prev !== null && Math.abs(top - prev) <= 1 ? steady + 1 : 0;
    if (steady >= 2) {
      landOn(found, true);
      return true;
    }
    found.scrollIntoView({ block: "center", behavior: "auto" });
    prev = Math.round(found.getBoundingClientRect().top);
    return false;
  }, 24);
  return true;
}

// jumpToMessage opens a message wherever it is: in another conversation, and
// further back than anything loaded. Search hits, pins, saved messages, the
// inbox, replies and message links all said "That message isn't loaded yet"
// for anything older than the newest page or two, which in a busy channel is
// most of its history. The feed only ever holds a contiguous run ending at the
// newest message, so reaching an old one means paging back to it — bounded,
// with the usual "Loading older messages…" line showing while it goes.
const JUMP_MAX_PAGES = 60; // 12,000 messages back
let jumping = false;
export async function jumpToMessage(channelId, id) {
  if (!id) return false;
  if (channelId && channelId !== S.activeChannelId) {
    if (!(await jumpToChannel(channelId))) {
      flash("You're not in that conversation");
      return false;
    }
  }
  const ch = S.activeChannelId;
  // A dashboard channel's grid draws no messages: a jump shows its timeline.
  const shown = activeGuild()?.channels?.find((c) => c.id === ch);
  if (gridShown(shown)) setTimeline(ch, true);
  // A channel switch is still fetching its first page.
  for (let i = 0; i < 100 && S.feedLoading && S.activeChannelId === ch; i++) await sleep(50);
  const have = () => S.messages.some((m) => m.id === id);
  // Held until the feed has been told where to go: the history paged in here
  // is exactly what the feed's at-the-bottom trim would otherwise drop again
  // on the next scroll event, target and all.
  jumping = true;
  cutRest?.();
  try {
    for (let p = 0; p < JUMP_MAX_PAGES && !have() && !S.feedReachedStart && !S.historyError; p++) {
      await loadOlder();
      if (S.activeChannelId !== ch) return false;
    }
    if (!have()) {
      flash(S.historyError ? S.historyError.msg : "That message is gone — it may have been deleted");
      return false;
    }
    await tick();
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
    const ok = scrollToMessage(id);
    // Loaded but not drawn: a deleted row with "show deleted" off, or one you
    // hid.
    if (!ok) flash("That message isn't shown here — it was deleted or hidden");
    return ok;
  } finally {
    jumping = false;
  }
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// ---- floating profile popover ----
// Single shared timer gives hover-intent: a small open delay, and a close
// grace period so the pointer can travel from the mention into the card.

let popTimer;
let popOpenedAt = 0;
export function openProfilePopover(fingerprint, anchorEl, { delay = 0 } = {}) {
  clearTimeout(popTimer);
  const r = anchorEl.getBoundingClientRect();
  const rect = { x: r.left, y: r.top, w: r.width, h: r.height };
  const show = () => {
    // `hover`: opened by resting the pointer on a mention, which must not
    // take focus away from what the keyboard is doing.
    S.profilePopover = { fingerprint, rect, hover: !!delay };
    popOpenedAt = Date.now();
  };
  if (delay) popTimer = setTimeout(show, delay);
  else show();
}
export function holdProfilePopover() {
  clearTimeout(popTimer);
}
export function scheduleCloseProfilePopover() {
  clearTimeout(popTimer);
  popTimer = setTimeout(() => (S.profilePopover = null), 240);
}
export function closeProfilePopover() {
  clearTimeout(popTimer);
  S.profilePopover = null;
}
// True briefly after opening, so the same click that opened the popover (which
// also bubbles to the window) doesn't immediately dismiss it.
export function popoverJustOpened() {
  return Date.now() - popOpenedAt < 250;
}

// ---- profile accent ----

// relLuminance parses a #hex or rgb() color and returns its sRGB relative
// luminance (0 dark … 1 light), or null if it can't be parsed.
function relLuminance(color) {
  if (!color) return null;
  let r, g, b;
  const hex = color.trim().replace(/^#/, "");
  if (/^[0-9a-fA-F]{3}$/.test(hex)) {
    r = parseInt(hex[0] + hex[0], 16);
    g = parseInt(hex[1] + hex[1], 16);
    b = parseInt(hex[2] + hex[2], 16);
  } else if (/^[0-9a-fA-F]{6}$/.test(hex)) {
    r = parseInt(hex.slice(0, 2), 16);
    g = parseInt(hex.slice(2, 4), 16);
    b = parseInt(hex.slice(4, 6), 16);
  } else {
    const m = color.match(/rgba?\(\s*(\d+)[,\s]+(\d+)[,\s]+(\d+)/i);
    if (!m) return null;
    [r, g, b] = [+m[1], +m[2], +m[3]];
  }
  const lin = (v) => {
    v /= 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}

// The two candidate inks. Near-black rather than pure black, so a dark label on
// an accent pill belongs to the same palette as the app's deepest surface.
const FG_DARK = "#141419";
const FG_LIGHT = "#ffffff";
const FG_DARK_L = relLuminance(FG_DARK);

// accentForeground picks black or white text for a given accent fill — whichever
// actually measures better, rather than a guessed luminance cutoff. The cutoff
// used to be 0.55, which is nowhere near the real crossover for this pair
// (0.196): everything from the default teal to nord and dracula was getting
// white at 1.8–3.5:1 when black would have cleared 5:1.
export function accentForeground(color) {
  const l = relLuminance(color);
  if (l == null) return FG_LIGHT;
  const onDark = (l + 0.05) / (FG_DARK_L + 0.05);
  const onLight = 1.05 / (l + 0.05);
  return onDark >= onLight ? FG_DARK : FG_LIGHT;
}

// ---- name ink --------------------------------------------------------------
//
// A member's colour is chosen once and worn everywhere, and it was chosen
// against a dark app. On the light palette the same hex is a pastel on
// near-white: measured on the phone with the light theme on, a mint-green name
// scored 1.79:1 against the feed and a lilac one 2.47:1, where 4.5 is the floor
// for body text at that size. The four Daylight packs have the same problem for
// the same reason, and nobody had opened one on a phone.
//
// The colour is not replaced — it is walked toward the ground's opposite ink
// until it clears the floor, so the hue that makes a name recognisable survives
// and only its lightness moves. Anything that already reads comes back
// untouched, which is every one of these colours on the dark palette; the same
// arithmetic catches the mirror case (a near-black role colour on dark) that
// nothing was watching for either.
const NAME_MIN = 4.5;
let inkGroundL = null; // relative luminance of --bg-2, per applied appearance
let inkGroundDark = true;
const inkCache = new Map();

function rgbTriple(color) {
  const hex = String(color).trim().replace(/^#/, "");
  if (/^[0-9a-fA-F]{3}$/.test(hex))
    return [...hex].map((c) => parseInt(c + c, 16));
  if (/^[0-9a-fA-F]{6}$/.test(hex))
    return [0, 2, 4].map((i) => parseInt(hex.slice(i, i + 2), 16));
  const m = String(color).match(/rgba?\(\s*(\d+)[,\s]+(\d+)[,\s]+(\d+)/i);
  return m ? [+m[1], +m[2], +m[3]] : null;
}

// The ground is READ, never assumed: a theme pack repaints --bg-2 and half of
// them do it with color-mix, which only resolves once something is painted with
// it. A throwaway probe is the one way to get the number the eye will see.
function readInkGround() {
  inkCache.clear();
  try {
    const probe = document.createElement("div");
    probe.style.cssText =
      "position:absolute;left:-9999px;top:0;width:1px;height:1px;background:var(--bg-2)";
    document.documentElement.appendChild(probe);
    const l = relLuminance(getComputedStyle(probe).backgroundColor);
    probe.remove();
    inkGroundL = l == null ? 0.02 : l;
  } catch {
    inkGroundL = 0.02;
  }
  inkGroundDark = inkGroundL < 0.5;
}

export function nameInk(color) {
  if (!color) return "";
  if (inkGroundL == null) readInkGround();
  const cached = inkCache.get(color);
  if (cached !== undefined) return cached;
  const rgb = rgbTriple(color);
  const ratio = (l) =>
    l == null ? NAME_MIN : (Math.max(l, inkGroundL) + 0.05) / (Math.min(l, inkGroundL) + 0.05);
  let out = color;
  if (rgb && ratio(relLuminance(color)) < NAME_MIN) {
    // Mixing straight toward black or white moves luminance monotonically, so
    // the smallest move that clears the floor is a plain bisection.
    const target = inkGroundDark ? [255, 255, 255] : [20, 20, 25];
    const at = (t) => rgb.map((v, k) => Math.round(v + (target[k] - v) * t));
    let lo = 0;
    let hi = 1;
    for (let i = 0; i < 10; i++) {
      const mid = (lo + hi) / 2;
      if (ratio(relLuminance(`rgb(${at(mid).join(",")})`)) >= NAME_MIN) hi = mid;
      else lo = mid;
    }
    out = `rgb(${at(hi).join(", ")})`;
  }
  inkCache.set(color, out);
  return out;
}

// syncAccentFg resolves whatever --accent currently is (an explicit color OR a
// theme pack's CSS value) and stamps a contrast-safe --accent-fg to match.
export function syncAccentFg() {
  const el = document.documentElement;
  const accent = getComputedStyle(el).getPropertyValue("--accent").trim();
  el.style.setProperty("--accent-fg", accentForeground(accent));
}

export function applyAccent(color) {
  // No profile colour and no preset is the commonest case of all, and it used to
  // leave --accent-fg wherever it happened to be — including whatever the last
  // accent needed. Fall through to the CSS accent and derive from that.
  if (!color) return syncAccentFg();
  // Held legible in the theme on screen: a weak colour would make the badges
  // that mean "this needs you" vanish into the sidebar (lib/guildaccent.js).
  // Measured against the ground actually painted (readInkGround), not the
  // theme attribute: a dark pack under the light theme is a dark ground.
  if (inkGroundL == null) readInkGround();
  const held = clampAccent(color, inkGroundDark ? "dark" : "light");
  document.documentElement.style.setProperty("--accent", held);
  document.documentElement.style.setProperty("--accent-fg", accentForeground(held));
}

const DENSITIES = new Set(["compact", "cozy", "comfortable"]);

// ---- appearance (theme / accent preset / density) ----
// Device-local prefs, stamped onto <html>: data-theme picks the palette in
// app.css, data-density the message spacing, and a non-empty accent pref
// overrides the brand teal (--accent-hover/-soft derive from it in CSS).

const sysDark = window.matchMedia?.("(prefers-color-scheme: dark)");

// Which packs exist, which of them are light grounds and which animate is
// lib/packs.js, the one table the stylesheets and the tests read as well.
export { ANIMATED_PACKS };

// The pack palettes are a fifth of the stylesheet and match nothing at all
// unless somebody chose one, so they travel in their own file. The pack is not
// stamped on the document until that file has arrived: half of them make the
// app's surfaces translucent so a backdrop can show through, and stamping that
// before the backdrop exists would show a frame of transparent panels over
// nothing.
let packsCSS = null;
let packsLoaded = false;
export function themePacksReady() {
  if (!packIdOrDefault(S.prefs.themePack)) return Promise.resolve();
  if (!packsCSS) packsCSS = import("../themepacks.css").catch(() => {});
  return packsCSS;
}

// hexColour turns a computed opaque rgb() into #rrggbb, the one shape the
// splash accepts from page storage; "" for anything else.
function hexColour(css) {
  const m = /^rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([\d.]+))?\)$/.exec(String(css).trim());
  if (!m || (m[4] !== undefined && Number(m[4]) < 1)) return "";
  return "#" + [m[1], m[2], m[3]].map((n) => Math.min(255, Number(n)).toString(16).padStart(2, "0")).join("");
}

// rememberBootPaint records the colours the app is painted in, for the boot
// splash in index.html to use on the next load before any of this has run. Not
// while a theme pack's stylesheet is still on its way: the default palette on
// screen in that moment is not the one the user chose.
function rememberBootPaint() {
  if (packIdOrDefault(S.prefs.themePack) && !packsLoaded) return;
  requestAnimationFrame(() => {
    try {
      // Kept as #rrggbb only: a colour the splash can use, and nothing else.
      const bg = hexColour(getComputedStyle(document.body).backgroundColor);
      const probe = document.createElement("i");
      probe.style.color = "var(--accent)";
      document.body.append(probe);
      const fg = hexColour(getComputedStyle(probe).color);
      probe.remove();
      if (bg) localStorage.setItem("concord.bootBg", bg);
      else localStorage.removeItem("concord.bootBg");
      if (fg) localStorage.setItem("concord.bootFg", fg);
      else localStorage.removeItem("concord.bootFg");
    } catch {
      /* storage full or blocked: the splash falls back to the theme choice */
    }
  });
}

export function applyAppearance() {
  const el = document.documentElement;
  setEasternDigits(S.prefs.easternDigits === true);
  // Appearance → Motion, or the OS asking: one attribute every stylesheet and
  // every scripted animation reads (lib/motion.js).
  el.dataset.motion = motionMode(S.prefs.motion);
  const t = S.prefs.theme || "dark";
  el.dataset.theme = t === "system" ? (sysDark && !sysDark.matches ? "light" : "dark") : t;
  // Three rungs now, and an unknown value still lands on the default rather
  // than on nothing — a pref written by a newer build must not leave the feed
  // with no density at all.
  el.dataset.density = DENSITIES.has(S.prefs.density) ? S.prefs.density : "cozy";
  // A pack this build does not have (a newer build's) draws as the default.
  const pack = packIdOrDefault(S.prefs.themePack);
  if (pack && !packsLoaded) {
    // Not yet: keep the default palette on screen and come back when the pack
    // stylesheet lands. main.js waits for this before the first mount, so the
    // only time anybody sees this branch is a live change from the picker.
    themePacksReady().then(() => {
      packsLoaded = true;
      applyAppearance();
    });
  }
  if (pack && packsLoaded) el.dataset.themePack = pack;
  else delete el.dataset.themePack;
  // Light or dark ground, decided once here from the pack table: the one
  // attribute every "is this a light ground?" rule in the stylesheets keys
  // off, so none of them has to list the light packs (lib/packs.js).
  el.dataset.ground = groundOf(el.dataset.theme, el.dataset.themePack || "");
  // Animated packs render a live backdrop (.theme-bg) and need translucent
  // surfaces so it shows through; a single flag drives both regardless of pack.
  if (packsLoaded && ANIMATED_PACKS.has(pack)) el.dataset.animBg = "1";
  else delete el.dataset.animBg;
  // The shine pref, stamped as ONE attribute the pack CSS keys off, so a pack
  // that has a specular pass needs a single extra rule and every pack that
  // doesn't needs none. Only the literal `true` turns it on — a value from a
  // newer build or a hand-edited prefs file reads as the default (off) rather
  // than as some half-painted third state (same contract as validFx).
  if (S.prefs.themeShine === true) delete el.dataset.themeShine;
  else el.dataset.themeShine = "off";
  // Shape and typeface: stamped ONLY when explicitly chosen, so the empty
  // value means "whatever this pack asked for" rather than "override it with
  // the base look" (app.css puts these last so they win when present).
  if (S.prefs.shape) el.dataset.shape = S.prefs.shape;
  else delete el.dataset.shape;
  if (S.prefs.font) el.dataset.font = S.prefs.font;
  else delete el.dataset.font;
  applySpeakRing(el, S.prefs);
  // Accent precedence: explicit preset > theme pack's own accent (CSS) >
  // profile color. An inline --accent would defeat the pack's palette, so
  // clear it when the pack should win.
  // UI scale rides CSS zoom: it scales the fixed-px type/spacing tokens in one
  // move and both engines this app ships on (Chromium, WebKitGTK) honor it.
  // …and it is stamped as a number too, because vh/vw do NOT shrink under a
  // zoomed root: app.css derives --vh/--vw/--dvh from it so that anything
  // sized against the screen (dialogs, menus, pickers) keeps meaning what it
  // says at 125% and 150%. See the block in app.css.
  const scale = Number(S.prefs.uiScale) || 1;
  el.style.setProperty("--ui-zoom", String(scale));
  if (scale !== 1) el.style.zoom = scale;
  else el.style.removeProperty("zoom");
  // The keyboard and system-bar insets are screen px; under the zoom they are
  // written divided by it, or the shell pads 85% of the keyboard at 85%
  // (lib/kbinset.js).
  insets.setZoom(scale);
  // Changing the zoom changes how much room there is without firing a resize,
  // so the squeezed-column flag has to be recomputed here or it stays stuck at
  // whatever the last window resize decided.
  const tight = detectNarrow();
  if (tight !== S.narrow) S.narrow = tight;
  const cramped = detectCramped();
  if (cramped !== S.cramped) S.cramped = cramped;
  // The ground the name colours are measured against has just changed.
  readInkGround();
  // The default ("" = teal) and a theme pack both leave the stylesheet's
  // --accent alone; only an explicit preset, or the opt-in "match my profile
  // colour", stamps one (lib/guildaccent.js resolveAccent).
  const chosen = resolveAccent(S.prefs.accent, S.identity.color);
  if (chosen) applyAccent(chosen);
  else {
    document.documentElement.style.removeProperty("--accent");
    document.documentElement.style.removeProperty("--accent-fg");
    // Let the theme's or pack's --accent apply, then derive a legible foreground from it.
    syncAccentFg();
  }
  rememberBootPaint();
}

// setAppearance persists one appearance pref and applies it under a brief
// cross-fade (app.css .theme-fade; zeroed for prefers-reduced-motion there).
let fadeTimer;
export function setAppearance(key, value) {
  setPref(key, value);
  const el = document.documentElement;
  el.classList.add("theme-fade");
  applyAppearance();
  clearTimeout(fadeTimer);
  fadeTimer = setTimeout(() => el.classList.remove("theme-fade"), 300);
}

// Track the OS while in System mode (fires when the OS theme flips live).
sysDark?.addEventListener?.("change", () => {
  if (S.prefs.theme === "system") setAppearance("theme", "system");
});

onOsMotionChange(() => applyAppearance());

// Stamp saved theme/density at import time, so even the login screen (before
// onLogin runs) honors them instead of flashing dark.
applyAppearance();

// ---- session / navigation ----

export async function onLogin() {
  // The account's drafts, failed sends and settings, sealed in the core: open
  // them before anything reads them (lib/pagestore.js).
  await openAccountStore({ read: api.pageValues, write: api.writePageValues, writeNow: api.writePageValuesNow, key: api.pageKey });
  S.identity = await api.identity();
  S.displayName = S.identity.displayName || "";
  applyAppearance(); // the profile colour matters only if the accent follows it
  await refreshGuilds();
  await refreshBlocked();
  await refreshRequests();
  await refreshOffDeviceSearch();
  backfillGameCovers(); // in the background; on with entries still uncovered
  S.ready = true;
  initEvents();
  // An invite the OS handed the core before sign-in stays held there until
  // an account is open (a page reloaded mid-setup still finds it); this take
  // is the one that forgets it, and opens Join if nothing else has.
  import("./deeplink.js").then((m) => m.takeHeldJoin());
  // Adopt reads that happened in other sessions/devices BEFORE counting, so
  // badges cleared elsewhere stay cleared here.
  await syncReadState();
  await syncChatPrefs();
  recomputeUnread();
  refreshInbox({ soon: true });
  refreshNetStatus();
  // Slow poll backstops the presence-event refresh (covers bootstrap dials that
  // don't produce a peer-presence event, e.g. a relay reservation forming).
  // Skipped while hidden — nobody can see the indicator, and on a phone every
  // needless timer keeps the CPU awake — and refreshed the moment we're back.
  setInterval(() => {
    if (!document.hidden) refreshNetStatus();
  }, 15000);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) refreshNetStatus();
  });
}


// refreshNetStatus pulls the current connectivity snapshot into S.netStatus.
export async function refreshNetStatus() {
  try {
    S.netStatus = await api.networkStatus();
  } catch {
    /* locked or transport down — leave the last known status */
  }
}

// The transport's own verdict on whether anything is listening, raised into the
// reconnecting bar. Coming back is worth a refresh: whatever happened while we
// were blind (messages, members, presence) never reached this page.
// While in a call, keep asking the core whether it is alive: a hung one is
// otherwise invisible (see probeCore). Only in a call, because that is where
// a silent core turns into a false statement about other people.
setInterval(() => {
  if (S.voice) probeCore().catch(() => {});
}, 5000);

onTransportHealth((up) => {
  const wasOffline = S.offline;
  S.offline = !up;
  // Losing the transport mid-call is the moment you most need to be told
  // something without reading anything: you are probably still talking, and
  // the stage will go on rendering everybody's faces. The banner says it in
  // words; this says it to someone who is looking at the person, not the app.
  if (!up && !wasOffline && S.voice) playCallDropped();
  // With the core gone nobody's presence is known — including our own — and
  // dots frozen at their last colour told the reader everyone was still there.
  // Shown as offline until the refresh below brings the truth back.
  if (!up && !wasOffline) {
    S.members = S.members.map((m) => ({ ...m, online: false }));
    S.guilds = S.guilds.map((g) => (g.dmPeerOnline ? { ...g, dmPeerOnline: false } : g));
  }
  if (up && wasOffline) {
    refreshGuilds().catch(() => {});
    refreshRightPanel().catch(() => {});
    refreshNetStatus();
    catchUpChannel();
  }
});

// The stream back after a gap (a core restart, a network drop, or a page the
// phone froze and lib/resume.js redialled): nothing said meanwhile reached this
// page, so fetch it — the open channel's rows, the rail, the panel, the reads
// other devices made and the badges they imply.
// The App Lock gate opening is the same: behind it the core sent the page
// nothing (see App.svelte's gate).
export function catchUpAfterGap() {
  if (!S.ready) return;
  catchUpChannel();
  refreshGuilds()
    .then(() => syncReadState())
    .then(() => recomputeUnread())
    .catch(() => {});
  refreshRightPanel().catch(() => {});
  refreshNetStatus();
}
onStreamReopen(catchUpAfterGap);
// And the gap between loading the page and its stream's first open: a message
// that landed in it was in neither. After a core restart that is the common
// case, not a corner one: the page reloads onto the new run just as the core
// meets the network again and the messages sent meanwhile pour in.
onStreamFirstOpen(catchUpAfterGap);

// The core this page is talking to, by run (api.bootId). A self-update
// restarts the core in place — same address, same PID, the open page's token
// carried over — and the page that was open carried on as the old version,
// or sat on "Installing update" for good. A stream that comes back from a
// different run reloads the page into whatever is serving now.
let bootSeen = "";
export function noteBoot() {
  api
    .bootId()
    .then((id) => (bootSeen ||= id || ""))
    .catch(() => {});
}
onStreamReopen(() => {
  api
    .bootId()
    .then((id) => {
      if (bootSeen && id && id !== bootSeen) location.reload();
    })
    .catch(() => {});
  refreshSeats();
});

// refreshSeats asks the core who holds each call now: after the stream was
// away, or when a call this page offered to take turned out to be over.
export function refreshSeats() {
  api
    .voiceSeats()
    .then((v) => applySeats(v))
    .catch(() => {});
}

// ---- which page holds the call ----

// heldOnOtherPage: this node is in the call on a channel for ANOTHER page of
// it (a second tab or window). That page has the
// call's media; here it is "in a call on another device".
export function heldOnOtherPage(channelId) {
  const id = own(S.voiceSeats, channelId);
  return !!id && id !== seatID();
}

// The call another page of this node holds, for the card that offers to take
// it here; "" when there is none.
export function callOnOtherPage() {
  for (const ch of Object.keys(S.voiceSeats)) if (heldOnOtherPage(ch)) return ch;
  return "";
}

// applySeats takes the core's "voice-seat" event (or its VoiceSeats answer).
function applySeats(v) {
  S.voiceSeats = { ...(v?.seats || {}) };
  for (const ch of Object.keys(S.voiceSeats)) {
    // Answered on another page: the ring here stops, and does not come back
    // when that page hangs up while the caller is still on their way out.
    if (heldOnOtherPage(ch)) {
      callEvent(ch, { type: "elsewhere" });
      // Another window of this node is in it: the call is ours from now on,
      // and is not one to ring for when that window lets go of it.
      oursAlready[ch] = true;
    }
  }
  for (const ch of v?.lost || []) {
    // The page holding it stopped answering and the core gave the call up —
    // it was never answered by anybody who is here. If the caller is still in
    // the room, ring the pages that are.
    if (S.voice?.channelId === ch) continue;
    delete oursAlready[ch];
    callEvent(ch, { type: "reset" });
    dmRosterChanged(ch);
  }
}

// ---- notification permission, asked late ----

// offerNotifications raises the in-app rationale bar the first time a message
// arrives that the user would have been notified about, had the OS grant
// existed. It does NOT open the system dialog — that is what the bar's Enable
// button does, so the system dialog only ever appears with the user's finger
// already moving towards "allow".
//
// Once per session at most, and never again after "Not now": a bar that comes
// back on every message is the same nagging as the cold prompt, just slower.
// The declined pref is device-local, and Settings -> Notifications still offers
// the switch, so saying no here is not a dead end.
let notifyAsked = false;
export async function offerNotifications() {
  if (notifyAsked || S.notifyAsk || S.prefs.notifyAskDeclined) return;
  notifyAsked = true;
  try {
    if (await wantsPermissionPrompt()) S.notifyAsk = true;
  } catch {
    /* no notification support here at all — nothing to offer */
  }
}

export function dismissNotifyAsk(remember) {
  S.notifyAsk = false;
  if (remember) setPref("notifyAskDeclined", true);
}

// ---- per-message hiding ----

// Hiding one message, as opposed to blocking its author. The case is a single
// thing somebody does not want on their screen again — a picture, a slur —
// where blocking the whole person would be an overreaction or, in a guild they
// have to keep reading, not an option.
//
// Local, persisted, reversible, and NOT a delete: the message stays in the
// store and in everyone else's copy. Concord cannot remove something from other
// people's devices and must never imply that it has.
export function hideMessage(id) {
  if (!id || S.hiddenMessages.includes(id)) return;
  S.hiddenMessages = [...S.hiddenMessages, id];
  saveJSON("concord.hiddenMessages", S.hiddenMessages);
}

export function unhideMessage(id) {
  S.hiddenMessages = S.hiddenMessages.filter((x) => x !== id);
  saveJSON("concord.hiddenMessages", S.hiddenMessages);
}

export function isHidden(id) {
  return !!id && S.hiddenMessages.includes(id);
}

// ---- blocking ----
export async function refreshBlocked() {
  try {
    S.blocked = (await api.blockedUsers()) || [];
  } catch {
    /* ignore */
  }
}
export function isBlocked(fingerprint) {
  return !!fingerprint && S.blocked.includes(fingerprint);
}

// Everything the block list filters is filtered on the way OUT of the core, so
// every one of those surfaces is holding an answer computed under the old list
// the moment it changes. Without this, blocking someone left their messages,
// their reactions, their moments and their mentions sitting on screen until the
// next guild switch — and unblocking looked like it had done nothing at all,
// which is the worse half: an unblock you cannot see is an unblock people press
// twice.
//
// The feed is re-fetched rather than filtered in place: the client does not
// know which sender each row belongs to once it is a view, and re-asking is one
// call against local SQLite.
async function repaintAfterBlockChange() {
  // The kept channels were filtered under the old list too.
  feedCache.clear();
  const ch = S.activeChannelId;
  const seq = feedSeq;
  if (ch) {
    try {
      const msgs = (await api.messages(ch)) || [];
      if (S.activeChannelId === ch && seq === feedSeq) S.messages = msgs;
    } catch {
      /* channel unreadable right now — the next open will be correct */
    }
  }
  refreshInbox({ soon: true });
  refreshRightPanel();
  // The moments tray owns its own fetch and only reloads on a backend story
  // event; a local block change never produces one.
  window.dispatchEvent(new CustomEvent("concord:stories-changed"));
}
export async function blockUser(fingerprint, name = "") {
  try {
    await api.blockUser(fingerprint);
    await refreshBlocked();
    // Closing the 1:1 DM used to be a leaveGuild call from here. It is the
    // core's job — a phone blocking someone has to close it too, and a DM that
    // arrives just after the block landed has to be closed by whatever notices
    // it, not by a client that has already moved on. All that is left is
    // repainting the list the core just changed.
    await refreshGuilds();
    // The toast is the only place most people ever read what block does, and
    // "they can't add you to DMs or guilds" was the half nobody pressed the
    // button for. Say the visible half, and say it is this device — the list
    // does not travel to a linked phone, and finding that out by being
    // harassed on the phone is the wrong way to learn it.
    await repaintAfterBlockChange();
    flash(`Blocked ${name || "user"} on this device — you won't see anything they post`, "success");
  } catch (err) {
    flash(err);
  }
}
export async function unblockUser(fingerprint, name = "") {
  try {
    await api.unblockUser(fingerprint);
    await refreshBlocked();
    await repaintAfterBlockChange();
    flash(`Unblocked ${name || "user"} — their messages are back`, "success");
  } catch (err) {
    flash(err);
  }
}

// ---- message requests ----
// A stranger's DM waits here until you say yes. Nothing in this list has been
// joined: the invite code is held, not redeemed, so declining costs the sender
// nothing they can observe (no read receipt for harassment).
export async function refreshRequests() {
  try {
    S.requests = (await api.messageRequests()) || [];
  } catch {
    /* older backend or locked — the tray just stays empty */
  }
  try {
    S.contactRequests = (await api.contactRequests()) || [];
    S.aliases = (await api.contactAliases()) || {};
  } catch {
    /* older backend */
  }
}
export async function acceptContact(nonce) {
  await api.acceptContactRequest(nonce);
  await refreshRequests();
  await refreshGuilds();
}
export async function declineContact(nonce, block = false) {
  await api.declineContactRequest(nonce, block);
  await refreshRequests();
  if (block) await refreshBlocked();
}
export async function acceptRequest(fingerprint) {
  const dm = await api.acceptMessageRequest(fingerprint);
  await refreshRequests();
  await refreshGuilds();
  if (dm?.id) await selectGuild(dm.id);
  return dm;
}
export async function declineRequest(fingerprint, block = false) {
  await api.declineMessageRequest(fingerprint, block);
  await refreshRequests();
  if (block) await refreshBlocked();
}

// nudge asks the core to reconnect + resync now (called on app resume / by the
// "reconnect" affordance), then refreshes the pill.
export async function nudge() {
  try {
    await api.nudge();
  } catch {
    /* ignore */
  }
  refreshNetStatus();
}

// browsing is true while a guild switch is choosing its resume channel on
// behalf of somebody who only asked to LOOK at the guild. selectChannel
// pushes the phone's conversation page over Home on every selection — that is
// what a row tap, an inbox entry, a palette pick or a notification means —
// but a tap on a guild in the rail means "show me its channels", and this is
// how selectChannel tells the two apart. Not reactive on purpose: it is read
// synchronously inside the selection, before its first await, and lowered the
// moment the selection has STARTED (raisedFor). It used to stay up until the
// switch resolved, so a channel tapped while a browsed guild's history was
// still loading read the browse's flag as its own and left the phone on Home.
let browsing = false;
const setBrowsing = (v) => (browsing = v);
export function browsingGuild() {
  return browsing;
}

// carryDraft writes a draft into another conversation's slot (the composer's
// storage key and the sidebar's index), reporting whether it took.
function carryDraft(channelId, text) {
  if (!acct.ready) return false;
  acct.setItem(`concord.draft.${channelId}`, text);
  noteDraft(channelId, text);
  return true;
}

export async function refreshGuilds() {
  const before = S.guilds;
  const list = await api.guilds();
  const wasPending = !!before.find((g) => g.id === S.activeGuildId)?.historyPending;
  S.guilds = list || [];
  // The open guild's first catch-up just finished: read the open channel
  // again, in case a row of it reached the store and not this page.
  if (wasPending && Array.isArray(list) && !list.find((g) => g.id === S.activeGuildId)?.historyPending) catchUpChannel();
  if (Array.isArray(list)) {
    policySync.guildsLoaded();
    // A meeting the core closed at its expiry says so, rather than just
    // leaving the rail (lib/meetinglife.js).
    for (const g of closedMeetings(before, list)) flash(`${g.name} expired and was closed.`, "info");
  }
  if (!S.activeGuildId && S.guilds.length) {
    // Pick up where you left off — the guild you had open when you closed the
    // app, and inside it the channel you were reading. Only when that place
    // still exists; a guild you've since left falls through to the default.
    const resume = S.guilds.find((g) => g.id === lastPlace.guildId);
    // No memory yet: land on the top GUILD in the rail rather than Notes/DMs,
    // which sort first in the raw list because they're usually the oldest.
    const first = resume || S.guilds.find((g) => g.kind !== "dm") || S.guilds[0];
    // Nothing here but Notes: leave the welcome showing (lib/firstrun.js).
    // The phone's Home list carries the same welcome, so it browses as before.
    if (!resume && !S.isMobile && landsOnWelcome(S.guilds)) return;
    // With nothing remembered, a phone lands on its Home page (the guild's
    // channel list) rather than inside whichever channel the guild resumes to:
    // a first launch that opens straight into a conversation nobody chose is
    // the most disorienting screen the app can show. With a memory it lands
    // where it was, like any messenger. drawerOpen is "Home is showing" —
    // set here because the shell may not be mounted yet to read the browse.
    const browse = S.isMobile && !resume;
    if (browse) S.drawerOpen = true;
    await selectGuild(first.id, { browse });
    return;
  }
  // If the active channel was deleted remotely (guild-updated -> refresh), don't
  // strand the user in a phantom channel that still renders + sends messages.
  const g = S.guilds.find((x) => x.id === S.activeGuildId);
  if (S.activeChannelId && !g?.channels?.some((c) => c.id === S.activeChannelId)) {
    // Say so. The view used to swap to another channel with no word at all,
    // and whatever was half-typed went with the channel.
    const goneId = S.activeChannelId;
    const gone = before.find((x) => x.id === S.activeGuildId)?.channels?.find((c) => c.id === goneId);
    const unsent = draftIn(goneId);
    // A replacement nobody chose: browse to it, so a phone sitting on Home
    // when a channel is deleted remotely is not pushed into another one.
    if (g?.channels?.length) {
      const next = g.channels[0];
      // The unsent text moves with you when the channel you land in has none
      // of its own; the composer reads it on the switch below.
      const carried = !!unsent && !draftIn(next.id) && carryDraft(next.id, unsent);
      await raisedFor(setBrowsing, true, () => selectChannel(next.id));
      if (gone) {
        flash(
          carried
            ? `#${gone.name} was deleted — your unsent message is in #${next.name}`
            : `#${gone.name} was deleted`,
        );
      }
    } else {
      if (gone) flash(`#${gone.name} was deleted`);
      S.activeChannelId = "";
      clearFeed();
    }
  }
}

export async function selectGuild(id, { browse = false } = {}) {
  // Rows first, chrome second. When the channel this guild resumes to is in
  // the feed cache, its rows can be on screen in the frame after the click,
  // but rebuilding the sidebar for the new guild in the same task (every
  // channel row, the place header, the strip's marks) pushed that frame back
  // past where v0.59.0 got its rows. The side chrome keeps showing the guild
  // being left (chromeGuildId) until the frame with the rows has been
  // painted, then follows — one frame later, in a task of its own.
  const g0 = S.guilds.find((x) => x.id === id);
  const prevGuild = S.activeGuildId;
  if (g0 && prevGuild && prevGuild !== id && g0.channels.length && hasCachedFeed(channelToResume(g0))) {
    S.chromeHold = prevGuild;
    afterPaint(() => {
      if (S.activeGuildId === id) S.chromeHold = "";
    });
  } else {
    S.chromeHold = "";
  }
  S.activeGuildId = id;
  // Drop the previous guild's archive index before anything renders: the feed
  // matches archived channels by mapped id, and two guilds' ids do not collide
  // but "no archive yet" briefly reading as "the last guild's archive" would.
  S.chronicle = null;
  S.bridge = null;
  const g = S.guilds.find((x) => x.id === id);
  if (g && g.channels.length) {
    await raisedFor(setBrowsing, browse, () => selectChannel(channelToResume(g)));
  } else {
    // A guild with no channels (or an unknown id) must not keep the previous
    // guild's channel active — otherwise the old feed renders and, worse,
    // messages get sent to the previous guild's channel.
    S.activeChannelId = "";
    clearFeed();
  }
  // After the channel, not before: the index is only consulted once live
  // history runs out, so it must never delay the first screen.
  refreshChronicle(id);
  await refreshRightPanel();
}

// selectNotes ensures the personal self-DM exists, then opens it, and says
// whether it did.
//
// Opening Notes can take a while on a device that does not hold one yet: it
// joins the Notes another of the account's devices offered, a round trip that
// can run to the dial timeout. A quiet "Opening Notes…" says so if it is not
// instant. For a few seconds after unlocking, a linked device that has heard
// nothing from its other devices answers "notes-arriving" rather than start a
// second Notes; that is not a failure, so it is told without the error sound,
// and `quiet` leaves the telling to the caller.
export async function selectNotes({ browse = false, quiet = false } = {}) {
  let pending = null;
  const slow = setTimeout(() => (pending = flashSlot("notes-open", "Opening Notes…")), 700);
  try {
    const notes = await api.notesDM();
    if (!S.guilds.some((g) => g.id === notes.id)) await refreshGuilds();
    await selectGuild(notes.id, { browse });
    return { ok: true };
  } catch (err) {
    if (err?.code === "notes-arriving") {
      if (!quiet) flashSlot("notes-open", err.message);
      return { ok: false, arriving: err.message };
    }
    flash(err);
    return { ok: false };
  } finally {
    clearTimeout(slow);
    if (pending !== null) dismissToast(pending);
  }
}

// openDMs enters the direct-messages area — selects the most recent DM, or
// creates/opens Notes if there are none yet.
// dmList is the direct-message column, in the order it is shown: Notes pinned
// on top, then conversations by most recent activity. Exported because the DM
// button used to pick S.guilds.find(kind === "dm") — the first DM in raw guild
// order, which is creation order and so effectively arbitrary. Two definitions
// of "your DMs" that disagree is how a button lands somewhere the list never
// suggested.
export function dmList() {
  // Hide empty pending DMs — a freshly-created invite nobody has joined yet
  // (just you) is noise until a peer redeems it and it gets a name/avatar.
  // Another copy of Notes holding notes stays listed, under its own name, so
  // those notes are never out of reach; an empty one is not.
  const list = S.guilds.filter((x) => x.kind === "dm" && (x.dmNotes || listedNotesCopy(x) || (isPersonDM(x) && (x.dmMembers ?? 2) >= 2)));
  list.sort(
    (a, b) => (a.dmNotes ? -1 : b.dmNotes ? 1 : 0) || (b.lastActivity || 0) - (a.lastActivity || 0),
  );
  return list;
}

// openDMs lands where you actually were: the DM you last had open, else Notes.
// It used to fall back to the conversation with the newest message — which is
// usually the one that just arrived, so pressing Home opened it and marked it
// read before you had chosen to read it, and the list you came to triage no
// longer showed what was new. For the same reason the DM you were in is only
// resumed while nothing new is waiting in it; Notes is yours and never unread.
export async function openDMs({ browse = false } = {}) {
  const list = dmList();
  const resume = list.find((d) => d.id === (lastPlace.dm || lastPlace.guildId) && !guildUnread(d).count);
  const target = resume || list.find((d) => d.dmNotes);
  if (!target || target.id === "__notes__") {
    const r = await selectNotes({ browse, quiet: true });
    if (r.ok || !r.arriving) return;
    // This device's Notes has not come from the account's other device yet.
    // Entering the DM area must not hinge on it: the newest conversation
    // with somebody instead, and only with none at all, a quiet word.
    const other = list.find((d) => isPersonDM(d));
    if (other) await selectGuild(other.id, { browse });
    else flashSlot("notes-open", r.arriving);
    return;
  }
  await selectGuild(target.id, { browse });
}

// startDM opens (creating if needed) a DM with a member, optionally sending a
// first message, then navigates to it. Powers the profile-card "Message" box.
// afterLeave: the "Message <name>" of a DM they left, which opens a fresh
// conversation instead (Service.StartDMAfterLeave).
export async function startDM(fingerprint, text = "", { afterLeave = false } = {}) {
  const dm = await api.startDM(fingerprint, afterLeave);
  await refreshGuilds();
  await selectGuild(dm.id);
  const t = text.trim();
  if (t && dm.channels?.[0]) await api.sendMessage(dm.channels[0].id, t, "");
  return dm;
}

// startMeeting creates a disposable meeting room (voice + chat, expiring), opens
// it, and pops the shareable invitation — a meeting link to send someone who has
// no account anywhere. The modal owns the link's lifetime from there.
// The rendezvous question is asked BEFORE anything is created. A meeting whose
// guest link cannot be minted is still a usable room, but "guest links need a
// rendezvous — set one in Settings › Connection" said at the point of SHARING,
// after the guild, the channel and the call already exist, is the answer
// arriving after the question stopped mattering. See ModalMeetingReady.
export async function startMeeting() {
  // Started from the switcher's menu, the switcher stayed open, dimmed,
  // behind the meeting's dialog: a second, stale layer to get out of.
  closeGuildSwitcher();
  let hasRendezvous = false;
  try {
    hasRendezvous = ((await api.getBootstrap()) || []).some((l) => l && l.trim());
  } catch {
    /* locked or transport down — treat as "ask", never as "silently can't" */
  }
  if (!hasRendezvous) {
    S.modal = { kind: "meetingReady", onReady: () => openMeeting() };
    return;
  }
  return openMeeting();
}

async function openMeeting() {
  try {
    const m = await api.startMeeting();
    await refreshGuilds();
    await selectGuild(m.guild.id);
    // A browser-guest link needs a rendezvous server; without one the modal
    // just offers the invite code (the app-to-app path).
    let guestLink = "";
    let expires = 0;
    try {
      guestLink = await api.createGuestLink(m.guild.id);
      expires = await api.meetingExpiry(m.guild.id);
    } catch {
      /* no rendezvous configured — code-only invitation */
    }
    // Put the host IN the meeting they just started. Without this you were left
    // standing in a new empty guild with the sidebar still announcing the call
    // you were in somewhere else — a meeting nobody had joined, including the
    // person who called it.
    const ch = (m.guild.channels || []).find((c) => c.type === "voice") || m.guild.channels?.[0];
    if (ch?.id) await joinMeetingCall(ch.id);
    S.modal = { kind: "meeting", code: m.code, guestLink, guildId: m.guild.id, expires };
  } catch (err) {
    flash(err);
  }
}

// The meeting's guest link again, after its dialog was closed. Asking the core
// for a meeting's link with no lifetime returns the SAME url and leaves its
// expiry alone, so this never mints a second link or shortens the first.
export async function meetingGuestLink(guildId) {
  return api.createGuestLink(guildId, 0);
}
// The meeting guild the call you are in belongs to, or null when the call is
// not a meeting's.
export function callMeetingGuild() {
  const id = S.voice?.channelId;
  if (!id) return null;
  return S.guilds.find((g) => g.kind === "meeting" && (g.channels || []).some((c) => c.id === id)) || null;
}
export async function copyMeetingGuestLink(guildId) {
  try {
    const link = await meetingGuestLink(guildId);
    await navigator.clipboard?.writeText(link);
    flash("Guest link copied — anyone with it can join from a browser", "success");
  } catch (err) {
    flash(
      /rendezvous|bootstrap/i.test(String(err?.message || err))
        ? "Guest links need a rendezvous — add one in Settings › Connection"
        : err,
    );
  }
}
export async function openMeetingDetails(guildId) {
  let code = "";
  let guestLink = "";
  let expires = 0;
  try {
    code = await api.inviteCode(guildId);
  } catch (err) {
    flash(err);
    return;
  }
  try {
    guestLink = await meetingGuestLink(guildId);
    expires = await api.meetingExpiry(guildId);
  } catch {
    /* no rendezvous: the dialog says so and offers the invite code */
  }
  S.modal = { kind: "meeting", code, guestLink, guildId, expires, reopened: true };
}

// Joining is App's lifecycle (it owns the mesh), so it registers the door and
// this knocks on it. One function, one registrar — the alternative was
// threading a callback through the guild rail, the rail's overflow menu and
// two modals to reach a room the user has not navigated to yet.
let meetingJoiner = null;
export function registerMeetingJoiner(fn) {
  meetingJoiner = fn;
}
// joinVoiceChannel is the same door for anything OUTSIDE App's own tree that
// needs to start a call — an event card drawn in the message feed, say. It is
// the registrar above, exported: threading App's voice lifecycle down through
// Message.svelte's props for one card would have meant a prop on every row.
export async function joinVoiceChannel(channelId) {
  await meetingJoiner?.(channelId);
}

// The tiles and the share, not the join. The stage sits over wherever you
// already were, so walking into a voice channel does not yank the feed.
export function openCallStage() {
  if (!S.voice && !S.joiningVoice) return;
  if (!S.callStage) S.callStageFrom = S.activeChannelId;
  S.callStage = true;
  if (S.isMobile) S.drawerOpen = false;
  // The feed under the stage stays mounted (display:none). If the composer
  // kept focus, typing would land in a box you cannot see.
  if (typeof document !== "undefined") document.activeElement?.blur?.();
}

export function closeCallStage() {
  const from = S.callStageFrom;
  const voiceId = S.voice?.channelId || S.joiningVoice;
  const restore = from && S.activeChannelId === voiceId && from !== voiceId;
  S.callStage = false;
  S.callStageChat = false;
  S.callStageFrom = "";
  if (restore) selectChannel(from);
}

// Desktop: the voice room's chat as a column beside the tiles. Phone: there
// is no beside, so the same button puts the stage away and opens that chat.
export async function toggleCallStageChat() {
  if (!S.callStage) return;
  const voiceId = S.voice?.channelId || S.joiningVoice;
  if (S.isMobile) {
    closeCallStage();
    if (voiceId) await selectChannel(voiceId);
    return;
  }
  if (S.callStageChat) {
    S.callStageChat = false;
    return;
  }
  S.callStageChat = true;
  if (voiceId && S.activeChannelId !== voiceId) await selectChannel(voiceId);
}

async function joinMeetingCall(channelId) {
  try {
    await meetingJoiner?.(channelId);
  } catch {
    /* the room exists either way; the invite dialog is still the point */
  }
}

// createGroupDM opens a group DM with the given verified contacts, then
// navigates to it. Powers the "New group DM" modal.
export async function createGroupDM(fingerprints) {
  const dm = await api.createGroupDM(fingerprints);
  await refreshGuilds();
  await selectGuild(dm.id);
  return dm;
}

// ---- folding a forum post back onto its board -------------------------------
//
// A post opens as a panel sliding in over the board it belongs to (App.svelte's
// .feedwrap.aspanel). It had an entrance and no exit: {#if postObj} dropped the
// panel out of the DOM the instant the channel changed, so something that
// arrived over 340 milliseconds left in one frame, and there was no way to
// close it by clicking the card that opened it — the only way out was a
// breadcrumb, which reads as "go somewhere else" rather than "put this back".
//
// closePost() folds it. The shells stamp `.folding` and play the exit; the
// channel only changes once the animation is over, so the panel is still
// carrying the post it is taking away rather than flashing the board's own
// feed on its way out. One function, so the card, the breadcrumbs, Escape and
// the phone's back button are all literally the same dismissal — which is what
// navstack asks of anything it can pop.
export const POST_FOLD_MS = 220;
let foldTimer;

export function postParentOf(id) {
  const ch = activeGuild()?.channels.find((c) => c.id === id);
  return ch?.parent || "";
}

export function closePost() {
  const id = S.activeChannelId;
  const parent = postParentOf(id);
  if (!parent || S.postFolding === id) return; // nothing open, or already folding
  S.postFolding = id;
  clearTimeout(foldTimer);
  foldTimer = setTimeout(() => {
    // Still the same post? A channel change mid-fold has already moved us.
    if (S.postFolding === id && S.activeChannelId === id) selectChannel(parent);
    if (S.postFolding === id) S.postFolding = "";
  }, POST_FOLD_MS);
}

export async function selectChannel(id) {
  // Before anything marks a channel read: the away summary is about the moment
  // you came back, and this is what moves the marks it is computed from.
  captureCatchUps();
  // Walking to another channel puts the stage away. Opening the voice room's
  // own chat while the stage is up (the side pane) is not walking away.
  if (S.callStage) {
    const voiceId = S.voice?.channelId || S.joiningVoice;
    if (id !== voiceId) {
      S.callStage = false;
      S.callStageChat = false;
      S.callStageFrom = "";
    }
  }
  // Any fold in flight is over: whatever it was going to do, going somewhere
  // else outranks it, and a stale flag would leave the next panel mid-exit.
  clearTimeout(foldTimer);
  S.postFolding = "";
  const mru = [id, ...S.recentChannels.filter((c) => c !== id)].slice(0, 15);
  S.recentChannels = mru;
  saveJSON("concord.mru", mru);
  // If the reader left the outgoing channel mid-scroll, remember the first
  // visible row so coming back doesn't dump them at the bottom to scroll-hunt.
  // At-bottom clears any stale anchor: bottom is where they chose to be.
  const prev = S.activeChannelId;
  if (prev && prev !== id) {
    if (!feedNearBottom()) scrollStash[prev] = firstVisibleMsgId();
    else delete scrollStash[prev];
    // Only a feed that finished loading is worth keeping: a half-loaded or
    // failed one is not what that channel looks like.
    if (!S.feedLoading && !S.historyError) feedCache.put(prev, S.messages);
  }
  S.activeChannelId = id;
  // Selecting a channel means "take me there". On a phone that is the page
  // being pushed over Home — and it has to happen HERE, on the selection, not
  // on a change of id: a tap on the row you are already in, "Open your Notes"
  // on a device whose Notes was just picked as the landing guild, a palette
  // pick of the current channel — none of those change the id, and every one
  // of them was leaving Home standing with the conversation parked behind it
  // (found on the APK: Open your Notes did nothing). The one exception is a
  // guild being browsed, which resumes to a channel nobody asked for.
  if (S.isMobile && !browsing) S.drawerOpen = false;
  rememberPlace(S.activeGuildId, id);
  // Snapshot where we left off BEFORE marking read, to place the "new messages"
  // divider for this viewing session.
  S.readAnchor = own(lastRead, id) || "";
  S.typingList.forEach((t) => clearTimeout(t.timer));
  S.typingList = [];
  S.replyingTo = null;
  S.editing = null;
  S.showPins = false;
  // Clear the outgoing channel's rows right away — they must not linger under
  // the new channel's header while history loads.
  clearFeed();
  const seq = feedSeq;
  const current = () => seq === feedSeq && S.activeChannelId === id;
  S.loadingOlder = false;
  S.historyError = null;
  // A channel you were just in paints from memory in this same frame; the
  // fetch below still runs and reconciles it with the store.
  const cached = feedCache.get(id);
  if (cached) {
    S.messages = cached;
    feedOldest = cached[0].sent;
    S.feedLoading = false;
    S.feedReachedStart = cached.length < 200;
    // After the flush, not now: the feed resets its window when the channel
    // changes, and that reset (in the same flush) would wipe a reveal placed
    // before it — a channel landing on its NEW divider came up blank.
    // Since Svelte 5.61 a frame can paint before that tick resolves, so the
    // feed is told now where this landing goes and builds its first window
    // around the NEW divider itself (feedLandsOnNew), rather than painting
    // the bottom screenful first: 63 rows and the divider out of view.
    pendingNewLanding = hasUnreadHistory() ? id : "";
    tick().then(() => current() && landFeed(id));
  } else {
    S.feedLoading = true;
    S.feedReachedStart = false;
  }
  let msgs;
  try {
    msgs = (await api.messages(id)) || [];
  } catch (err) {
    if (current()) {
      S.feedLoading = false;
      // Rows already on screen from memory stay readable; the error is only
      // the feed's to show when there is nothing else to show.
      if (!cached) S.historyError = { msg: humanError(err), older: false };
    }
    return;
  }
  // Guard against a stale fetch: if the user switched channels while this was in
  // flight, don't overwrite the now-active channel's messages/read-cursor.
  if (!current()) return;
  if (cached) {
    const merged = reconcileFeed(S.messages, msgs, compareSent, new Set(cached.map((m) => m.id)));
    if (merged !== S.messages) S.messages = merged;
    // The cursor is the oldest row actually held, whichever side it came from;
    // history paged in meanwhile keeps its own answer about the start.
    const paged = S.messages.length && msgs.length && compareSent(S.messages[0], msgs[0]) < 0;
    feedOldest = S.messages.length ? S.messages[0].sent : "";
    if (!paged) S.feedReachedStart = msgs.length < 200;
    return;
  }
  // Rows that reached this channel as events while the page was on its way
  // are on screen already (the feed was cleared before the fetch, so nothing
  // else is). The answer was read before some of them were stored, so it
  // must not replace them: a new member's history landing during the fetch
  // left the open channel blank, "Nothing has been said here yet", until a
  // reload. The answer's copy wins for a row both hold (an edit or delete
  // whose event was dropped is in it); an arrival older than a full page's
  // first row stays out, or the paging cursor would skip what lies between.
  const page = msgs;
  if (S.messages.length) {
    const full = page.length >= 200;
    const byId = new Map();
    for (const m of S.messages) if (!full || compareSent(m, page[0]) >= 0) byId.set(m.id, m);
    for (const m of page) byId.set(m.id, m);
    msgs = [...byId.values()].sort(compareSent);
  }
  S.messages = msgs;
  // Which replies point at a hidden message (the reply line says so).
  api
    .hiddenMessages(id)
    .then((ids) => {
      if (ids?.length) for (const x of ids) S.hiddenIds = withHidden(S.hiddenIds, x, true);
    })
    .catch(() => {});
  feedOldest = msgs.length ? msgs[0].sent : "";
  S.feedLoading = false;
  // A short first page means there's nothing older to page back to.
  S.feedReachedStart = page.length < 200;
  landFeed(id);
}

// Whether the loaded history holds something someone else wrote after the
// read anchor: a landing then goes to the NEW divider.
// except: one message id left out of the question, for an arrival asking
// whether anything before it was unread.
function hasUnreadHistory(except = "") {
  return (
    !!S.readAnchor &&
    S.messages.some(
      (m) =>
        m.id !== except &&
        (m.kind === "" || m.kind === "guest") &&
        (m.sender !== S.identity.fingerprint || m.kind === "guest") &&
        m.sent > S.readAnchor,
    )
  );
}

// The channel whose cached rows are about to land on their NEW divider, for
// the feed's first window (see the cached path in selectChannel).
let pendingNewLanding = "";
export function feedLandsOnNew(id) {
  return !!id && pendingNewLanding === id;
}

// landFeed puts a freshly filled feed where the reader should start.
function landFeed(id) {
  pendingNewLanding = "";
  // Land on the "NEW" divider when there's unread history, instead of dumping
  // the reader at the bottom past everything they missed.
  const hasUnread = hasUnreadHistory();
  // Unread beats the stash: catching up on what you missed outranks resuming
  // an old scrollback session.
  if (hasUnread) scrollToNewDivider();
  else if (!restoreReadingPosition(id)) scrollSoon();
  // Whether this counts as reading depends on where the feed lands, so ask
  // once it has (the feed's own scroll listener covers the reader moving on).
  tick().then(() => requestAnimationFrame(syncReading));
}

// retryHistory answers the feed's "Try again" after a failed history fetch.
// The channel's first page goes through selectChannel again, so everything it
// sets up (the NEW divider, the landing) happens as it would have; a failed
// page of scrollback just clears, and the feed asks for it again.
export async function retryHistory() {
  const e = S.historyError;
  if (!e) return;
  S.historyError = null;
  if (!e.older && S.activeChannelId) await selectChannel(S.activeChannelId);
}

// catchUpChannel brings the open channel up to date in place: the newest page
// is fetched and merged into what is on screen, without clearing the feed or
// moving the reader. For a stream that was down — events said in the gap are
// never replayed — and for a page coming back after the phone froze it.
export async function catchUpChannel() {
  const id = S.activeChannelId;
  if (!id) return;
  let fresh;
  try {
    fresh = (await api.messages(id)) || [];
  } catch {
    return; // the next reopen or channel switch tries again
  }
  if (S.activeChannelId !== id || !fresh.length) return;
  const byId = new Map(S.messages.map((m) => [m.id, m]));
  // More was missed than one page holds: the rows on screen and the fresh
  // ones no longer touch, so the fresh page replaces them, gap and all.
  const touches = S.messages.length && fresh[0].sent <= S.messages[S.messages.length - 1].sent;
  let merged;
  if (!touches) {
    merged = fresh;
    feedOldest = fresh[0].sent;
    S.feedReachedStart = fresh.length < 200;
  } else {
    for (const m of fresh) byId.set(m.id, m);
    merged = [...byId.values()].sort((a, b) => (a.sent < b.sent ? -1 : a.sent > b.sent ? 1 : 0));
  }
  for (const m of fresh) if (m.id) countedMsgIds.add(m.id);
  const nearBottom = feedNearBottom();
  S.messages = merged;
  if (readingNow()) {
    let newest = "";
    for (const m of fresh) if (m.sent > newest) newest = m.sent;
    if (newest) markRead(id, newest);
  }
  if (nearBottom) scrollSoon();
}

// loadOlder pages in the messages just before the oldest row currently loaded.
// Returns the number of rows prepended (0 = nothing more / no-op), so the caller
// can hold the reader's scroll position steady across the insert.
//
// It keeps fetching until a page yields rows we don't already have (or history
// runs out), bounded so overlapping pages can't spin it forever.
const OLDER_PAGE_TRIES = 5;

// onApply, if given, runs synchronously right before the older rows go in:
// the moment the caller must read where the reader is (MessageList pageBack).
// If it returns a promise, the rows wait for it, and onApply(true) is then
// called once more, synchronously, right before they go in.
// The page in flight, so a caller that arrives meanwhile (a jump to an old
// message) waits for it rather than counting a page that came back empty.
let olderInflight = null;
// Cuts short a page waiting for the scroller to rest (a jump needs it now).
let cutRest = null;
export async function loadOlder(onApply) {
  if (S.loadingOlder && olderInflight) {
    await olderInflight;
    return 0;
  }
  const run = loadOlderPage(onApply);
  olderInflight = run;
  try {
    return await run;
  } finally {
    if (olderInflight === run) olderInflight = null;
  }
}
async function loadOlderPage(onApply) {
  const id = S.activeChannelId;
  if (!id || S.loadingOlder || S.feedReachedStart || S.historyError) return 0;
  if (!feedOldest) return 0;
  const seq = feedSeq;
  S.loadingOlder = true;
  let prepended = 0;
  for (let attempt = 0; attempt < OLDER_PAGE_TRIES && !prepended; attempt++) {
    let older;
    try {
      older = (await api.messagesBefore(id, feedOldest, 200)) || [];
    } catch (err) {
      // Said in the feed with a retry, and it stops the scroll handler asking
      // again on every frame until the reader does.
      if (S.activeChannelId !== id || seq !== feedSeq) return prepended;
      S.historyError = { msg: humanError(err), older: true };
      break;
    }
    // Bail if the feed was refilled while the fetch was in flight (another
    // channel, or this one opened afresh: its loading flag is no longer ours).
    if (S.activeChannelId !== id || seq !== feedSeq) return prepended;
    if (older.length === 0) {
      S.feedReachedStart = true;
      break;
    }
    feedOldest = older[0].sent;
    let have = new Set(S.messages.map((m) => m.id));
    let fresh = older.filter((m) => !have.has(m.id));
    if (fresh.length) {
      // onApply may ask to wait (an engine without scroll anchoring puts the
      // page in only when the scroller is at rest, lib/scrollrest.js). The
      // feed can change while it waits: ask again what is still ours.
      const wait = onApply?.();
      if (wait && typeof wait.then === "function") {
        await new Promise((r) => {
          cutRest = r;
          wait.then(r);
        });
        cutRest = null;
        if (S.activeChannelId !== id || seq !== feedSeq) return prepended;
        have = new Set(S.messages.map((m) => m.id));
        fresh = older.filter((m) => !have.has(m.id));
        onApply?.(true);
      }
      if (fresh.length) S.messages = [...fresh, ...S.messages];
    }
    prepended = fresh.length;
    if (older.length < 200) {
      S.feedReachedStart = true;
      break;
    }
  }
  S.loadingOlder = false;
  return prepended;
}

// MAX_LOADED_ROWS caps how much history one channel may hold in memory. Every
// page-back added 200 rows and nothing ever took any away, so a long afternoon
// in a busy channel grew the array — and, before the feed was windowed, the DOM
// — without limit, and the only thing that ever released it was switching
// channels.
//
// Trimming happens at exactly one moment: when the reader is back at the bottom.
// Everything dropped is then far above the viewport, the scroller clamps to the
// same place it was already resting, and nothing on screen moves. It also
// undoes the two pieces of state that say "there is nothing older": there is
// again, and scrolling up re-fetches it from the same sqlite pages it came from
// the first time. Editing a message that is about to be dropped defers the trim
// rather than throwing the draft away.
const MAX_LOADED_ROWS = 600;

export function trimLoadedHistory() {
  if (S.messages.length <= MAX_LOADED_ROWS || jumping) return false;
  if (S.loadingOlder || S.feedLoading || S.archiveLoading) return false;
  const keep = S.messages.slice(-MAX_LOADED_ROWS);
  if (S.editing && !keep.some((m) => m.id === S.editing.id)) return false;
  S.messages = keep;
  feedOldest = keep[0].sent;
  S.feedReachedStart = false;
  // The archive hangs off the START of live history. With that start no longer
  // loaded there is nothing for it to hang from, and its rows are the largest
  // single thing this channel is holding.
  clearArchive();
  return true;
}

// scrollToNewDivider places the unread divider comfortably in view (falling
// back to the bottom if it isn't rendered for any reason).
function scrollToNewDivider() {
  feedReveal?.("new");
  let waited = 0;
  // The divider is usually in the DOM as soon as the reveal's rows are: put
  // it in view before the first paint rather than a frame after it, when the
  // reader would see the top of the window flash past.
  // Two ticks: the reveal's own measure-and-pad pass lands in between, and a
  // scroll taken before it would be undone by the padding moving.
  tick()
    .then(() => tick())
    .then(() => {
      const el = S.activeChannelId && feedEl?.querySelector(".new-divider");
      if (el) el.scrollIntoView({ block: "center" });
    });
  afterRender(() => {
    const el = feedEl?.querySelector(".new-divider");
    if (el) {
      el.scrollIntoView({ block: "center" });
      return true;
    }
    // There may simply be no divider (nothing unread, or it is not in this
    // channel's loaded history). Give the window a few frames to prove it, then
    // fall back to the newest message.
    if (++waited < 8) return false;
    if (feedEl) feedEl.scrollTop = feedEl.scrollHeight;
    return true;
  });
}

export async function refreshRightPanel() {
  // Which guild this pass is FOR, captured before the first await. Two of these
  // overlap routinely — selectGuild runs one while an event-driven
  // scheduleRefresh runs another — and without the guard the slower fetch wins
  // by finishing last, painting the guild you just left into the member panel of
  // the one you just opened. It corrects itself on the next refresh, which is
  // exactly what makes it read as the panel repainting on its own.
  const forGuild = S.activeGuildId;
  // The right panel is CHROME. Every fetch below is optional to the app being
  // usable — you can read a channel, send a message and switch guilds with the
  // member list empty — and yet this function is awaited from selectGuild,
  // which is awaited from refreshGuilds, which is awaited from onLogin BEFORE
  // S.ready. So one failing member fetch used to mean the app never opened at
  // all. A real install with a guild whose MLS group state had gone missing hit
  // exactly that: "mls: group not found" from a side panel, and the whole
  // account was unreachable behind a login screen that said nothing.
  //
  // Each fetch therefore keeps its own failure. The panel shows what it could
  // get, the rest of the app opens, and the missing part fills in on the next
  // refresh — which is what a panel is for.
  if (forGuild) {
    try {
      const members = (await api.members(forGuild)) || [];
      if (S.activeGuildId !== forGuild) return; // moved on: this answer is stale
      S.members = members;
      S.membersFor = forGuild;
    } catch {
      if (S.activeGuildId !== forGuild) return;
      S.members = [];
      S.membersFor = forGuild;
    }
    const g = activeGuild();
    if (g && g.kind !== "dm") {
      try {
        const roles = (await api.roles(forGuild)) || [];
        if (S.activeGuildId !== forGuild) return;
        S.roles = roles;
      } catch {
        if (S.activeGuildId !== forGuild) return;
        S.roles = [];
      }
    } else {
      S.roles = [];
    }
  }
  try {
    S.contacts = (await api.contacts()) || [];
  } catch {
    /* the contact list is a convenience; an empty one is not a reason to
       refuse to open the app */
  }
}

// refreshChannelSeers asks the core who may read the active channel. Only a
// restricted channel has members other than the guild's; the core answers
// with the set its key is wrapped to (app ChannelMembers), never a rule
// re-evaluated here.
let seersSeq = 0;
export async function refreshChannelSeers() {
  const gid = S.activeGuildId;
  const cid = S.activeChannelId;
  const ch = activeChannel();
  const mine = ++seersSeq;
  if (!gid || !cid || !ch?.restricted) {
    S.channelSeers = null;
    return;
  }
  try {
    const fprs = (await api.channelMembers(gid, cid)) || [];
    if (mine !== seersSeq) return;
    S.channelSeers = { channelId: cid, fprs: new Set(fprs) };
  } catch {
    if (mine === seersSeq) S.channelSeers = null;
  }
}

// channelMembers: the members of the active channel. For a restricted one,
// only who may read it: a bot kept out of #general is not drawn as one of its
// members, counted in its header, or offered for an @-mention there.
export function channelMembers() {
  const seers = S.channelSeers;
  if (!seers || seers.channelId !== S.activeChannelId) return S.members;
  return S.members.filter((m) => seers.fprs.has(m.fingerprint));
}

// roleColorFor: the color of a member's highest-ranked colored role (roles come
// back highest-position first), or "" for none.
export function roleColorFor(fpr) {
  const m = memberByFpr(fpr);
  if (!m?.roleIds?.length) return "";
  for (const r of S.roles) {
    if (m.roleIds.includes(r.id) && r.color) return r.color;
  }
  return "";
}

// nameColorFor: the color a member's name is painted in, everywhere (chat,
// typing line). A colored role wins; otherwise the member's own
// chosen accent color. "" means fall back to the default name color.
export function nameColorFor(fpr) {
  // nameInk is the last step, not the caller's job: six places paint a name and
  // every one of them was handing the raw hex to an inline `color:`.
  return nameInk(roleColorFor(fpr) || memberByFpr(fpr)?.color || "");
}

// Coalesce refreshes: a member join, history sync, or presence flap can emit a
// burst of guild-updated/presence events in quick succession, each otherwise
// triggering full guild + member + contact refetches and a whole-list re-render.
// scheduleRefresh batches them into a single pass ~120ms later, keeping the UI
// smooth during exactly the multi-peer activity where events cluster.
let _refreshTimer = null;
let _pendingGuilds = false;
let _pendingPanel = false;
export function scheduleRefresh({ guilds = false, panel = false } = {}) {
  _pendingGuilds = _pendingGuilds || guilds;
  _pendingPanel = _pendingPanel || panel;
  if (_refreshTimer) return;
  _refreshTimer = setTimeout(async () => {
    _refreshTimer = null;
    const g = _pendingGuilds;
    const p = _pendingPanel;
    _pendingGuilds = false;
    _pendingPanel = false;
    if (g) {
      await refreshGuilds();
      // The tray rides the guild refresh rather than an event of its own: a
      // request arriving IS a guild-list change as far as the sidebar is
      // concerned, and it inherits the same coalescing.
      await refreshRequests();
    }
    if (p) await refreshRightPanel();
    // An archive arrives the way any other guild fact does — gossiped as guild
    // metadata — so a member who was online when the owner finished an import
    // gets the divider without reopening the guild.
    if (g && S.activeGuildId) refreshChronicle(S.activeGuildId);
    // Own profile can change server-side without user input (rich-presence
    // overlay) — keep S.identity live so your own card/status match reality.
    if (p && S.ready) {
      try {
        S.identity = await api.identity();
      } catch {
        /* locked or transport down */
      }
    }
  }, 120);
}

// jumpToChannel finds the guild owning channelId and navigates there.
export async function jumpToChannel(channelId) {
  for (const g of S.guilds) {
    if (g.channels.some((c) => c.id === channelId)) {
      // Guild and channel move in the same breath. Switching the guild and
      // then waiting on its member list before selecting the channel left a
      // gap as long as that fetch: the header and sidebar on the new guild
      // while the old channel (a forum post, say) stayed active with its rows
      // in the feed, and a composer that found no such channel in this guild
      // and read "Select a channel". selectChannel moves the channel and
      // empties the feed before its first await.
      const moved = S.activeGuildId !== g.id;
      S.activeGuildId = g.id;
      const opened = selectChannel(channelId);
      if (moved) await refreshRightPanel();
      await opened;
      return true;
    }
  }
  return false;
}

// chromeGuildId: the guild the side chrome (channel list, place header, the
// strip's "current" mark) is drawing. The same as activeGuildId except for the
// one frame of a guild switch in which the feed paints first (selectGuild).
export const chromeGuildId = () => S.chromeHold || S.activeGuildId;
export const chromeGuild = () => {
  const id = chromeGuildId();
  return id === S.activeGuildId ? activeGuild() : S.guilds.find((g) => g.id === id) || null;
};

// afterPaint runs fn in a task of its own once the next frame has been drawn.
function afterPaint(fn) {
  requestAnimationFrame(() => {
    const ch = new MessageChannel();
    ch.port1.onmessage = () => fn();
    ch.port2.postMessage(0);
  });
}

// hasCachedFeed: would opening this channel paint from memory?
export const hasCachedFeed = (channelId) => !!channelId && feedCache.has(channelId);

// guildOfChannel: the guild (or DM) a channel belongs to. Asked for every
// arriving message, so it is a lookup in an index rebuilt only when the guild
// list itself is replaced, not a walk over every channel of every guild. A
// miss falls back to the walk (a channel added in place since the rebuild).
let chIndex = { list: null, map: null };
function guildOfChannel(channelId) {
  if (!channelId) return undefined;
  if (chIndex.list !== S.guilds) {
    const map = new Map();
    for (const g of S.guilds) for (const c of g.channels || []) map.set(c.id, g);
    chIndex = { list: S.guilds, map };
  }
  const hit = chIndex.map.get(channelId);
  if (hit && hit.channels?.some((c) => c.id === channelId)) return hit;
  return S.guilds.find((g) => g.channels.some((c) => c.id === channelId));
}

// isDMChannel reports whether a channel belongs to a kind=dm guild (a direct
// message), so incoming DMs can ping even without an @mention.
export function isDMChannel(channelId) {
  return guildOfChannel(channelId)?.kind === "dm";
}

export function channelName(chId) {
  for (const g of S.guilds) {
    const c = g.channels.find((x) => x.id === chId);
    if (c) return `${g.name} #${c.name}`;
  }
  return "unknown channel";
}

// channelShort: what to CALL this room — the channel's own name, except where
// the channel is an implementation detail.
//
// A direct message, a group and an instant meeting each hold exactly one
// channel, and in a DM that channel is literally named `dm`. So the commonest
// call anybody makes showed an internal identifier in both places that name the
// room: the stage header read `dm  1 in call` and the sidebar bar read `Voice
// connected 0:04 / dm`, while the chat header two centimetres above correctly
// said "Amina Sadiq". The guild's display name IS the string the header
// resolves, and every other surface that named the room — saved messages, the
// quick switcher's "Mute dm" — had the same bug from the same line.
export function channelShort(chId) {
  for (const g of S.guilds) {
    const c = g.channels.find((x) => x.id === chId);
    if (!c) continue;
    if ((g.kind === "dm" || g.kind === "meeting") && g.name) return g.name;
    return c.name;
  }
  // Not "voice": a fallback is read by people, and the caller knows better than
  // this function what an unresolvable channel should be called.
  return "";
}

// ---- messaging actions ----

export async function sendMessage(text, replyToId, dir = "") {
  await api.sendMessage(S.activeChannelId, text, replyToId || "", dir);
}

export async function react(m, emoji) {
  try {
    await api.toggleReaction(m.channelId, m.id, emoji);
  } catch (err) {
    flash(err);
  }
}

// forwardMessage sends a copy of a message's content to another channel. The
// body opens with a forward token (lib/forward.js) naming the author and time,
// and — only when the destination is in the source's own guild — the ids that
// let a reader jump back to the original. Attachment tokens forward with the
// content (the blob is served P2P by anyone who holds it, the forwarder too).
export async function forwardMessage(m, destChannelId) {
  const author = m.kind === "guest" ? m.senderName : authorName(m, nameFor);
  const src = { guildId: guildOfChannel(m.channelId)?.id || "", channelId: m.channelId };
  const dest = { guildId: guildOfChannel(destChannelId)?.id || "" };
  await api.sendMessage(destChannelId, buildForward(m, src, dest, author), "");
}

// forwardTarget: where a forward card leads for this viewer — the original's
// channel name when they hold it in the guild the card names, else null (the
// card is then not a link).
export function forwardTarget(meta) {
  if (!canJump(meta, (c) => guildOfChannel(c)?.id || "")) return null;
  return { channelId: meta.c, messageId: meta.m, name: channelShort(meta.c) };
}

// deleteMsg asks first, and the asking is where the privacy fact belongs.
//
// That "deleted" means something different in a guild than in a DM — hidden
// from members but still readable by moderators, versus erased for both people
// — is something you have to know BEFORE you delete, not after. It used to be
// printed in the guild's NAME AND ARTWORK panel, of all places, because InfoDot
// renders wrong at the bottom of a short dialog; and the honest sentence it was
// standing in for arrived as a toast, once per session, after the fact.
//
// A confirmation is also what every other destructive action here already does
// — channel, category, kick, ban — and the hover bar's Delete is one stray
// click from a message that is gone for everyone.
// opts.now: Shift held on the delete button — the fast path deletes without
// asking. opts.emptied: an edit cleared the whole text, and an empty message is
// not something the core will store, so the honest offer is to delete it.
export function deleteMsg(m, opts = {}) {
  const g = activeGuild();
  const isDM = g?.kind === "dm";
  if (opts.now) {
    api.deleteMessage(m.channelId, m.id).catch((err) => flash(err));
    return;
  }
  S.modal = {
    kind: "confirm",
    title: opts.emptied ? "Delete this message instead?" : "Delete this message?",
    body: opts.emptied
      ? "A message can't be empty. Deleting it removes it from the conversation."
      : isDM
      ? "It is erased for both of you — the content is gone, not hidden."
      : "It is hidden from members here, but moderators can still read the original.",
    confirmLabel: "Delete",
    onConfirm: async () => {
      S.modal = null;
      try {
        await api.deleteMessage(m.channelId, m.id);
      } catch (err) {
        flash(err);
      }
    },
  };
}

// hideMsg is "Delete for me": the message disappears from this account's
// devices only; nobody else is told. Asks first (the wording says what it is
// not), then offers a short Undo. The "message-hidden" event does the actual
// removal on every open window and linked device, this one included.
export function hideMsg(m, opts = {}) {
  const run = async () => {
    try {
      await api.hideMessage(m.channelId, m.id);
      flash("Message deleted for you", "info", {
        label: "Undo",
        run: () => api.unhideMessage(m.channelId, m.id).catch((err) => flash(err)),
      });
    } catch (err) {
      flash(err);
    }
  };
  if (opts.now) {
    run();
    return;
  }
  S.modal = {
    kind: "confirm",
    title: HIDE_TITLE,
    body: HIDE_BODY,
    confirmLabel: "Delete for me",
    onConfirm: async () => {
      S.modal = null;
      await run();
    },
  };
}

// `dir` is the edit's instruction about the message's base direction: "rtl",
// "ltr", "auto" for back-to-per-line, or "" for "unchanged". An edit that only
// changes the direction is still an edit worth sending, so the no-op test asks
// about both halves.
export async function saveEdit(m, text, dir = "") {
  S.editing = null;
  text = text.trim();
  if (!m) return;
  // Emptied (or left holding only invisible characters): the editor used to
  // just close with the message unchanged and nothing said.
  if (isBlankText(text)) {
    deleteMsg(m, { emptied: true });
    return;
  }
  if (text === m.content && !dir) return;
  try {
    await api.editMessage(m.channelId, m.id, text, dir);
  } catch (err) {
    flash(err);
  }
}

// ---- event wiring (once, after login) ----

// onOwnMessage runs fn(message) for each message of the person's own the core
// announces, from this page or anywhere else.
const ownMessageHooks = new Set();
export function onOwnMessage(fn) {
  ownMessageHooks.add(fn);
}

let eventsWired = false;
function initEvents() {
  if (eventsWired) return;
  eventsWired = true;

  // The account's values another open page wrote (lib/pagestore.js).
  on("page-values", (c) => applyRemoteValues(c, clientID));
  // The desktop's scheme handler gave the core a concord://join link; the
  // event carries nothing, and the page takes the code once.
  on("join-link", () => import("./deeplink.js").then((m) => m.takeHeldJoin()));
  // The core's stream had to drop events for this page (a burst it could not
  // hold: a new member's history landing): read again what is on screen.
  // Once per burst, and at most every two seconds while one lasts.
  let lostTimer = 0;
  let lostAt = 0;
  on("events-lost", () => {
    if (lostTimer) return;
    const wait = Math.max(250, 2000 - (Date.now() - lostAt));
    lostTimer = setTimeout(() => {
      lostTimer = 0;
      lostAt = Date.now();
      catchUpAfterGap();
    }, wait);
  });
  // What was written between the unlock's read and the stream opening, or
  // while it was down, came with no announcement this page heard.
  const rereadValues = () => {
    api
      .pageValues()
      .then(applyRemoteSnapshot)
      .catch(() => {});
  };
  onStreamFirstOpen(rereadValues);
  onStreamReopen(rereadValues);

  // Coming back to a hidden window, or bringing a desktop window to the front,
  // is an edge that makes the open channel read again (lib/readstate.js).
  document.addEventListener("visibilitychange", syncReading);
  window.addEventListener("focus", syncReading);

  on("message", (m) => {
    // Deleted or expired: its words leave the notification shade as well.
    if (m.deleted) retract(m);
    if (m.sender === S.identity.fingerprint) for (const fn of ownMessageHooks) fn(m);
    // Is this the FIRST time we've seen this message id? The backend re-emits the
    // whole message on every edit/reaction/pin and on sync backfill, all reusing
    // the original id + `sent`. Deduping by id is what keeps those from inflating
    // unread counts and re-firing chimes/notifications.
    // Keep the conversation's recency current. lastActivity is computed by the
    // backend when guilds are fetched, so without this the DM list stays in
    // whatever order the last refresh produced: a DM that just received a
    // message did not move to the top until something else happened to
    // re-fetch. Bumping it here is what makes "most recent first" true while
    // you are sitting there watching it. Stored in UnixNano to match what the
    // backend sends.
    //
    // A field write, not a new S.guilds array: the guild objects are deep
    // state, so dmList()'s sort already re-runs on this property. Reassigning
    // the whole list here re-ran everything that reads S.guilds — the rail,
    // the channel list, every unread and ordering derivation — for every
    // message that arrived anywhere, which in a busy guild is most of the
    // main thread.
    const arrivedAt = m.sent ? new Date(m.sent).getTime() * 1e6 : Date.now() * 1e6;
    const owner = guildOfChannel(m.channelId);
    if (owner && arrivedAt > (owner.lastActivity || 0)) owner.lastActivity = arrivedAt;
    // The DM row's preview line has the same problem: it is the backend's
    // answer as of the last guild fetch, and the unread badge beside it is
    // live. A conversation whose first messages arrived after that fetch read
    // "No messages yet" next to a badge of 2. The newest message wins, by its
    // own timestamp, so a backfilled older one never overwrites a newer line.
    // A call record is a line too, worded the way the backend words it.
    const callLine = callPreview(m.kind, m.content, m.sender === S.identity.fingerprint);
    if (owner?.kind === "dm" && (countsAsChat(m) || callLine)) {
      const at = m.sent ? new Date(m.sent).getTime() : Date.now();
      if (at >= (owner.dmPreviewAt || 0)) {
        owner.dmPreview = m.deleted ? "" : callLine || plainSnippet(m.content || "", 160);
        owner.dmPreviewMine = !callLine && m.sender === S.identity.fingerprint;
        owner.dmPreviewAt = at;
      }
    }

    const firstSeen = !!m.id && !countedMsgIds.has(m.id);
    if (m.id) {
      countedMsgIds.add(m.id);
      if (countedMsgIds.size > 12000) countedMsgIds.clear(); // bound memory (rare)
    }
    const typed = typistsAfter(S.typingList, m, S.activeChannelId, firstSeen);
    if (typed.gone.length) {
      typed.gone.forEach((t) => clearTimeout(t.timer));
      S.typingList = typed.keep;
    }
    // Live (not a sync backfill of old history): within the last minute, AND
    // not flagged as backfill by the core. The age test alone was the whole
    // gate for years and is still right for the common case; the flag is the
    // core saying so outright (MessageView.backfill), which is the only way
    // to be sure about a row whose author's clock is wrong.
    const isLive = !m.backfill && Date.now() - new Date(m.sent).getTime() < 60000;

    // A message deleted or disappeared takes its decrypted pictures out of
    // memory, read from the copy shown before the update.
    if (m.deleted) {
      const prev =
        m.channelId === S.activeChannelId
          ? S.messages.find((x) => x.id === m.id)
          : feedCache.peek(m.channelId, m.id);
      if (prev && !prev.deleted) forgetAttachments(prev.content);
    }
    // A channel kept for a fast return hears the same news the open one does.
    if (m.channelId !== S.activeChannelId) feedCache.apply(m);
    if (m.channelId === S.activeChannelId) {
      const i = S.messages.findIndex((x) => x.id === m.id);
      if (i >= 0) {
        S.messages = S.messages.map((x) => (x.id === m.id ? m : x)); // update (edit/delete/react)
      } else {
        // A send effect (/hearts …) plays once, on live arrival, as its row
        // mounts — armed here, before the row exists (lib/fxtoken.js).
        if (firstSeen && isLive && !m.deleted) armFx(m.id, m.content);
        // In the store's order, not arrival order — see lib/feedorder.js.
        S.messages = insertBySent(S.messages, m);
        // A sound for something already on screen. Off by default and it has
        // to be — but in a quiet room some people want to hear the room, and
        // the app had nothing at all for a message arriving in the channel you
        // are looking at. Live, from somebody else, and never for the
        // bookkeeping a game move is.
        // In the foreground only: in the background the channel on screen gets
        // the received-message sound (chimeFor), or on Android the tray's, and
        // the blip on top of it would be the same news twice.
        if (
          S.prefs.soundOnArrive &&
          !document.hidden &&
          (S.isMobile || document.hasFocus()) &&
          firstSeen &&
          isLive &&
          countsAsChat(m) &&
          !m.deleted &&
          m.sender !== S.identity.fingerprint
        )
          playArrive();
        // Follow the conversation only if the reader is already at the end
        // (or it's their own message) — never yank them out of history.
        if (m.sender === S.identity.fingerprint || feedNearBottom()) {
          scrollSoon();
        } else {
          S.newBelow = true;
        }
        // The open channel is read only while someone is reading it (the
        // rule is in lib/readstate.js). Otherwise this message is unread like
        // any other — it falls through to the badge below — and syncReading
        // marks it the moment the window, page or scroll comes back.
        if (readingNow()) {
          markRead(m.channelId, readThrough([m, ...S.messages]));
          // …and read means no NEW divider over it. The divider's place was
          // taken from the mark as it stood when the channel opened, so a
          // message arriving under the reader's eyes was "newer than where
          // you left off" and got the divider. With nothing unread before it,
          // the visit's anchor moves past it; with something unread, the
          // divider already sits above that and stays where it is. Not while
          // the history is still loading: the feed is empty then, so nothing
          // looks unread, and moving the anchor would lose the divider for
          // everything that history is about to bring. Never past now, either:
          // a sender's fast clock must not silence the divider for later ones.
          if (S.readAnchor && !S.feedLoading && !hasUnreadHistory(m.id) && m.sent > S.readAnchor) {
            const now = new Date().toISOString();
            S.readAnchor = m.sent < now ? m.sent : now;
          }
        }
      }
    }
    if (
      firstSeen &&
      m.channelId &&
      countsAsChat(m) &&
      !m.deleted &&
      // Our own key signs relayed guest messages, but a guest is not us.
      (m.sender !== S.identity.fingerprint || m.kind === "guest") &&
      !(m.channelId === S.activeChannelId && readingNow())
    ) {
      // Genuinely-new (first-seen) message in an unread channel bumps the badge.
      const since = own(lastRead, m.channelId);
      // An alert word counts towards the mention badge as well as the plain
      // count: the point of the setting is that those messages reach you the way
      // your own name does, and a badge that stayed grey would be the first
      // thing to make a liar of it.
      // A channel with no mark counts everything — right for a live message
      // in a room you have never opened, wrong for the backlog that follows a
      // join, where it made every channel's badge the size of its history.
      // The core floors that count at the moment the guild arrived here
      // (arrival.go) on the next refresh; this keeps the live tally from
      // outrunning it.
      if (!since ? !m.backfill : new Date(m.sent) > new Date(since))
        bumpUnread(m.channelId, isMentionOfSelf(m) || !!alertWordIn(m));
    }

    // Chimes + desktop notifications: only for a genuinely-new, live message from
    // someone else (not edits/reactions/pins, not a sync backfill of old msgs).
    //
    // An alert word counts as a mention here, deliberately: the whole promise of
    // the setting is "ping me the way my own name does", and a word that lights
    // a row but does not make a sound is a setting people report as broken.
    const isMention = isMentionOfSelf(m) || !!alertWordIn(m);
    const genuinelyNew = firstSeen && isLive && m.sender !== S.identity.fingerprint && !m.deleted && m.kind === "";
    // The inbox is a scan, not a running total, so a new message does not update
    // it — it invalidates it. Coalesced, so a burst costs one query.
    if (genuinelyNew) refreshInbox();
    // One decision, both outputs: the chime and the OS notification agree by
    // construction rather than by two similar-looking conditions drifting apart.
    // A DM counts as a mention here — someone talking only to you is the case
    // "only @mentions" is meant to still let through.
    const alert =
      genuinelyNew &&
      wantsAlert(notifLevel(m.channelId), {
        // ...unless that DM was set to "Only @mentions", which then means it.
        mention: isMention || addressedToYou(isDMChannel(m.channelId), notifLevel(m.channelId)),
        dnd: S.identity.presence === "dnd",
      });
    // The sound: in another channel or DM, or with the app in the background,
    // and never for the channel on screen (lib/notifs.js chimeFor has the rule).
    const chime = chimeFor({
      alert,
      dm: isDMChannel(m.channelId),
      mention: isMention,
      onScreen: m.channelId === S.activeChannelId,
      background: document.hidden || (!S.isMobile && !document.hasFocus()),
      trayCarries: document.hidden && trayPosts(),
    });
    // A burst (a sync catching up, a lively channel) is one sound, not ten,
    // and a louder kind is never swallowed by a quieter one before it.
    if (chime && chimeGate(chimeGateState, chime, m.channelId, Date.now())) {
      if (chime === "dm") playDM();
      else if (chime === "mention") playMention();
      else playMessage();
    }
    if (alert) {
      const direct = isMention || addressedToYou(isDMChannel(m.channelId), notifLevel(m.channelId));
      const where =
        owner?.kind === "dm"
          ? { kind: owner.dmPeer ? "dm" : "group", place: owner.name || "" }
          : { channel: owner?.channels.find((c) => c.id === m.channelId)?.name || "", place: owner?.name || "" };
      notify(m, {
        selfFpr: S.identity.fingerprint,
        direct,
        mention: isMention,
        where,
        mobile: !!S.isMobile,
        nameOf: (f) => nameFor(f),
        onClick: () => jumpToChannel(m.channelId),
      });
      // ...and if that notification went nowhere because the OS grant was never
      // asked for, this is the moment to ask — a message the user wanted and
      // did not get is the only honest argument for the permission.
      offerNotifications();
    }
  });

  on("presence", () => {
    // Refresh BOTH the member panel and the guild list. A DM peer's online/idle
    // dot is computed as part of the GuildView (dmPeerOnline/dmPeerPresence), so
    // without `guilds` a presence change updated the guild member list but left
    // DM/rail dots stale — "right in the guild, wrong in the DM".
    scheduleRefresh({ panel: true, guilds: true });
    refreshNetStatus();
    // A member who connected may hold the archive page the feed is waiting on.
    if (S.archiveWaiting && !S.archiveLoading) S.archiveRetry++;
  });

  on("guild-updated", () => {
    scheduleRefresh({ guilds: true, panel: true });
    // A personal invite that started or stopped waiting for its host says so
    // this way too; the channel list reads them again.
    pinvWaitTick.n++;
  });

  // A chat-export import reports itself every few hundred messages. The wizard
  // draws the bar from S.chronImport; this handler exists so that the run
  // survives the wizard being closed, and so the person who started it is told
  // when it lands even if they went back to reading.
  on("chronicle-import", async (p) => {
    if (!p) return;
    S.chronImport = p;
    if (p.phase !== "done" && p.phase !== "failed") return;
    releasePhonePick(); // the phone's copy of the export has been read
    let st = null;
    try {
      st = await api.chronicleImportStatus(p.jobId);
    } catch {
      /* the job is over either way; the toast below just gets less specific */
    }
    S.chronImportDone = st;
    if (st?.error) flash(st.error);
    else if (st?.result)
      // fmtCount, not plural(): a seven-digit import reads as gibberish
      // without the thousands separators.
      // Not over the wizard: it says the same thing on its own last step,
      // and a toast there sat on top of its Done button.
      if (!(S.modal?.kind === "chronicleImport" && (p.guildId || S.activeGuildId) === S.activeGuildId))
        flash(
          `Archive imported — ${fmtCount(st.result.imported)} message${plur(st.result.imported)}`,
          "success",
        );
    // An import creates channels and attaches the archive, so both the sidebar
    // and the index above the feed are stale the moment it finishes.
    await refreshGuilds();
    refreshChronicle(p.guildId || S.activeGuildId);
  });

  // Delivery / read ticks under our own DM messages (lib/receipts.svelte.js).
  watchReceipts(() => S.activeChannelId);

  // Another session (a second window) or another linked device advanced a
  // channel's read cursor: adopt it and re-count that channel's badge, so a
  // message read anywhere clears (or trims) the badge here immediately.
  on("chat-prefs", (m) => {
    S.chatPrefs = m || {};
  });
  on("read-state", async (r) => {
    if (!r?.channelId || !r?.at) return;
    const local = own(lastRead, r.channelId) ? Date.parse(own(lastRead, r.channelId)) : 0;
    if (r.at <= local) return; // we already know a newer read
    lastRead[r.channelId] = new Date(r.at).toISOString();
    saveJSON("concord.lastRead", lastRead);
    // A channel read on the phone retires its inbox entries here too — the mark
    // the inbox consults is the account's, not this session's.
    refreshInbox();
    if (r.channelId === S.activeChannelId && readingNow()) return; // being read: nothing to badge
    try {
      const u = await countChannelUnread(r.channelId);
      const next = { ...S.unread };
      if (u) next[r.channelId] = u;
      else delete next[r.channelId];
      S.unread = next;
    } catch {
      /* history unreadable right now — badge stays until the next recount */
    }
  });

  // "Delete for me" on this window, another one, or another linked device.
  on("message-hidden", async (h) => {
    if (!h?.messageId) return;
    S.hiddenIds = withHidden(S.hiddenIds, h.messageId, h.hidden);
    feedCache.drop(h.channelId);
    if (h.channelId === S.activeChannelId) {
      if (h.hidden) {
        const next = dropMessage(S.messages, h.messageId);
        if (next !== S.messages) S.messages = next;
      } else {
        // Undo: the row is back in the store; fetch it into the open feed.
        try {
          const msgs = (await api.messages(h.channelId)) || [];
          if (h.channelId === S.activeChannelId) {
            const have = new Set(S.messages.map((x) => x.id));
            const back = msgs.find((x) => x.id === h.messageId);
            if (back && !have.has(back.id)) S.messages = insertBySent(S.messages, back);
          }
        } catch {
          /* the next channel load picks it up */
        }
      }
    }
    // The badge, the DM preview line and the inbox all derive from the store.
    refreshInbox();
    refreshGuilds();
    try {
      const u = await countChannelUnread(h.channelId);
      const next = { ...S.unread };
      if (u) next[h.channelId] = u;
      else delete next[h.channelId];
      S.unread = next;
    } catch {
      /* badge stays until the next recount */
    }
  });

  on("typing", (t) => {
    if (t.channelId !== S.activeChannelId) return;
    // An explicit stop: they emptied the draft or left the channel.
    if (t.stop) {
      const gone = S.typingList.find((x) => x.from === t.from);
      if (gone) {
        clearTimeout(gone.timer);
        S.typingList = S.typingList.filter((x) => x.from !== t.from);
      }
      return;
    }
    // Your own typing, relayed from another of your devices, IS shown — typing
    // on your phone lighting up your name on your desktop is the proof the
    // devices are talking (suppressing it read as breakage; the user overruled
    // v0.49 here). It carries your account name, with a quiet "(you)".
    const self = t.from && t.from === S.identity?.fingerprint;
    // Resolve a human name: yours from the identity/roster, everyone else via
    // the backend-resolved name, the member roster, then the contact list.
    let label = self
      ? S.displayName || memberByFpr(t.from)?.name || t.name
      : t.name || memberByFpr(t.from)?.name || S.contacts.find((c) => c.fingerprint === t.from)?.name;
    // No resolvable name means NO entry: a raw key or truncated fingerprint is
    // never rendered in the typing strip. The backend only emits attributable
    // signals, so this drop is a startup-order edge, not a normal path.
    if (!label) return;
    if (self) label += " (you)";
    // Clear the previous timer for this person, else its stale 4s timeout fires
    // and removes the FRESH entry — making a continuously-typing peer flicker off.
    const prev = S.typingList.find((x) => x.from === t.from);
    if (prev) clearTimeout(prev.timer);
    S.typingList = S.typingList.filter((x) => x.from !== t.from);
    const timer = setTimeout(() => {
      S.typingList = S.typingList.filter((x) => x.from !== t.from);
    }, 4000);
    S.typingList = [...S.typingList, { from: t.from, label, timer }];
  });

  // Voice presence is now guild-wide: every peer hears join/leave heartbeats for
  // every voice channel, so the sidebar can show who's in each call.
  on("voice-presence", (v) => {
    // Which page of this node holds a call is the seat table's news
    // ("voice-seat"), never a presence: one that claims it came from elsewhere.
    if (v.action === "held" || v.action === "unheld") return;
    // Another device of this account is taking our call ("Switch here"). The
    // core raises it only for a request from one of our own devices, over the
    // account's own sync (app/calltake.go); nothing on the voice topic can.
    if (v.action === "take") {
      if (S.voice?.channelId === v.channelId) S.callTaken = { channelId: v.channelId, by: v.from || "" };
      return;
    }
    // Somebody outside the room watching what is shared in it (the guild's
    // peek topic, app/voicepeek.go). Never a participant: it returns before
    // the roster and the mesh.
    if (v.action === "peek" || v.action === "unpeek") {
      notePeekPresence(v);
      return;
    }
    // Soundboard: a ~30-byte trigger; every client synthesizes locally
    // (lib/sounds.js). `target` is either one of the six built-in ids or a
    // whole recipe (lib/sfxrecipe.js) — playSfxTrigger looks up both and plays
    // nothing when neither resolves, which is also what a client that predates
    // recipes does with one.
    //
    // Gates: only while WE are in that room, never our own echo (we played on
    // press), a per-sender rate limit so a held button can't become a siren,
    // deafen, and a zeroed per-peer volume slider mutes their sound effects
    // along with their voice.
    //
    // Two of those gates were written down here and did not work. The volume
    // slider is keyed by PEER ID — setPeerVolume(peerId, …), read as
    // own(S.peerVolumes, pid) everywhere else — and this read it by fingerprint, so
    // "Mute <name> for me" silenced their voice and left their airhorns at full
    // level for everyone except a guest (whose two ids happen to be the same
    // string). And deafen lives inside the mesh, which a soundboard press never
    // goes through, so a deafened member still heard the room's sound effects.
    if (v.action === "sfx") {
      if (
        S.voice?.channelId === v.channelId &&
        v.fingerprint !== S.identity.fingerprint &&
        !S.deafened &&
        S.peerVolumes[v.from] !== 0
      ) {
        const now = Date.now();
        if (now - (own(sfxLast, v.fingerprint) || 0) >= 1000) {
          sfxLast[v.fingerprint] = now;
          playSfxTrigger(v.target);
        }
      }
      return;
    }
    // Lock control actions ride the same presence topic (see voice.go).
    if (v.action === "lock" || v.action === "unlock") {
      // The actor is the AUTHENTICATED sender, stamped by voice.go — not
      // anything the message body claims. It is checked against that guild's
      // governance state the way a move or a disconnect is, so a client with
      // the padlock hacked back on convinces nobody but itself.
      applyLockSignal(v);
      return;
    }
    if (v.action === "door") {
      // A locked room turned us away. This is not a kick — nobody decided
      // anything about US, the door was simply shut before we arrived — and the
      // copy has to keep that distinct, so it raises a knock rather than the
      // "you were removed" banner a disconnect raises.
      if (v.target !== S.identity.fingerprint) return;
      const locks = { ...S.callLocks };
      locks[v.channelId] = true;
      S.callLocks = locks;
      if (v.fingerprint) S.callLockBy = { ...S.callLockBy, [v.channelId]: v.fingerprint };
      persistLocks();
      peekOnLock(v.channelId);
      if (S.voice?.channelId === v.channelId) S.turnedAway = v.channelId;
      else if (!S.knocking) {
        S.knocking = v.channelId;
        api.signalCall(v.channelId, "knock").catch(() => {});
      }
      return;
    }
    if (v.action === "knock") {
      // Someone wants into a call — surface it to people IN that call.
      if (S.voice?.channelId === v.channelId && v.fingerprint !== S.identity.fingerprint) {
        noteKnock(v.channelId, v.fingerprint);
      } else if (isGuestFpr(v.fingerprint) && !announcedKnocks.has(v.fingerprint)) {
        // A guest is knocking at a room we're not sitting in. A member's knock
        // can wait (they have the app, they'll knock again); a guest is holding
        // an open socket at the door with a five-minute budget, so say so once.
        announcedKnocks.add(v.fingerprint);
        playDM();
        flash(`${guestName(v.fingerprint)} is knocking to join — hit Call to let them in`, "info");
      }
      return;
    }
    if (v.action === "unknock") {
      // The knocker gave up (or was dealt with elsewhere). Local-only, emitted
      // for browser guests — see voice.go on why it is never gossiped.
      announcedKnocks.delete(v.fingerprint);
      dropKnock(v.channelId, v.fingerprint);
      return;
    }
    if (v.action === "admit") {
      // Everyone hears it, not just the person let in: the admitted set is what
      // every insider's join gate consults, so it has to converge across the
      // room rather than living only in the admitter's head.
      if (v.target) applyAdmitSignal(v);
      // We were let in → join for real (App.svelte watches admittedJoin).
      if (v.target === S.identity.fingerprint && S.knocking === v.channelId) {
        S.knocking = "";
        S.admittedJoin = v.channelId;
      }
      return;
    }
    if (v.action === "move" || v.action === "disconnect") {
      handleVoiceModeration(v);
      return;
    }
    if (v.action === "invite") {
      // Someone in a call is asking us to come. Only for us, only from someone
      // we share this guild with (they're on its voice topic, which is proof
      // enough for an invitation — it opens a prompt, it doesn't move anyone).
      // Not for a call one of our devices is already in: that one is ours.
      if (
        v.target === S.identity.fingerprint &&
        !S.voice &&
        v.fingerprint !== S.identity.fingerprint &&
        !callOnOwnDevice(v.channelId)
      ) {
        const guild = S.guilds.find((g) => g.channels?.some((c) => c.id === v.channelId));
        const ch = guild?.channels?.find((c) => c.id === v.channelId);
        if (ch) {
          playDM();
          S.callInvite = {
            channelId: v.channelId,
            from: nameFor(v.fingerprint),
            where: guild.kind === "dm" ? guild.name : `${guild.name} · ${ch.name}`,
          };
        }
      }
      return;
    }
    if (v.action === "state") {
      // "<muted><deafened>" as two flags, e.g. "10". Compact because it rides
      // the presence topic and gets re-sent whenever anyone new arrives.
      if (v.fingerprint && v.fingerprint !== S.identity.fingerprint) {
        S.voiceStates = {
          ...S.voiceStates,
          [v.fingerprint]: { muted: v.target?.[0] === "1", deafened: v.target?.[1] === "1" },
        };
      }
      return;
    }

    // Someone new in our call hasn't heard our mute state yet — say it again.
    if (v.action === "join" && S.voice?.channelId === v.channelId && v.fingerprint !== S.identity.fingerprint) {
      publishVoiceState();
    }
    if (v.action === "leave" && own(S.voiceStates, v.fingerprint)) {
      const next = { ...S.voiceStates };
      delete next[v.fingerprint];
      S.voiceStates = next;
    }
    if (v.action === "leave") delete shunned[v.from];
    if (v.action === "join") notePeekJoin(v);
    else if (v.action === "leave") notePeekLeave(v);
    updateVoiceRoster(v.channelId, v.from, v.fingerprint, v.action, v.links, v.live, v.eyes);
    dmRosterChanged(v.channelId, v);

    // A browser guest joined the call from their invite link. If we're not in
    // the call yet they'd be sitting there alone, so say so — one nudge per
    // guest, not once per heartbeat.
    if (isGuestPeer(v.from)) {
      const inThisCall = S.voice && S.voice.channelId === v.channelId;
      if (v.action === "join" && !inThisCall && !announcedGuests.has(v.from)) {
        announcedGuests.add(v.from);
        playDM();
        flash(`${guestName(v.fingerprint)} is waiting in the call — hit Call to join them`, "info");
      } else if (v.action === "leave") {
        announcedGuests.delete(v.from);
      }
    }

    // Additionally drive the WebRTC mesh + sounds for the room we're actually in.
    if (S.voice && v.channelId === S.voice.channelId) meshPresence(v);
  });
  // A verified contact is offering to add us to their guild. We show it; we
  // never join on their say-so.
  on("guild-invite", (inv) => {
    if (!inv?.code) return;
    playDM();
    S.modal = { kind: "guildInvite", invite: inv };
  });
  on("voice-seat", (v) => applySeats(v));
  on("voice-signal", (v) => {
    // A peek, as the core decided, goes to its own doors and never reaches the
    // mesh's (lib/peekroom.js). Everything below is unchanged.
    if (v.kind === "peek") return onPeekSignal(v);
    const declined = parseDecline(v.data);
    // v.channelId: the call the node checked this sender's membership for.
    // A decline is for that call or it is nothing.
    if (declined) return declined === v.channelId ? onDeclineSignal(declined, v.data) : undefined;
    if (S.voice) {
      // Signalling from a peer we had given up on is a page that is running:
      // it is welcome back at once.
      if (shunned[v.from]) {
        delete shunned[v.from];
        const fpr = own(own(S.voiceRosters, S.voice.channelId) || {}, v.from)?.fingerprint;
        if (fpr) S.voicePeerFpr = { ...S.voicePeerFpr, [v.from]: fpr };
      }
      // THE DOOR, signal side. A peer connection carries our microphone, so
      // one is made only for a peer the presence handler let in: on our
      // roster for this room and past the lock (voicePeerFpr is set only
      // there). Anything else is held for a moment, since an offer can land
      // just before the presence that goes with it, and replayed when that
      // presence is let in; otherwise it lapses. Before this, any member could
      // skip the room and the door and offer straight in.
      if (!signalLetIn(v.from, v.channelId)) return holdSignal(v);
      S.voice.mesh.handleSignal(v.from, v.data, v.channelId);
    }
  });
  // Who is in which call right now, as the node has been hearing it. A page
  // that has just loaded would otherwise learn it a heartbeat at a time: a
  // call still live after a reload showed nothing for seconds, and then rang.
  loadVoiceRosters();

  // Expire voice-roster entries whose heartbeat stopped (missed ~3 beats = 9s),
  // covering peers that crashed or dropped without a clean "leave". Skipped
  // while hidden UNLESS we're in a call ourselves (then the roster drives real
  // audio state); a hidden idle app repainting rosters is wasted battery.
  setInterval(() => {
    if (document.hidden && !S.voice) return;
    const now = Date.now();
    let changed = false;
    const next = {};
    const gone = [];
    for (const [ch, peers] of Object.entries(S.voiceRosters)) {
      const kept = {};
      for (const [pid, info] of Object.entries(peers)) {
        if (now - info.ts < 9000) kept[pid] = info;
        else {
          changed = true;
          if (S.voice?.channelId === ch) gone.push(pid);
        }
      }
      if (Object.keys(kept).length) next[ch] = kept;
      else if (Object.keys(peers).length) changed = true;
    }
    if (changed) {
      S.voiceRosters = next;
      for (const ch of Object.keys(S.calls)) if (!next[ch]) dmRosterChanged(ch);
    }
    // In a DM call, the other side's heartbeat stopping with nobody of theirs
    // left is a departure without a goodbye: the call holds behind
    // "Reconnecting…" and ends after LOST_MS (lib/callflow.js), so a lone call
    // does not keep the microphone open in the background.
    if (gone.length && S.voice && own(S.calls, S.voice.channelId) && !otherAccounts(S.voice.channelId).size) {
      callEvent(S.voice.channelId, { type: "depart", goodbye: false, remaining: 0, now });
    }
    // A peer whose heartbeat stopped has left the call, whatever their
    // RTCPeerConnection still believes. This is the third of three layers that
    // clear a departed participant — the beacon on their side, the node
    // dropping their heartbeat, and this — and it is the only one that works
    // when the other two can't, because it trusts nothing but silence. Without
    // it a crashed tab stayed on the stage as a healthy tile until WebRTC
    // finally gave up on the connection, which took eighteen seconds.
    for (const pid of gone) dropVoicePeer(pid);
    // …and a connection to somebody presence has never listed, or stopped
    // listing, goes too. The mesh opens one for any signalling blob from a
    // peer it does not hold, so a window that closed while another window of
    // the same account kept negotiating left a nameless "Joining…" tile on
    // everybody's stage, and it never left: no heartbeat was ever going to
    // expire for it, because none had ever arrived.
    if (S.voice) {
      const r = ghostsToReap(
        [...S.voice.mesh.peers.keys()],
        own(S.voiceRosters, S.voice.channelId) || {},
        ghostSeen,
        now,
      );
      ghostSeen = r.firstSeen;
      for (const pid of r.reap) dropVoicePeer(pid);
      dropFailedPeers(now);
    } else {
      ghostSeen = {};
      failedSince = {};
      shunned = {};
    }
  }, 3000);
}

// A browser guest in a meeting call is the voice peer "guest:<session>", and
// carries its display name where a member's fingerprint would be — a guest has
// no identity to look up, which is the entire point of being a guest.
export const isGuestPeer = (peerId = "") => peerId.startsWith("guest:");
export const isGuestFpr = (fpr = "") => fpr.startsWith("guest:");
// "guest:Alice#3f9c1d" → "Alice". The session id is in there because knocks and
// moderation are keyed by fingerprint, and two strangers who both type "Alice"
// have to be two separate decisions. A guest can't smuggle a '#' into their name
// (the host strips it), so the last one is always the separator — and a
// fingerprint from before the id existed still reads back as the whole name.
export const guestName = (fpr = "") => {
  const s = fpr.slice(6);
  const cut = s.lastIndexOf("#");
  return (cut > 0 ? s.slice(0, cut) : s) || "Guest";
};
const announcedGuests = new Set();
// Mesh peers presence does not list, and since when. See ghostsToReap.
let ghostSeen = {};
// Peers whose connection the watchdog gave up on: since when each has been
// "failed", and the ones taken off the stage ({ until, n }, see shunDelay).
let failedSince = {};
let shunned = {};

// dropFailedPeers takes a peer off the stage once every offer to it has gone
// unanswered for FAILED_DROP_MS on top of the watchdog's own ~30 s. Presence
// still lists such a peer — a node in the room with no page behind it, or one
// no path reaches — and the tile used to sit there for the whole call. It is
// tried again after shunDelay, or at once if it signals us.
function dropFailedPeers(now) {
  const ch = S.voice?.channelId;
  if (!ch) return;
  const next = {};
  let dropped = false;
  for (const [pid, st] of Object.entries(S.voicePeerStatus)) {
    if (st?.state !== "failed") continue;
    const at = own(failedSince, pid) ?? now;
    if (now - at < FAILED_DROP_MS) {
      next[pid] = at;
      continue;
    }
    const n = shunned[pid]?.n || 0;
    shunned[pid] = { until: now + shunDelay(n), n: n + 1 };
    dropVoicePeer(pid, { quiet: true });
    dropped = true;
  }
  failedSince = next;
  // A 1:1 whose only other person is now off the stage is not a call any
  // more: hold it behind "Reconnecting…" like a heartbeat that stopped.
  if (dropped && own(S.calls, ch)?.phase === "active" && dmOf(ch) && !othersConnected()) {
    callEvent(ch, { type: "depart", goodbye: false, unreachable: true, remaining: 0, now });
  }
}

// connectedPeers counts the media connections of the call we are in.
export function connectedPeers() {
  return Object.values(S.voicePeerStatus).filter((st) => st?.state === "connected").length;
}

// Whether any connection is to a device of ANOTHER account.
function othersConnected() {
  const self = S.identity?.fingerprint;
  const roster = own(S.voiceRosters, S.voice?.channelId) || {};
  return Object.entries(S.voicePeerStatus).some(([pid, st]) => {
    if (st?.state !== "connected") return false;
    const fpr = own(S.voicePeerFpr, pid) || own(roster, pid)?.fingerprint;
    return !!fpr && fpr !== self;
  });
}

// notePeerStatus: the mesh reported a connection's state. A connection to
// somebody else's device is what answers a DM call; their node's presence in
// the room is not (lib/callflow.js).
export function notePeerStatus(peerId, st) {
  const ch = S.voice?.channelId;
  if (!ch || st?.state !== "connected" || !dmOf(ch)) return;
  if (othersConnected()) callEvent(ch, { type: "arrive", now: Date.now() });
}

// Knocking guests we have already nudged about, so a knock re-announced every
// few seconds rings once rather than every tick.
const announcedKnocks = new Set();

// dropVoicePeer takes one participant off the call we are in: closes their
// media connection, forgets their name and their connection state, and says so
// out loud. The single exit for a departing peer, whether they said goodbye or
// simply stopped answering.
// The signal-side door (see the voice-signal handler): a signal makes or feeds
// a peer connection only from a peer the presence handler has let in.
const HELD_SIGNAL_MS = 10000;
const HELD_SIGNAL_MAX = 64;
const heldSignals = {}; // peerId -> [{ v, at }]
function signalLetIn(peerId, channelId) {
  if (!S.voice || channelId !== S.voice.channelId) return false;
  if (own(S.voicePeerFpr, peerId) || S.voice.mesh.peers.has(peerId)) return true;
  // Already on this room's roster (the node heard them join) and the door
  // would let them in: in now, not at their next heartbeat. Waiting for that
  // beat added seconds to every answered call, since the caller offers the
  // moment we join and its last "join" was heard before we were in the room.
  const fpr = own(own(S.voiceRosters, channelId) || {}, peerId)?.fingerprint;
  if (!fpr) return false;
  // The presence handler's door, same terms (our own other device passes).
  if (
    isCallLocked(channelId) &&
    fpr !== S.identity?.fingerprint &&
    !isAdmitted(channelId, fpr) &&
    isDoorkeeper()
  ) return false;
  S.voicePeerFpr = { ...S.voicePeerFpr, [peerId]: fpr };
  return true;
}
function holdSignal(v) {
  const now = Date.now();
  const list = (own(heldSignals, v.from) || []).filter((h) => now - h.at < HELD_SIGNAL_MS);
  if (list.length >= HELD_SIGNAL_MAX) return;
  if (!list.length && Object.keys(heldSignals).length >= HELD_SIGNAL_MAX) {
    for (const [p, hs] of Object.entries(heldSignals)) {
      if (now - hs[hs.length - 1].at >= HELD_SIGNAL_MS) delete heldSignals[p];
    }
    if (Object.keys(heldSignals).length >= HELD_SIGNAL_MAX) return;
  }
  list.push({ v, at: now });
  heldSignals[v.from] = list;
}
function replayHeldSignals(peerId) {
  const list = own(heldSignals, peerId);
  if (!list) return;
  delete heldSignals[peerId];
  const now = Date.now();
  for (const { v, at } of list) {
    if (now - at < HELD_SIGNAL_MS && signalLetIn(v.from, v.channelId)) {
      S.voice.mesh.handleSignal(v.from, v.data, v.channelId);
    }
  }
}

function dropVoicePeer(peerId, { quiet = false } = {}) {
  if (!S.voice) return;
  // "Did we know them" decides whether anything audible happens: the roster
  // expiry and a stray goodbye can both name someone we never had, and a chime
  // for a person who was never on the stage is a noise with no referent.
  const knew = !!own(S.voicePeerFpr, peerId) || S.voice.mesh.peers.has(peerId);
  const fpr = own(S.voicePeerFpr, peerId);
  if (fpr) {
    const c = { ...S.voicePeerFpr };
    delete c[peerId];
    S.voicePeerFpr = c;
    // The person is still here on another device: their call moved.
    if (Object.values(c).includes(fpr)) quiet = true;
  }
  if (own(S.voicePeerStatus, peerId)) {
    const st = { ...S.voicePeerStatus };
    delete st[peerId];
    S.voicePeerStatus = st;
  }
  S.voice.mesh.handlePresence(peerId, "leave");
  if (knew && !quiet) playVoiceLeave();
}

// loadVoiceRosters asks the node who it has heard in every voice room and
// folds that into the roster. What arrived by heartbeat meanwhile is newer and
// wins.
export async function loadVoiceRosters() {
  let seen;
  try {
    seen = await api.voiceRosters();
  } catch {
    return; // an older core: the heartbeats fill the roster as before
  }
  if (!Array.isArray(seen) || !seen.length) return;
  const now = Date.now();
  const rosters = { ...S.voiceRosters };
  const touched = new Set();
  for (const e of seen) {
    if (!e?.channelId || !e.from || e.from === S.identity?.peerId) continue;
    // A call one of our devices has been in is one to go back to, not to ring for.
    if (e.ours) oursAlready[e.channelId] = true;
    const room = { ...(own(rosters, e.channelId) || {}) };
    if (own(room, e.from)) continue;
    room[e.from] = {
      fingerprint: e.fingerprint,
      ts: now - (e.ageMs || 0),
      since: now - (e.sinceMs || 0),
      links: e.links ?? undefined,
      live: typeof e.live === "string" ? e.live : "",
    };
    rosters[e.channelId] = room;
    touched.add(e.channelId);
  }
  if (!touched.size) return;
  S.voiceRosters = rosters;
  for (const ch of touched) dmRosterChanged(ch);
}

// updateVoiceRoster folds one presence heartbeat into the guild-wide roster.
function updateVoiceRoster(channelId, peerId, fingerprint, action, links, live, eyes) {
  if (!channelId || !peerId) return;
  const rosters = { ...S.voiceRosters };
  const room = { ...(own(rosters, channelId) || {}) };
  if (action === "leave") {
    delete room[peerId];
  } else {
    // `since` survives the heartbeats, so "who was in the room first" — the
    // person calling, on a ring card — is answerable.
    // `links` is that node's count of media connections, when it reports one
    // (voice.go): what tells a node with a page behind it from one without.
    room[peerId] = {
      fingerprint,
      ts: Date.now(),
      since: room[peerId]?.since || Date.now(),
      links: links ?? room[peerId]?.links,
      // What it shares for peeks and whom it serves: every join says it in
      // full, so absent means nothing (lib/peekroom.js).
      live: typeof live === "string" ? live : "",
      eyes: Array.isArray(eyes) ? eyes.filter((f) => typeof f === "string").slice(0, 8) : [],
    };
  }
  if (Object.keys(room).length) rosters[channelId] = room;
  else {
    delete rosters[channelId];
    // …but the lock survives if WE are the ones in the room. The roster counts
    // only other peers, so "empty" here also describes a host sitting alone in a
    // locked meeting waiting for people to knock — which is exactly office
    // hours, and dropping the lock there let the next guest walk straight in the
    // moment the previous one left. The stale-lock worry (see forgetLock) is
    // about a room with nobody inside to admit anyone.
    if (S.voice?.channelId !== channelId) forgetLock(channelId);
  }
  S.voiceRosters = rosters;
}

// forgetLock drops a soft lock once its call is empty.
//
// A lock only means "ask the people inside to let you in". With nobody inside
// there is no one to ask, so a lock that outlives its call is a door that can
// never open — including for whoever set it. That happens easily: "unlock" is
// sent once and gossip is missable (which is why "lock" is re-announced every
// few seconds), and a client that quits or crashes never sends one at all.
// Tying the lock's lifetime to the roster makes every one of those self-heal.
export function forgetLock(channelId) {
  if (own(S.callLocks, channelId)) {
    const locks = { ...S.callLocks };
    delete locks[channelId];
    S.callLocks = locks;
    const a = { ...S.callAdmitted };
    delete a[channelId];
    S.callAdmitted = a;
    S.callLockBy = { ...S.callLockBy, [channelId]: "" };
    persistLocks();
  }
  if (own(S.callKnocks, channelId)) {
    const k = { ...S.callKnocks };
    delete k[channelId];
    S.callKnocks = k;
  }
  if (S.knocking === channelId) S.knocking = "";
}

// ---- voice moderation (move / disconnect) ----
//
// There is no server to enforce anything here, so the enforcement lives where
// it can't be forged: on the RECEIVING side. A move or disconnect is a request
// carried on the voice topic, and each client obeys it only after checking, in
// its own copy of the guild's governance state, that the sender really holds
// the authority. The sender's claim about itself is never consulted — the
// fingerprint comes from the authenticated libp2p sender (voice.go), not the
// message body.

// canModerateVoice: does this fingerprint have the standing to move or kick
// people in this guild? Owner, or a role granting member management or mutes —
// the same authority that can already remove someone from the guild entirely.
//
// `members` must be THAT guild's roster. S.members only holds the guild
// currently on screen, and permissions don't travel between guilds: an admin of
// the guild you happen to be looking at has no authority over a call in a
// different one. Callers acting on a remote guild pass its roster explicitly
// (see modAuthority).
export function canModerateVoice(fingerprint, guild = activeGuild(), members = null) {
  if (!fingerprint || !guild) return false;
  if (guild.ownerFingerprint === fingerprint) return true;
  const list = members ?? (guild.id === S.activeGuildId ? S.members : null);
  if (!list) return false; // unknown roster: refuse rather than guess
  const mem = list.find((m) => m.fingerprint === fingerprint);
  if (!mem) return false;
  return mem.isOwner || has(mem.perms || 0, PERM.MANAGE_MEMBERS) || has(mem.perms || 0, PERM.MUTE_MEMBERS);
}

// canLockVoice: does this fingerprint have the standing to lock this guild's
// calls? Manage-channels, or the owner. Same shape and same reasoning as
// canModerateVoice above, and a DIFFERENT permission on purpose: shutting a
// door is a channel decision ("what happens in this room"), which is what
// manage-channels already governs for slow mode and post locking, while moving
// and disconnecting people are decisions about PEOPLE. A member of Warshat
// al-Layl holding a role with permissions zero locked the guild owner's own
// room, because nothing on either side asked this question.
export function canLockVoice(fingerprint, guild = activeGuild(), members = null) {
  if (!fingerprint || !guild) return false;
  if (guild.kind === "dm" || guild.kind === "meeting") return true;
  if (guild.ownerFingerprint === fingerprint) return true;
  const list = members ?? (guild.id === S.activeGuildId ? S.members : null);
  if (!list) return false; // unknown roster: refuse rather than guess
  const mem = list.find((m) => m.fingerprint === fingerprint);
  if (!mem) return false;
  return mem.isOwner || has(mem.perms || 0, PERM.MANAGE_CHANNELS);
}

// lockAuthority is modAuthority for the door: the same receive-side re-check,
// against the guild that owns the CALL rather than the one on screen.
async function lockAuthority(channelId, fingerprint) {
  const guild = S.guilds.find((g) => g.channels?.some((c) => c.id === channelId));
  if (!guild) return false;
  if (guild.kind === "dm" || guild.kind === "meeting") return true;
  if (guild.ownerFingerprint === fingerprint) return true;
  if (guild.id === S.activeGuildId) return canLockVoice(fingerprint, guild);
  try {
    return canLockVoice(fingerprint, guild, (await api.members(guild.id)) || []);
  } catch {
    return false; // can't verify → don't obey
  }
}

// modAuthority resolves the sender's standing in the guild that owns the call,
// fetching that guild's roster when it isn't the one on screen.
async function modAuthority(fingerprint, guild) {
  if (!guild) return false;
  if (guild.ownerFingerprint === fingerprint) return true;
  if (guild.id === S.activeGuildId) return canModerateVoice(fingerprint, guild);
  try {
    const members = await api.members(guild.id);
    return canModerateVoice(fingerprint, guild, members || []);
  } catch {
    return false; // can't verify → don't obey
  }
}

async function handleVoiceModeration(v) {
  if (v.target !== S.identity.fingerprint) return; // not about us
  if (!S.voice || S.voice.channelId !== v.channelId) return; // we're not there
  if (v.fingerprint === S.identity.fingerprint) return; // our own echo
  // The guild that owns the call, not whichever one happens to be on screen.
  const guild = S.guilds.find((g) => g.channels?.some((c) => c.id === v.channelId));
  if (!(await modAuthority(v.fingerprint, guild))) return;
  // Re-check after the await: we may have left the call in the meantime.
  if (!S.voice || S.voice.channelId !== v.channelId) return;
  const by = nameFor(v.fingerprint);
  if (v.action === "disconnect") {
    S.moderatedVoice = { action: "disconnect", by };
    return;
  }
  const dest = guild?.channels?.find((c) => c.id === v.dest && c.type === "voice");
  if (!dest) return;
  S.moderatedVoice = { action: "move", by, channelId: v.dest, name: dest.name };
}

// moveVoiceMember / disconnectVoiceMember are the moderator side. Both are
// requests: a client that ignores them simply stays put, which is the honest
// limit of moderation without a server in the middle.
export function moveVoiceMember(fingerprint, fromChannelId, toChannelId) {
  if (!fingerprint || !toChannelId || fromChannelId === toChannelId) return;
  api.signalCall(fromChannelId, "move", fingerprint, toChannelId).catch(() => {});
  const name = activeGuild()?.channels?.find((c) => c.id === toChannelId)?.name || "the other channel";
  flash(`Moving ${nameFor(fingerprint)} to ${name}…`, "info");
}
export function disconnectVoiceMember(fingerprint, channelId) {
  if (!fingerprint || !channelId) return;
  api.signalCall(channelId, "disconnect", fingerprint).catch(() => {});
  flash(`Disconnecting ${nameFor(fingerprint)}…`, "info");
}

// inviteToCall pings someone to come and join the call you're in. It's a
// request that opens a prompt on their side — never anything that moves them,
// which is what separates "come hang out" from the moderator's move.
export function inviteToCall(fingerprint) {
  const ch = S.voice?.channelId;
  if (!ch || !fingerprint || fingerprint === S.identity.fingerprint) return;
  api.signalCall(ch, "invite", fingerprint).catch(() => {});
  flash(`Asked ${nameFor(fingerprint)} to join`, "success");
}

// ---- how the call is actually doing, once, for everything that claims to know
//
// Four surfaces state the call at the same time — the stage, the header pill,
// the sidebar bar and the dock — and only the stage had a state machine behind
// it. `ChannelList` printed the literal string "Voice connected" in --ok green
// with a pulsing dot, so killing the node under a peer left it saying "Voice
// connected", with a clock still counting, directly under a banner reading
// "You're offline. The call is trying to reconnect too." Two of the three
// statements were true.
//
// So there is one answer now and every surface renders it at its own size.
// `roomLine` on the stage keeps its own sentences, because it is speaking about
// the ROOM rather than about this device, but it is a function of this state.
export const CALL_STATE = {
  connected: { label: "Voice connected", tone: "ok" },
  connecting: { label: "Connecting…", tone: "warn" },
  reconnecting: { label: "Reconnecting…", tone: "warn" },
  failed: { label: "Call not connected", tone: "bad" },
  ringing: { label: "Calling…", tone: "warn" },
  unreachable: { label: "They're offline", tone: "warn" },
};
export function callHealth() {
  if (!S.voice) return { state: "idle", ...CALL_STATE.connected, live: false };
  // Our own node is gone: nothing else we could say about the far side is
  // worth more than that.
  if (S.offline) return { state: "reconnecting", ...CALL_STATE.reconnecting, live: false };
  // A DM call nobody has answered is not a connected call, and the clock does
  // not run for it. "Voice connected" in green with ring time counting up was
  // what every surface but the stage said while the other phone was ringing.
  const dial = own(S.calls, S.voice.channelId);
  if (dial?.phase === "reconnecting") return { state: "reconnecting", ...CALL_STATE.reconnecting, live: false };
  // In the room with their node, and no media connection to anyone yet: not a
  // connected call, whatever the stage has or has not drawn so far.
  if (dial?.phase === "joining") return { state: "connecting", ...CALL_STATE.connecting, live: false };
  if (isRinging(dial)) {
    return { state: "ringing", ...(dial.phase === "unreachable" ? CALL_STATE.unreachable : CALL_STATE.ringing), live: false };
  }
  const others = S.voiceParticipants;
  // Alone in the room is not a fault. The mesh is up; there is nobody on it.
  // In a DM's room that is somebody to wait for, and the bar says who.
  if (!others.length) {
    const g = dmOf(S.voice.channelId);
    if (g) {
      const label = isGroupDM(g) ? "Waiting for the others…" : `Waiting for ${g.name || "them"}…`;
      return { state: "connected", label, tone: "ok", live: true, waiting: true };
    }
    return { state: "connected", ...CALL_STATE.connected, live: true };
  }
  const st = (p) => S.voicePeerStatus[p]?.state;
  if (others.some((p) => st(p) === "connected")) {
    return { state: "connected", ...CALL_STATE.connected, live: true };
  }
  if (others.every((p) => st(p) === "failed")) {
    return { state: "failed", ...CALL_STATE.failed, live: false };
  }
  if (others.some((p) => st(p) === "reconnecting")) {
    return { state: "reconnecting", ...CALL_STATE.reconnecting, live: false };
  }
  return { state: "connecting", ...CALL_STATE.connecting, live: false };
}

// Everyone on the stage, self first — the ONE list the tiles are drawn from and
// the one "N in call" counts, so the number and the picture cannot disagree.
// How long two devices of one person may both be in a room before the others
// are told (a switch takes a few seconds; this is well past one).
const LINGER_MS = 15000;

// refreshParticipants recomputes who the stage shows from the mesh's peers:
// one device per person, the others silenced (lib/callflow.js).
export function refreshParticipants() {
  const ids = S.voiceMeshIds || [];
  const room = own(S.voiceRosters, S.voice?.channelId) || {};
  const conn = {};
  const since = {};
  const fprOf = {};
  for (const id of ids) {
    conn[id] = own(S.voicePeerStatus, id)?.state === "connected";
    since[id] = own(room, id)?.since;
    fprOf[id] = own(S.voicePeerFpr, id) || "";
  }
  const { shown, hidden } = oneDevicePerPerson(ids, fprOf, conn, since);
  if (shown.join() !== S.voiceParticipants.join()) S.voiceParticipants = shown;
  const counts = lingeringDevices(shown, ids, fprOf, since, Date.now(), LINGER_MS);
  if (JSON.stringify(counts) !== JSON.stringify(S.voiceDeviceCount)) S.voiceDeviceCount = counts;
  const mesh = S.voice?.mesh;
  if (mesh?.setHidden) for (const id of ids) mesh.setHidden(id, hidden.includes(id));
}

// callOnOwnDevice is the call one of this account's OTHER devices is in right
// now, as the rooms' heartbeats say (the same rule that keeps a ring quiet,
// ownDeviceHolds): { channelId, peerId, name } or null. Not the call this page
// is in.
export function callOnOwnDevice(onlyChannel = "") {
  const self = S.identity?.fingerprint;
  const me = S.identity?.peerId;
  if (!self) return null;
  const now = Date.now();
  for (const [ch, room] of Object.entries(S.voiceRosters)) {
    if (ch === S.voice?.channelId || (onlyChannel && ch !== onlyChannel)) continue;
    const entries = Object.entries(room || {});
    const others = entries.filter(([, e]) => e.fingerprint !== self).map(([, e]) => e.since || e.ts);
    const otherSince = others.length ? Math.min(...others) : undefined;
    for (const [pid, e] of entries) {
      if (pid === me || e.fingerprint !== self || !ownDeviceHolds(e, otherSince, now)) continue;
      const name = own(S.ownDeviceNames, pid);
      if (name === undefined) loadOwnDeviceNames();
      return { channelId: ch, peerId: pid, name: name || "" };
    }
  }
  return null;
}

// loadOwnDeviceNames fills S.ownDeviceNames from the core's device list, at
// most once every half minute.
let ownNamesAt = 0;
export async function loadOwnDeviceNames(force = false) {
  const now = Date.now();
  if (!force && now - ownNamesAt < 30000) return;
  ownNamesAt = now;
  let list;
  try {
    list = await api.linkedDevices();
  } catch {
    return;
  }
  const names = {};
  for (const d of Array.isArray(list) ? list : []) if (d?.peerId) names[d.peerId] = d.name || "";
  S.ownDeviceNames = names;
}

export function callRoster() {
  return ["self", ...S.voiceParticipants];
}

// publishVoiceState tells the room whether we're muted or deafened. Nobody can
// observe it otherwise — muting disables a track locally, which looks exactly
// like not speaking — so a badge on someone's tile only means anything if the
// client behind it volunteers the fact.
export function publishVoiceState() {
  const ch = S.voice?.channelId;
  if (!ch) return;
  api.signalCall(ch, "state", `${S.muted ? 1 : 0}${S.deafened ? 1 : 0}`).catch(() => {});
}

// ---- mute and deafen ----
//
// These live here, not in App.svelte, because the keyboard has to reach them.
// The shortcut handlers used to carry their own copy of this logic and it had
// drifted in the two ways a copy always drifts: they never called
// publishVoiceState, so Ctrl+Shift+D deafened you without the room seeing a
// thing — the one state everybody else most needs to know — and they had no
// mutedBeforeDeafen, so undeafening left you muted. Two identical presses of a
// toggle handed you back a dead microphone, which is the "you're on mute"
// disaster, caused by the app. One code path, one behaviour.

// What our mic was doing before deafen muted it, so undeafening can put it
// back. Module-level rather than per-call: it is only ever read between a
// deafen and the undeafen that follows it.
let mutedBeforeDeafen = false;

// copyCallDiagnostics puts the live call's recent SDPs and connection states
// on the clipboard, for a call that went one-way with another client. It is
// read from memory on request; nothing is sent anywhere.
export async function copyCallDiagnostics() {
  const mesh = S.voice?.mesh;
  if (!mesh?.diagnostics) return;
  try {
    await navigator.clipboard.writeText(mesh.diagnostics());
    flash("Call diagnostics copied", "success");
  } catch {
    flash("Couldn't copy the call diagnostics", "error");
  }
}

// meshPresence drives the WebRTC mesh and its sounds from one presence event
// of the room we are in.
function meshPresence(v) {
  // Another device of ours in the same room is the call moving between
  // them, never someone to connect to: the two would play each other's
  // microphones into one room.
  if (v.action === "join" && v.fingerprint && v.fingerprint === S.identity?.fingerprint) return;
  if (v.action === "join") {
    // THE DOOR. We are inside a locked room and somebody has announced
    // themselves who is not on the admitted set — a walk-in. Their client
    // may have skipped the knock for any reason, honest or not; it does not
    // matter, because the thing they came for is on this side of the
    // refusal. We do not create a peer connection for them, we put them on
    // the door card so somebody can let them in, and we tell them once that
    // that is what happened.
    if (
      isCallLocked(v.channelId) &&
      v.fingerprint &&
      v.fingerprint !== S.identity.fingerprint &&
      !isAdmitted(v.channelId, v.fingerprint) &&
      // Not somebody we are already connected to. Presence is a HEARTBEAT:
      // everyone in the room re-announces "join" every few seconds, so
      // without this the gate would turn on the people already inside and
      // the room would throw itself out one beat at a time.
      !S.voicePeerFpr[v.from] &&
      // And not while we are the new arrival ourselves. A peer that has
      // just walked into a room is in no position to police its door: its
      // roster is seconds old, and every established peer's next heartbeat
      // would look to it like a walk-in. See noteCallJoined.
      isDoorkeeper()
    ) {
      noteKnock(v.channelId, v.fingerprint);
      // Not for a browser guest: a guest's socket is held by ONE node and
      // that node's own guest door (voice.go noteGuestDoor / decideGuest)
      // is what admits or refuses them. Telling them twice, through two
      // mechanisms, is how they end up refused by one and let in by the
      // other. The mesh refusal above still applies to them.
      if (!isGuestFpr(v.fingerprint) && !refusedRecently(v.channelId, v.fingerprint)) {
        api.signalCall(v.channelId, "door", v.fingerprint).catch(() => {});
      }
      return;
    }
    // A chime per ARRIVAL, not per person present. Presence is a heartbeat:
    // walking into a room of five means five "join" announcements land in
    // the first second, and each one was a fresh fingerprint, so the fifth
    // person in heard five chimes and the ruder the room the ruder the
    // entrance. The first roster is a baseline. `callSettled()` is the same
    // grace the door already stands down for — everyone visible in those
    // four seconds was there before we were.
    // A peer every offer to failed is off the stage for a while (see the
    // roster ticker below); its heartbeat alone does not bring it back.
    if (shunned[v.from] && Date.now() < shunned[v.from].until) return;
    // …and none for a person already here on another device: that is
    // their call moving to this one, not an arrival.
    const sameAccount = Object.values(S.voicePeerFpr).includes(v.fingerprint);
    if (!S.voicePeerFpr[v.from] && callSettled() && !sameAccount) playVoiceJoin();
    S.voicePeerFpr = { ...S.voicePeerFpr, [v.from]: v.fingerprint };
    refreshParticipants();
    replayHeldSignals(v.from);
    S.voice.mesh.handlePresence(v.from, v.action);
  } else {
    dropVoicePeer(v.from);
  }
}

// meetRoster connects, at once, to everyone the roster already shows in the
// room we have just joined, instead of waiting for each one's next heartbeat
// (or its reaction to ours): the side whose turn it is to offer can then offer
// in the first moment, which is most of a call's time to first audio. The same
// gates apply as for a heartbeat (meshPresence).
export function meetRoster(channelId) {
  if (!S.voice || S.voice.channelId !== channelId) return;
  for (const [pid, info] of Object.entries(own(S.voiceRosters, channelId) || {})) {
    if (pid === S.identity?.peerId || S.voice.mesh.peers?.has(pid)) continue;
    meshPresence({ channelId, from: pid, fingerprint: info.fingerprint, action: "join" });
  }
}

// retryMic re-asks for the microphone from inside a live call. It is the whole
// answer to "I plugged the headset in / I allowed it, now what" — without it
// the only recovery from a listen-only join was to leave and come back, which
// on a meeting is a visible exit and re-entry for a hardware fumble.
export async function retryMic() {
  const mesh = S.voice?.mesh;
  if (!mesh || S.micRetrying) return;
  S.micRetrying = true;
  try {
    const ok = await mesh.openMic();
    S.micError = mesh.micError || "";
    if (ok) {
      // Arriving with a live mic muted would be a second silent failure.
      S.muted = false;
      mesh.setMuted?.(false);
      flash("Microphone connected", "success");
    } else {
      flash(micReason(S.micError), "error");
    }
  } catch (err) {
    S.micError = err?.name || "NotAllowedError";
    flash(micReason(S.micError), "error");
  } finally {
    S.micRetrying = false;
  }
}

export function toggleMicMute() {
  // Talking again means you can hear again: unmuting lifts deafen too.
  S.muted = !S.muted;
  if (!S.muted && S.deafened) {
    S.deafened = false;
    S.voice?.mesh.setDeafened(false);
  }
  S.voice?.mesh.setMuted(S.muted);
  // Said out loud, because this is the control people press without looking.
  (S.muted ? playMuteOn : playMuteOff)();
  publishVoiceState();
}

// Deafening also mutes you — you can't sensibly talk to a room you can't hear,
// which is what every other client does too. Undeafening then puts your mic
// back the way it was: if you were talking before you stepped away, you are
// talking again, rather than silently wondering why nobody replies.
export function toggleDeafen() {
  if (!S.deafened) mutedBeforeDeafen = S.muted;
  S.deafened = !S.deafened;
  S.voice?.mesh.setDeafened(S.deafened);
  if (S.deafened) {
    S.muted = true; // the mesh already muted; mirror it for the UI
  } else {
    S.muted = mutedBeforeDeafen;
    S.voice?.mesh.setMuted(S.muted);
  }
  // Deafening silences the call, so the cue for it has to be the last thing you
  // hear rather than something the deafen swallows — it plays through the UI
  // bus, which the mesh's deafen never touches.
  (S.deafened ? playDeafenOn : playDeafenOff)();
  publishVoiceState();
}

// ---- the call lock (see voice.go PublishCallControl) ----
//
// "Locked — people must knock" is a claim about a door, and for a while it was
// advice the joiner's own client was free to skip. Two entirely ordinary
// actions skipped it: leave and rejoin (clearCallState called forgetLock, so
// the room stopped being locked as far as WE knew and Join went straight back
// in), and a plain reload (a tab that has never heard the 3-second lock gossip
// knows nothing to honour). No knock, no card at the door, three in the call.
//
// The lock is enforced where the roster is now. Everyone inside knows both that
// the room is locked and who is admitted, so an insider REFUSES the mesh
// connection of a fingerprint that is not on that set and tells them, once, on
// the way past: a walk-in becomes a knock. That is a rule a patched client
// cannot route around, because the thing it needs — five other people's
// microphones — is on the other side of it. The local checks stay in front of
// it as courtesy, not as the guarantee.
//
// Two supporting pieces:
//   · The admitted set is seeded from the roster the moment the lock goes on,
//     so nobody already in the room is thrown out by it, and grows by one on
//     every admit — which every insider hears, so the set converges.
//   · Lock, locker and admitted set are persisted per channel, so a reload does
//     not forget. That is what closes the second walk-in path AND lets the
//     person who set the lock reload without losing their own room.
const LOCK_KEY = "concord.calllock";

function persistLocks() {
  try {
    const out = {};
    for (const ch of Object.keys(S.callLocks)) {
      if (!own(S.callLocks, ch)) continue;
      out[ch] = { by: own(S.callLockBy, ch) || "", admitted: own(S.callAdmitted, ch) || [] };
    }
    if (Object.keys(out).length) acct.setItem(LOCK_KEY, JSON.stringify(out));
    else acct.removeItem(LOCK_KEY);
  } catch {
    /* storage blocked: the lock still holds for this session */
  }
}
function restoreLocks() {
  try {
    const raw = JSON.parse(acct.getItem(LOCK_KEY) || "{}");
    const locks = {}, by = {}, adm = {};
    for (const [ch, v] of Object.entries(raw)) {
      if (!ch || !v) continue;
      put(locks, ch, true);
      put(by, ch, String(v.by || ""));
      put(adm, ch, Array.isArray(v.admitted) ? v.admitted.map(String) : []);
    }
    S.callLocks = locks;
    S.callLockBy = by;
    S.callAdmitted = adm;
  } catch {
    /* nothing stored, or unreadable */
  }
}
// Restored when the account's values arrive (adoptAccountValues).

// A restored lock describes a call that may well be over. The invariant
// forgetLock exists for — a lock with nobody inside is a door that can never
// open, including for whoever set it — has to hold across a reload too, and on
// a cold start there are no rosters yet to check it against. So: once the first
// presence heartbeats have had time to land, drop any restored lock whose room
// turns out to be empty.
if (typeof window !== "undefined") {
  setTimeout(() => {
    for (const ch of Object.keys(S.callLocks)) {
      if (S.voice?.channelId === ch) continue;
      if (!Object.keys(own(S.voiceRosters, ch) || {}).length) forgetLock(ch);
    }
  }, 12000);
}

export function isCallLocked(channelId) {
  return !!own(S.callLocks, channelId);
}

// Who locked it, as a name. The fingerprint comes off the authenticated sender
// of the lock signal (voice.go stamps it; the body never carries it), so this
// is the same class of claim as a message's author.
export function callLockedBy(channelId) {
  const fpr = own(S.callLockBy, channelId);
  if (!fpr) return "";
  if (fpr === S.identity.fingerprint) return "you";
  return nameFor(fpr);
}

// canLockCall — who may set the lock at all.
//
// There was no check whatsoever: a member of `Warshat al-Layl` holding a role
// with permissions ZERO locked the guild owner's own voice room, and the pill
// did not even say who had done it. The gate is manage-channels, which is the
// existing permission for "decide what happens in this channel" and is already
// what the backend requires for slow mode, post locking and channel settings —
// a new permission bit would have to be granted by hand in every guild that
// already exists, and would therefore start life switched off for everybody.
// A DM has no roles and two people in it: both sides may lock.
export function canLockCall(channelId) {
  const ch = channelId || S.voice?.channelId;
  if (!ch) return false;
  const g = S.guilds.find((gg) => gg.channels?.some((c) => c.id === ch));
  if (!g) return false;
  if (g.kind === "dm" || g.kind === "meeting") return true;
  return !!g.isOwner || has(g.myPerms || 0, PERM.MANAGE_CHANNELS);
}

// admittedIn / isAdmitted — the guest list, and the question the join gate asks.
export function isAdmitted(channelId, fpr) {
  if (!fpr) return false;
  return (own(S.callAdmitted, channelId) || []).includes(fpr);
}
function admit(channelId, fpr) {
  if (!channelId || !fpr) return;
  const list = own(S.callAdmitted, channelId) || [];
  if (list.includes(fpr)) return;
  S.callAdmitted = { ...S.callAdmitted, [channelId]: [...list, fpr] };
  persistLocks();
}
// Everyone in the room when the lock goes on is in it. A lock that threw out
// the people already talking would be a kick with extra steps.
function seedAdmitted(channelId) {
  const room = own(S.voiceRosters, channelId) || {};
  const fprs = new Set(own(S.callAdmitted, channelId) || []);
  fprs.add(S.identity.fingerprint);
  for (const p of Object.values(room)) if (p?.fingerprint) fprs.add(p.fingerprint);
  S.callAdmitted = { ...S.callAdmitted, [channelId]: [...fprs] };
}

let lockRebroadcast = null;
export function toggleCallLock() {
  const ch = S.voice?.channelId;
  if (!ch) return;
  if (!canLockCall(ch)) {
    flash("You don't have permission to lock this call", "error");
    return;
  }
  const locking = !own(S.callLocks, ch);
  api.signalCall(ch, locking ? "lock" : "unlock").catch(() => {});
  const locks = { ...S.callLocks };
  if (locking) locks[ch] = true;
  else delete locks[ch];
  S.callLocks = locks;
  S.callLockBy = { ...S.callLockBy, [ch]: locking ? S.identity.fingerprint : "" };
  if (locking) seedAdmitted(ch);
  else {
    const a = { ...S.callAdmitted };
    delete a[ch];
    S.callAdmitted = a;
  }
  persistLocks();
  // A locked room has no peeks: every one in progress ends now.
  if (locking) peekOnLock(ch);
  else syncPeekState();
  // The transition, said out loud once. The stage carries the standing state
  // in a pill (VoicePanel's header); this is the moment it changed, which the
  // pill alone can't distinguish from "it was already like that".
  flash(
    locking
      ? "Call locked — people have to knock now"
      : "Call unlocked — anyone in the guild can walk in",
    locking ? "info" : "success",
  );
  clearInterval(lockRebroadcast);
  if (locking) {
    // One-off gossip is missable, so re-announce the lock every few seconds
    // while it's on, so late watchers (and knockers) learn the call is locked.
    lockRebroadcast = setInterval(() => {
      if (S.voice?.channelId === ch && own(S.callLocks, ch)) api.signalCall(ch, "lock").catch(() => {});
      else clearInterval(lockRebroadcast);
    }, 3000);
  }
}
export function admitKnocker(channelId, fpr) {
  api.signalCall(channelId, "admit", fpr).catch(() => {});
  // Locally too, and immediately: the admit we just sent is the same gossip
  // every other insider will act on, and our own copy must not wait for a
  // round trip that never comes back to us.
  admit(channelId, fpr);
  dropKnock(channelId, fpr);
}
export function denyKnocker(channelId, fpr) {
  // A member's knock is simply ignored — it times out on their side and they
  // still have the app. A GUEST is holding a socket open at the door, so silence
  // would be an eternal spinner: tell the backend to close it with a reason.
  if (isGuestFpr(fpr)) api.signalCall(channelId, "refuse", fpr).catch(() => {});
  dropKnock(channelId, fpr); // silently ignore; their knock times out
}
// applyLockSignal / applyAdmitSignal — the receive halves of the door.
//
// Async because the authority check may have to fetch the roster of a guild
// that is not the one on screen (permissions do not travel between guilds), and
// synchronous-looking code that guessed instead would be a lock anybody could
// set in any room they could reach.
async function applyLockSignal(v) {
  if (!(await lockAuthority(v.channelId, v.fingerprint))) return;
  const locks = { ...S.callLocks };
  if (v.action === "lock") {
    locks[v.channelId] = true;
    S.callLockBy = { ...S.callLockBy, [v.channelId]: v.fingerprint };
  } else {
    delete locks[v.channelId];
    const a = { ...S.callAdmitted };
    delete a[v.channelId];
    S.callAdmitted = a;
    S.callLockBy = { ...S.callLockBy, [v.channelId]: "" };
  }
  S.callLocks = locks;
  // Everyone in the room at the moment it locks is admitted — including us, if
  // we are in it. Seeded on every lock re-announcement rather than only the
  // first, because the first is the one that can be missed, and because someone
  // admitted since must not be dropped by the next beat.
  if (v.action === "lock" && S.voice?.channelId === v.channelId) seedAdmitted(v.channelId);
  persistLocks();
  if (v.action === "lock") peekOnLock(v.channelId);
  else if (S.voice?.channelId === v.channelId) syncPeekState();
}
async function applyAdmitSignal(v) {
  if (!(await lockAuthority(v.channelId, v.fingerprint))) return;
  admit(v.channelId, v.target);
}

// ---- when are we entitled to hold the door? ----
//
// Only once we are properly inside. DOOR_SETTLE is the grace after our own
// join: long enough for the roster to fill and for everyone present to be
// seeded onto the admitted set, so that the first arrival we judge is a real
// one. Enforcement is redundant across the room — every insider refuses
// independently — so one peer standing down for four seconds costs nothing.
const DOOR_SETTLE = 4000;
let doorFrom = 0;
function isDoorkeeper() {
  return doorFrom > 0 && Date.now() >= doorFrom;
}
// The same grace, asked for a different reason: has our own join settled? The
// door uses it to decide whether it may judge an arrival; the join chime uses
// it to tell an arrival from somebody who was already in the room. Both
// questions are "is the roster we are holding our own, or the room's".
export function callSettled() {
  return isDoorkeeper();
}

// noteCallJoined: we are in. Everyone already in the room is inside by
// definition, so they go on the admitted set — this is what stops a peer that
// joined a locked call from doing violence to the people who were there first.
export function noteCallJoined(channelId) {
  doorFrom = Date.now() + DOOR_SETTLE;
  if (!channelId) return;
  seedAdmitted(channelId);
  // …and again once the roster has actually arrived. The first pass runs on
  // whatever gossip had already reached us, which on a cold join is very little.
  setTimeout(() => {
    if (S.voice?.channelId === channelId) seedAdmitted(channelId);
  }, DOOR_SETTLE - 500);
}
export function noteCallLeft() {
  doorFrom = 0;
}

// noteKnock puts a fingerprint on the door card, once.
function noteKnock(channelId, fpr) {
  if (!fpr) return;
  const list = own(S.callKnocks, channelId) || [];
  if (list.includes(fpr)) return;
  S.callKnocks = { ...S.callKnocks, [channelId]: [...list, fpr] };
}

// A walk-in's client re-announces itself on every presence heartbeat, and every
// insider refuses independently — so without this one arrival would produce a
// door notice per insider per beat. One per person per ten seconds is enough to
// be sure it landed and quiet enough not to be a flood.
const refusedAt = new Map();
function refusedRecently(channelId, fpr) {
  const key = `${channelId}:${fpr}`;
  const now = Date.now();
  const last = refusedAt.get(key) || 0;
  if (now - last < 10000) return true;
  refusedAt.set(key, now);
  return false;
}

function dropKnock(channelId, fpr) {
  const list = (own(S.callKnocks, channelId) || []).filter((f) => f !== fpr);
  const k = { ...S.callKnocks };
  if (list.length) k[channelId] = list;
  else delete k[channelId];
  S.callKnocks = k;
}
// clearCallState wipes the knock bookkeeping for a channel we've left.
//
// It used to drop the LOCK too, and the comment beside it explained why:
// keeping it would lock us out, because isCallLocked() would still be true next
// time we clicked the channel and we would knock at a room we had just left
// with nobody inside to answer. That reasoning was right about the risk and
// wrong about the fix — and it is the whole of the leave-and-rejoin walk-in,
// because forgetting the lock is exactly what let Join go straight back in.
//
// With an admitted set there is nothing to be locked out of: we are on it, so
// our own rejoin is waved through by everyone inside. The stale-lock case the
// old comment worried about is handled where it always was — forgetLock, when
// the roster empties and there is genuinely nobody left to ask.
export function clearCallState(channelId) {
  clearInterval(lockRebroadcast);
  noteCallLeft();
  const k = { ...S.callKnocks };
  delete k[channelId];
  S.callKnocks = k;
  if (S.knocking === channelId) S.knocking = "";
  if (S.turnedAway === channelId) S.turnedAway = "";
}

// ---- DM calls: the state machine in lib/callflow.js, wired to the app ----

// DM rooms one of our devices has been in since the room last emptied: a call
// already answered, which does not ring again while it lasts.
const oursAlready = {};

// The DM (or group DM) that owns a channel, or null for a guild channel.
function dmOf(channelId) {
  const g = S.guilds.find((x) => x.channels?.some((c) => c.id === channelId));
  return isPersonDM(g) && g.name !== "Notes" ? g : null;
}
const isGroupDM = (g) => (g?.dmMembers ?? 2) > 2;

// Distinct OTHER accounts in a room, from presence. Our own other devices do
// not make a call answered, and do not ring us.
function otherAccounts(channelId) {
  const self = S.identity?.fingerprint;
  const out = new Set();
  for (const info of Object.values(own(S.voiceRosters, channelId) || {})) {
    if (info.fingerprint && info.fingerprint !== self) out.add(info.fingerprint);
  }
  return out;
}

// callEvent feeds one event to a DM call's machine and carries out what it
// says. The machine decides; this only has the hands.
export function callEvent(channelId, ev) {
  if (!channelId) return;
  const prev = own(S.calls, channelId);
  const { st, fx } = callStep(prev, ev);
  if (st !== prev) S.calls = { ...S.calls, [channelId]: st };
  for (const f of fx) {
    if (f.leave && S.voice?.channelId === channelId) S.callEnd = channelId;
    if (f.clock === "start") startCallClock(ev.now);
    if (f.wire) api.sendCallNotice(channelId, "call-missed", f.wire).catch(() => {});
    if (f.local) api.noteCall(channelId, f.local).catch(() => {});
    if (f.sendDecline) {
      const blob = declineBlob(channelId);
      for (const pid of Object.keys(own(S.voiceRosters, channelId) || {})) {
        if (pid !== S.identity?.peerId) api.relaySignal(pid, blob).catch(() => {});
      }
    }
    if (f.say) sayCallOutcome(channelId, f.say, ev.by);
  }
}

function sayCallOutcome(channelId, what, by) {
  const g = dmOf(channelId);
  const who = (by && nameFor(by)) || (g && !isGroupDM(g) ? g.name : "") || "They";
  if (what === "declined") flash(`${who} declined the call`, "info");
  else if (what === "missed") flash(`No answer from ${g?.name || "them"}`, "info");
  else if (what === "unreachable") flash(`${who} is offline — they'll see a missed call`, "info");
  else if (what === "ended") flash(`${who} ended the call`, "info");
  else if (what === "left") flash(`${who} left the call`, "info");
  else if (what === "alone") flash("Call ended — nobody came back", "info");
  else if (what === "failed") flash(`Couldn't connect the call with ${g?.name || "them"}`, "info");
}

// The roster of a DM's room changed: tell its call. Called after every
// presence update and every roster expiry.
function dmRosterChanged(channelId, v = null) {
  const g = dmOf(channelId);
  if (!g) return;
  const now = Date.now();
  const others = otherAccounts(channelId);
  if (S.voice?.channelId === channelId) {
    if (!v || v.fingerprint === S.identity?.fingerprint) return;
    if (v.action === "join") {
      // Their node is in the room. Only a connection answers the call
      // (notePeerStatus); one that is already up counts now that we know
      // whose it is.
      // Not from a node we gave up on: its heartbeat is what it was sending
      // while every offer to it failed.
      if (!(shunned[v.from] && now < shunned[v.from].until)) callEvent(channelId, { type: "present", now });
      if (othersConnected()) callEvent(channelId, { type: "arrive", now });
    } else if (v.action === "leave") {
      const remaining = others.has(v.fingerprint) ? 1 : 0;
      // A goodbye from a page that was reloaded or closed says so; a 1:1 holds
      // the call for that one behind "Reconnecting…" (lib/callflow.js).
      callEvent(channelId, { type: "depart", goodbye: true, unload: v.reason === "unload" || v.reason === "moved", remaining, now });
    }
    return;
  }
  if (S.joiningVoice === channelId) return;
  const roster = own(S.voiceRosters, channelId) || {};
  if (!Object.keys(roster).length) {
    delete oursAlready[channelId];
    callEvent(channelId, { type: "gone", now });
    return;
  }
  // One of OUR devices is in the room: that call is ours already, and the
  // desktop ringing for the call the phone placed is a ring at yourself.
  // …if that device really holds it. A node of ours that sits in the room
  // with no connection to anyone has nobody behind it, and deferring to it
  // meant a call that rang on none of our devices (ownDeviceHolds).
  // Another page of this very node holding it is the same thing as a device
  // of ours holding it: that page has the call (see heldOnOtherPage). A page
  // that stopped answering holds nothing for long: the core gives its call up.
  const entries = Object.values(roster);
  const self = S.identity?.fingerprint;
  const otherSince = Math.min(...entries.filter((i) => i.fingerprint !== self).map((i) => i.since || i.ts));
  const selfIn = entries.some((i) => i.fingerprint === self && ownDeviceHolds(i, otherSince, now));
  // Our own outgoing call, placed from another device: never a ring here.
  const ourCall = ownDevicePlacedCall(entries, self);
  const st = own(S.calls, channelId);
  // Answered on another of our devices, or in another window of this node:
  // stop ringing here now, not when the ring times out.
  if ((selfIn || ourCall || heldOnOtherPage(channelId)) && st?.phase === "incoming") {
    callEvent(channelId, { type: "reset" });
    return;
  }
  // …and a call one of our devices is really in (connected to somebody, or
  // an older build that does not say) is ours from then on. A device merely
  // sitting in the room is not: that is the ghost again.
  if (selfIn && others.size && entries.some((i) => i.fingerprint === self && (i.links === undefined || i.links > 0))) {
    oursAlready[channelId] = true;
  }
  if (selfIn || ourCall || heldOnOtherPage(channelId) || !others.size) return;
  // A 1:1 stays up for the person still in it when the other leaves. That is
  // a call to go back to (the header's "Live · Join"), not one to ring for:
  // one of our devices has already been in it.
  if (own(oursAlready, channelId)) return;
  if (!st || st.phase === "idle") {
    // The caller is whoever of the others was in the room first, as far as
    // we heard it: never ourselves.
    callEvent(channelId, {
      type: "ring",
      now,
      group: isGroupDM(g),
      caller: callerOf(entries, self) || [...others][0],
      answeredElsewhere: others.size > 1,
    });
  } else if (others.size > 1) {
    callEvent(channelId, { type: "seen-answer" });
  }
}

// A callee said no. Only the decline blob's channel is trusted: the libp2p
// sender is authenticated, but this event names it by peer id alone, and in a
// 1:1 there is only one person it can be.
function onDeclineSignal(channelId, raw) {
  const g = dmOf(channelId);
  if (!g || S.voice?.channelId !== channelId) return;
  let by = g.dmPeer || "";
  if (isGroupDM(g)) {
    try {
      by = JSON.parse(raw).by || "";
    } catch {
      by = "";
    }
  }
  const st = own(S.calls, channelId);
  const declined = new Set([...(st?.declinedBy || []), by]);
  const everyone = !isGroupDM(g) || declined.size >= (g.dmMembers ?? 2) - 1;
  callEvent(channelId, { type: "declined", by, everyone, now: Date.now() });
}

// Ring clocks. One tick a second while any DM call is ringing either way; a
// caller ringing a 1:1 also re-reads whether the other side is reachable, so
// "they're offline" turns into "ringing" the moment they come online.
setInterval(() => {
  const now = Date.now();
  for (const [ch, st] of Object.entries(S.calls)) {
    if (isRinging(st)) {
      const g = dmOf(ch);
      // dmPeerOnline is omitted when false (omitempty), so dmPeer is what says
      // the view knows who the other side is at all.
      if (g && !isGroupDM(g) && g.dmPeer) {
        if ((st.phase === "unreachable") !== !g.dmPeerOnline) callEvent(ch, { type: "reach", reachable: !!g.dmPeerOnline });
      }
      callEvent(ch, { type: "tick", now });
    } else if (st.phase === "incoming" || st.phase === "reconnecting" || st.phase === "joining") {
      callEvent(ch, { type: "tick", now });
    }
  }
}, 1000);

// joinedDMCall: we are now in a DM's room. Either somebody was there (we
// answered, or rejoined a call in progress) or we are ringing them. Returns
// the call's phase, or false for a room that is not a DM's.
export function joinedDMCall(channelId) {
  const g = dmOf(channelId);
  if (!g) return false;
  oursAlready[channelId] = true;
  const now = Date.now();
  const answered = now - (answering[channelId] || 0) < 15000;
  delete answering[channelId];
  if (otherAccounts(channelId).size) {
    callEvent(channelId, { type: "join-existing", now, group: isGroupDM(g) });
  } else if (answered) {
    // We pressed Answer as they hung up: the room is empty. That is a missed
    // call, and walking into the room must not ring them back as a new one.
    callEvent(channelId, { type: "reset" });
    flash(`${isGroupDM(g) ? "They" : g.name || "They"} hung up`, "info");
    S.callEnd = channelId;
    return "gone";
  } else {
    const reachable = isGroupDM(g) || !g.dmPeer ? true : !!g.dmPeerOnline;
    // A fresh dial: a previous call in this DM that ended is history.
    callEvent(channelId, { type: "reset" });
    callEvent(channelId, { type: "dial", now, group: isGroupDM(g), reachable });
  }
  return own(S.calls, channelId)?.phase || "active";
}

// leavingDMCall: we are hanging up. The machine decides what record that
// leaves (a missed-call line if it never connected, our own "Call ended").
export function leavingDMCall(channelId) {
  if (!dmOf(channelId)) return;
  callEvent(channelId, { type: "hangup", now: Date.now() });
  // Nobody else is in the room, so the call is over and the next one is a new
  // call. The roster emptied while we were still in it, which is the one
  // moment nothing told the machine: it stayed "ended", and the next call from
  // the same person did not ring here.
  if (!Object.keys(own(S.voiceRosters, channelId) || {}).length) {
    delete oursAlready[channelId];
    callEvent(channelId, { type: "gone", now: Date.now() });
  }
}

export function declineCall(channelId) {
  callEvent(channelId, { type: "decline" });
}
export function acceptingCall(channelId) {
  answering[channelId] = Date.now();
  callEvent(channelId, { type: "accept" });
}
// When each DM call was answered here, so joining a room the caller has just
// left reads as the missed call it is, not as us placing a new one.
const answering = {};

// The DM call our own side is ringing out on, if any — for the stage's pill.
export function outgoingRing() {
  const ch = S.voice?.channelId;
  const st = ch && own(S.calls, ch);
  return isRinging(st) ? { channelId: ch, phase: st.phase } : null;
}

// incomingCall: the DM call ringing us right now, or null. The card names the
// person calling, and the conversation separately when it is a group — "Ada,
// Ben, Dov is calling you…" named two people who were not in the call.
export function incomingCall() {
  for (const [ch, st] of Object.entries(S.calls)) {
    if (st.phase !== "incoming") continue;
    if (S.voice?.channelId === ch || S.joiningVoice === ch) continue;
    const g = dmOf(ch);
    if (!g) continue;
    return {
      guildId: g.id,
      channelId: ch,
      name: g.name,
      caller: st.caller ? nameFor(st.caller) : g.name,
      callerFpr: st.caller || "",
      group: isGroupDM(g),
    };
  }
  return null;
}

// voiceMembersFor returns the display list for a voice channel: {fingerprint,
// self, speaking, sharing} per participant, including ourselves when we're in it.
export function voiceMembersFor(channelId) {
  const out = [];
  // Ourselves, if we're in this room (we don't hear our own gossip heartbeat).
  if (S.voice && S.voice.channelId === channelId) {
    out.push({
      peerId: S.identity.peerId,
      fingerprint: S.identity.fingerprint,
      self: true,
      speaking: S.voiceSpeaking.includes("self"),
      sharing: S.sharing,
      muted: S.muted,
      deafened: S.deafened,
    });
  }
  // Keyed by PEER, not by account. Linked devices share one fingerprint, so
  // deduping on that quietly hid your own phone from your desktop (and vice
  // versa) whenever you joined the same call from both — the audio was flowing
  // the whole time, the roster just refused to admit the second device existed.
  // Only our own peer id is skipped, because we added it above.
  for (const [pid, info] of Object.entries(own(S.voiceRosters, channelId) || {})) {
    if (pid === S.identity.peerId) continue;
    out.push({
      peerId: pid,
      fingerprint: info.fingerprint,
      self: false,
      // Same account, different device — worth labelling, since otherwise it
      // looks like you're in the call twice for no reason.
      otherDevice: info.fingerprint === S.identity.fingerprint,
      muted: !!S.voiceStates[info.fingerprint]?.muted,
      deafened: !!S.voiceStates[info.fingerprint]?.deafened,
      // Speaking is known for the room we're in (from the local mesh), and
      // for one we are peeking at, from the sharer's voice-activity booleans.
      speaking:
        S.voiceSpeaking.includes(pid) ||
        (S.peek?.channelId === channelId && !!S.peek.nonce && (S.peek.speaking || []).includes(info.fingerprint)),
      sharing: !!own(S.voiceSharing, pid),
      // What it shares for people outside the call to peek at (lib/peekroom.js).
      live: info.live || "",
    });
  }
  // …but somebody else's two devices are one person: that is their call
  // moving from one to the other, for the moment both are in the room. In the
  // room we are in, the one the stage shows (refreshParticipants); elsewhere,
  // the one that was there first.
  const keep = {};
  for (const m of out) {
    if (m.self || m.fingerprint === S.identity.fingerprint || !m.fingerprint) continue;
    const cur = keep[m.fingerprint];
    const shown = S.voice?.channelId === channelId && S.voiceParticipants.includes(m.peerId);
    const since = own(own(S.voiceRosters, channelId) || {}, m.peerId)?.since ?? 0;
    if (!cur || (shown && !cur.shown) || (shown === cur.shown && since < cur.since)) {
      keep[m.fingerprint] = { peerId: m.peerId, shown, since };
    }
  }
  return out.filter((m) => m.self || !keep[m.fingerprint] || keep[m.fingerprint].peerId === m.peerId);
}

// signOut ends the session: what the account has pending goes to its sealed
// store first, and nothing of it stays in this page.
export async function signOut() {
  await closeAccountStore();
  await api.logout();
  await releasePhonePick();
  // Shares from other apps still waiting for a tap belong to this session.
  await globalThis.window?.Capacitor?.Plugins?.ConcordCore?.clearHeldShares?.().catch(() => {});
}
