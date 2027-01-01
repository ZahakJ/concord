<script>
  import { insets } from "./lib/kbinset.js";
  import { own } from "./lib/lookup.js";
  import { platform, selfUpdateAllowed } from "./lib/installsource.js";
  import OwnDeviceLine from "./OwnDeviceLine.svelte";
  import CallHero from "./CallHero.svelte";
  import { lingeringOwnDevice } from "./lib/callflow.js";
  import { setNotifyMode } from "./lib/notifprivacy.js";
  import { cycleRegion } from "./lib/regions.js";
  // App.svelte is the shell: login gate, the four-column layout, voice
  // lifecycle, global shortcuts, and modal routing. All shared state and the
  // backend event wiring live in lib/state.svelte.js.
  import { onMount, untrack } from "svelte";
  import { watchMoments, refreshMoments } from "./lib/momentsunseen.svelte.js";
  import { precacheEmoji } from "./lib/emojifull.svelte.js";
  import { api, leaveVoiceOnUnload, on as onCoreEvent, pageLeavesCalls, seatID } from "./lib/api.js";
  import { callIce, noServersWarning } from "./lib/callice.js";
  import { holdSeat, standDownMessage } from "./lib/voiceseat.js";
  import { createVisibilityReporter } from "./lib/visibility.js";
  import { windowTitle } from "./lib/readstate.js";
  import { flushOutbox } from "./lib/outbox.svelte.js";
  import { VoiceMesh } from "./lib/voice.js";
  import { throttled } from "./lib/calllog.js";
  import { followDevices } from "./lib/audiodevices.js";
  import {
    peekBeforeJoin,
    peekCallEnded,
    peekLimited,
    peekSourceChanged,
    peekSpeaking,
    syncPeekState,
  } from "./lib/peekroom.js";
  import { requestPermission, asksLazily } from "./lib/notify.js";
  import { installShortcuts } from "./lib/shortcuts.js";
  import { playVoiceJoin, playVoiceLeave, playRing } from "./lib/sounds.js";
  import { answerVerdict, noteUnanswered, ringCool, ringQuiet } from "./lib/shellring.js";
  import { startCallClock, stopCallClock, holdCallClock } from "./lib/calltimer.svelte.js";
  import {
    S,
    backPanel,
    activeGuild,
    activeChannel,
    guildUnread,
    onLogin,
    refreshGuilds,
    refreshRightPanel,
    catchUpAfterGap,
    applyAppearance,
    flash,
    humanError,
    registerMeetingJoiner,
    setVideoStream,
    clearVideoStreams,
    incomingCall,
    connectedPeers,
    notePeerStatus,
    declineCall,
    acceptingCall,
    joinedDMCall,
    meetRoster,
    leavingDMCall,
    isDMChannel,
    voiceMembersFor,
    jumpToChannel,
    returnToInbox,
    openCallStage,
    memberByFpr,
    closeCallStage,
    toggleCallStageChat,
    channelShort,
    checkForUpdate,
    nudge,
    selectChannel,
    closePost,
    selectGuild,
    flashChannel,
    isCallLocked,
    isAdmitted,
    noteCallJoined,
    callHealth,
    nameFor,
    forgetLock,
    clearCallState,
    callEvent,
    heldOnOtherPage,
    callOnOtherPage,
    callOnOwnDevice,
    loadOwnDeviceNames,
    refreshParticipants,
    noteBoot,
    refreshSeats,
    publishVoiceState,
    toggleMicMute,
    toggleDeafen,
    setPref,
    refreshChannelSeers,
    signOut,
    pinvWaitTick,
  } from "./lib/state.svelte.js";
  import { inviteCodeIn, peekInvite } from "./lib/invitetext.js";
  import { shortFp } from "./lib/restoreprofile.js";
  import { keepsCallsInBackground, backAtRoot, LEFT_CALL_NOTE } from "./lib/callbg.js";
  import { acct, flushOnHide } from "./lib/pagestore.js";

  import { guildAccent } from "./lib/guildaccent.js";
  import { bioMessage, unlockWithBiometric } from "./lib/biometric.js";
  import { onRaiseGate } from "./lib/gateraise.js";
  import { fingerprintUsed } from "./lib/passnudge.js";
  import PassNudge from "./PassNudge.svelte";
  import { initDeepLinks, consumePendingChannel, openJoinCode, openContactCode } from "./lib/deeplink.js";
  import { closeSearch } from "./lib/search.js";
  import { armGuildSetup } from "./lib/setup.js";
  import { scaffoldTemplate } from "./lib/guildtemplates.js";
  import { popLayer, navDepth, syncLayer } from "./lib/navstack.svelte.js";
  import { haptic, hapticNotify } from "./lib/touch.js";
  import Icon from "./Icon.svelte";
  import GuildSwitcher from "./GuildSwitcher.svelte";
  import { GSW } from "./lib/guildswitch.svelte.js";
  import { tooltip } from "./lib/tooltip.js";
  import Login from "./Login.svelte";
  import MobileShell from "./MobileShell.svelte";
  import GuildRail from "./GuildRail.svelte";
  import ChannelList from "./ChannelList.svelte";
  import PeekViewer from "./PeekViewer.svelte";
  import ChatHeader from "./ChatHeader.svelte";
  import MessageList from "./MessageList.svelte";
  import DashboardView from "./DashboardView.svelte";
  import { gridShown } from "./lib/dashview.svelte.js";
  import { showsComposer } from "./lib/dashboard.js";
  import Composer from "./Composer.svelte";
  import TransfersStrip from "./TransfersStrip.svelte";
  import Inspector from "./Inspector.svelte";
  import { dmMedia } from "./lib/inspector.svelte.js";
  import Welcome from "./Welcome.svelte";
  import EmptyState from "./EmptyState.svelte";
  import { PERM, has } from "./lib/perms.js";
  import ProfilePopover from "./ProfilePopover.svelte";
  import ContextMenu from "./ContextMenu.svelte";
  import FeedViewer from "./FeedViewer.svelte";
  import Toasts from "./Toasts.svelte";
  import { micReason, canCarryACall, noCallReason } from "./lib/devices.js";
  import { media, mediaReady } from "./lib/mediasupport.svelte.js";
  import FxOverlay from "./FxOverlay.svelte";
  import { validFx } from "./lib/themefx.js";
  import JoinVeil from "./JoinVeil.svelte";
  import PostHeader from "./PostHeader.svelte";
  import EventNudges from "./EventNudges.svelte";
  import { pointOf, rectOf } from "./lib/place.js";
  import { SETTINGS_ITEMS, inSettings } from "./lib/settingsnav.js";
  import {
    voiceStage,
    forumBoard,
    searchTakeover,
    commandPalette,
    parkedCall,
    selfView,
    callMiniControls,
    warmIslands,
    islandFailed,
  } from "./lib/islands.svelte.js";
  import { GUILD_ITEMS, inGuildHub } from "./lib/guildnav.js";

  // ---- the dialogs ----
  //
  // Fifty of them, and every one used to be compiled into the first chunk the
  // app downloads — a fifth of it — so that a session could open the one it
  // wanted without waiting. They are all opened by a click, and a click is an
  // eternity next to reading a file that is already on the device, so they are
  // fetched then instead.
  // The local call log, at most 20 events a second (lib/calllog.js).
  const callLogSend = throttled((kind, fields) => api.logCallEvent(kind, fields));

  const MODAL_LOADERS = {
    create: () => import("./modals/ModalCreate.svelte"),
    channel: () => import("./modals/ModalCreateChannel.svelte"),
    category: () => import("./modals/ModalCreate.svelte"),
    emoji: () => import("./modals/ModalEmoji.svelte"),
    gifs: () => import("./modals/ModalGifs.svelte"),
    meme: () => import("./modals/ModalMeme.svelte"),
    forward: () => import("./modals/ModalForward.svelte"),
    report: () => import("./modals/ModalReport.svelte"),
    bans: () => import("./modals/ModalBans.svelte"),
    members: () => import("./modals/ModalMembers.svelte"),
    mute: () => import("./modals/ModalMute.svelte"),
    ownership: () => import("./modals/ModalOwnership.svelte"),
    roles: () => import("./modals/ModalRoles.svelte"),
    modLog: () => import("./modals/ModalModerationLog.svelte"),
    guildHub: () => import("./modals/ModalGuildHub.svelte"),
    guildSettings: () => import("./modals/ModalGuildSettings.svelte"),
    exportGuild: () => import("./modals/ModalExportGuild.svelte"),
    leaveGuild: () => import("./modals/ModalLeaveGuild.svelte"),
    shortcuts: () => import("./modals/ModalShortcuts.svelte"),
    whatsNew: () => import("./modals/ModalWhatsNew.svelte"),
    saved: () => import("./modals/ModalSaved.svelte"),
    when: () => import("./modals/ModalWhen.svelte"),
    scheduled: () => import("./modals/ModalScheduled.svelte"),
    poll: () => import("./modals/ModalPoll.svelte"),
    newPanel: () => import("./modals/ModalNewPanel.svelte"),
    doodle: () => import("./modals/ModalDoodle.svelte"),
    soundboard: () => import("./modals/ModalSoundboard.svelte"),
    game: () => import("./modals/ModalGame.svelte"),
    compose: () => import("./modals/ModalCompose.svelte"),
    disappear: () => import("./modals/ModalDisappear.svelte"),
    bridge: () => import("./modals/ModalBridge.svelte"),
    backup: () => import("./modals/ModalBackup.svelte"),
    retention: () => import("./modals/ModalRetention.svelte"),
    door: () => import("./modals/ModalDoor.svelte"),
    bots: () => import("./modals/ModalBots.svelte"),
    stats: () => import("./modals/ModalStats.svelte"),
    chronicle: () => import("./modals/ModalChronicle.svelte"),
    chronicleImport: () => import("./modals/ModalChronicleImport.svelte"),
    people: () => import("./modals/ModalPeople.svelte"),
    chronLink: () => import("./modals/ModalChronLink.svelte"),
    personalInvite: () => import("./modals/ModalPersonalInvite.svelte"),
    chronOffer: () => import("./modals/ModalChronOffer.svelte"),
    inviteUsed: () => import("./modals/ModalInviteUsed.svelte"),
    nameAsk: () => import("./modals/ModalNameAsk.svelte"),
    blocked: () => import("./modals/ModalBlocked.svelte"),
    requests: () => import("./modals/ModalRequests.svelte"),
    contactLink: () => import("./modals/ModalContactLink.svelte"),
    contactOpen: () => import("./modals/ModalContactOpen.svelte"),
    events: () => import("./modals/ModalEvents.svelte"),
    myCalendar: () => import("./modals/ModalMyCalendar.svelte"),
    storyCompose: () => import("./modals/ModalStoryCompose.svelte"),
    storyViewer: () => import("./StoryViewer.svelte"),
    newDM: () => import("./modals/ModalNewDM.svelte"),
    renameGroup: () => import("./modals/ModalRenameGroup.svelte"),
    groupPhoto: () => import("./modals/ModalGroupPhoto.svelte"),
    groupMembers: () => import("./modals/ModalGroupMembers.svelte"),
    renameChannel: () => import("./modals/ModalRenameChannel.svelte"),
    // One channel editor (General, Access), whichever door it is opened by.
    channelTopic: () => import("./modals/ModalChannelSettings.svelte"),
    channelSettings: () => import("./modals/ModalChannelSettings.svelte"),
    guildChannels: () => import("./modals/ModalGuildChannels.svelte"),
    channelLinks: () => import("./modals/ModalChannelLinks.svelte"),
    channelAccess: () => import("./modals/ModalChannelSettings.svelte"),
    publish: () => import("./modals/ModalPublish.svelte"),
    meeting: () => import("./modals/ModalMeeting.svelte"),
    meetingReady: () => import("./modals/ModalMeetingReady.svelte"),
    newPost: () => import("./modals/ModalNewPost.svelte"),
    forumSettings: () => import("./modals/ModalForumSettings.svelte"),
    rename: () => import("./modals/ModalCreate.svelte"),
    profile: () => import("./modals/ModalProfile.svelte"),
    settings: () => import("./modals/ModalSettings.svelte"),
    account: () => import("./modals/ModalAccount.svelte"),
    notifications: () => import("./modals/ModalNotifications.svelte"),
    inbox: () => import("./modals/ModalInbox.svelte"),
    privacy: () => import("./modals/ModalPrivacy.svelte"),
    bookings: () => import("./modals/ModalBookings.svelte"),
    connection: () => import("./modals/ModalConnection.svelte"),
    offgrid: () => import("./modals/ModalOffGrid.svelte"),
    reach: () => import("./modals/ModalReach.svelte"),
    linkDevice: () => import("./modals/ModalLinkDevice.svelte"),
    agents: () => import("./modals/ModalAgents.svelte"),
    addAgent: () => import("./modals/ModalAddAgent.svelte"),
    appearance: () => import("./modals/ModalAppearance.svelte"),
    devices: () => import("./modals/ModalDevices.svelte"),
    join: () => import("./modals/ModalJoin.svelte"),
    guildInvite: () => import("./modals/ModalGuildInvite.svelte"),
    invite: () => import("./modals/ModalInvite.svelte"),
    confirm: () => import("./modals/ConfirmDialog.svelte"),
    verify: () => import("./modals/ModalVerify.svelte"),
    update: () => import("./modals/ModalUpdate.svelte"),
  };

  // The component for whatever S.modal names, or null while it is arriving.
  let ModalView = $state(null);
  let modalSlow = $state(false);
  // WHICH dialog ModalView currently is. The ladder below branches on THIS,
  // not on S.modal.kind: the chunk arrives a tick after the kind changes, and
  // rendering the old component on the new branch is how "Back from Your
  // profile" used to crash (ModalProfile mounted as Settings, no identity).
  //
  // We do NOT blank ModalView while the next chunk is in flight. Blanking it
  // was the whole-screen flash on every settings-rail click: the dialog
  // unmounted, the scrim went with it, the app shone through, then the next
  // page popped in. Keep showing the page you are on until the next one is
  // actually in hand, then swap both together. Closing (kind === "") still
  // tears it down immediately.
  let modalLoadedKind = $state("");
  const railFamilyPreloaded = new Set();
  function preloadRailFamily(kind) {
    const key = inSettings(kind) ? "settings" : inGuildHub(kind) ? "guild" : "";
    if (!key || railFamilyPreloaded.has(key)) return;
    railFamilyPreloaded.add(key);
    const items = key === "settings" ? [{ kind: "settings" }, ...SETTINGS_ITEMS] : GUILD_ITEMS;
    for (const it of items) {
      if (it.kind !== kind) MODAL_LOADERS[it.kind]?.();
    }
  }
  // The non-dialog islands (lib/islands.svelte.js): ask for the chunk the
  // moment the surface is wanted, so the {#if}s below can render it the tick
  // it lands. warmIslands() in onMount fetches them all after boot anyway;
  // these cover a surface opened in the first seconds.
  // Who may read the open channel, asked again whenever the channel, its rule
  // or the guild's roster changes.
  $effect(() => {
    void [S.activeChannelId, activeChannel()?.restricted, activeChannel()?.access, S.members.length];
    refreshChannelSeers();
  });
  // The one platform switch, readable from CSS: the settings kit keys its
  // phone sizes on :root[data-phone], never on (pointer: fine), so a touch
  // laptop or a phone with a mouse gets one layout, not a mixture
  // (docs/SETTINGS-DESIGN.md, principle 1).
  $effect(() => {
    document.documentElement.toggleAttribute("data-phone", !!S.isMobile);
  });
  $effect(() => {
    if (S.callStage) voiceStage.want((err) => islandFailed(err, () => (S.callStage = false)));
  });
  $effect(() => {
    // No state to put back: leaving the channel and returning is the retry.
    if (boardObj) forumBoard.want((err) => islandFailed(err));
  });
  $effect(() => {
    if (S.searchResults !== null) searchTakeover.want((err) => islandFailed(err, () => (S.searchResults = null)));
  });
  $effect(() => {
    if (S.quickSwitcher) commandPalette.want((err) => islandFailed(err, () => (S.quickSwitcher = false)));
  });
  $effect(() => {
    if (S.voice) {
      // Call chrome, not the call: a miss here is retried on the next join.
      parkedCall.want(() => {});
      selfView.want(() => {});
      callMiniControls.want(() => {});
    }
  });

  $effect(() => {
    const kind = S.modal?.kind || "";
    // untrack: this effect WRITES modalLoadedKind, so reading it tracked would
    // make the effect its own trigger and reload the chunk on every settle.
    if (kind === untrack(() => modalLoadedKind)) return;
    if (!kind) {
      modalLoadedKind = "";
      ModalView = null;
      modalSlow = false;
      return;
    }
    const load = MODAL_LOADERS[kind];
    if (!load) {
      modalLoadedKind = "";
      ModalView = null;
      return;
    }
    preloadRailFamily(kind);
    const slow = setTimeout(() => (modalSlow = true), 150);
    load().then(
      (m) => {
        clearTimeout(slow);
        modalSlow = false;
        // Opened and shut again, or swapped for another dialog, while the chunk
        // was in the air.
        if (S.modal?.kind !== kind) return;
        modalLoadedKind = kind;
        ModalView = m.default;
      },
      (err) => {
        clearTimeout(slow);
        modalSlow = false;
        S.modal = null;
        flash(err);
      },
    );
    return () => clearTimeout(slow);
  });
  import { startScheduler } from "./lib/scheduled.svelte.js";
  import { startEventRadar, markCalendarSeen, markAllCalendarsSeen } from "./lib/radar.svelte.js";
  import { startEphemeralSweep } from "./lib/ephemeral.svelte.js";
  import { parseShare, fileSrc, skippedNote, heldBack, expiredNote, chipHome } from "./lib/sharein.js";
  import { deferredLine } from "./lib/chips.js";
  import { backStep, makeTrail, installWebBack } from "./lib/webback.js";
  import { reducedMotion } from "./lib/motion.js";

  let composer = $state(null);

  // DMs (incl. the self-DM "Notes") drop the member panel for a roomier view.
  const isDM = $derived(activeGuild()?.kind === "dm");
  // No open channel → show the welcome screen instead of an empty chat.
  const hasChannel = $derived(!!S.activeChannelId && !!activeGuild());
  // Forum channels swap the chat feed for the post board.
  const activeChannelObj = $derived(
    activeGuild()?.channels.find((c) => c.id === S.activeChannelId) || null,
  );
  // A dashboard channel showing its grid (lib/dashview.svelte.js).
  const dashObj = $derived(gridShown(activeChannelObj) ? activeChannelObj : null);

  // A post (or a thread started from a message) is a channel parented to
  // another one. Opening it used to REPLACE the board with a plain chat: the
  // channel's face vanished, and coming back was a breadcrumb press. It now
  // slides in over the board, which stays mounted behind it as the thing the
  // channel actually is.
  const postObj = $derived(activeChannelObj?.parent ? activeChannelObj : null);
  // The search results are covering the conversation column (SearchPanel draws
  // whenever any of these is set).
  const searchCovers = $derived(!!searchTakeover.C && (S.searchResults !== null || S.searchLoading || !!S.searchHint));
  // The face to leave behind the panel. Only a FORUM has one: a thread started
  // from a message in a text channel has a parent that is itself a feed, and
  // there is exactly one MessageList — so that case gets the panel's chrome
  // and its own way out, over an empty ground rather than a second copy of a
  // conversation.
  const boardObj = $derived.by(() => {
    if (activeChannelObj?.type === "forum") return activeChannelObj;
    if (!postObj) return null;
    const p = activeGuild()?.channels.find((c) => c.id === postObj.parent) || null;
    return p?.type === "forum" ? p : null;
  });

  // ---- the shell's grid (§2.1–2.2) ----
  //
  // Two arrangements of the same navigation, chosen by one device-local pref:
  // `navModel` "sidebar" (the default — one sidebar with a shortcut strip under
  // the place header) or "rail" (the classic slim guild rail beside the list).
  // Nothing outside the shell's own files knows which is on screen.
  const railModel = $derived(S.prefs.navModel === "rail");
  const sidebarHidden = $derived(S.prefs.sidebarHidden === true);

  // Widths. The sidebar is 280 by default (264 in the 769–1150 band, where the
  // conversation must keep ≥ 556 at 820), dragged within 240–360 (240–320 in
  // the band); the classic arrangement's list is narrower, the rail beside it
  // taking 64. The inspector is 320, dragged within 280–420. A drag persists
  // once, on release (colChannels / colMembers).
  const RAIL_W = 64;
  // Put away, the sidebar's column is 0: the conversation takes the whole
  // width, and the way back is the header's toggle, Ctrl/Cmd+B, or the grip on
  // the left edge (.sb-edge).
  const HIDDEN_W = 0;
  // A drag of the sidebar's edge that ends narrower than this puts it away.
  const SB_SNAP = 140;
  const sbMin = 240;
  const sbMax = $derived(S.narrow ? 320 : 360);
  const sbDefault = $derived(railModel ? (S.narrow ? 240 : 264) : S.narrow ? 264 : 280);
  const INSP_MIN = 280;
  const INSP_MAX = 420;
  const INSP_DEFAULT = 320;
  let liveCols = $state({ colChannels: 0, colMembers: 0 });
  // A column drag is live: the grid's width transition is off while it is, or
  // the column would trail the pointer.
  let colDragging = $state(false);
  // The sidebar dragged narrower than SB_SNAP: let go here and it is put away.
  let sbWillHide = $state(false);
  const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, Math.round(v)));
  // A width you dragged on a wide window is kept, clamped to what the band
  // allows; an untouched one follows the band's default.
  const sidebarW = $derived(
    liveCols.colChannels || (Number(S.prefs.sidebarW) ? clamp(S.prefs.sidebarW, sbMin, sbMax) : sbDefault),
  );
  // What the list inside is laid out at. Never under the minimum: dragged past
  // it toward put-away, or folding away, the list keeps its shape and is
  // clipped by its column instead of reflowing into a sliver.
  const sidebarContentW = $derived(Math.max(sbMin, sidebarW));
  const modLabel = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || "") ? "⌘" : "Ctrl+";
  const inspectorW = $derived(
    liveCols.colMembers || (Number(S.prefs.inspectorW) ? clamp(S.prefs.inspectorW, INSP_MIN, INSP_MAX) : INSP_DEFAULT),
  );
  const leftW = $derived((railModel ? RAIL_W : 0) + (sidebarHidden ? HIDDEN_W : sidebarW));

  // Docking (§2.2): the inspector sits beside the conversation only when the
  // conversation keeps 640px with it there. Measured on the app's own box, so
  // the app's zoom and a dragged sidebar both count — a media query sees
  // neither. The answer is the shell's contract with the inspector:
  // data-inspector="docked" | "overlay" on .app.
  let appW = $state(0);
  let appEl = $state(null);
  $effect(() => {
    if (!appEl || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => (appW = e.contentRect.width));
    ro.observe(appEl);
    return () => ro.disconnect();
  });
  const docked = $derived(appW > 0 && appW - leftW - inspectorW >= 640);

  // Open or closed is remembered per device AND per context: closing the
  // overlay on a laptop must not hide the docked panel on the desk monitor.
  // `memberPanel` (what Ctrl+U and the header toggle flip) is the live value;
  // crossing between docked and overlay files it under the context being left
  // and takes up the one being entered. The overlay starts closed.
  let lastDocked = null;
  $effect(() => {
    if (!appW) return;
    const d = docked;
    const open = !!S.prefs.memberPanel;
    untrack(() => {
      const key = d ? "inspectorDockedOpen" : "inspectorOverlayOpen";
      if (d !== lastDocked) {
        lastDocked = d;
        // A docked panel follows what the toggle last said (the pref predates
        // contexts); an overlay you never opened stays shut.
        const want = d ? (S.prefs[key] ?? open) !== false : S.prefs[key] === true;
        if (want !== open) setPref("memberPanel", want);
        return;
      }
      if (S.prefs[key] !== open) setPref(key, open);
    });
  });
  // In a DM the inspector is the conversation's Media tab, opened from the
  // header's Media button (lib/inspector.svelte.js dmMedia), not the guild
  // inspector's pref.
  const inspectorShown = $derived(
    hasChannel && !S.callStage && (isDM ? dmMedia.open : !!S.prefs.memberPanel),
  );
  function closeInspector() {
    if (isDM) dmMedia.open = false;
    else setPref("memberPanel", false);
  }
  // The overlay is a layer: Escape and Back close it, like any other. Not on a
  // phone: MobileShell draws no inspector there (its right page is a layer of
  // its own), yet appW stays 0 so `docked` is false and the pref is on by
  // default. The phantom layer took the first Back, flipped the pref, and the
  // conversation stayed where it was.
  syncLayer("panel", () => !S.isMobile && inspectorShown && !docked, closeInspector);
  // …and so does a press on the empty feed (never a link, a reaction, a picture
  // or the composer: those are things you meant to press).
  function overlayOutside(e) {
    if (docked || !inspectorShown) return;
    const t = e.target;
    // Empty background only: the feed's own box or its spacers, never a row.
    if (t?.classList?.contains("feed") || t?.classList?.contains("vs") || t?.classList?.contains("feedwrap"))
      closeInspector();
  }

  const gridStyle = $derived(
    [
      `--rail-w:${railModel ? RAIL_W : 0}px`,
      `--sb-w:${sidebarHidden ? HIDDEN_W : sidebarW}px`,
      `--insp-w:${inspectorW}px`,
      `grid-template-columns:${[
        railModel ? "var(--rail-w)" : "",
        "var(--sb-w)",
        "minmax(0, 1fr)",
        inspectorShown && docked ? "var(--insp-w)" : "",
      ]
        .filter(Boolean)
        .join(" ")}`,
    ].join(";"),
  );

  // dir: +1 when dragging right widens the column (the sidebar, handle on its
  // right edge), -1 when dragging left widens it (the inspector). Layout
  // pixels throughout (lib/place.js): at 125% the column used to grow 1.25px
  // per pixel of travel.
  function startColDrag(e, key, dir) {
    if (e.button !== 0) return;
    e.preventDefault();
    const handle = e.currentTarget;
    const startW = key === "colChannels" ? sidebarW : inspectorW;
    const [lo, hi] = key === "colChannels" ? [sbMin, sbMax] : [INSP_MIN, INSP_MAX];
    const startX = pointOf(e).x;
    handle.setPointerCapture(e.pointerId);
    colDragging = true;
    const sb = key === "colChannels";
    const move = (ev) => {
      const raw = startW + dir * (pointOf(ev).x - startX);
      // The sidebar follows the pointer below its minimum, down to nothing,
      // so a drag toward the edge reads as putting it away; past SB_SNAP it
      // will be.
      liveCols[key] = sb && raw < lo ? Math.max(1, Math.round(raw)) : clamp(raw, lo, hi);
      if (sb) sbWillHide = raw < SB_SNAP;
    };
    const up = (ev) => {
      handle.removeEventListener("pointermove", move);
      handle.removeEventListener("pointerup", up);
      handle.removeEventListener("pointercancel", up);
      colDragging = false;
      if (sb && sbWillHide && ev?.type === "pointerup") {
        // Put away, and the width it had before the drag is kept for coming back.
        setPref("sidebarHidden", true);
      } else if (liveCols[key]) {
        setPref(sb ? "sidebarW" : "inspectorW", clamp(liveCols[key], lo, hi));
      }
      sbWillHide = false;
      liveCols[key] = 0;
    };
    handle.addEventListener("pointermove", move);
    handle.addEventListener("pointerup", up);
    handle.addEventListener("pointercancel", up);
  }
  function resetCol(key) {
    setPref(key === "colChannels" ? "sidebarW" : "inspectorW", 0);
  }

  // Voice: joining does not open the tiles. The full call is a layer you open
  // on a second click; walk to another channel and it pins to the dock.
  // Friendly OS name for the update banner's download button (cosmetic — the
  // actual asset is chosen server-side from runtime.GOOS).
  const ua = navigator.userAgent;
  const osLabel = /windows/i.test(ua)
    ? "Windows"
    : /mac/i.test(ua)
      ? "macOS"
      : /linux|x11/i.test(ua)
        ? "Linux"
        : "your OS";

  // The dock is the call when the stage is not: you joined, you are still
  // reading #general, and the picture lives in a window you can put back.
  const callElsewhere = $derived(!!S.voice && !S.callStage && S.voice.channelId !== S.activeChannelId);
  // When the floating call window is up. Away from the call's own room it
  // always is — another channel, guild, DM or Settings, sidebar shown or not —
  // because that is where the call stops being visible: the sidebar bar alone
  // could not show a peer's shared screen, and the people who asked for the
  // window back were looking for exactly that. With the sidebar hidden it also
  // covers the call's own conversation, where nothing else carries the call.
  // The sidebar bar folds to one line while this is up (one call surface).
  //
  // On a phone the call's own conversation counts too: nothing else there
  // carries the call (the sidebar dock is a desktop thing), so putting the
  // stage away to read the chat left mute and hang-up two taps deep in ⋯.
  //
  // A DM call counts too, in its own DM. The DM is not a voice room: the
  // conversation is what you went back to read, and with the window hidden
  // there a minimized DM call left nothing on screen but the sidebar's line,
  // while the same call minimized in a guild kept its window.
  // The sidebar keeps its full call bar there (dockFolds below): the DM's
  // own bar is where its call status has always been read.
  const dockFolds = $derived(!!S.voice && !S.callStage && (S.isMobile || callElsewhere || sidebarHidden));
  const callFloats = $derived(dockFolds || (!!S.voice && !S.callStage && isDMChannel(S.voice.channelId)));
  const call = $derived(incomingCall());

  // Which guilds hold moments you have not watched (lib/momentsunseen): read
  // once the core is unlocked, then kept current from its "story" events.
  $effect(() => {
    if (!S.ready) return;
    return untrack(() => watchMoments(() => S.guilds.filter((g) => g.kind !== "dm").map((g) => g.id)));
  });
  // A guild joined since, or one whose event was missed, is caught on opening.
  $effect(() => {
    const id = S.activeGuildId;
    if (S.ready && id) untrack(() => refreshMoments(id));
  });
  const ringingChannel = $derived(call?.channelId || "");
  // Friendly label for the floating call window: DM name, or "Guild · #ch".
  const callLabel = $derived.by(() => {
    if (!S.voice) return "";
    for (const gg of S.guilds) {
      const c = gg.channels.find((x) => x.id === S.voice.channelId);
      // The room first: where space runs out it is the guild's name that
      // truncates, not the room you are in ("Lantern Makers · Quiet cor…").
      if (c) return gg.kind === "dm" ? gg.name : `${c.name} · ${gg.name}`;
    }
    return "";
  });

  // One-time "What's new" splash after an update. Polish used to ship
  // invisibly — v0.54's headline features arrived unannounced. A fresh install
  // has nothing to announce, so it only records the version and stays quiet.
  let whatsNewChecked = false;
  $effect(() => {
    if (!S.ready || whatsNewChecked) return;
    whatsNewChecked = true;
    api
      .appVersion()
      .then((v) => {
        if (!v) return;
        const seen = localStorage.getItem("concord.seenVersion") || "";
        if (seen === v) return;
        localStorage.setItem("concord.seenVersion", v);
        if (seen && !S.modal) S.modal = { kind: "whatsNew", version: v, seen };
      })
      .catch(() => {});
  });

  // The call clock IS the liveness claim, so it is wired to the thing it claims
  // about. While the mesh is not carrying — this device offline, every peer
  // reconnecting or failed — the number holds where it stopped, and it resumes
  // from there rather than jumping over the gap. See lib/calltimer.svelte.js.
  $effect(() => {
    holdCallClock(!callHealth().live);
  });

  // One-time notice when this machine cannot play a sound at all.
  //
  // Nothing here is broken: the app has an AudioContext, it reports itself
  // running, and it renders nothing, because the desktop's Web Audio goes
  // through GStreamer and the plugins are not installed. Every chime and ping
  // is then silence with no explanation anywhere — which is how a missing
  // package gets reported as "the join sound doesn't work".
  //
  // It waits for a real gesture (the probe needs a context the browser will
  // start), says it once ever per install, and says it in the toast rather than
  // in a dialog: the fix is a package to install later, not something to answer
  // now. Settings › Notifications & sounds keeps the same sentence permanently.
  $effect(() => {
    if (!S.ready || S.prefs.audioDeadNoticed) return;
    let done = false;
    const check = () => {
      if (done) return;
      done = true;
      window.removeEventListener("pointerdown", check, true);
      window.removeEventListener("keydown", check, true);
      import("./lib/sounds.js")
        .then(async (m) => {
          await m.probeAudioOutput();
          const why = m.audioTrouble();
          if (!why) return;
          setPref("audioDeadNoticed", true);
          flash(why, "error");
        })
        .catch(() => {});
    };
    window.addEventListener("pointerdown", check, { capture: true, passive: true });
    window.addEventListener("keydown", check, { capture: true, passive: true });
    return () => {
      done = true;
      window.removeEventListener("pointerdown", check, true);
      window.removeEventListener("keydown", check, true);
    };
  });

  // A session that just unlocked sends what was written while the core was
  // gone ("Messages will send when you're back" — lib/outbox.svelte.js).
  $effect(() => {
    if (S.ready) untrack(flushOutbox);
  });

  // Window title carries the unread signal to the taskbar/dock: "(3) #general
  // — Concord" while minimized or behind another window. Things aimed at you
  // only (mentions, and every DM message) — raw unread counts would make the
  // title flicker on every chatty channel. See lib/readstate.js.
  $effect(() => {
    const ch = activeChannel();
    let n = 0;
    for (const g of S.guilds) n += guildUnread(g).attention;
    document.title = windowTitle({ attention: n, channelName: ch?.name || "", guild: ch ? activeGuild() : null });
  });

  // Ring while a DM call is incoming; stops when accepted, declined, or ended.
  // In the phone's shell, a page out of sight leaves the ringtone to the
  // native ring (NativeRing.java), which rings with the page asleep or gone;
  // and a ring that ends here is one the native side must not ring again.
  // A DM that rang twice unanswered within two minutes rings silently for
  // five (lib/shellring.js): the card shows, the ringtone does not.
  const cool = ringCool();
  $effect(() => {
    const ch = ringingChannel;
    if (!ch) return;
    const core = typeof window !== "undefined" ? window.Capacitor?.Plugins?.ConcordCore : null;
    const quiet = ringQuiet(cool, ch, Date.now());
    const ring = () => {
      if (quiet || (core && document.hidden)) return;
      playRing();
    };
    ring();
    const id = setInterval(ring, 2400);
    return () => {
      clearInterval(id);
      if (untrack(() => S.voice?.channelId !== ch && S.joiningVoice !== ch)) noteUnanswered(cool, ch, Date.now());
      core?.settleRing?.({ channelId: ch }).catch(() => {});
    };
  });

  // The native ring's Answer: join once the app is up and unlocked (a cold
  // start from the lock screen is neither yet). Its Decline: the page's call
  // machine hears it too, so it stops ringing here.
  // Only a call still ringing here is joined, and an answer that reaches the
  // page more than 45 s after the tap is dropped (lib/shellring.js): a late
  // one must not put the microphone into a room that has emptied. Until the
  // page has heard the ring (a cold start) it asks again each second.
  let shellAnswer = $state(null);
  $effect(() => {
    const ans = shellAnswer;
    if (!ans || !S.ready || appLocked) return;
    const v = answerVerdict({ phase: S.calls?.[ans.ch]?.phase, at: ans.at, now: Date.now() });
    if (v === "wait") {
      const t = setTimeout(() => {
        if (shellAnswer === ans) shellAnswer = { ...ans };
      }, 1000);
      return () => clearTimeout(t);
    }
    shellAnswer = null;
    if (v === "join") untrack(() => acceptCall(ans.ch));
    else flash("That call had already ended", "info");
  });

  // This page is still here: a beat every three seconds while it holds a call,
  // from a worker's timer, and the answer says whether it still does
  // (lib/voiceseat.js, internal/bridge/voicelife.go). A page that stops —
  // frozen in a phone's background, discarded — loses the call after about
  // fifteen seconds instead of holding it for nobody. Not on the native
  // shell, which joins as no page in particular.
  $effect(() => {
    const ch = S.voice?.channelId;
    if (!ch) return;
    // The phone's shell holds no seat and is never timed out (its page sleeps
    // while the call service carries the call), but it still says how many
    // connections it has.
    if (!seatID()) {
      const id = setInterval(() => api.voiceBeat(connectedPeers()).catch(() => {}), 3000);
      return () => clearInterval(id);
    }
    return holdSeat(ch, { beat: () => api.voiceBeat(connectedPeers()), lost: seatLost });
  });
  // Another page took the call: this one stands down at once. Asked of the
  // core first, because the event stream and the join's answer race: a seat
  // event sent just before this page's own join can land just after it.
  $effect(() => {
    const ch = S.voice?.channelId;
    if (!ch || !heldOnOtherPage(ch)) return;
    return holdSeat(ch, { beat: () => api.voiceBeat(connectedPeers()), lost: seatLost, tick: () => () => {} });
  });
  // The call another page of this node holds, if this one holds none.
  const otherPageCall = $derived(S.voice ? "" : callOnOtherPage());
  // A DM whose call is going on without us: we left it, or it started while
  // we were away. A room lasts while anyone is in it, so this is a call to go
  // back to, said in the conversation itself, with no ring.
  const dmRejoin = $derived.by(() => {
    const ch = S.activeChannelId;
    if (!ch || !isDMChannel(ch) || S.voice?.channelId === ch || call?.channelId === ch) return null;
    const self = S.identity?.fingerprint;
    const fprs = [...new Set((voiceMembersFor(ch) || []).filter((m) => !m.self && m.fingerprint !== self).map((m) => m.fingerprint))];
    if (!fprs.length) return null;
    const names = fprs.slice(0, 3).map((f) => nameFor(f));
    return { ch, who: names.join(", "), many: fprs.length > 1 };
  });
  // The call another DEVICE of this account is in, if this page is in none:
  // "In call on <device> · Switch here".
  const ownDeviceCall = $derived(S.voice ? null : callOnOwnDevice());
  // The card can be put away for the call it is about ("Not now"): a phone
  // would otherwise wear it over its navigation for as long as the desktop
  // is in the call. A different call brings it back.
  let ownCardHidden = $state("");
  const ownDeviceWhere = $derived.by(() => {
    for (const gg of S.guilds) {
      const c = gg.channels?.find((x) => x.id === ownDeviceCall?.channelId);
      if (c) return gg.kind === "dm" ? gg.name : `${c.name} · ${gg.name}`;
    }
    return "";
  });
  // Another device of ours took this page's call: hand it over.
  $effect(() => {
    const t = S.callTaken;
    if (!t) return;
    S.callTaken = null;
    if (S.voice?.channelId === t.channelId) callMovedAway(t.channelId, t.by);
  });
  const otherPageWhere = $derived.by(() => {
    for (const gg of S.guilds) {
      const c = gg.channels?.find((x) => x.id === otherPageCall);
      if (c) return gg.kind === "dm" ? gg.name : `${c.name} · ${gg.name}`;
    }
    return "";
  });

  // Admitted into a locked call → join for real (admitted=true skips the knock).
  $effect(() => {
    const ch = S.admittedJoin;
    if (!ch) return;
    S.admittedJoin = "";
    flash("You were let in", "success");
    joinVoice(ch, true);
  });

  // A locked room turned us away: an insider refused the connection because we
  // are not on its admitted set, and told us so. This is deliberately NOT the
  // "you were removed" path — nobody decided anything about us, the door was
  // shut before we arrived — so it leaves the call quietly and knocks, which is
  // what a locked door is for. Being kicked stays its own sentence below.
  $effect(() => {
    const ch = S.turnedAway;
    if (!ch) return;
    S.turnedAway = "";
    if (S.voice?.channelId === ch) leaveVoice();
    S.knocking = ch;
    api.signalCall(ch, "knock").catch(() => {});
  });

  // A moderator moved or disconnected us. The authority check already happened
  // in state.svelte.js against our own copy of the guild's governance — by the
  // time it lands here it's a decision to carry out, and to say out loud: being
  // moved with no explanation is the kind of thing that feels like a bug.
  $effect(() => {
    const m = S.moderatedVoice;
    if (!m) return;
    S.moderatedVoice = null;
    if (m.action === "disconnect") {
      flash(`${m.by} disconnected you from the call`, "info");
      leaveVoice();
    } else {
      flash(`${m.by} moved you to ${m.name}`, "info");
      // admitted=true: being moved BY a moderator shouldn't make us knock at
      // the destination, even if it happens to be locked.
      joinVoice(m.channelId, true);
    }
  });

  // Calendar watermarks for the event radar: standing in a calendar IS seeing
  // its events. While ModalEvents (one guild/DM) or ModalMyCalendar (all of
  // them) is open, keep that scope's "seen" mark current — the effect re-runs
  // on every event-cache change, so an event landing under the user's nose is
  // seen too — and advance it once more at close. Clears the rail/pill badges.
  let openCal = null;
  $effect(() => {
    const m = S.modal;
    const cur =
      m?.kind === "myCalendar"
        ? { all: true }
        : m?.kind === "events"
          ? { gid: m.guildId || S.activeGuildId } // same freeze rule ModalEvents uses
          : null;
    if (cur) {
      if (cur.all) markAllCalendarsSeen();
      else markCalendarSeen(cur.gid);
    } else if (openCal) {
      if (openCal.all) markAllCalendarsSeen();
      else markCalendarSeen(openCal.gid);
    }
    openCal = cur;
  });

  // While this page holds a call that a reload would end, the sealed store
  // holds a note of it, freshened every half minute; leaving on purpose
  // clears it. The note is read once, after the next unlock (below).
  let notedCall = "";
  $effect(() => {
    const ch = S.ready && pageLeavesCalls() ? S.voice?.channelId || "" : "";
    return untrack(() => {
      if (ch) {
        const note = () => acct.setItem("concord.leftCall", JSON.stringify({ channelId: ch, at: Date.now() }));
        note();
        notedCall = ch;
        const t = setInterval(note, 30000);
        return () => clearInterval(t);
      }
      if (notedCall) {
        acct.removeItem("concord.leftCall");
        notedCall = "";
      }
    });
  });

  // After a reload mid-call: the call we were in, offered back once.
  let rejoin = $state("");
  let rejoinChecked = false;
  $effect(() => {
    if (!S.ready || rejoinChecked) return;
    rejoinChecked = true;
    let left = null;
    try {
      left = JSON.parse(acct.getItem("concord.leftCall") || "null");
      acct.removeItem("concord.leftCall");
    } catch {
      left = null;
    }
    // Two minutes: past that it is not "a second ago", and the call has moved on.
    if (left?.channelId && Date.now() - left.at < 120000) {
      rejoin = left.channelId;
      // Back where the call is: a reload used to land on the first channel,
      // with the call it had just left out of sight in another conversation.
      jumpToChannel(left.channelId).catch(() => {});
    }
  });
  const rejoinWhere = $derived.by(() => {
    for (const gg of S.guilds) {
      const c = gg.channels?.find((x) => x.id === rejoin);
      // The room first: where space runs out it is the guild's name that
      // truncates, not the room you are in ("Lantern Makers · Quiet cor…").
      if (c) return gg.kind === "dm" ? gg.name : `${c.name} · ${gg.name}`;
    }
    return "";
  });

  // Is somebody still in the call we reloaded out of? Then it is the same
  // call to go back into, not a new one to place.
  const rejoinLive = $derived(!!rejoin && voiceMembersFor(rejoin).some((m) => !m.self));

  async function acceptCall(channelId) {
    acceptingCall(channelId);
    await jumpToChannel(channelId); // open the DM so the call box is in view
    await joinVoice(channelId);
  }

  // A DM call ended by itself — declined, rang out, or the other side hung
  // up. The machine (lib/callflow.js) decided; leaving is App's to do because
  // App owns the mesh.
  $effect(() => {
    const ch = S.callEnd;
    if (!ch) return;
    S.callEnd = "";
    if (S.voice?.channelId === ch) leaveVoice();
  });

  // Skip the login screen if the backend is already unlocked (e.g. after a
  // browser refresh — the Go process stays running and holds the session).
  // The boot mark from index.html. Svelte's mount() appends to #app rather than
  // clearing it, so it has to go by hand — but NOT before we know what replaces
  // it. Removing it up front is what made a refresh flash the login card on its
  // way back to the app: the session probe is a round trip, and until it
  // answers, `!S.ready` means "login". Now the splash covers that gap and
  // crossfades into whichever screen won.
  function clearBootMark() {
    const el = document.getElementById("boot");
    if (!el) return;
    el.classList.add("gone");
    setTimeout(() => el.remove(), 240);
  }

  // A meeting that has just been created has to put its host in its own call,
  // and joining lives here because the mesh does. See startMeeting().
  registerMeetingJoiner((channelId) => joinVoice(channelId));

  onMount(async () => {
    // Login asks for the gate when the core refuses its unlock with
    // "app-locked": a session is open behind it (lib/gateraise.js).
    onRaiseGate(window, () => {
      appLocked = true;
      tryBioGate();
    });
    noteBoot(); // which run of the core this page started on (lib/state.svelte.js)
    // Skip the self-update check where a store owns updates (iOS, a Play
    // install); a sideloaded Android copy updates itself (ModalUpdate).
    if (!window.Capacitor) checkForUpdate(); // fire-and-forget; works on the login screen too
    else if (platform() === "android") selfUpdateAllowed().then((ok) => ok && checkForUpdate());
    initDeepLinks(); // concord:// links (QR scanned with the OS camera)
    // Hardware back and the resume/pause hooks must exist from the FIRST frame:
    // the login and device-linking screens are where a stray back press used to
    // drop a half-set-up user on the launcher.
    wireMobileLifecycle();
    pullInsets();
    // Escape is the desktop half of the same navigation stack, so it has to be
    // live from the first frame for the same reason: the login screen raises
    // dialogs and a full-screen QR scanner, and until Escape moved into the
    // keymap each dialog answered it with a listener of its own.
    installShortcuts();
    // Hand the launch splash over now that there is something to look at. Held
    // by MainActivity across the WebView load AND the Go core boot, which is a
    // blank window otherwise.
    window.Capacitor?.Plugins?.ConcordCore?.appReady?.().catch(() => {});
    watchSystemBars();
    watchVisibility();
    // Fetch the full emoji table once there is something on screen, in the
    // first idle moment: typing a colon or opening the picker must not be the
    // first time anyone asks for 35KB of Unicode. On a phone that means
    // requestIdleCallback; a desktop window has the headroom to just do it
    // after the frame.
    // The dialogs people open most ride it too: the first Settings of a
    // session otherwise waited on a chunk fetch (about 100 ms on a desktop,
    // more on a phone) before its first frame.
    const warm = () => {
      precacheEmoji();
      warmIslands();
      for (const k of ["settings", "guildSettings", "profile", "confirm"]) MODAL_LOADERS[k]?.().catch(() => {});
    };
    if (window.Capacitor && "requestIdleCallback" in window)
      requestIdleCallback(warm, { timeout: 4000 });
    else requestAnimationFrame(() => setTimeout(warm, 0));
    // Closing or reloading the tab while in a call: tell the node to leave, so
    // it stops announcing us to a room we're no longer in. "pagehide" is the
    // one that also fires when a mobile browser backgrounds the page.
    //
    // A reload is a leave too, and it used to be a silent one: the page came
    // back on #general with nothing to say you were in a call a second ago.
    // The note is the account's (which call), so it lives in the sealed store,
    // not the tab's storage. It is written while the call is up (the effect
    // below), so a reload does not have to win a race to the core with it;
    // pagehide only freshens it. The two-minute window above is the line
    // between "offer to put you back" and "you closed it".
    addEventListener("pagehide", () => {
      const ch = S.voice?.channelId || "";
      if (!ch || !pageLeavesCalls()) return;
      leaveVoiceOnUnload(ch);
      acct.setItem("concord.leftCall", JSON.stringify({ channelId: ch, at: Date.now() }));
      flushOnHide();
    });
    // Settle exactly once, whatever happens: session restored, no session, or
    // a core that never answers. The deadline is the safety net — a wedged
    // probe must not trap someone behind a splash forever, and the login
    // screen is the honest thing to show when we can't tell.
    let settled = false;
    const settle = () => {
      if (settled) return;
      settled = true;
      booting = false;
      clearBootMark();
    };
    const deadline = setTimeout(settle, 8000);
    try {
      // Two failures used to arrive here wearing the same clothes and get the
      // same answer. "Nothing is unlocked" is the ordinary one and the login
      // screen is the right response to it. "The session IS open and start()
      // threw halfway through" is not — the account is unlocked, the passphrase
      // is not the problem, and dropping the user at a passphrase box is a
      // straight lie about what went wrong. Say it instead, in the one place a
      // failure this early can be said.
      if (await api.session()) {
        // An account created in a window that went away before its recovery
        // phrase was saved: the core is unlocked, so this used to walk straight
        // into the app and the step was skipped for good. Login holds the door
        // again until the words are saved.
        if (S.prefs.backupGate) {
          resumeBackup = true;
          return;
        }
        try {
          await start();
        } catch (err) {
          flash(err);
        }
      }
    } catch (err) {
      // Not unlocked yet: the login screen. Unless the App Lock gate refused
      // the question, which it does only over an open session: a page the
      // phone reloaded behind the gate (its renderer was killed) shows the
      // gate, and goes into the app when it opens. It used to fall through to
      // the login screen, which then took the gate's refusal of HasIdentity
      // for "no account" and offered to create one.
      if (err?.code === "app-locked") {
        appLocked = true;
        tryBioGate();
      }
    } finally {
      clearTimeout(deadline);
      settle();
    }
  });

  // Concorde fly-in: a short takeoff moment between unlocking and the app.
  // Only on a real login (not session-restore refreshes), and never under
  // prefers-reduced-motion.
  // True until the session probe answers — see clearBootMark below.
  let booting = $state(true);

  // The live theme backdrop holds still while nobody is looking (the window
  // unfocused or the tab hidden), as the window effects do (FxOverlay): its
  // layers stop asking the compositor for a frame sixty times a second.
  let bgPaused = $state(false);
  $effect(() => {
    const sync = () => (bgPaused = document.hidden || !document.hasFocus());
    sync();
    document.addEventListener("visibilitychange", sync);
    window.addEventListener("blur", sync);
    window.addEventListener("focus", sync);
    return () => {
      document.removeEventListener("visibilitychange", sync);
      window.removeEventListener("blur", sync);
      window.removeEventListener("focus", sync);
    };
  });
  let resumeBackup = $state(false);
  let flyIn = $state(false);
  function playFlyIn() {
    if (reducedMotion()) return;
    flyIn = true;
    setTimeout(() => (flyIn = false), 1500);
  }

  let starting = false;
  async function start(fromLogin = false) {
    // Once: the unlock screen's own submit and its watch for an unlock made
    // elsewhere (Login.svelte) can both arrive.
    if (starting || S.ready) return;
    starting = true;
    try {
      await startInner(fromLogin);
    } finally {
      starting = false;
    }
  }
  async function startInner(fromLogin) {
    if (fromLogin) playFlyIn();
    await onLogin();
    // Desktop and the browser ask now, as they always have — a dismissed
    // prompt is recoverable there. A phone does not: see asksLazily() in
    // lib/notify.js. On mobile the ask waits for a message the user missed,
    // which offerNotifications() turns into the rationale bar below.
    if (!asksLazily()) requestPermission();
    startScheduler();
    startEventRadar(); // live-meeting + new-event radar (lib/radar.svelte.js)
    startEphemeralSweep();
    registerPushToken();
    applyStayConnected();
    // App lock: the Go core (and its unlocked session) stays alive in the
    // background, so reopening the app skips the passphrase. The gate is the
    // core's (it closes when the phone leaves the app); this page only shows
    // it, and the fingerprint opens it natively.
    syncGate();
    refreshAppLock();
    // A notification tapped while the app was cold parked its channel here; the
    // guild list only exists now, so this is the first moment it can be opened.
    const pending = consumePendingChannel();
    if (pending) jumpToChannel(pending).catch(() => {});
    // Likewise a share that arrived before login: the composer exists (or is
    // about to — insertShare retries while it mounts) only from here on.
    if (pendingShareText) {
      const t = pendingShareText;
      pendingShareText = "";
      shareRetries = 0;
      insertShare(t);
    }
  }

  // ---- system bar / theme-color sync ----
  // Concord picks light vs dark IN the app (Appearance → Theme, plus 18 packs),
  // while Android decides status-bar icon colour from the SYSTEM setting. So a
  // phone in light mode running Concord's dark theme drew dark icons on a
  // near-black bar — invisible. Watch the attribute the appearance code stamps
  // on <html> and tell the OS (and the PWA's theme-color) what we actually are.
  function syncBars() {
    const bg = getComputedStyle(document.documentElement).getPropertyValue("--bg-1").trim();
    const meta = document.querySelector('meta[name="theme-color"]');
    if (bg && meta) meta.setAttribute("content", bg);
    // Relative luminance is overkill here: the question is only "are the bar
    // icons going to be readable if they're dark".
    const light = document.documentElement.getAttribute("data-theme") === "light";
    window.Capacitor?.Plugins?.ConcordCore?.setSystemBarStyle?.({ light }).catch(() => {});
  }
  function watchSystemBars() {
    syncBars();
    const mo = new MutationObserver(syncBars);
    mo.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme", "data-theme-pack"],
    });
    return () => mo.disconnect();
  }

  // ---- is anyone looking? ----
  // The Go core drops every periodic loop to one slow shared beat when the app
  // is off screen. Android drives that natively from the Activity lifecycle;
  // until now nothing drove it anywhere else, so a minimised desktop window and
  // a browser tab buried behind forty others kept walking the DHT every fifteen
  // seconds for a UI nobody had looked at in hours.
  //
  // This reports only for THIS page. The backend takes a vote across every
  // attached client and settles only when all of them are hidden, so a second
  // tab (or the phone) does not put the window you are typing in to sleep. On
  // Android the native signal still has the final say — see
  // internal/bridge/visibility.go — because a WebView considers itself visible
  // in situations where the OS has stopped drawing it.
  function watchVisibility() {
    const reporter = createVisibilityReporter({
      send: (visible) => api.setClientVisible(visible).catch(() => {}),
    });
    const onVis = () => reporter.update(!document.hidden);
    const onLeave = () => reporter.leave();
    document.addEventListener("visibilitychange", onVis);
    // pageshow/pagehide cover the back-forward cache, where a restored page
    // never fires visibilitychange — and pagehide is the only one a mobile
    // browser reliably fires on the way out.
    addEventListener("pageshow", onVis);
    addEventListener("pagehide", onLeave);
    onVis(); // the state at mount, not just the first change
    return () => {
      reporter.stop();
      document.removeEventListener("visibilitychange", onVis);
      removeEventListener("pageshow", onVis);
      removeEventListener("pagehide", onLeave);
    };
  }

  // ---- app lock (biometric re-entry gate) ----
  // appLocked mirrors the core's gate. Behind it the core answers this page
  // nothing but SessionState, sign-out and a call's controls, and sends it no
  // events, so what arrived meanwhile is fetched when it opens.
  let appLocked = $state(false);
  let gateNote = $state("");
  let gateTrying = false;
  // null until the core has said: pushing a guess to the phone would turn off
  // the app-switcher privacy of an app whose App Lock is on.
  let appLockOn = $state(null);
  async function tryBioGate() {
    if (gateTrying) return;
    gateTrying = true;
    try {
      const code = await unlockWithBiometric();
      if (code === "ok") {
        gateNote = "";
        fingerprintUsed();
        openGate();
      } else {
        gateNote = bioMessage(code);
      }
    } finally {
      gateTrying = false;
    }
  }
  function openGate() {
    if (!appLocked) return;
    appLocked = false;
    // Locked before this page ever started (it loaded behind the gate): there
    // is nothing to catch up, the whole start is still to do, if there is a
    // session to start (a cover raised over the login screen has none).
    if (!S.ready) {
      api
        .session()
        .then((open) => {
          if (open) start().catch(flash);
        })
        .catch(() => {});
      return;
    }
    catchUpAfterGap();
    // Asked behind the gate, App Lock's state was refused; ask again now.
    refreshAppLock();
  }
  async function syncGate() {
    if (!S.isMobile && !window.Capacitor) return;
    try {
      const st = await api.sessionState();
      if (st?.gated) {
        appLocked = true;
        tryBioGate();
      } else openGate();
    } catch {
      /* the stream's own recovery covers a core that is away */
    }
  }
  async function refreshAppLock() {
    if (!S.isMobile) return;
    try {
      appLockOn = !!(await api.appLock())?.on;
    } catch {
      /* behind the gate or locked: keep what we had */
    }
  }
  // The recents snapshot follows the App Lock pref (withheld while it is on;
  // screenshots stay allowed, see MainActivity.applySecureFlag). The gate itself
  // is a WebView repaint, which lands AFTER the OS has already snapshotted the
  // app for the recents carousel — so without this the last open conversation,
  // decrypted, sat in the task switcher of an app whose whole premise is that
  // it doesn't.
  $effect(() => {
    const on = appLockOn;
    if (on === null) return;
    window.Capacitor?.Plugins?.ConcordCore?.setSecure?.({ secure: on }).catch(() => {});
  });

  // ---- what notifications show (lib/notifprivacy.js) ----
  // JS doors read the module copy; the Android side keeps its own persisted
  // copy because it posts DM notifications while no JavaScript is running.
  $effect(() => {
    const mode = setNotifyMode(S.prefs.notifyShows);
    window.Capacitor?.Plugins?.ConcordCore?.setNotifyPrivacy?.({ mode }).catch(() => {});
  });

  // ---- the call notification follows the call ----
  // Its Mute reads Unmute while muted, whichever control did it, and turning
  // "Keep calls going in the background" off mid-call applies to this call.
  $effect(() => {
    if (!S.voice) return;
    const muted = S.muted;
    const background = keepsCallsInBackground(S.prefs);
    window.Capacitor?.Plugins?.ConcordCore?.updateCallService?.({ muted, background }).catch(() => {});
  });

  // ---- keep the screen awake during a call ----
  // Without this the display times out (typically 30s) with no touch input,
  // which is precisely what a call is; once the WebView is hidden the voice
  // monitor is throttled and the AudioContext can be suspended, so the call
  // degrades exactly when the user stopped touching the phone.
  $effect(() => {
    if (!S.voice || !navigator.wakeLock) return;
    let lock = null;
    let dead = false;
    const acquire = async () => {
      if (dead || document.hidden) return;
      try {
        lock = await navigator.wakeLock.request("screen");
      } catch {
        /* denied, or no permission policy for it — the call still works */
      }
    };
    // The OS drops a wake lock whenever the page hides; re-take it on return.
    const onVis = () => !document.hidden && acquire();
    document.addEventListener("visibilitychange", onVis);
    acquire();
    return () => {
      dead = true;
      document.removeEventListener("visibilitychange", onVis);
      lock?.release?.().catch(() => {});
    };
  });

  // "Stay connected" (Android): run a foreground service so the P2P node keeps
  // receiving messages while the app is backgrounded. Default on; a settings
  // toggle (S.prefs.stayConnected) can turn it off. No-op on web/desktop/iOS.
  function applyStayConnected() {
    const core = window.Capacitor?.Plugins?.ConcordCore;
    if (!core?.startBackground) return;
    if (S.prefs.stayConnected === false) core.stopBackground?.().catch(() => {});
    else core.startBackground().catch(() => {});
  }

  // Whether this build can register for push at all.
  //
  // It has to be asked, not assumed: PushNotifications.register() reaches
  // FirebaseMessaging, which throws a NATIVE exception on a device with no
  // google-services.json — on a background handler thread, where a JS
  // try/catch cannot stop it, so the app dies. This used to be gated on a
  // window.__CONCORD_PUSH global somebody had to remember to set at build
  // time, in a second place, in step with dropping the file in. The Android
  // shell now reports whether Firebase is actually configured, so the gate
  // follows the build instead of a promise about it.
  //
  // Every failure path answers "no", which is exactly today's behaviour: no
  // registration, no crash, and delivery still working over live sockets and
  // mailbox-drain-on-open. __CONCORD_PUSH is still honoured as an explicit
  // override for iOS, whose APNs entitlement has no equivalent to probe.
  // See docs/PUSH.md.
  async function pushConfigured() {
    if (window.__CONCORD_PUSH) return true;
    const core = window.Capacitor?.Plugins?.ConcordCore;
    if (!core?.pushAvailable) return false;
    try {
      return (await core.pushAvailable())?.available === true;
    } catch {
      return false;
    }
  }

  // Acquire the platform push token (FCM on Android, APNs on iOS) and register
  // it with the rendezvous mailbox, so deposits that land while the app is
  // backgrounded trigger a contentless wake.
  async function registerPushToken() {
    if (!(await pushConfigured())) return; // do NOT call register() — see above
    const cap = typeof window !== "undefined" ? window.Capacitor : null;
    const Push = cap?.Plugins?.PushNotifications;
    if (!Push) return;
    try {
      const perm = await Push.requestPermissions();
      if (perm.receive !== "granted") return;
      Push.addListener("registration", (t) => {
        const platform = cap.getPlatform?.() === "ios" ? "apns" : "fcm";
        api.registerPush(platform, t.value).catch(() => {});
      });
      Push.addListener("pushNotificationReceived", () => nudge());
      await Push.register();
    } catch {
      /* no push available — foreground delivery still works */
    }
  }

  // ---- hardware back ----
  //
  // Back has exactly two jobs, in this order: take away whatever is covering
  // the screen, and then walk out of where you are. The first is the layer
  // stack in lib/navstack.svelte.js, which back shares with desktop Escape. The
  // second is the ladder below, and it is deliberately short:
  //
  //   a post inside a forum board  →  the board
  //   a conversation               →  the channel list (the drawer)
  //   the channel list             →  press again to exit
  //
  // What used to be here was thirteen if/else rungs with a latch in the middle,
  // and it could not leave the app at all. Two of the rungs were "close the
  // drawer" and "open the drawer", so back oscillated between them: press,
  // press, press and you were exactly where you started, while a toast promised
  // an exit that never came. The latch (`backRevealedDrawer`) stopped the loop
  // being infinite and made it a four-press cycle instead.
  //
  // The drawer is the fix. It is not an overlay to be popped, it is the phone's
  // channel list — the only screen that shows one — so leaving a conversation
  // reveals it and leaving IT leaves the app. There is no rung that closes it,
  // which is why the sequence can no longer double back on itself: every press
  // moves strictly outwards and the toast's promise is kept.

  // Layers with no component of their own to register from. Each is something
  // that visibly covers or claims the screen and that back should take away
  // before it starts leaving places.
  syncLayer("reply", () => !!S.replyingTo, () => (S.replyingTo = null));
  // A phone edits in the composer (Composer.svelte), and Back cancels it. On a
  // desktop the edit box is in the row and Escape is its own.
  syncLayer("edit", () => S.isMobile && !!S.editing, () => (S.editing = null));
  syncLayer("call-invite", () => !!S.callInvite, () => (S.callInvite = null));
  syncLayer("knock", () => !!S.knocking, () => (S.knocking = ""));
  syncLayer("call-stage", () => S.callStage, () => closeCallStage());
  $effect(() => {
    if (!S.voice && !S.joiningVoice && S.callStage) closeCallStage();
  });

  let exitArmed = $state(0);
  // A call ended because Concord left the screen (background calls off): said
  // once, on the way back in.
  let leftCallNote = false;
  let exitTimer;
  // How many presses this app still has an answer for: one per open layer, one
  // per place left to walk out of, and one for the "press back again" ask. The
  // drawer standing open IS the outermost place, however it was opened.
  //
  // The panel trail counts too, and navDepth() cannot see it: a settings
  // sub-panel REPLACES the dialog it came from rather than stacking on it, so
  // three panels deep is still one layer. Each one on `S.modalStack` is a press
  // the app answers by going back a rung, and Android has to be told so or it
  // takes the gesture for itself and leaves the app from inside Settings.
  const backSteps = $derived(
    navDepth() +
      S.modalStack.length +
      (activeChannelObj?.parent ? 1 : 0) +
      (S.isMobile && S.activeChannelId && !S.drawerOpen ? 1 : 0) +
      1,
  );

  function confirmExit(App) {
    // Double-tap to leave. A single press dropping the user on the launcher
    // mid-conversation is the thing that made back feel dangerous.
    if (Date.now() < exitArmed) {
      // Leaving finishes the activity and the call's WebView with it: a call
      // kept in the background steps aside to the home screen instead.
      if (backAtRoot({ inCall: !!S.voice, background: keepsCallsInBackground(S.prefs) }) === "minimize" && App.minimizeApp) {
        exitArmed = 0;
        App.minimizeApp();
      } else App.exitApp();
      return;
    }
    exitArmed = Date.now() + 2000;
    // Arming hands the NEXT press to the OS (see reportBackDepth): on Android
    // 13+ that is what lets the system draw its own predictive back-to-home
    // animation for the press that actually leaves.
    clearTimeout(exitTimer);
    exitTimer = setTimeout(() => (exitArmed = 0), 2000);
    flash("Press back again to exit");
  }

  function handleBack(App, canGoBack) {
    // Something is covering the screen: take the top one away.
    if (popLayer()) return;
    // Sent here by the Inbox: back is the Inbox, where it was left.
    if (returnToInbox()) return;
    // A forum post is a channel nested under its board; going "back" from one
    // means the board, exactly as ChatHeader's breadcrumb does on desktop.
    // Same fold the card, the breadcrumb and Escape perform, so back out of a
    // post plays the exit rather than snapping the panel away.
    if (activeChannelObj?.parent) {
      closePost();
      return;
    }
    // Out of a conversation and into the list it came from — the single most
    // used back action in every messenger.
    if (S.isMobile && S.activeChannelId && !S.drawerOpen) {
      S.drawerOpen = true;
      return;
    }
    if (canGoBack) return; // let the WebView handle a real history entry
    confirmExit(App);
  }

  // The web build's Back button walks the same steps (lib/webback.js), and on
  // a desktop-sized window one more: back to the conversation you came from.
  const trail = makeTrail();
  let walkingBack = false;
  $effect(() => {
    const id = S.activeChannelId;
    if (walkingBack) {
      walkingBack = false;
      return;
    }
    trail.visit(id);
  });
  function webBackStep() {
    if (popLayer()) return true;
    if (returnToInbox()) return true;
    const step = backStep({
      inPost: !!activeChannelObj?.parent,
      phoneChat: S.isMobile && !!S.activeChannelId && !S.drawerOpen,
      prevChannel: !S.isMobile && trail.previous(),
    });
    if (step === "closePost") closePost();
    else if (step === "toList") S.drawerOpen = true;
    else if (step === "prevChannel") {
      walkingBack = true;
      jumpToChannel(trail.pop()).catch(() => (walkingBack = false));
    }
    return !!step;
  }
  $effect(() => {
    if (!S.ready || typeof window === "undefined" || window.Capacitor || window.go) return;
    return installWebBack(webBackStep);
  });

  // On Capacitor, hook the OS: hardware back walks the stack above, and resuming
  // from the background triggers a fast reconnect + resync (the libp2p sockets
  // die while suspended). No-op on web/desktop.
  //
  // Wired from onMount, NOT from start(): before this ran only after login, so
  // during onboarding back fell through to Capacitor's default and quit the app
  // — including with the full-screen QR scanner open, which registers an overlay
  // closer that nothing was listening to.
  function wireMobileLifecycle() {
    const cap = typeof window !== "undefined" ? window.Capacitor : null;
    const App = cap?.Plugins?.App;
    if (!App) return;
    const core = cap?.Plugins?.ConcordCore;
    // Predictive back (Android 13+): the native side owns an
    // OnBackInvokedCallback whose registration follows reportBackDepth below,
    // and hands each intercepted press back through this event. A shell too old
    // to have it falls back to Capacitor's legacy backButton event, which
    // cannot drive a predictive preview but does still call the same handler.
    if (core?.setBackDepth) core.addListener?.("backPressed", () => handleBack(App, false));
    else App.addListener("backButton", ({ canGoBack }) => handleBack(App, canGoBack));
    App.addListener("resume", () => {
      nudge();
      if (leftCallNote) {
        leftCallNote = false;
        flash(LEFT_CALL_NOTE);
      }
      // The core closed its gate when the phone left the app; the event may
      // not have reached a page the phone had frozen. A gate already up (the
      // shell's cover, or a page loaded behind it) is checked too: it comes
      // down only on the core's word.
      if (S.ready || appLocked) syncGate();
    });
    // The shell, the moment Concord leaves the screen with App Lock on: cover
    // now, before the core's gate has closed (it may be busy, or stuck, under
    // its lock). No fingerprint prompt from the background; resume asks.
    core?.addListener?.("gateCover", () => {
      appLocked = true;
    });
    // The gate moving, from the core. Settings changing App Lock, from the
    // privacy modal.
    onCoreEvent("applock", (e) => {
      if (e?.gated) appLocked = true;
      else openGate();
    });
    window.addEventListener("concord:applock", (e) => {
      appLockOn = !!e?.detail?.on;
    });
    // The ongoing-call notification's "Hang up" action, relayed by the native
    // call service. Same teardown as any in-app leave.
    // "left": Concord left the screen with background calls off (the shell
    // has already stopped the mic service); said on the way back in.
    cap?.Plugins?.ConcordCore?.addListener?.("hangup", (e) => {
      if (e?.reason === "left" && S.voice) leftCallNote = true;
      leaveVoice();
    });
    // The notification's Mute, and its tap, which opens the call.
    cap?.Plugins?.ConcordCore?.addListener?.("callmute", () => S.voice && toggleMicMute());
    cap?.Plugins?.ConcordCore?.addListener?.("opencall", () => S.voice && openCallStage());
    cap?.Plugins?.ConcordCore?.addListener?.("answercall", (e) => {
      if (typeof e?.channelId === "string" && e.channelId) shellAnswer = { ch: e.channelId, at: Number(e.at) };
    });
    cap?.Plugins?.ConcordCore?.addListener?.("declinedcall", (e) => {
      const ch = e?.channelId;
      if (typeof ch === "string" && S.calls?.[ch]?.phase === "incoming") declineCall(ch);
    });
    // A fresh page holds no call. A mic service still up from the page before
    // it (a reload, a renderer that died) announces a call nobody is on.
    // The core may still be in that call's room (the page joins with no
    // client id on the phone, so nothing reaps it): it leaves too.
    if (!S.voice) {
      cap?.Plugins?.ConcordCore?.stopCallService?.().catch(() => {});
      cap?.Plugins?.ConcordCore?.leaveAllVoice?.().catch(() => {});
    }
    // Text, pictures and videos shared from another app (the OS share
    // sheet). The native side retains the event across a cold start, so this
    // listener catches both warm and cold shares once it's attached in onMount.
    cap?.Plugins?.ConcordCore?.addListener?.("shareIn", (ev) => handleShareEvent(ev));
  }

  // Shares held for a tap when the page before this one went (the app was
  // closed, or the system stopped it): their chips again while Android still
  // lets them be read, and one line for those it no longer does. Asked once,
  // when the account on this device is known: the native side keeps whose
  // tray each chip was in and drops another account's (an unlink or erase
  // it did not hear about), unread and unnamed.
  let heldAsked = false;
  $effect(() => {
    const account = S.identity?.fingerprint;
    if (!account || heldAsked) return;
    const core = typeof window !== "undefined" ? window.Capacitor?.Plugins?.ConcordCore : null;
    if (!core?.heldShares) return;
    heldAsked = true;
    core
      .heldShares({ account })
      .then((r) => {
        const back = heldBack(r, seenDeferred);
        if (back.files.length) handleShareEvent({ files: back.files });
        if (back.expired.length) expiredShares = expiredNote(back.expired);
      })
      .catch(() => {});
  });

  // ---- the insets, asked for rather than waited on ----
  //
  // The native side PUSHES --sa-top/--sa-bottom/--kb onto the document whenever
  // the window's insets change (MainActivity.pushInsets). On a Galaxy S24
  // the header still sat against the status bar, which means that on some
  // devices the push does not land, or does not land in time, or lands on a
  // document that was then replaced. This is the other direction: the page
  // asks (ConcordCore.insets), on mount, once more a moment later in case the
  // first answer came before the WebView was attached, on every orientation
  // change, and on resume — and applies the answer itself through the same
  // properties the push writes. A value of 0 is never applied over a real one:
  // the CSS floor (app.css, --sa-floor-top) stays under both paths.
  function applyNativeInsets(r) {
    if (!r || typeof r.top !== "number") return;
    const px = (n) => `${Math.max(0, Math.round(n))}px`;
    // The same per-document log the push writes (Settings › Connection →
    // Stats reads it), tagged, so a phone we cannot hold can still say which
    // of the two paths answered and what it said.
    try {
      const L = (window.__saLog = window.__saLog || []);
      L.push({ t: Date.now(), src: "pull", top: r.top, floor: r.floor, attached: r.attached !== false });
      if (L.length > 40) L.shift();
    } catch {
      /* diagnostics only */
    }
    if (r.attached !== false) {
      // Through the one writer (lib/kbinset.js), like the push.
      insets.set({
        "--sa-top": px(r.top),
        "--sa-bottom": px(r.bottom || 0),
        "--sa-left": px(r.left || 0),
        "--sa-right": px(r.right || 0),
        "--kb": px(r.kb || 0),
      });
    }
    if (r.floor > 0) insets.set({ "--sa-bars-top": px(r.floor), "--sa-floor-top": px(r.floor) });
  }
  function pullInsets() {
    const core = window.Capacitor?.Plugins?.ConcordCore;
    if (!core?.insets) return;
    const ask = () => core.insets().then(applyNativeInsets).catch(() => {});
    ask();
    setTimeout(ask, 400);
    setTimeout(ask, 1500);
    window.addEventListener("orientationchange", () => {
      ask();
      setTimeout(ask, 300);
    });
    window.Capacitor?.Plugins?.App?.addListener?.("resume", ask);
    // A text field took focus, so the keyboard is coming: ask once its slide
    // is done, in case the push for it never landed (lib/kbinset.js). A
    // composer left under the keyboard was that miss (0.69.37, Android).
    // And when it leaves, so the keyboard's room is given back.
    const askAfterSlide = (e) => {
      const t = e.target;
      if (!(t instanceof HTMLTextAreaElement || (t instanceof HTMLInputElement && t.type !== "checkbox" && t.type !== "radio"))) return;
      setTimeout(ask, 450);
      setTimeout(ask, 1100);
    };
    document.addEventListener("focusin", askAfterSlide);
    document.addEventListener("focusout", askAfterSlide);
  }

  // ---- how much back the web side wants ----
  //
  // The number is not the layer count: it is "how many more presses does this
  // app have an answer for", and the only distinction the OS cares about is
  // zero versus not. At zero the native callback unregisters and Android owns
  // the gesture — which is what draws the predictive back-to-home preview and
  // performs a real task exit, neither of which a WebView can fake.
  //
  // That is also why arming the exit toast counts as zero. The press that
  // actually leaves is the system's, animation and all; ours is only the one
  // that asks first.
  $effect(() => {
    const core = window.Capacitor?.Plugins?.ConcordCore;
    if (!core?.setBackDepth) return;
    const armed = Date.now() < exitArmed;
    core.setBackDepth({ depth: armed ? 0 : backSteps }).catch(() => {});
  });

  // ---- share-sheet intake (Android) ----
  // Into the ACTIVE conversation's composer: text/links into the draft,
  // pictures and videos as staged attachments (lib/sharein.js has the route).
  // A conversation picker is a follow-up.
  let pendingShareText = "";
  let shareRetries = 0;
  // Shared pictures/videos waiting for a composer to stage them into: a cold
  // share arrives before login, and a share onto a forum board or an empty
  // guild has no composer until the user opens a conversation. The effect
  // below stages them the moment one exists.
  let pendingShareFiles = $state([]);
  let shareStaging = false;
  // Tokens of shares held for a tap that this page has taken (ShareIntake):
  // one taken as the page loads can arrive both as a share and in the
  // answer to heldShares, and gets one chip.
  const seenDeferred = new Set();
  // Shares held for a tap that did not outlive the process (expiredNote):
  // said once, where their chips would have been, when a conversation is
  // open and has stayed open a moment. A toast raised while the app is
  // still landing on its first conversation goes with the move.
  let expiredShares = $state("");
  $effect(() => {
    if (!expiredShares || !S.ready || !S.activeChannelId || !composer) return;
    const note = expiredShares;
    const t = setTimeout(() => {
      flash(note, "error");
      expiredShares = "";
    }, 800);
    return () => clearTimeout(t);
  });
  const shareCore = () => window.Capacitor?.Plugins?.ConcordCore;
  function releaseShared(paths) {
    if (paths.length) shareCore()?.releaseShared?.({ paths }).catch(() => {});
  }
  function shareWhere() {
    const g = activeGuild();
    return g?.kind === "dm" ? g.name || "the conversation" : `#${activeChannel()?.name || "channel"}`;
  }
  function handleShareEvent(ev) {
    const share = parseShare(ev);
    share.files = share.files.filter((f) => !f.deferred || !seenDeferred.has(f.deferred));
    for (const f of share.files) if (f.deferred) seenDeferred.add(f.deferred);
    const note = skippedNote(share.skipped);
    if (note) flash(note, "error");
    releaseShared(share.skipped.filter((x) => x.path).map((x) => x.path));
    // Refused after the native side staged it in the core: dropped there too.
    for (const x of share.skipped) if (x.staged) api.discardStagedFile(x.staged).catch(() => {});
    if (share.files.length) {
      pendingShareFiles = [...pendingShareFiles, ...share.files];
      // Still waiting a few seconds on: say where they will go, not nothing.
      setTimeout(() => {
        if (S.ready && pendingShareFiles.length) flash("Open a conversation to attach what you shared", "error");
      }, 4000);
    }
    handleShareIn(share.text);
  }
  $effect(() => {
    if (!pendingShareFiles.length || !S.ready || !S.activeChannelId || !composer) return;
    queueMicrotask(stageSharedFiles);
  });
  async function stageSharedFiles() {
    if (shareStaging || !composer || !pendingShareFiles.length) return;
    shareStaging = true;
    const batch = pendingShareFiles;
    pendingShareFiles = [];
    // A Send pressed before all of them are in the tray waits, so what was
    // shared together goes together.
    const release = composer.holdSend();
    let staged = 0;
    const waiting = [];
    // Chips that went back to a conversation other than the open one.
    const away = [];
    try {
      for (const f of batch) {
        // Over 25 MB: already streamed into the core by the native side,
        // held in the tray as it is (Composer.attachStaged).
        if (f.staged) {
          const held = composer?.attachStaged(f);
          if (held === true) staged++;
          else api.discardStagedFile(f.staged).catch(() => {});
          continue;
        }
        // Over what may be sealed with no tap: a chip that reads it in on
        // the person's tap (Composer.attachDeferred, ShareIntake).
        if (f.deferred) {
          const take = (token) => shareCore()?.takeDeferredShare({ token });
          const drop = (token) => shareCore()?.dropDeferredShare?.({ token }).catch(() => {});
          const place = (token, channel) => shareCore()?.placeDeferredShare?.({ token, channel, account: S.identity?.fingerprint || "" }).catch(() => {});
          // Restored after a restart: back into the conversation it was in,
          // not whichever one is open now (sharein.chipHome).
          const home = chipHome(f, S.activeChannelId, S.guilds);
          if (composer?.attachDeferred(f, take, drop, home.channel, place) === true) {
            staged++;
            if (home.away) away.push({ f, where: home.where });
            else waiting.push(f);
          }
          continue;
        }
        try {
          const res = await fetch(fileSrc(f.path, window.Capacitor));
          if (!res.ok) throw new Error(`share copy ${res.status}`);
          const blob = await res.blob();
          composer?.attachFile(new File([blob], f.name, { type: f.type }));
          staged++;
        } catch {
          /* counted below */
        }
      }
    } finally {
      releaseShared(batch.filter((f) => f.path).map((f) => f.path));
      shareStaging = false;
      release(staged === batch.length);
    }
    if (staged < batch.length) {
      flash(skippedNote(Array(batch.length - staged).fill({ reason: "unreadable" })), "error");
    }
    // Said whatever else is said: a chip put back out of sight is otherwise
    // found only by chance.
    if (away.length) {
      setTimeout(() => flash(away.length === 1 ? `${away[0].f.name} is waiting in ${away[0].where || "the conversation it was shared to"}` : `${away.length} shared files are waiting in the conversations they were shared to`, "info"), staged > away.length ? 2500 : 0);
    }
    if (staged === away.length) {
      /* said above */
    } else if (waiting.length) flash(waiting.length === 1 ? deferredLine({ name: waiting[0].name, bytes: waiting[0].size }) : `${waiting.length} large files: tap each to attach`, "info");
    else if (staged) flash(`Attached to ${shareWhere()} — add a message or send`, "success");
    if (pendingShareFiles.length) stageSharedFiles();
  }
  function handleShareIn(text) {
    const t = (text || "").trim();
    if (!t) return;
    // A cold share arrives before login/guilds; start() drains this stash.
    if (!S.ready || !S.activeChannelId) {
      pendingShareText = t;
      return;
    }
    shareRetries = 0;
    insertShare(t);
  }
  function insertShare(text) {
    // The composer owns its draft privately (per-channel, localStorage-backed
    // only on switch), so reach it the way a paste does — through the textarea,
    // whose input event feeds bind:value, the autosize AND the draft save.
    const el = document.querySelector("textarea.draft");
    if (!el) {
      // Mounts a beat after login / channel selection — or never, on a forum
      // board. Try briefly, then tell the user instead of losing their share.
      if (shareRetries++ < 12) {
        setTimeout(() => insertShare(text), 250);
      } else {
        flash("Open a conversation to share into it", "error");
      }
      return;
    }
    el.value = el.value ? `${el.value.replace(/\s+$/, "")}\n${text}` : text;
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.focus();
    flash(`Shared into ${shareWhere()}`, "success");
  }

  // ---- voice lifecycle (owns the mesh; state lives in S) ----

  let joining = false;
  // "Hide my IP" is a promise we can only keep when the rendezvous is running
  // TURN. Say so once per session if they asked for it and we cannot — not on
  // every join, and never as if the mesh itself were down.
  let hidIpNotice = false;
  // take: move a call another page of this node holds to this one ("Take it
  // here" on the card that says it is in a call on another device).
  async function joinVoice(channelId = S.activeChannelId, admitted = false, take = false) {
    if (!channelId || joining) return; // re-entrancy guard: no orphan meshes
    // A 1:1 the other person left: the call would ring nobody.
    const left = S.guilds.find((x) => x.kind === "dm" && x.dmLeft && x.channels?.some((c) => c.id === channelId));
    if (left) {
      flash(`${left.name} left this conversation`, "info");
      return;
    }
    // One of our other devices is in this call: joining here moves it here.
    const handOff = !!callOnOwnDevice(channelId);
    // Before anything else — before leaving the call we are in, before knocking
    // on a locked one: is there a peer connection to be had at all? On the
    // Linux desktop build the answer can be no — WebKitGTK exposes no
    // RTCPeerConnection when the system's GStreamer WebRTC elements are absent
    // — and joining then produces a call in which nobody can hear anybody and
    // nothing says why. This is the one failure that is NOT worth entering the
    // room for: a mic-less join still lets you listen, and this one does not.
    // The same holds for an engine with no audio sink to play the room
    // through: it would crash on the first peer's audio element.
    if (!(await mediaReady()) && media.inline !== false) {
      flash("Concord isn't responding — trying to reconnect", "error");
      return;
    }
    if (!canCarryACall()) {
      hapticNotify("ERROR");
      flash(noCallReason(), "error");
      S.joiningVoice = "";
      return;
    }
    if (S.voice) {
      const inThisRoom = S.voice.channelId === channelId;
      await leaveVoice();
      // Re-clicking the room you're already in toggles you out (no need to hunt
      // for the disconnect button). Clicking a different one switches rooms.
      if (inThisRoom) return;
    }
    // Another window of this same node is already in a call. Joining from here
    // too made the two windows take the node's one connection from each other
    // every few seconds, and closing either pulled the node out under the
    // other. One window holds the call; this one says where it is.
    const heldElsewhere = take ? "" : await api.voiceHeldElsewhere().catch(() => "");
    if (heldElsewhere) {
      flash(
        heldElsewhere === channelId
          ? "You're already in this call in another window"
          : "You're in a call in another window — leave it there first",
        "info",
      );
      return;
    }
    // A lock on an EMPTY call can only be stale — the one person who could
    // admit us would have to be inside. Rather than knock at a door with nobody
    // behind it, drop the lock and walk in. (forgetLock also covers the roster
    // going empty; this is the last-line check at the moment it matters.)
    if (!Object.keys(own(S.voiceRosters, channelId) || {}).length) forgetLock(channelId);
    // Locked call: don't barge in — knock and wait to be admitted (unless we're
    // arriving BECAUSE we were just admitted). Someone already in the call
    // approves, which flips admittedJoin and re-calls us with admitted=true.
    // …unless we are ALREADY on this room's admitted set, which is what leaving
    // and coming back looks like. The lock now survives our own leave (it has
    // to, or leave-and-rejoin is a walk-in), so without this the person who was
    // let in five minutes ago would have to knock again every time they stepped
    // out — and so would the person who set the lock. Everyone inside holds the
    // same set, so they will wave us through; this only stops us knocking at a
    // door that is open for us.
    if (!admitted && isCallLocked(channelId) && !isAdmitted(channelId, S.identity.fingerprint)) {
      S.knocking = channelId;
      api.signalCall(channelId, "knock").catch(() => {});
      // No flash here: the knock-wait pill says the same thing persistently,
      // and the toast used to land right on top of it.
      return;
    }
    joining = true;
    // A peek at this room ends before the join: nothing of it is reused, and
    // the microphone travels only on the mesh (lib/peekroom.js).
    peekBeforeJoin(channelId);
    // Kill the incoming-call ring the instant we commit to joining — otherwise
    // it keeps brringing through the mic prompt + mesh setup (seconds) until
    // S.voice is finally set, which is the "we're both on the call but it's
    // still ringing" cringe. incomingCall() skips S.joiningVoice.
    S.joiningVoice = channelId;
    // A one-to-one call on a phone opens on its call screen: the person being
    // called (or the one who called), large, with the controls under them —
    // not a banner over the conversation. A room is still joined in place.
    if (S.isMobile && isDMChannel(channelId)) openCallStage();

    // IP privacy. Fetch ICE config (STUN + optional TURN) up front. We
    // force-relay — hiding our IP from the call's peers — when either:
    //   • this is a MEETING (guests join meetings from public links; a stranger
    //     must never learn the host's IP, and forcing relay on both ends is what
    //     makes that mutual — the guest page already relays), or
    //   • the user turned on "Hide my IP on calls" globally.
    // If no TURN is available we fall back to a normal call (can't hide, but
    // still connects) rather than failing.
    //
    // A connected rendezvous is not a media relay. The rendezvous is how
    // peers find each other (libp2p); hiding a call IP needs TURN on that
    // same host, which is optional and off unless the operator set it up.
    // Meetings already warn at share time, and the guest page does too, so a
    // join does not toast "no relay" — that phrase was read as the mesh
    // being down. The only remaining promise we might break is "Hide my IP".
    // Resolve the guild that OWNS this channel, not the one that happens to be
    // active — admitting to a locked meeting (the knock→admit path) joins without
    // navigating, so keying off S.activeGuildId could miss the "meeting" kind and
    // skip the forced IP-hiding relay. IP privacy must follow the channel.
    const kind =
      S.guilds.find((g) => g.channels?.some((c) => c.id === channelId))?.kind ??
      S.guilds.find((g) => g.id === S.activeGuildId)?.kind;
    const noThirdParty = S.prefs.noThirdPartyIce !== false;
    let iceServers = callIce(null, { noThirdParty });
    let forceRelay = false;
    let peerRelayOnly = false;
    let iceStatus = "unreachable"; // the core itself not answering reads the same
    try {
      const cfg = await api.callIceServers();
      iceServers = callIce(cfg?.iceServers, { noThirdParty });
      iceStatus = cfg?.status || (cfg?.iceServers?.length ? "ok" : "not-offered");
      // The browser suite's relay-only mode, set in the core's environment by
      // the e2e harness alone (internal/app/ice.go): no server but the member
      // relay, no candidate that is not relayed.
      peerRelayOnly = cfg?.peerRelayOnly === true;
      const wantRelay = kind === "meeting" || S.prefs.hideCallIp === true;
      // A relay that is there but busy is still a relay: a call that must hide
      // its address stays relay-only and waits for a credential (the refresh
      // in lib/voice.js asks again) rather than going direct.
      const relayBusy = cfg?.relayBusy === true;
      forceRelay = wantRelay && (cfg?.relayAvailable === true || relayBusy);
      if (wantRelay && relayBusy) {
        flash("The call relay is busy for a moment. Your IP stays hidden; the call connects when it frees up.", "info");
      } else if (S.prefs.hideCallIp === true && !cfg?.relayAvailable && !hidIpNotice) {
        hidIpNotice = true;
        flash(
          "Can't hide your IP — this rendezvous isn't running a media relay. The call still connects.",
          "info",
        );
      }
    } catch {
      // stay on the default (no relay, and no server at all unless the user allowed the public one)
    }
    if (peerRelayOnly) {
      iceServers = [];
      forceRelay = true;
    }
    // No STUN server and no relay: said now, as an error, and kept for the
    // call's own "couldn't connect" line (VoicePanel), so nobody watches
    // "connecting" without knowing it has nothing to connect through.
    S.callNoServers = peerRelayOnly ? "" : noServersWarning(iceServers, iceStatus);
    if (S.callNoServers) {
      flash(S.callNoServers, "error");
      callLogSend("error", { call: channelId, reason: `ice-none-${iceStatus}` });
    }

    callLogSend("call.start", { call: channelId, policy: forceRelay ? "relay" : "all" });
    const mesh = new VoiceMesh({
      selfPeerId: S.identity.peerId,
      channelId,
      iceServers,
      // The same servers asked for again while the call is up: the
      // rendezvous relay's credentials must begin within five minutes, and a
      // call outlives that (lib/voice.js, ICE_REFRESH_MS).
      refreshIce: peerRelayOnly
        ? null
        : async () => {
            const cfg = await api.callIceServers();
            return cfg?.status === "ok" ? callIce(cfg.iceServers, { noThirdParty }) : null;
          },
      forceRelay,
      // A member's own desktop relay for each connection, when one serves:
      // what connects a phone behind carrier NAT (internal/mediarelay). Not a
      // third-party server: it is one of the two people in the call.
      relayFor: (peerId) => api.callRelayFor(channelId, peerId),
      // The local call log (internal/calllog): kinds and timings, never addresses.
      callLog: callLogSend,
      // This device's chosen hardware + audio knobs (Voice & Video settings).
      devices: {
        mic: S.prefs.micId,
        speaker: S.prefs.speakerId,
        camera: S.prefs.cameraId,
        shareAudio: S.prefs.shareAudioId,
      },
      audio: {
        output: S.prefs.outputVolume,
        gain: S.prefs.micGain,
        gate: S.prefs.micGate,
        nr: S.prefs.micNr,
        pushToTalk: S.prefs.pushToTalk,
        bitrate: S.prefs.voiceBitrate,
        echoCancel: S.prefs.echoCancel,
        noiseSuppress: S.prefs.noiseSuppress,
        autoGain: S.prefs.autoGain,
      },
      relay: api.relaySignal,
      onRoster: (ids) => {
        S.voiceMeshIds = ids;
        refreshParticipants();
      },
      onSpeaking: (keys) => {
        S.voiceSpeaking = keys;
        // Whoever peeks at our share sees who is talking: booleans, never
        // sound (lib/peekroom.js).
        peekSpeaking(keys);
      },
      // Our upload or encoder struggling: peeks give way to the call.
      onLimited: (limited) => peekLimited(limited),
      // How each connection is really doing, per peer. The stage renders it;
      // without it a deadlocked call and a working one look identical.
      onPeerStatus: (peerId, st) => {
        const was = connectedPeers();
        S.voicePeerStatus = { ...S.voicePeerStatus, [peerId]: st };
        // A second device of somebody's is shown once it connects.
        refreshParticipants();
        // A connection is what answers a DM call (lib/callflow.js), and the
        // count of them is what this node's heartbeat tells our other devices.
        notePeerStatus(peerId, st);
        if (connectedPeers() !== was) api.voiceBeat(connectedPeers()).catch(() => {});
      },
      onVideo: (key, stream, meta) => setVideoStream(key, stream, meta),
      onWatcher: (peerId) => {
        const fpr = own(S.voicePeerFpr, peerId);
        flash(`${fpr ? nameFor(fpr) : "Someone"} is watching your screen`, "info");
      },
      onVideoState: (kind, on, info) => {
        // If a source stopped via the browser's own chrome (not our button),
        // update the flag and drop our local preview tile too.
        if (kind === "screen") {
          S.sharing = on;
          // Silence on the other end is the kind of thing you only find out
          // about ten minutes in, so say which way it went.
          if (on && info) {
            flash(
              info.audio
                ? "Sharing your screen, with sound"
                : "Sharing your screen — no sound: your system didn't offer it. Settings › Voice & Video can capture it from an input instead.",
              info.audio ? "success" : "info",
            );
          }
          if (!on) setVideoStream("self:screen", null);
        } else {
          S.cameraOn = on;
          if (!on) setVideoStream("self:camera", null);
        }
        // What we share for peeks, and an end to peeks of a source that stopped.
        peekSourceChanged(kind, on);
      },
    });
    // A microphone is not a condition of entry. mesh.start() no longer throws
    // for a mic it could not open — it records why and comes up listen-only —
    // so the only thing left to do here is say so, once, and let the room have
    // its guest. Refusing the join was the wrong shape of answer to "your mic
    // is broken": people join calls to LISTEN constantly, and being locked out
    // of a meeting because a headset is unplugged is a worse failure than being
    // in it without a voice.
    mesh.onMicState = (why) => (S.micError = why || "");
    await mesh.start();
    S.micError = mesh.micError || "";
    if (S.micError) {
      hapticNotify("ERROR");
      flash(micReason(S.micError), "error");
    }
    try {
      await api.joinVoice(channelId, take);
    } catch (err) {
      // Presence never broadcast — don't leave a phantom "in call" with a live
      // mesh (open mic, peer connections) that leaveVoice can't fully undo.
      mesh.stop();
      hapticNotify("ERROR");
      // Another page of this node answered first (two pages, one ring); or
      // "Take it here" on a card whose call has since ended, which the core
      // refuses rather than placing a new call — the card goes with it.
      if (err?.code === "call-gone") refreshSeats();
      flash(
        err?.code === "held-elsewhere"
          ? "You're already in this call in another window"
          : err?.code === "call-gone"
            ? "That call has ended"
            : err,
      );
      joining = false;
      S.joiningVoice = "";
      return;
    }
    S.voice = { mesh, channelId };
    S.joiningVoice = "";
    // The call follows the hardware: a headset plugged in takes it over (with
    // an Undo), a picked device that returns is picked again, and "Default"
    // means the OS default as it is now (lib/audiodevices.js).
    deviceFollow?.stop();
    deviceFollow = followDevices(mesh, {
      prefs: () => ({ mic: S.prefs.micId || "", speaker: S.prefs.speakerId || "" }),
      notify: (text, undo) => flash(text, "info", { label: "Undo", run: undo }),
    });
    syncPeekState();
    // We are inside. Everyone already in the room goes on the admitted set, and
    // the door is not ours to hold for a few seconds yet — see noteCallJoined.
    noteCallJoined(channelId);
    // Everyone the roster already shows, connected to now rather than at
    // their next heartbeat.
    meetRoster(channelId);
    // A DM call's clock starts when somebody answers, not when we start
    // ringing them — the machine starts it. Everything else is answered by
    // walking in.
    const dmPhase = joinedDMCall(channelId);
    // Answered into a room the caller had just left: the machine has already
    // said so and asked for the leave (S.callEnd).
    if (dmPhase === "gone") return;
    if (!dmPhase) startCallClock();
    // Android: a microphone-type foreground service for the call's duration —
    // without it, Android 14+ cuts the mic the moment the app leaves the
    // screen, and the room hears you silently drop.
    window.Capacitor?.Plugins?.ConcordCore?.startCallService?.({ background: keepsCallsInBackground(S.prefs) }).catch(() => {});
    playVoiceJoin();
    publishVoiceState();
    haptic("medium"); // the phone is usually at the ear by now — say it connected
    if (handOff) takeOverWhenConnected(channelId);
    // No toast. The call dock (the call strip on a phone) appears in the same
    // frame saying "Calling…" or "Voice connected", and a toast beside it was
    // the same news twice. Failures still toast, above.
    joining = false;
  }

  // A switch checks TAKE_CHECK_MS after its ask whether the other device is
  // still heard in the room more than TAKE_GRACE_MS after it (heartbeats are
  // three seconds apart).
  const TAKE_CHECK_MS = 9000;
  const TAKE_GRACE_MS = 4000;

  // takeOverWhenConnected asks our other device to leave a call this page has
  // just joined, once this page is connected to someone in it (or at once in a
  // room with nobody else, or after ten seconds): the call moves without a
  // moment where nobody of ours is in it. Until then the others show and hear
  // only the device they already had (lib/callflow.js oneDevicePerPerson).
  async function takeOverWhenConnected(ch) {
    const self = S.identity?.fingerprint;
    const until = Date.now() + 10000;
    while (S.voice?.channelId === ch && Date.now() < until) {
      const room = own(S.voiceRosters, ch) || {};
      const others = Object.values(room).some((e) => e.fingerprint && e.fingerprint !== self);
      if (!others || connectedPeers() > 0) break;
      await new Promise((r) => setTimeout(r, 250));
    }
    if (S.voice?.channelId !== ch) return;
    const askedAt = Date.now();
    const asked = await api.takeCall(ch).then(
      () => true,
      () => false,
    );
    // The other device should be gone within a heartbeat or two. Still heard
    // well after the ask, it did not take it: its clock is too far off ours
    // for the request to count, or the request never reached it. Say so,
    // rather than leaving the person in the call twice without knowing.
    await new Promise((r) => setTimeout(r, TAKE_CHECK_MS));
    if (S.voice?.channelId !== ch) return;
    const pid = lingeringOwnDevice(own(S.voiceRosters, ch) || {}, self, S.identity?.peerId, askedAt, TAKE_GRACE_MS);
    if (!asked || pid) {
      if (pid && own(S.ownDeviceNames, pid) === undefined) await loadOwnDeviceNames(true);
      const name = (pid && own(S.ownDeviceNames, pid)) || "your other device";
      flash(`Couldn't move the call from ${name} — hang up there`, "error");
    }
  }

  // callMovedAway: another device of this account took this page's call. The
  // call is not over, so nothing is recorded and nothing chimes; the goodbye
  // says "moved", which the others read as the person stepping across, not out.
  async function callMovedAway(ch, by) {
    if (S.voice?.channelId !== ch) return;
    closeCallStage();
    window.Capacitor?.Plugins?.ConcordCore?.stopCallService?.().catch(() => {});
    window.Capacitor?.Plugins?.CallAudio?.reset?.().catch(() => {});
    dropMesh(ch);
    await api.leaveVoice(ch, "moved").catch(() => {});
    if (by && own(S.ownDeviceNames, by) === undefined) await loadOwnDeviceNames(true);
    const name = own(S.ownDeviceNames, by);
    flash(name ? `Your call moved to ${name}` : "Your call moved to your other device", "info");
  }

  async function leaveVoice() {
    if (!S.voice) return;
    closeCallStage();
    const ch = S.voice.channelId;
    // Before anything is torn down: what this hang-up means for a DM call
    // (a missed-call line if it never connected, our "Call ended" record).
    leavingDMCall(ch);
    // The call is over — release the microphone foreground service first so
    // the ongoing-call notification never outlives the call it announces.
    window.Capacitor?.Plugins?.ConcordCore?.stopCallService?.().catch(() => {});
    // Hand the audio route back to the OS: MODE_IN_COMMUNICATION (and the
    // earpiece proximity lock) outliving the call would mute media playback
    // and blank the screen in-pocket. Every leave path funnels through here,
    // so this is the single place the route is cleared. The setRoute/getRoute
    // half of the contract lives in lib/devices.js; reset is call-teardown
    // only, hence the direct runtime-global reach (no-op off Android).
    window.Capacitor?.Plugins?.CallAudio?.reset?.().catch(() => {});
    // If we locked the call, unlock it as we leave, and clear knock bookkeeping.
    if (isCallLocked(ch)) api.signalCall(ch, "unlock").catch(() => {});
    dropMesh(ch);
    playVoiceLeave();
    haptic("medium");
    await api.leaveVoice(ch);
  }

  // dropMesh takes the call off this page: the mesh, the microphone and every
  // piece of call state. What it means for the room is the caller's business.
  let deviceFollow = null;
  function dropMesh(ch) {
    deviceFollow?.stop();
    deviceFollow = null;
    clearCallState(ch);
    peekCallEnded();
    S.voice.mesh.stop();
    S.voice = null;
    stopCallClock();
    S.voiceParticipants = [];
    S.voiceMeshIds = [];
    S.voiceStates = {};
    S.voiceSpeaking = [];
    S.voicePeerFpr = {};
    S.voicePeerStatus = {};
    S.muted = false;
    S.micError = "";
    S.micRetrying = false;
    S.deafened = false;
    S.talking = false;
    S.peerVolumes = {};
    S.sharing = false;
    S.cameraOn = false;
    clearVideoStreams();
  }

  // standDown: this page no longer holds its call. Another page of this node
  // took it ("Take it here"), or this page was frozen long enough that the
  // core gave the call up. Not leaveVoice: there is no goodbye to send — the
  // node is in the call for the other page, or has already left — and the
  // call's record belongs to whichever page ends it.
  function standDown(ch) {
    if (S.voice?.channelId !== ch) return;
    closeCallStage();
    dropMesh(ch);
    callEvent(ch, { type: "reset" });
    // Which it was, from the core's table: the beat's answer can land before
    // the seat event that says another page took the call.
    api
      .voiceSeats()
      .then((v) => v?.seats)
      .catch(() => S.voiceSeats)
      .then((seats) => flash(standDownMessage(seats, ch, seatID()), "info"));
  }

  // seatLost: the core says this page does not hold its call. If another page
  // of this node has it, this one stands down. If nobody has it, the node left
  // the room without us (it was restarted, or this page was quiet too long)
  // and the page, which still has the call on screen, takes the node back in.
  let retaking = "";
  async function seatLost(ch) {
    if (S.voice?.channelId !== ch || retaking === ch) return;
    retaking = ch;
    try {
      const seats = await api
        .voiceSeats()
        .then((v) => v?.seats)
        .catch(() => S.voiceSeats);
      if (S.voice?.channelId !== ch) return;
      const holder = seats?.[ch];
      if (holder && holder !== seatID()) return standDown(ch);
      if (holder === seatID()) return;
      await api.joinVoice(ch);
    } catch (e) {
      if (e?.code === "held-elsewhere") standDown(ch);
    } finally {
      retaking = "";
    }
  }

  // Move the call another device of this account is in to this one.
  async function switchCallHere(ch) {
    await jumpToChannel(ch);
    await joinVoice(ch);
  }

  // Take the call another page of this node holds.
  async function takeCallHere(ch) {
    await jumpToChannel(ch);
    await joinVoice(ch, false, true);
  }

  async function toggleScreenShare() {
    if (!S.voice) return;
    const stream = await S.voice.mesh.toggleVideo("screen");
    setVideoStream("self:screen", stream, { self: true, kind: "screen" });
  }

  async function toggleCamera() {
    if (!S.voice) return;
    const stream = await S.voice.mesh.toggleVideo("camera");
    setVideoStream("self:camera", stream, { self: true, kind: "camera" });
  }

  // ---- modal handlers ----

  // Creating a guild used to close the dialog and leave you exactly where you
  // were: the only evidence anything had happened was a new two-letter pill in
  // the far-left rail. The whole point of the action was to go there, so it
  // goes there — the same move createChannel already makes.
  async function createGuild(opts) {
    // ModalCreate hands the guild path an object and the category/rename paths
    // a bare string; both still land here through onSubmit.
    const { name, icon, description, template } =
      typeof opts === "string" ? { name: opts } : opts || {};
    if (!name?.trim()) return;
    let g;
    try {
      g = await api.createGuild(name.trim());
    } catch (err) {
      flash(err);
      return;
    }
    S.modal = null;
    // The identity, then the rooms. Both are best-effort on purpose: the guild
    // EXISTS the moment CreateGuild returns, and failing to land an icon must
    // not read as a failure to create.
    if (icon || description) {
      try {
        await api.setGuildProfile(g.id, name.trim(), icon || "", "", description || "");
      } catch (err) {
        flash(err);
      }
    }
    const made = await scaffoldTemplate(api, g.id, template, flash);
    await refreshGuilds();
    armGuildSetup(g.id);
    // The record is in the account store, which nothing watches: say it
    // changed, or a card already drawn for this guild (the core may have
    // made it active before this line) stays unarmed until something else
    // moves, and the first screen after Create offers nothing.
    S.setupRev++;
    await selectGuild(g.id);
    flash(made ? `${name.trim()} is ready — ${made}` : `${name.trim()} created`, "success");
  }

  async function createChannel({ name, type, view, category, topic }) {
    if (!name?.trim() || !S.activeGuildId) return;
    let made;
    try {
      made = await api.createChannel(S.activeGuildId, name.trim(), type || "", category || "");
    } catch (err) {
      flash(err); // e.g. "you don't have permission" — never fail silently
      return;
    }
    // The topic is a second call because CreateChannel has never taken one.
    // Best effort: the channel exists either way, and a lost topic is one
    // menu item to fix, while failing the creation over it would not be.
    if (topic?.trim() && made?.id) {
      try {
        await api.setChannelMeta(S.activeGuildId, made.id, type || "", category || "", 0, topic.trim());
      } catch (err) {
        flash(err);
      }
    }
    // The layout too: a dashboard is a text channel with a view.
    if (view && made?.id) {
      try {
        await api.setChannelView(S.activeGuildId, made.id, view);
      } catch (err) {
        flash(err);
      }
    }
    await refreshGuilds();
    S.modal = null;
    // Creating a channel produced no acknowledgement at all: the dialog shut and
    // the new row appeared somewhere in a list of thirty, below the fold as
    // often as not. Say so, and go there.
    if (made?.id) {
      selectChannel(made.id);
      // …and point at it. A toast in the corner says it worked; it does not
      // answer "where did it go?", and the answer is a row somewhere in a list
      // of thirty, below the fold as often as not.
      flashChannel(made.id);
    }
    flash(`#${name.trim()} created`, "success");
  }

  async function createCategory(name) {
    if (!name?.trim() || !S.activeGuildId) return;
    try {
      await api.createCategory(S.activeGuildId, name.trim());
    } catch (err) {
      flash(err);
      return;
    }
    await refreshGuilds();
    S.modal = null;
  }

  async function renameGuild(name) {
    if (!name?.trim() || !S.activeGuildId) return;
    await api.renameGuild(S.activeGuildId, name.trim());
    await refreshGuilds();
    S.modal = null;
  }

  // Joining, like creating, ends where you were going. The veil is the same
  // door JoinVeil already draws for an event join: it names the destination
  // for the beat the channel takes to open, so the first frame of a guild you
  // have never seen is not indistinguishable from a failed join.
  async function joinGuild(code, name = "") {
    if (!code?.trim()) return;
    // The wait itself belongs to the Join dialog, which knocks and says whose
    // door it is. A veil raised before the request drew "Joining “”…" over
    // the dialog, translucent, for as long as the inviter took to answer —
    // and on a refusal it had to be torn down again before the dialog could
    // say why. The veil covers only the hop into the guild once it is ours.
    const dwell = new Promise((r) => setTimeout(r, 400));
    try {
      const [g] = await Promise.all([api.joinViaInvite(code.trim()), dwell]);
      S.joinVeil = { title: g?.name || name || "your new guild" };
      S.modal = null;
      await refreshGuilds();
      if (g?.id && S.guilds.some((x) => x.id === g.id)) await selectGuild(g.id);
      S.joinVeil = { title: g?.name || "", leaving: true };
      setTimeout(() => {
        if (S.joinVeil?.leaving) S.joinVeil = null;
      }, 260);
      flash(`You're in ${g?.name || "the guild"}`, "success");
      // A personal invite let them in and linked nothing yet: ask now
      // (PERSONAL-INVITES 2.5). An ordinary invite has no pending entry.
      try {
        const pending = (await api.personalInvites()).find((v) => v.state === "pending" && v.guild === g?.id);
        if (pending) S.modal = { kind: "personalInvite", guild: pending.guild, invite: pending };
      } catch {
        /* unanswered, it waits in the channel list's nudge row */
      }
    } catch (err) {
      S.joinVeil = null;
      // A personal invite has two answers of its own (PERSONAL-INVITES 2.10,
      // 4.6): its host turned it away, which gets a sheet that leads with
      // what to press on Discord; or its host is away, and Concord keeps
      // trying by itself, which the channel list's nudge then shows.
      // The core names the case in a field (bridge CodePersonalInvite).
      const reason = err?.code === "personal-invite" ? err.detail?.reason || "" : "";
      if (reason) {
        const guildName = peekInvite(inviteCodeIn(code) || code.trim())?.name || "";
        if (reason === "waiting") {
          S.modal = null;
          flash(`${guildName || "The guild"}'s host is not reachable right now. Concord will finish joining as soon as it is.`, "info");
          pinvWaitTick.n++;
          return;
        }
        S.modal = { kind: "inviteUsed", reason, guildName };
        return;
      }
      // humanError first (it folds a transport failure's six hundred characters
      // of multiaddrs into one line); the dialog then turns that into a cause
      // and a next step (lib/joinerror.js), never the raw string.
      S.modal = { ...S.modal, error: humanError(err) };
    }
  }

  // A personal invite from a link that arrived while a dialog was open, or
  // before the session was up, opens once nothing else is (lib/deeplink.js).
  $effect(() => {
    if (!S.ready || S.modal || !S.pendingJoinCode) return;
    const code = S.pendingJoinCode;
    S.pendingJoinCode = "";
    openJoinCode(code);
  });
  // The same for a contact link.
  $effect(() => {
    if (!S.ready || S.modal || !S.pendingContactCode) return;
    const code = S.pendingContactCode;
    S.pendingContactCode = "";
    openContactCode(code);
  });

  // An account made from an invite asked no name, since the persona brings
  // one at the consent. If none came (the invite failed, the person answered
  // No, or never pressed Join), ask for one now: no account stays nameless.
  $effect(() => {
    void S.guilds.length;
    void pinvWaitTick.n;
    if (!S.ready || !S.nameAfterInvite || S.modal || S.pendingJoinCode) return;
    let stopped = false;
    (async () => {
      const list = await api.personalInvites().catch(() => null);
      if (stopped || !list || list.some((v) => v.state === "pending" || v.state === "waiting")) return;
      const me = await api.identity().catch(() => null);
      if (stopped || !me) return;
      if (me.displayName && me.displayName !== shortFp(me.fingerprint)) {
        S.nameAfterInvite = false;
        return;
      }
      if (!S.modal) S.modal = { kind: "nameAsk" };
    })();
    return () => {
      stopped = true;
    };
  });

  async function saveProfile(p) {
    await api.setProfile(
      p.name, p.status, p.emoji, p.color, p.avatar || "", p.banner || "",
      p.presence || "", p.bio || "", p.color2 || "", p.frame || "", p.effect || "",
      p.style ? JSON.stringify(p.style) : "",
    );
    S.identity = await api.identity();
    S.displayName = S.identity.displayName || "";
    applyAppearance(); // the accent may be set to follow the profile colour
    await refreshRightPanel();
    // Stays on the pane: Settings is a rail, and closing the whole dialog on
    // Save sent someone who meant to go on to Appearance back to the app, and
    // reopened them on Account.
    flash("Profile updated", "success");
  }

  function copy(text) {
    navigator.clipboard?.writeText(text);
    flash("Copied to clipboard", "success");
  }

  // "Later" on the recovery-phrase nudge. Session-only, deliberately: the
  // sticky "don't ask again" that the notification bar gets would be the wrong
  // shape here, because the thing being asked for has not been done and the
  // consequence of never doing it is losing the account.

  // Every fenced code block the markdown renderer emits carries a Copy button.
  // The blocks arrive as {@html}, in the feed, the archive, forum posts and the
  // preview pane alike, so no component owns them — one delegated listener at
  // the root serves all of them and cannot go stale when a body re-renders.
  // Copying code out of chat was a select-and-drag through a horizontally
  // scrolling box, which is how people ended up with half a line.
  function onRootClick(e) {
    const btn = e.target?.closest?.("[data-code-copy]");
    if (!btn) return;
    e.preventDefault();
    e.stopPropagation();
    const code = btn.parentElement?.querySelector("pre code");
    if (!code) return;
    navigator.clipboard?.writeText(code.textContent || "");
    haptic("light");
    btn.classList.add("copied");
    setTimeout(() => btn.classList.remove("copied"), 1400);
  }
</script>

<svelte:window onclick={onRootClick} />

<!-- The core stopped answering. Everything on screen is now a photograph: the
     presence dots, the member list and the peer count all render the last thing
     the backend said, and they will keep saying it forever. This bar is the only
     thing that knows, so it is not dismissible and it outranks the other two —
     an update offer from a process that is no longer there is noise. -->
{#if S.offline && S.ready}
  <!-- A full-width bar ABOVE the app, not a pill floating over it. As a
       centered pill it landed squarely on the channel header and took search,
       pinned, events and the call controls with it — so the one moment you most
       want to reach the call you are sitting in was the moment its buttons were
       covered. The bar reserves its own height instead (see .app below).
       The wording is for the person reading it: nobody has a "core". -->
  <div class="offline-bar" role="status" aria-live="polite">
    <span class="ob-spin" aria-hidden="true"></span>
    <span class="ob-text">
      <strong>Reconnecting…</strong> You're offline. Messages will send when you're back.
      {#if S.voice}<span class="ob-call">The call is trying to reconnect too.</span>{/if}
    </span>
  </div>
{/if}

<!-- The notification offer, the update offer and the recovery-phrase reminder
     are nudges now: one at a time, in the sidebar's nudge row (ChannelList),
     never floating over the conversation or a dialog. -->

{#if S.ready}
  <!-- Live backdrop for animated theme packs; inert/hidden otherwise (CSS gates
       it on [data-anim-bg]). Sits behind the app; surfaces go translucent. -->
  <div class="theme-bg" class:paused={bgPaused} aria-hidden="true">
    <span class="tb-a"></span>
    <span class="tb-b"></span>
    <span class="tb-c"></span>
  </div>
  <!-- Stackable effect, over the app rather than behind it, so it composes
       with the opaque packs too. On a phone the particle field gets a smaller
       `scale`, which is the engine's own signal to cut the particle count
       (lib/fx.js); the gradient effects drop a layer in CSS. -->
  <FxOverlay fx={validFx(S.prefs.themeFx)} scale={S.isMobile ? 0.55 : 1} />
{/if}

{#if booting}
  <!-- Nothing: index.html's boot splash still owns the screen until the
       session probe says whether this is a login or a restored session. -->
{:else if appLocked && !S.ready}
  <!-- Loaded behind the App Lock gate: the gate below is the whole screen. -->
{:else if !S.ready}
  <Login onLogin={() => start(true)} {resumeBackup} />
{:else if S.isMobile}
  <MobileShell
    bind:composer
    onJoinVoice={joinVoice}
    onLeaveVoice={leaveVoice}
    onToggleMute={toggleMicMute}
    onToggleDeafen={toggleDeafen}
    onToggleShare={toggleScreenShare}
    onToggleCamera={toggleCamera}
  />
{:else}
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div
    class="app"
    class:rail-model={railModel}
    class:sb-hidden={sidebarHidden}
    class:col-dragging={colDragging}
    class:offline-shift={S.offline}
    data-inspector={docked ? "docked" : "overlay"}
    data-nav-model={railModel ? "rail" : "sidebar"}
    style={gridStyle}
    bind:this={appEl}
    onpointerdown={overlayOutside}
  >
    {#if railModel}<GuildRail layout="rail" />{/if}
    <!-- The sidebar stays mounted when it is put away (its call bar, its
         scroll and its open categories are all still there when it comes
         back); only its column closes, from its width to 0, and the list
         inside keeps its own width and slides under the conversation's edge
         instead of reflowing. Closed, it is inert: nothing in it takes focus. -->
    <div
      class="sb-slot"
      class:closed={sidebarHidden}
      class:will-hide={sbWillHide}
      inert={sidebarHidden}
      style="--sb-content-w:{sidebarContentW}px"
    >
      <ChannelList
        strip={!railModel}
        callFloating={dockFolds && !S.isMobile}
        onJoinVoice={joinVoice}
        onLeaveVoice={leaveVoice}
        onToggleMute={toggleMicMute}
        onToggleDeafen={toggleDeafen}
        onToggleShare={toggleScreenShare}
        onToggleCamera={toggleCamera}
      />
    </div>
    {#if sidebarHidden}
      <!-- The way back on the edge itself: a grip on the conversation's left
           edge that grows into a tab under the pointer. -->
      <button
        class="sb-edge"
        aria-label="Show sidebar"
        use:tooltip={{ text: `Show sidebar  ${modLabel}B`, side: "right" }}
        onclick={() => setPref("sidebarHidden", false)}
      >
        <span class="sb-edge-tab" aria-hidden="true"><Icon name="chevron" size={12} /></span>
      </button>
    {:else}
      <!-- The sidebar's resize handle: out of the grid flow (absolute), so it
           never takes a track. Double-click resets to the default; dragged
           under SB_SNAP it puts the sidebar away. -->
      <div
        class="col-rz rz-channels"
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize sidebar"
        onpointerdown={(e) => startColDrag(e, "colChannels", 1)}
        ondblclick={() => resetCol("colChannels")}
      ></div>
    {/if}

    <main class="chat" class:staging={S.callStage} class:with-chat={S.callStage && S.callStageChat}>
      {#if S.callStage && voiceStage.C}
        {@const VoicePanel = voiceStage.C}
        <VoicePanel
          onLeaveVoice={leaveVoice}
          onToggleMute={toggleMicMute}
          onToggleDeafen={toggleDeafen}
          onToggleShare={toggleScreenShare}
          onToggleCamera={toggleCamera}
        />
      {/if}
      {#if hasChannel}
        <div
          class="chat-col"
          class:aside={S.callStage && S.callStageChat}
          class:behind={S.callStage && !S.callStageChat}
        >
        {#if S.callStage && S.callStageChat}
          <div class="stage-chat-head">
            <Icon name="hash" size={14} />
            <span class="stage-chat-name">{channelShort(S.voice?.channelId || S.joiningVoice) || "Chat"}</span>
            <button type="button" class="stage-chat-hide" aria-label="Hide chat" onclick={() => toggleCallStageChat()}>
              <Icon name="close" size={14} />
            </button>
          </div>
        {:else if !S.callStage}
          <ChatHeader onJoinVoice={joinVoice} onLeaveVoice={leaveVoice} />
        {/if}
        <!-- Search results TAKE the pane, for every channel type. They used to
             be mounted inside MessageList, which a forum channel never renders —
             so searching from a forum board filled S.searchResults and displayed
             them nowhere.
             They also used to be a 380px band in the flow, with the live channel
             carrying on at full brightness underneath and the join landing
             wherever it landed: the boundary cut a message row through the
             middle, which reads as a rendering fault rather than as a panel.
             Covering the column instead means nothing is ever half-drawn, and
             the feed keeps its scroll position because it is still mounted and
             still laid out — merely behind. -->
        <div class="pane-body">
          <!-- The covered view is a stacking context of its own, under the
               results. Without it every layer the view draws for itself — a
               forum board's sticky toolbar, a post's panel over its board —
               competed with the results panel number for number, and the
               toolbar won: the filters and the first results were painted
               underneath it, visible and out of reach. Inert for the same
               reason as the feed below it used to be: Tab must not walk into
               a page nobody can see. -->
          <div class="pane-view" inert={searchCovers}>
          {#if boardObj && forumBoard.C}
            {@const ForumView = forumBoard.C}
            <ForumView forum={boardObj} />
          {/if}
          {#if !boardObj || postObj}
            <!-- The feed. As a PANEL when it is a post: absolutely positioned
                 over the board, sliding in on its own spring. The board keeps
                 its scroll position and its state because it is still mounted,
                 which is the whole reason the post is a layer over it rather
                 than a navigation away from it. -->
            <!-- Inert while the search results cover it (on .pane-view): still
                 mounted (see above), but Tab used to walk from the search box
                 into the hidden feed, popping a message toolbar over the
                 results and putting Enter on a message nobody could see. -->
            <div
              class="feedwrap"
              class:aspanel={!!postObj}
              class:overboard={!!boardObj}
              class:beside={!!boardObj && !S.narrow && !S.isMobile}
              class:folding={!!postObj && S.postFolding === postObj.id}
            >
              {#if postObj}
                <PostHeader channel={postObj} />
              {/if}
              {#if dashObj}
                <!-- A dashboard channel draws its panels' grid in place of the
                     feed, until this device asks for the timeline (header
                     toggle). A dashboard takes panels only (the core
                     refuses messages there), so neither view has a
                     composer (lib/dashboard.js showsComposer). -->
                <DashboardView channel={dashObj} />
              {:else}
                <MessageList onJoinVoice={joinVoice} onDropFiles={(files) => files.forEach((f) => composer?.attachFile(f))} />
              {/if}
              <TransfersStrip />
              {#if dmRejoin}
                <div class="call-rejoin" role="region" aria-label="Call in this conversation">
                  <span class="cr-dot" aria-hidden="true"></span>
                  <span class="cr-text">{dmRejoin.who} {dmRejoin.many ? "are" : "is"} in the call</span>
                  <button class="ring-btn accept" onclick={() => joinVoice(dmRejoin.ch)}>Join call</button>
                </div>
              {/if}
              {#if showsComposer(activeChannelObj)}
                <Composer bind:this={composer} />
              {:else if !dashObj}
                <p class="dash-readonly" data-testid="dash-readonly">Panels only. Messages are off in a dashboard channel.</p>
              {/if}
            </div>
          {/if}
          </div>
          {#if searchTakeover.C}
            {@const SearchPanel = searchTakeover.C}
            <SearchPanel />
          {/if}
        </div>
        </div>
      {:else if !S.callStage && activeGuild() && activeGuild().kind !== "dm" && !(activeGuild().channels || []).length}
        <!-- A guild with nothing in it yet (or whose channels were all deleted).
             The first-run welcome — "Create a guild", "Join…" — is the wrong
             page for someone standing inside one. -->
        {@const cg = activeGuild()}
        <div class="no-channels">
          <EmptyState
            icon="hash"
            headline="No channels yet"
            sub={cg.isOwner || has(cg.myPerms || 0, PERM.MANAGE_CHANNELS)
              ? "Make the first one and people have somewhere to talk."
              : "Nothing to read here yet — someone with Manage channels can add one."}
          >
            {#snippet actions()}
              {#if !cg.evicted && (cg.isOwner || has(cg.myPerms || 0, PERM.MANAGE_CHANNELS))}
                <button class="primary" onclick={() => (S.modal = { kind: "channel" })}>Create a channel</button>
              {/if}
            {/snippet}
          </EmptyState>
        </div>
      {:else if !S.callStage}
        <Welcome />
      {/if}
    </main>

    <!-- The inspector's slot (§2.2). Docked: a grid column beside the
         conversation, with its resize handle. Overlay: over the right of the
         conversation, starting BELOW the header so the header and its toggle
         stay usable. Whether it docks is decided here, by width; the panel
         only reads data-inspector on .app. -->
    {#if inspectorShown}
      <div class="insp-slot" class:overlay={!docked}>
        <Inspector {docked} onClose={closeInspector} />
      </div>
      {#if docked}
        <div
          class="col-rz rz-members"
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize inspector"
          onpointerdown={(e) => startColDrag(e, "colMembers", -1)}
          ondblclick={() => resetCol("colMembers")}
        ></div>
      {/if}
    {/if}
  </div>{/if}
{#if S.ready}

  {#if S.quickSwitcher && commandPalette.C}
    {@const QuickSwitcher = commandPalette.C}
    <QuickSwitcher />
  {/if}

  <!-- The end of the tab order. Past the inspector's last control Tab used to
       run off the document and leave focus on <body>, where the next key did
       nothing visible; it now wraps to the sidebar's current row, the same
       landing as F6 (lib/regions.js). A real control, so the hop is named. -->
  {#if !S.isMobile && !S.modal}
    <button type="button" class="sr-only" onfocus={() => cycleRegion(1)}>Back to the sidebar</button>
  {/if}

  {#if GSW.open}<GuildSwitcher />{/if}
  <ProfilePopover />
  {#if S.viewer}<FeedViewer />{/if}
  <ContextMenu />

  <!-- Knocking on a locked call: waiting to be admitted. The door icon ripples
       on the same knock-knock rhythm the host sees on our avatar — both ends of
       the door share one heartbeat. -->
  <!-- Your own camera, wherever the stage can't already show it to you. -->
  {#if S.voice && selfView.C}
    {@const SelfView = selfView.C}
    <SelfView onToggleCamera={toggleCamera} />
  {/if}

  <!-- …and mute, wherever a dialog has covered every other way to reach it. -->
  {#if S.voice && S.modal && callMiniControls.C}
    {@const CallMiniControls = callMiniControls.C}
    <CallMiniControls label={callLabel} onToggleMute={toggleMicMute} onLeave={leaveVoice} />
  {/if}

  {#if S.knocking}
    <div class="knock-wait" role="status">
      <span class="kw-door" aria-hidden="true">
        <span class="kw-ring"></span>
        <Icon name="door" size={16} />
      </span>
      <span class="kw-copy">
        <span class="kw-line">Knocking…</span>
        <!-- Says WHY there is a door at all. The host's stage carries the same
             sentence in its locked pill, so both ends of a locked call are
             told the same thing in the same words. -->
        <span class="kw-sub">this call is locked — waiting for someone inside to let you in</span>
      </span>
      <button class="kw-cancel" onclick={() => (S.knocking = "")}>Cancel</button>
    </div>
  {/if}

  <!-- Ongoing call while the stage is put away: a draggable pinned window,
       shown whenever the call's room is not on screen (callFloats). Mounted
       for the whole call and merely hidden while the tiles are up —
       remounting it threw away wherever it had been parked, which is the same
       reason the component already hides rather than unmounts behind the phone
       drawers. -->
  {#if S.voice && parkedCall.C}
    {@const FloatingCall = parkedCall.C}
    <FloatingCall
      label={callLabel}
      away={callFloats}
      onLeave={leaveVoice}
      onToggleMute={toggleMicMute}
      onToggleDeafen={toggleDeafen}
      onToggleShare={toggleScreenShare}
      onToggleCamera={toggleCamera}
      onReturn={() => openCallStage()}
    />
  {/if}

  <!-- A peek at a voice room, grown into a window (Watch). Not a call. -->
  {#if S.peek?.mode === "view" && !S.isMobile}
    <PeekViewer onJoin={(id) => joinVoice(id)} />
  {/if}

  <!-- Someone is ringing you in a DM. On a phone, the whole screen: who it
       is, large, and two buttons a thumb cannot miss. -->
  {#if call && S.isMobile}
    {@const cm = call.callerFpr ? memberByFpr(call.callerFpr) : null}
    {@const busy = !!S.voice && S.voice.channelId !== call.channelId}
    <div class="ring-card ring-full" role="dialog" aria-modal="true" aria-label="Incoming call from {call.caller}">
      <CallHero
        fingerprint={call.callerFpr || ""}
        name={call.caller}
        image={cm?.avatar || ""}
        emoji={cm?.emoji || ""}
        color={cm?.color || ""}
        status={call.group ? `Group call · ${call.name}` : "Incoming call"}
        sub={busy ? `Answering leaves ${callLabel || "your current call"}` : ""}
      />
      <div class="rf-actions">
        <div class="rf-act">
          <button class="rf-btn decline" aria-label="Decline" onclick={() => { haptic("medium"); declineCall(call.channelId); }}>
            <span class="rf-hang"><Icon name="phone" size={28} /></span>
          </button>
          <span class="rf-lbl" aria-hidden="true">Decline</span>
        </div>
        <div class="rf-act">
          <button
            class="rf-btn accept"
            aria-label={busy ? `Leave ${callLabel || "your call"} and answer` : "Answer"}
            onclick={() => { haptic("medium"); acceptCall(call.channelId); }}
          >
            <Icon name="phone" size={28} />
          </button>
          <span class="rf-lbl" aria-hidden="true">{busy ? "Leave and answer" : "Answer"}</span>
        </div>
      </div>
    </div>
  {:else if call}
    <div class="ring-card">
      <span class="ring-pulse"></span>
      <div class="ring-info">
        <strong>{call.caller}</strong>
        <span class="muted">is calling you{call.group ? ` · ${call.name}` : ""}…</span>
        {#if S.voice && S.voice.channelId !== call.channelId}
          <!-- Answering moves you: say so before the click, not after it. -->
          <span class="ring-note">Answering leaves {callLabel || "your current call"}</span>
        {/if}
      </div>
      <div class="ring-actions">
        <button class="ring-btn decline" onclick={() => declineCall(call.channelId)}>Decline</button>
        <!-- "Answer", the word for picking up a ring; "Join" is what you do to
             a channel. In the accent, the one primary colour, not a green. -->
        <button class="ring-btn accept" onclick={() => acceptCall(call.channelId)}>Answer</button>
      </div>
    </div>
  {/if}

  <!-- Another page of this node has the call (a second tab or window on
       the same core): its media is there, not here. One tap brings it here. -->
  {#if otherPageCall && !call}
    <div class="ring-card invite" role="status">
      <div class="ring-info">
        <strong>In a call on another device</strong>
        {#if otherPageWhere}<span class="muted">{otherPageWhere}</span>{/if}
      </div>
      <div class="ring-actions">
        <button class="ring-btn accept" onclick={() => takeCallHere(otherPageCall)}>Take it here</button>
      </div>
    </div>
  {/if}

  <!-- Another device of this account has the call: one tap moves it here,
       and that device drops out once this one is connected. -->
  {#if ownDeviceCall && !call && !otherPageCall && ownCardHidden !== ownDeviceCall.channelId && S.isMobile}
    {#if !S.membersOpen}
    <!-- On a phone: one line where the call's own pill will sit, not a ring
         card over the top bar (OwnDeviceLine). On Home it sits above the tab
         bar instead, so it never covers the guild strip or the header. Switch
         joins from where you are, without opening the room, so the call's
         pill takes the line's place: the line turns into the call. -->
    <OwnDeviceLine
      device={ownDeviceCall.name}
      where={ownDeviceWhere}
      at={S.drawerOpen ? "bottom" : "top"}
      onSwitch={() => joinVoice(ownDeviceCall.channelId)}
      onDismiss={() => (ownCardHidden = ownDeviceCall.channelId)}
    />
    {/if}
  {:else if ownDeviceCall && !call && !otherPageCall && ownCardHidden !== ownDeviceCall.channelId}
    <div class="ring-card invite own-device-call" role="status">
      <div class="ring-info">
        <strong>In call on {ownDeviceCall.name || "your other device"}</strong>
        {#if ownDeviceWhere}<span class="muted">{ownDeviceWhere}</span>{/if}
      </div>
      <div class="ring-actions">
        <button class="ring-btn decline" onclick={() => (ownCardHidden = ownDeviceCall.channelId)}>Not now</button>
        <button class="ring-btn accept" onclick={() => switchCallHere(ownDeviceCall.channelId)}>Switch here</button>
      </div>
    </div>
  {/if}

  <!-- We reloaded out of a call: say so, once, and offer the way back. -->
  {#if rejoin && rejoinWhere && !S.voice && !call && !S.callInvite && !otherPageCall && !ownDeviceCall}
    <div class="ring-card invite" role="status">
      <span class="ring-pulse"></span>
      <div class="ring-info">
        <strong>You left {rejoinWhere}</strong>
        <span class="muted">when the page reloaded</span>
      </div>
      <div class="ring-actions">
        <button class="ring-btn decline" onclick={() => (rejoin = "")}>Dismiss</button>
        <button
          class="ring-btn accept"
          onclick={() => {
            const ch = rejoin;
            rejoin = "";
            acceptCall(ch);
          }}
        >
          {isDMChannel(rejoin) && !rejoinLive ? "Call again" : "Rejoin"}
        </button>
      </div>
    </div>
  {/if}

  <!-- Someone in a call asked you to come. Reuses the ring card's shape but is
       a quieter thing: an invitation, not a phone ringing. -->
  {#if S.callInvite && !S.voice}
    <div class="ring-card invite">
      <span class="ring-pulse"></span>
      <div class="ring-info">
        <strong>{S.callInvite.from}</strong>
        <span class="muted">wants you in {S.callInvite.where}</span>
      </div>
      <div class="ring-actions">
        <button class="ring-btn decline" onclick={() => (S.callInvite = null)}>Not now</button>
        <button
          class="ring-btn accept"
          onclick={() => {
            const ch = S.callInvite.channelId;
            S.callInvite = null;
            acceptCall(ch);
          }}
        >
          Join
        </button>
      </div>
    </div>
  {/if}

  <Toasts />

  <!-- The event radar's banners: "live now — Join" and "new event — View".
       Top-center, apart from the toast pile — these carry a verb. -->
  <EventNudges onJoinVoice={joinVoice} />

  <!-- The join threshold — covers everything while an event room is entered. -->
  <JoinVeil />

  <!-- Concorde fly-in: the mark spools up on the runway, cracks off with a
       shockwave ring, then BANKS into a climb to the upper right, dragging a
       contrail and a sweep of speed through the curtain it pulls off the app.
       Pure theater, 1.5s, once per unlock. pointer-events:none — never blocks
       input, and playFlyIn() bails entirely under reduced motion. -->
  {#if flyIn}
    <div class="flyin" aria-hidden="true">
      <span class="boom"></span>
      {#each [0, 1, 2, 3, 4] as i (i)}
        <span class="streak s{i}"></span>
      {/each}
      <span class="sweep"></span>
      <div class="flyin-jet">
        <span class="contrail"></span>
        <Icon name="concorde" size={54} />
      </div>
    </div>
  {/if}

  <!-- Self-update curtain: goes up the moment "Restart now" is clicked, so
       the outgoing version's UI (update banner and all) is never seen while
       the process swaps binaries. The page reloads into the new version. -->
  {#if S.restarting}
    <div class="restart-curtain" role="status" aria-live="polite">
      <div class="rc-inner">
        <span class="rc-jet"><Icon name="concorde" size={44} /></span>
        <h2>Installing update</h2>
        <p class="muted">Concord will be right back…</p>
      </div>
    </div>
  {/if}

  <!-- The passphrase card, for someone who mostly unlocks by fingerprint:
       rare, skippable, never on the lock screen or behind the gate. -->
  {#if S.ready && S.isMobile && !appLocked}
    <PassNudge />
  {/if}


  <!-- Modals. One component variable for all of them: ModalView is whichever
       dialog the current S.modal.kind has been loaded for (see MODAL_LOADERS),
       which is what lets fifty dialogs stay off the boot bundle without any of
       them losing the props they are called with.

       The ladder branches on `modalLoadedKind`, not `S.modal.kind`. S.modal
       changes synchronously and its chunk arrives a tick later; putting the
       OLD component on the NEW branch is how "Back from Your profile" crashed
       (ModalProfile mounted as Settings, no identity). Branching on the kind
       we have actually loaded keeps the props and the component in lockstep.
       And we hold the current page on screen until the next chunk is in hand
       (see the loader above), so a rail click cannot blank the dialog. -->
  {#if S.modal && ModalView && modalLoadedKind}
    {#if modalLoadedKind === "create"}
      <ModalView onSubmit={createGuild} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "channel"}
      <ModalView onSubmit={createChannel} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "category"}
      <ModalView
        onSubmit={createCategory}
        onClose={() => (S.modal = null)}
        title="Create a category"
        hint="Groups channels in the sidebar."
        placeholder="Category name"
      />
    {:else if modalLoadedKind === "emoji"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "gifs"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "doodle"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "game"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "soundboard"}
      <!-- onPick is set when the studio is opened from a voice room, where the
           outcome is a sound played for everyone rather than a message sent. -->
      <ModalView onPick={S.modal.onPick || null} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "meme"}
      <!-- `edit` reopens a meme already in the channel; `src` starts a new one
           from a picture. They are mutually exclusive — see ModalMeme. -->
      <ModalView src={S.modal.src || ""} edit={S.modal.edit || null} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "forward"}
      <ModalView message={S.modal.message} items={S.modal.items || null} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "report"}
      <ModalView message={S.modal.message} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "bans"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "members"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "mute"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "ownership"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "roles"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "modLog"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "guildHub"}
      <!-- The phone's drill-down list. On a desktop openGuildHub goes straight
           to guildSettings with the rail (lib/guildnav.js). -->
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "guildSettings"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "exportGuild"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "leaveGuild"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "shortcuts"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "whatsNew"}
      <ModalView version={S.modal.version} seen={S.modal.seen} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "saved"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "when"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "scheduled"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "poll"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "newPanel"}
      <ModalView channelId={S.modal.channelId} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "compose"}
      <ModalView
        initial={S.modal.initial || ""}
        editId={S.modal.editId || ""}
        editChannelId={S.modal.editChannelId || ""}
        onSent={S.modal.onSent}
        onClose={() => (S.modal = null)}
      />
    {:else if modalLoadedKind === "disappear"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "bridge"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "backup"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "retention"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "door"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "bots"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "stats"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "chronicle"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "chronicleImport"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "people"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "chronLink"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "personalInvite"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "chronOffer"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "inviteUsed"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "nameAsk"}
      <ModalView />
    {:else if modalLoadedKind === "blocked"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "requests"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "contactLink"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "contactOpen"}
      <ModalView code={S.modal.code} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "events"}
      <!-- onJoinVoice: a voice-channel-located event's Join enters the call
           through the same lifecycle a sidebar click uses (knock included). -->
      <ModalView onClose={() => (S.modal = null)} onJoinVoice={joinVoice} />
    {:else if modalLoadedKind === "myCalendar"}
      <ModalView onClose={() => (S.modal = null)} onJoinVoice={joinVoice} />
    {:else if modalLoadedKind === "storyCompose"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "storyViewer"}
      <!-- Not a Modal: a fullscreen overlay (the studios' tier). It still
           routes through S.modal so the tray can open it from anywhere, and it
           registers its own overlay closer for Esc / the hardware back button. -->
      <ModalView
        stories={S.modal.stories || []}
        start={S.modal.start || 0}
        onClose={() => (S.modal = null)}
      />
    {:else if modalLoadedKind === "newDM"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "groupMembers"}
      <ModalView guildId={S.modal.guildId} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "renameGroup"}
      <ModalView
        guildId={S.modal.guildId}
        current={S.modal.current}
        onClose={() => (S.modal = null)}
      />
    {:else if modalLoadedKind === "groupPhoto"}
      <ModalView guildId={S.modal.guildId} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "renameChannel"}
      <ModalView
        guildId={S.modal.guildId}
        channelId={S.modal.channelId}
        current={S.modal.current}
        onClose={() => (S.modal = null)}
      />
    {:else if modalLoadedKind === "channelTopic" || modalLoadedKind === "channelSettings" || modalLoadedKind === "channelAccess"}
      <!-- Keyed and guarded: while the next dialog's chunk loads, this branch
           is still drawn with the next S.modal, which carries no channel. -->
      {#if S.modal.channel}{#key S.modal.channel.id}
        <ModalView
          channel={S.modal.channel}
          tab={modalLoadedKind === "channelAccess" ? "access" : S.modal.tab || "general"}
          onClose={() => (S.modal = null)}
        />
      {/key}{/if}
    {:else if modalLoadedKind === "guildChannels"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "channelLinks"}
      <ModalView channel={S.modal.channel} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "publish"}
      <ModalView message={S.modal.message} channel={S.modal.channel} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "meeting"}
      <ModalView
        code={S.modal.code}
        guestLink={S.modal.guestLink || ""}
        guildId={S.modal.guildId || ""}
        expires={S.modal.expires || 0}
        reopened={!!S.modal.reopened}
        onClose={() => (S.modal = null)}
      />
    {:else if modalLoadedKind === "meetingReady"}
      <!-- Asked before the meeting is created; onReady carries on with it. -->
      <ModalView onReady={S.modal?.onReady} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "newPost"}
      <ModalView forum={S.modal.forum} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "forumSettings"}
      <ModalView forum={S.modal.forum} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "rename"}
      <ModalView
        onSubmit={renameGuild}
        onClose={() => (S.modal = null)}
        title="Rename guild"
        hint="Renames the guild for everyone."
        placeholder="Guild name"
        initial={activeGuild()?.name || ""}
        confirmLabel="Rename"
      />
    {:else if modalLoadedKind === "profile"}
      <ModalView identity={S.identity} onSubmit={saveProfile} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "settings" || modalLoadedKind === "account"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "notifications"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "inbox"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "privacy"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "bookings"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "connection"}
      <ModalView
        onClose={() => (S.modal = null)}
        onSaved={() => flash("Rendezvous saved", "success")}
      />
    {:else if modalLoadedKind === "reach"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "offgrid"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "linkDevice"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "agents"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "addAgent"}
      <ModalView onClose={backPanel} />
    {:else if modalLoadedKind === "appearance"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "devices"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "join"}
      <ModalView error={S.modal.error} initial={S.modal.code || ""} onSubmit={joinGuild} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "guildInvite"}
      <ModalView invite={S.modal.invite} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "invite"}
      <ModalView code={S.modal.code} guildId={S.modal.guildId} onCopy={copy} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "update"}
      <ModalView onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "verify"}
      <ModalView fingerprint={S.modal.fingerprint} name={S.modal.name} onClose={() => (S.modal = null)} />
    {:else if modalLoadedKind === "confirm"}
      <ModalView
        title={S.modal.title}
        body={S.modal.body}
        confirmLabel={S.modal.confirmLabel}
        danger={S.modal.danger !== false}
        reasonLabel={S.modal.reasonLabel || ""}
        reasonPlaceholder={S.modal.reasonPlaceholder || ""}
        onConfirm={S.modal.onConfirm}
        onClose={() => (S.modal = null)}
      />
    {/if}
  {:else if S.modal && modalSlow}
    <!-- The dialog's code is still on its way. Only after 150ms, so opening one
         from a chunk already in memory — which is every time after the first —
         shows nothing at all rather than a flicker. -->
    <div class="modal-wait" role="status" aria-label="Opening…">
      <span class="mw-spin"></span>
    </div>
  {/if}
{/if}

<!-- App lock: fully opaque (privacy in the app switcher), above everything.
     Outside the S.ready block: a page loaded behind the gate shows it before
     the app has started (App's onMount). -->
{#if appLocked}
  <div class="lock-gate" role="dialog" aria-label="Locked">
    <div class="lock-glow" aria-hidden="true"></div>
    <div class="lock-inner">
      <div class="lock-head">
        <span class="lock-badge" aria-hidden="true"><Icon name="lock" size={28} /></span>
        <h2>Concord is locked</h2>
        <p class="muted">Unlock with your fingerprint.</p>
        {#if gateNote}<p class="gate-note" role="status">{gateNote}</p>{/if}
      </div>
      <div class="lock-actions">
      <button class="primary lock-btn" onclick={tryBioGate}>Unlock</button>
      <!-- Honest label: this path signs the device out and reloads. It used to
           read "Use passphrase instead", which sounds like a second door into
           the same room. -->
      <button
        class="lock-alt"
        onclick={async () => {
          await signOut();
          location.reload();
        }}
      >
        Sign out and use my passphrase
      </button>
      </div>
    </div>
    <!-- The gate is opaque and above the call dock, so backgrounding the app
         mid-call left no way to mute or hang up until biometrics succeeded.
         These two controls reveal nothing the gate is protecting. -->
    {#if S.voice}
      <div class="lock-call">
        <span class="lc-label">In a call{callLabel ? ` · ${callLabel}` : ""}</span>
        <button class="lc-btn" onclick={toggleMicMute}>{S.muted ? "Unmute" : "Mute"}</button>
        <button class="lc-btn danger" onclick={leaveVoice}>Leave</button>
      </div>
    {/if}
  </div>
{/if}

<style>
  /* An empty state in a feed is bottom-anchored and left-aligned (§5.15). */
  .no-channels {
    flex: 1;
    display: flex;
    flex-direction: column;
    justify-content: flex-end;
    padding: var(--sp-6) var(--sp-edge);
  }
  /* Shown only when a dialog's code takes longer than a frame or two to arrive
     — a cold first open, or a slow disk. Deliberately not a full backdrop: the
     dialog is about to draw its own, and two of them fading over each other
     reads as a flicker. */
  .modal-wait {
    position: fixed;
    inset: 0;
    z-index: 200;
    display: grid;
    place-items: center;
    pointer-events: none;
  }
  .mw-spin {
    width: 22px;
    height: 22px;
    border: 2px solid color-mix(in srgb, var(--border) 60%, transparent);
    border-top-color: var(--accent);
    border-radius: 50%;
    animation: mw-turn 0.7s linear infinite;
  }
  @keyframes mw-turn {
    to {
      transform: rotate(360deg);
    }
  }
  :global(:root[data-motion="reduced"]) .mw-spin {
    animation: none;
  }

  /* Concorde fly-in: overlay fades from the login backdrop to nothing while
     the jet sweeps lower-left → upper-right. Under the app lock (privacy
     wins), above everything else. */
  .flyin {
    position: fixed;
    inset: 0;
    z-index: 490;
    pointer-events: none;
    background:
      radial-gradient(circle at 50% 18%, color-mix(in srgb, var(--accent) 7%, transparent), transparent 55%),
      radial-gradient(circle at 50% 30%, color-mix(in srgb, var(--bg-3) 70%, var(--bg)), var(--bg));
    animation: flyin-fade 1.5s ease forwards;
    overflow: hidden;
  }
  /* The mark is a head-on view with the nose UP, so a climb to the upper right
     means banking the sprite ~40° first — the nose has to point where it's
     going or it reads as a jet sliding sideways. It spools on the spot, then
     the same keyframe rotates AND translates, which is what sells the bank.
     Everything here is transform/opacity; the glow is a static drop-shadow. */
  .flyin-jet {
    position: absolute;
    left: 46%;
    top: 74%;
    color: var(--text);
    filter: drop-shadow(0 0 16px color-mix(in srgb, var(--accent) 60%, transparent));
    animation: flyin-jet 1.4s cubic-bezier(0.5, 0, 0.25, 1) forwards;
  }
  /* Trail hangs from the tail in the jet's OWN rotated frame, so it lines up
     with the flight path for free once the sprite banks — brightest at the
     nozzle, gone by the far end. */
  .contrail {
    position: absolute;
    top: 88%;
    left: 50%;
    transform: translateX(-50%);
    width: 3px;
    height: 74vh;
    border-radius: 2px;
    background: linear-gradient(
      180deg,
      color-mix(in srgb, var(--accent) 80%, white),
      color-mix(in srgb, var(--accent) 35%, transparent) 45%,
      transparent
    );
    opacity: 0.85;
  }
  @keyframes flyin-jet {
    /* On the runway: nose still up, engines lighting. */
    0% {
      transform: translate(-50%, 6vh) rotate(0deg) scale(0.8);
      opacity: 0;
    }
    14% {
      transform: translate(-50%, 2vh) rotate(0deg) scale(1);
      opacity: 1;
    }
    /* The crack: banks into the climb and goes. */
    30% {
      transform: translate(-50%, -4vh) rotate(38deg) scale(1.06);
      opacity: 1;
    }
    100% {
      transform: translate(78vw, -104vh) rotate(42deg) scale(1.3);
      opacity: 1;
    }
  }
  /* Shockwave at the moment of acceleration — one ring, gone in 700ms. */
  .boom {
    position: absolute;
    left: 46%;
    top: 74%;
    width: 60px;
    height: 60px;
    margin: -30px 0 0 -30px;
    border-radius: 50%;
    border: 2px solid color-mix(in srgb, var(--accent) 70%, white);
    opacity: 0;
    animation: flyin-boom 0.75s ease-out 0.26s forwards;
  }
  @keyframes flyin-boom {
    0% {
      transform: scale(0.3);
      opacity: 0.85;
    }
    100% {
      transform: scale(7);
      opacity: 0;
    }
  }
  /* Speed lines racing along the flight axis — the cheap trick that turns
     "something moved" into "something moved FAST". */
  .streak {
    position: absolute;
    left: 40%;
    top: 70%;
    width: 2px;
    height: 130px;
    border-radius: 2px;
    background: linear-gradient(180deg, transparent, color-mix(in srgb, var(--accent) 60%, white), transparent);
    opacity: 0;
    transform: rotate(42deg);
    animation: flyin-streak 0.6s ease-out forwards;
  }
  .streak.s0 {
    left: 26%;
    top: 84%;
    animation-delay: 0.3s;
  }
  .streak.s1 {
    left: 58%;
    top: 88%;
    animation-delay: 0.36s;
  }
  .streak.s2 {
    left: 38%;
    top: 60%;
    height: 90px;
    animation-delay: 0.42s;
  }
  .streak.s3 {
    left: 70%;
    top: 66%;
    animation-delay: 0.48s;
  }
  .streak.s4 {
    left: 16%;
    top: 62%;
    height: 80px;
    animation-delay: 0.54s;
  }
  @keyframes flyin-streak {
    0% {
      transform: rotate(42deg) translateY(40px);
      opacity: 0;
    }
    35% {
      opacity: 0.7;
    }
    100% {
      transform: rotate(42deg) translateY(-260px);
      opacity: 0;
    }
  }
  /* The curtain being pulled: a wide skewed band of light crossing along the
     flight path. Reads as a directional wipe, but it's one translate — no
     mask or clip-path animation on a full-screen element. */
  .sweep {
    position: absolute;
    top: -60%;
    left: -70%;
    width: 60%;
    height: 220%;
    transform: rotate(42deg) translateX(-60vw);
    background: linear-gradient(
      90deg,
      transparent,
      color-mix(in srgb, var(--accent) 22%, transparent) 45%,
      color-mix(in srgb, var(--accent) 8%, transparent) 60%,
      transparent
    );
    opacity: 0;
    animation: flyin-sweep 0.95s cubic-bezier(0.4, 0, 0.2, 1) 0.24s forwards;
  }
  @keyframes flyin-sweep {
    0% {
      transform: rotate(42deg) translateX(-60vw);
      opacity: 0;
    }
    25% {
      opacity: 1;
    }
    100% {
      transform: rotate(42deg) translateX(190vw);
      opacity: 0;
    }
  }
  @keyframes flyin-fade {
    0%,
    38% {
      opacity: 1;
    }
    100% {
      opacity: 0;
    }
  }

  /* App lock overlay: opaque so chat content is never visible behind it. */
  /* Self-update curtain: opaque, above everything but the app lock. */
  .restart-curtain {
    position: fixed;
    inset: 0;
    z-index: 480;
    display: grid;
    place-items: center;
    background: var(--bg-0);
    animation: rc-in 0.2s ease;
  }
  @keyframes rc-in {
    from {
      opacity: 0;
    }
  }
  .rc-inner {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
    text-align: center;
  }
  .rc-inner h2 {
    margin: 4px 0 0;
    font-size: 18px;
  }
  .rc-inner p {
    margin: 0;
    font-size: var(--fs-ui);
  }
  .rc-jet {
    color: var(--accent-hover);
    animation: rc-bob 1.6s ease-in-out infinite;
  }
  @keyframes rc-bob {
    0%,
    100% {
      transform: translateY(2px) rotate(-4deg);
    }
    50% {
      transform: translateY(-4px) rotate(3deg);
    }
  }
  :global(:root[data-motion="reduced"]) .restart-curtain,
  :global(:root[data-motion="reduced"]) .rc-jet {
    animation: none;
  }

  /* The App Lock gate: opaque (the app switcher shows nothing behind it),
     in the login screen's language: the aurora as a light over the top, a
     lit badge, the heading, and the one action. On a phone the action sits
     at the bottom in thumb reach, above the call controls when a call is on. */
  .lock-gate {
    position: fixed;
    inset: 0;
    z-index: 500;
    display: grid;
    place-items: center;
    isolation: isolate;
    overflow: hidden;
    background: var(--bg-0);
    color: var(--text);
  }
  .lock-glow {
    position: absolute;
    inset: 0;
    z-index: -1;
    background-image: var(--aurora);
    opacity: 0.6;
    -webkit-mask-image: radial-gradient(75% 60% at 50% 0%, #000, transparent);
    mask-image: radial-gradient(75% 60% at 50% 0%, #000, transparent);
    pointer-events: none;
  }
  .lock-inner {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-6);
    width: min(360px, 100%);
    text-align: center;
    padding: var(--sp-5);
  }
  .lock-head {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
  }
  .lock-badge {
    display: grid;
    place-items: center;
    width: 72px;
    height: 72px;
    margin-bottom: var(--sp-3);
    border-radius: 22px;
    background: linear-gradient(150deg, var(--aurora-1), var(--aurora-2) 60%, var(--aurora-3));
    color: #fff;
    box-shadow:
      inset 0 0 0 1px color-mix(in srgb, #fff 18%, transparent),
      0 18px 40px -16px color-mix(in srgb, var(--aurora-2) 70%, transparent);
  }
  .lock-gate h2 {
    margin: 0;
    font-family: var(--display-font);
    font-size: 26px;
    font-weight: 650;
    letter-spacing: -0.02em;
  }
  .lock-gate p {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.5;
  }
  .gate-note {
    margin-top: var(--sp-2) !important;
    max-width: 32ch;
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: color-mix(in srgb, var(--warn, var(--accent)) 12%, transparent);
    color: var(--text);
  }
  .lock-actions {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: var(--sp-1);
    width: 100%;
  }
  .lock-btn {
    width: 100%;
    min-height: 48px;
    font-size: var(--fs-body);
    font-weight: 600;
    border-radius: 999px;
  }
  .lock-alt {
    min-height: var(--tap-min);
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-ui);
    padding: 10px;
  }
  .lock-alt:hover {
    background: transparent;
    color: var(--text);
  }
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .lock-gate {
      place-items: stretch;
    }
    .lock-inner {
      width: 100%;
      box-sizing: border-box;
      justify-content: space-between;
      /* On its side the screen is short: the room over the lock goes first. */
      padding: calc(var(--safe-top) + min(22vh, max(16px, 100vh - 480px))) calc(24px + var(--safe-right))
        calc(var(--safe-bottom) + 16px) calc(24px + var(--safe-left));
    }
    /* A call keeps its controls at the very bottom; the action sits above. */
    .lock-gate:has(.lock-call) .lock-inner {
      padding-bottom: calc(var(--safe-bottom) + 96px);
    }
  }
  .lock-call {
    position: absolute;
    left: var(--sp-3);
    right: var(--sp-3);
    bottom: calc(var(--sp-3) + max(var(--safe-bottom), var(--sa-bottom, 0px)));
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2);
    border-radius: var(--radius-lg);
    background: var(--bg-1);
    border: 1px solid var(--border);
  }
  .lc-label {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .lc-btn {
    flex-shrink: 0;
    min-height: var(--tap-min);
    padding: 0 var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--bg-3);
    color: var(--text);
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .lc-btn.danger {
    background: var(--danger);
    color: var(--danger-fg);
  }
  /* The shell (§2.1). The columns are written by the script (gridStyle): the
     classic rail if chosen, the sidebar, the conversation, and the inspector
     only when it docks. */
  .app {
    display: grid;
    height: 100%;
    /* Sit above the animated theme backdrop (.theme-bg, z-index 0). */
    position: relative;
    z-index: 1;
    /* Pin the single row to the viewport so tall columns (the chat feed)
       scroll internally instead of pushing the layout past the screen. */
    grid-template-rows: 100%;
    overflow: hidden;
  }
  /* The wide layout inside the Android app (a phone in landscape, a tablet,
     a foldable open): the activity is edge-to-edge, so nothing but the inset
     bridge keeps the header out from under the status bar and the composer
     out from under the keyboard. The phone shell pads itself (MobileShell);
     this is the same for the wide one, which used to pad nothing at all, and
     in landscape the keyboard covered the composer. */
  :global(:root[data-platform="android"]) .app {
    box-sizing: border-box;
    padding: var(--safe-top) var(--safe-right) max(var(--kb, 0px), var(--safe-bottom)) var(--safe-left);
  }
  :global(:root[data-platform="android"]) .app.offline-shift {
    padding-top: 0;
  }
  /* A phone in landscape with the keyboard up has about a hundred pixels
     left: the conversation's header gives its room to the line being typed
     and the last message, until the keyboard goes (lib/kbinset.js). */
  :global(:root[data-platform="android"][data-kb-tight="1"]) .app :global(.chat-head) {
    display: none;
  }
  :global(:root[data-platform="android"][data-kb-tight="1"]) .app :global(.composer) {
    padding-bottom: var(--sp-1);
  }
  /* Room for the offline bar. Shifting the whole shell rather than overlaying
     it is the entire point: the header underneath stays usable. */
  .app.offline-shift {
    --ob-total: calc(var(--offline-bar-h) + max(var(--safe-top), var(--sa-top, 0px)));
    margin-top: var(--ob-total);
    height: calc(100% - var(--ob-total));
  }
  /* The sidebar's column opens and closes in 150ms. This IS a layout
     transition, the one deliberate exception to tokens.test rule 6b: the
     conversation has to widen with the column, or it jumps a sidebar's width
     in one frame, and no transform can widen a column of text. It runs once,
     on an explicit toggle; it is off while a column is dragged (it would
     trail the pointer) and under reduced motion, where it simply changes.
     The list itself only slides and fades (transform and opacity). */
  .app {
    transition: grid-template-columns var(--dur-standard) var(--ease-out);
  }
  .app.col-dragging,
  :global(:root[data-motion="reduced"]) .app {
    transition: none;
  }
  .sb-slot {
    display: flex;
    min-width: 0;
    min-height: 0;
    height: 100%;
    overflow: hidden;
  }
  .sb-slot > :global(.cols) {
    flex: none;
    width: var(--sb-content-w);
    transition:
      opacity var(--dur-standard) var(--ease-out),
      transform var(--dur-move) var(--ease-out);
  }
  /* Folding away it drifts a little left and fades, so it reads as tucked
     under the conversation rather than cropped. */
  .sb-slot.closed > :global(.cols) {
    opacity: 0;
    transform: translateX(-24px);
  }
  .sb-slot.will-hide > :global(.cols) {
    opacity: 0.4;
  }
  :global(:root[data-motion="reduced"]) .sb-slot > :global(.cols) {
    transition: opacity var(--dur-quick) linear;
    transform: none;
  }
  /* Put away: a grip on the conversation's left edge, below the header. A
     3x36 rounded line at rest; under the pointer (or focus) it grows into a
     tab holding a chevron. The hit area is the whole 14px strip. */
  .sb-edge {
    position: absolute;
    left: var(--rail-w);
    top: var(--header-h);
    bottom: 0;
    width: 14px;
    z-index: 6;
    display: flex;
    align-items: center;
    padding: 0;
    border: none;
    background: transparent;
    cursor: pointer;
    animation: sb-edge-in var(--dur-standard) var(--ease-out) both;
    animation-delay: var(--dur-quick);
  }
  @keyframes sb-edge-in {
    from {
      opacity: 0;
    }
  }
  .sb-edge-tab {
    display: grid;
    place-items: center;
    width: 4px;
    height: 36px;
    margin-left: 3px;
    border-radius: 999px;
    background: var(--border-strong);
    color: transparent;
    opacity: 0.55;
    transition:
      width var(--dur-quick) var(--ease-out),
      height var(--dur-quick) var(--ease-out),
      margin var(--dur-quick) var(--ease-out),
      background var(--dur-quick) ease,
      color var(--dur-quick) ease,
      opacity var(--dur-quick) ease;
  }
  .sb-edge:hover .sb-edge-tab,
  .sb-edge:focus-visible .sb-edge-tab {
    width: 20px;
    height: 48px;
    margin-left: 0;
    border-radius: 0 12px 12px 0;
    background: var(--bg-3);
    box-shadow:
      inset 0 0 0 1px var(--border),
      var(--shadow-rest);
    color: var(--accent-hover);
    opacity: 1;
  }
  .sb-edge:focus-visible {
    outline: none;
  }
  .sb-edge:focus-visible .sb-edge-tab {
    box-shadow: 0 0 0 2px var(--accent);
  }
  :global(:root[data-motion="reduced"]) .sb-edge,
  :global(:root[data-motion="reduced"]) .sb-edge-tab {
    animation: none;
    transition: none;
  }

  /* The inspector's slot. Docked it is a grid column; as an overlay it sits
     over the conversation's right edge, below the header, on the lifted
     surface — it is floating, so it is the one that casts the shadow. */
  .insp-slot {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
  }
  .insp-slot > :global(*) {
    flex: 1;
    min-height: 0;
  }
  /* The overlay's place: over the conversation's right edge, below the header
     and ABOVE the composer (the panel paints its own lifted surface). It used
     to run to the bottom of the window, which in a desktop window too narrow
     to dock it put the panel over the composer's send row and the right half
     of the input. --composer-h is the composer's live height (Composer.svelte
     publishes it, and removes it where there is no composer, such as a forum
     board), so the panel ends where the composer begins as the draft grows. */
  .insp-slot.overlay {
    position: absolute;
    top: var(--header-h);
    right: 0;
    bottom: var(--composer-h, 0px);
    width: min(var(--insp-w), calc(100% - var(--rail-w) - var(--sb-w)));
    z-index: var(--z-raised);
  }
  /* Column resize handles: thin strips over each side column's inner edge.
     Absolute, OUT of the grid flow: as grid children they rehomed every later
     sibling. Pointer-only — a finger cannot hit a 5px strip. */
  .col-rz {
    display: none;
    position: absolute;
    top: 0;
    bottom: 0;
    width: 5px;
    z-index: 5;
    cursor: col-resize;
    touch-action: none; /* a drag resizes; it must never scroll */
    background: var(--border-strong);
    opacity: 0; /* invisible until hovered; the cursor is the affordance */
    transition: opacity var(--dur-quick) ease;
  }
  .rz-channels {
    left: calc(var(--rail-w) + var(--sb-w) - 3px);
  }
  .rz-members {
    right: calc(var(--insp-w) - 3px);
  }
  @media (pointer: fine) {
    .col-rz {
      display: block;
    }
    .col-rz:hover {
      opacity: 0.6;
    }
  }
  :global(:root[data-motion="reduced"]) .col-rz {
    transition: none;
  }
  .chat {
    display: flex;
    flex-direction: column;
    min-width: 0;
    /* min-height:0 lets the feed (flex:1) shrink and scroll rather than
       growing to fit every message and shoving the composer off-screen. */
    min-height: 0;
    overflow: hidden;
    background: var(--bg-2);
  }
  /* The full call is the column. Chat, when asked for, sits beside it — not
     a strip under the tiles, which is what made a 16:9 share look like a
     leftover band. */
  .chat.staging {
    flex-direction: row;
  }
  .chat.staging :global(.voice-panel) {
    flex: 1 1 0;
    min-width: 0;
    min-height: 0;
    max-height: none;
    border-bottom: none;
  }
  .chat.staging.with-chat :global(.voice-panel) {
    border-right: 1px solid var(--border);
  }
  .chat-col {
    flex: 1;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }
  .chat-col.behind {
    display: none;
  }
  .chat-col.aside {
    flex: 0 0 min(380px, 38%);
    width: min(380px, 38%);
    max-width: 420px;
  }
  .stage-chat-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex: none;
    padding: var(--sp-2) var(--sp-3);
    border-bottom: 1px solid var(--border);
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text);
  }
  .stage-chat-name {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .stage-chat-hide {
    margin-left: auto;
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
  }
  .stage-chat-hide:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  /* Everything below the header and the call panel: the feed and the composer,
     with the search results able to cover exactly that and no more. The header
     stays out of it deliberately — the search box you are typing into lives
     there. */
  .pane-body {
    position: relative;
    isolation: isolate;
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
  }
  /* Beside-mode: the board shrinks to the strip the panel does not cover, so
     the cards reflow instead of being clipped under the post. A viewport
     media query cannot see the member panel or the app zoom; :has the
     beside class, which already keys off S.narrow. */
  .pane-body:has(.feedwrap.aspanel.overboard.beside) :global(.board) {
    width: min(46%, 520px);
    flex: none;
    min-width: 0;
    overflow-y: auto;
  }
  /* Everything the search results cover, in one stacking context below them
     (see the markup). Positioned, so a post's panel still covers exactly this
     box. */
  .pane-view {
    position: relative;
    isolation: isolate;
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
  }
  /* The feed's own column. In the ordinary case it is simply the pane. */
  .feedwrap {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
  }
  /* …and as a post, a panel over the board. Transform and opacity only, so the
     entrance is compositor work — a slide that repaints a whole board behind
     it is the kind of "magical" that drops frames. */
  .feedwrap.aspanel {
    position: absolute;
    inset: 0;
    /* Above everything the board paints, including its own sticky toolbar and
       floating controls — a panel that a search field shows through is not a
       panel. .pane-view isolates so this stays local. */
    z-index: var(--z-raised);
    background: var(--bg-1);
    animation: post-in 0.34s var(--ease-spring) both;
  }
  /* Beside the board, not over it, once there is room for both: a forum's face
     is the list of posts, and losing it entirely to read one is the takeover
     this replaces. Below that width the panel covers — a 340px board strip
     beside a 340px post is two unusable columns. */
  /* Keyed off S.narrow rather than a media query, and for the reason recorded
     in app.css: the app's own zoom shrinks the layout without touching the
     viewport a media query reads. At 150% in a 1440px window `min-width: 1150px`
     still matched, so the board and the post were told to share 960 effective
     pixels — two unusable columns, which is the exact thing the rule above
     exists to prevent. detectNarrow divides by the zoom; this follows it. */
  .feedwrap.aspanel.overboard.beside {
    left: min(46%, 520px);
    border-left: 1px solid var(--border);
    box-shadow: -18px 0 40px -24px rgba(0, 0, 0, 0.55);
  }
  /* The same journey, backwards. The panel is still showing its own post while
     this plays — closePost() waits for it to finish before changing channel —
     so what leaves is the thing you closed, not the board flashing through it.
     Faster than the entrance, because a dismissal that takes as long as an
     arrival feels like the app arguing. */
  .feedwrap.aspanel.folding {
    /* 220ms: the same number as POST_FOLD_MS in state.svelte.js, which is
       what waits for it before changing channel. Change both or neither. */
    animation: post-out 220ms var(--ease-out) both;
    pointer-events: none;
  }
  @keyframes post-in {
    from {
      opacity: 0;
      transform: translateX(26px);
    }
  }
  @keyframes post-out {
    to {
      opacity: 0;
      transform: translateX(26px);
    }
  }
  :global(:root[data-motion="reduced"]) .feedwrap.aspanel,
  :global(:root[data-motion="reduced"]) .feedwrap.aspanel.folding {
    animation: none;
  }
  /* Update-available banner: a floating top-center pill (doesn't cover the rail). */
  .update-banner {
    position: fixed;
    top: calc(12px + max(var(--safe-top), var(--sa-top, 0px)));
    left: 50%;
    transform: translateX(-50%);
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    max-width: calc(100 * var(--vw) - 24px);
    padding: 8px 10px 8px 16px;
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--accent);
    border-radius: 22px;
    box-shadow: var(--shadow-pop);
    z-index: 205;
    font-size: var(--fs-ui);
  }
  /* The recovery-phrase nudge floats where the update pill does until the
     sidebar has a nudge row to hold it. Its look is Nudge's own; the warn
     tone tints the icon, because the consequence of ignoring this one is
     losing the account. */
  .backup-nudge {
    position: fixed;
    top: calc(12px + max(var(--safe-top), var(--sa-top, 0px)));
    left: 50%;
    transform: translateX(-50%);
    width: min(640px, calc(100 * var(--vw) - 24px));
    z-index: 205;
  }
  .ub-text {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* Trouble, not news: the warning colour, and no dismiss button, because the
     condition doesn't end when you stop looking at it. A BAR rather than one of
     the floating pills above, because it can be up for minutes and nothing
     underneath it should be unreachable for that whole time. */
  .offline-bar {
    position: fixed;
    top: 0;
    left: 0;
    right: 0;
    z-index: 205;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-3);
    height: var(--offline-bar-h);
    padding: 0 var(--sp-4);
    padding-top: max(var(--safe-top), var(--sa-top, 0px));
    box-sizing: content-box;
    background: var(--bg-1);
    border-bottom: 1px solid var(--warn);
    color: var(--warn-text);
    font-size: var(--fs-ui);
  }
  .ob-text {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ob-call {
    opacity: 0.85;
  }
  .ob-spin {
    flex-shrink: 0;
    width: 12px;
    height: 12px;
    border-radius: 50%;
    border: 2px solid color-mix(in srgb, var(--warn) 30%, transparent);
    border-top-color: var(--warn);
    animation: ob-spin 0.8s linear infinite;
  }
  @keyframes ob-spin {
    to {
      transform: rotate(360deg);
    }
  }
  :global(:root[data-motion="reduced"]) .ob-spin {
    animation: none;
  }
  .ub-dl {
    flex-shrink: 0;
    padding: 5px 14px;
    background: var(--accent);
    color: var(--accent-fg);
    border-radius: var(--radius-lg);
    font-weight: 600;
    text-decoration: none;
  }
  .ub-dl:hover {
    background: var(--accent-hover);
  }
  .ub-alt {
    flex-shrink: 0;
    color: var(--text-muted);
    text-decoration: none;
    font-size: var(--fs-small);
  }
  .ub-alt:hover {
    color: var(--text);
    text-decoration: underline;
  }
  .ub-close {
    flex-shrink: 0;
    background: transparent;
    color: var(--text-muted);
    font-size: 18px;
    line-height: 1;
    padding: 2px 6px;
    border-radius: 50%;
  }
  .ub-close:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  /* Waiting-at-the-door pill. */
  .knock-wait {
    position: fixed;
    top: calc(16px + max(var(--safe-top), var(--sa-top, 0px)));
    max-width: calc(100 * var(--vw) - 24px);
    left: 50%;
    /* Centering lives on `translate`, not `transform`, so the entrance keyframe
       can animate transform without snapping the pill off-center. */
    translate: -50% 0;
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: 8px 10px 8px 8px;
    /* Same doorway light as the host's knock card: accent spilling from the
       icon's corner, so the two ends of this interaction rhyme. */
    background: linear-gradient(
      115deg,
      color-mix(in srgb, var(--accent) 14%, var(--bg-elevated, var(--bg-1))),
      var(--bg-elevated, var(--bg-1)) 70%
    );
    border: 1px solid color-mix(in srgb, var(--accent) 45%, transparent);
    border-radius: 999px;
    box-shadow: var(--shadow-pop);
    z-index: 215;
    font-size: var(--fs-compact);
    animation: kw-in 240ms var(--ease-calm);
  }
  @keyframes kw-in {
    from {
      opacity: 0;
      transform: translateY(-8px);
    }
  }
  .kw-door {
    flex-shrink: 0;
    position: relative;
    width: 34px;
    height: 34px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: color-mix(in srgb, var(--accent) 20%, transparent);
    color: var(--accent-hover, var(--accent));
  }
  .kw-ring {
    position: absolute;
    inset: 0;
    border-radius: 50%;
    border: 2px solid var(--accent);
    opacity: 0;
    pointer-events: none;
    /* 2.4s to match the host-side knock rings — one knock, one heartbeat. */
    animation: kw-ping 2.4s ease-out infinite;
  }
  @keyframes kw-ping {
    0% {
      transform: scale(0.8);
      opacity: 0.6;
    }
    45%,
    100% {
      transform: scale(1.45);
      opacity: 0;
    }
  }
  .kw-copy {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .kw-line {
    font-weight: 650;
    line-height: 1.2;
  }
  .kw-sub {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .kw-cancel {
    flex-shrink: 0;
    padding: 6px 14px;
    background: var(--bg-3);
    color: var(--text);
    border-radius: 999px;
    font-size: var(--fs-tiny);
    font-weight: 600;
  }
  .kw-cancel:hover {
    background: var(--bg-input);
  }
  :global(:root[data-motion="reduced"]) .knock-wait {
    animation: none;
  }
  :global(:root[data-motion="reduced"]) .kw-ring {
    /* Still-waiting must read without motion: one static soft halo. */
    animation: none;
    opacity: 0.3;
    transform: none;
  }
  /* Below the header, so it never sits on the header's own controls. */
  /* The call going on in this DM without us: a strip above the composer. */
  .call-rejoin {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    margin: 0 var(--sp-3) var(--sp-2);
    padding: var(--sp-2) var(--sp-3);
    background: var(--bg-1);
    border: 1px solid var(--accent);
    border-radius: var(--radius-lg);
  }
  .cr-dot {
    width: var(--sp-2);
    height: var(--sp-2);
    border-radius: 50%;
    background: var(--ok);
    flex: none;
  }
  .cr-text {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-ui);
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ring-card {
    position: fixed;
    top: calc(var(--header-h) + var(--sp-3));
    left: 50%;
    transform: translateX(-50%);
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 14px 18px;
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--accent);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-pop);
    z-index: 210;
  }
  /* The phone's incoming call: the whole screen, over everything. */
  .ring-card.ring-full {
    inset: 0;
    top: 0;
    left: 0;
    transform: none;
    flex-direction: column;
    align-items: stretch;
    gap: 0;
    padding: var(--safe-top, 0px) 0 calc(var(--safe-bottom, 0px) + var(--sp-7)) 0;
    border: none;
    border-radius: 0;
    background: var(--bg-0, var(--bg-1)); /* the caller's own glow is CallHero's */
    overflow: hidden;
    box-shadow: none;
    /* Over the toasts too: a call taking the whole screen is the one thing
       on it. */
    z-index: calc(var(--z-toast) + 1);
  }
  .rf-actions {
    display: flex;
    justify-content: space-around;
    padding: 0 var(--sp-6);
  }
  .rf-act {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
  }
  .rf-btn {
    display: grid;
    place-items: center;
    width: 72px;
    height: 72px;
    border: none;
    border-radius: 50%;
    color: #fff;
    box-shadow: var(--shadow-pop);
    -webkit-tap-highlight-color: transparent;
    transition: transform var(--dur-quick) ease;
  }
  .rf-btn:active {
    transform: scale(0.94);
  }
  .rf-btn.decline {
    background: color-mix(in srgb, var(--danger) 30%, #d42a1e);
  }
  .rf-btn.accept {
    background: var(--presence-on);
  }
  .rf-hang {
    display: grid;
    rotate: 135deg;
  }
  .rf-lbl {
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  :global(:root[data-motion="reduced"]) .rf-btn:active {
    transform: none;
  }
  .ring-pulse {
    width: 14px;
    height: 14px;
    border-radius: 50%;
    background: var(--ok);
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--ok) 60%, transparent);
    animation: ring-pulse 1.3s ease-out infinite;
    flex-shrink: 0;
  }
  @keyframes ring-pulse {
    0% {
      box-shadow: 0 0 0 0 color-mix(in srgb, var(--ok) 60%, transparent);
    }
    100% {
      box-shadow: 0 0 0 12px transparent;
    }
  }
  :global(:root[data-motion="reduced"]) .ring-pulse {
    animation: none;
  }
  .ring-info {
    display: flex;
    flex-direction: column;
    line-height: 1.3;
    /* Or the buttons win the space fight and the text column collapses to
       min-content — one word per line. */
    flex: 1;
    min-width: 0;
  }
  .ring-note {
    font-size: var(--fs-small);
    color: var(--warn-text);
  }
  .ring-actions {
    display: flex;
    gap: var(--sp-2);
    flex-shrink: 0;
  }
  .ring-btn {
    padding: 7px 16px;
    border-radius: var(--radius-md);
    font-weight: 600;
    font-size: var(--fs-ui);
    white-space: nowrap;
    transition: background var(--dur-quick) ease, transform 0.08s ease, border-color var(--dur-quick) ease, color var(--dur-quick) ease;
  }
  /* The most time-critical buttons in the app were visually inert — no hover or
     press feedback. Give them clear states so they feel like live controls. */
  .ring-btn:active {
    transform: scale(0.96);
  }
  .ring-btn.accept {
    background: var(--accent);
    color: var(--accent-fg);
  }
  .ring-btn.accept:hover {
    background: var(--accent-hover);
  }
  .ring-btn.decline {
    background: transparent;
    border: 1px solid var(--border);
    color: var(--text-muted);
  }
  .ring-btn.decline:hover {
    background: var(--danger-soft);
    border-color: var(--danger);
    color: var(--danger-text);
  }
  :global(:root[data-motion="reduced"]) .ring-btn:active {
    transform: none;
  }
  /* Touch: a full-width banner rather than a centred card that has to squeeze
     name, status line and both buttons into whatever the text doesn't claim. */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    /* The update banner's × sat ~6px from "Update now", both about 22px tall —
       so dismissing it regularly started a 200MB download instead. Give them
       real targets and put a gap between them, and let the sentence wrap rather
       than ellipsise to six words. */
    .update-banner {
      /* BELOW the phone's top bar, not on it. The desktop rule pins these to
         `12px + safe-top`, which on a phone is the middle of the shell's own
         header — and the mobile layout below wraps the sentence onto its own
         line, making the pill ~100px tall, so it swallowed the hamburger, the
         channel name, Members and the overflow menu whole. --mchrome is the
         variable that exists for this; MobileShell keeps it in step with the
         connection bar and the search row, and the toast stack already reads
         it. The .offline-bar above learned the same lesson years earlier and
         its comment says so; these three pills were simply never told. */
      top: calc(var(--mchrome) + var(--sp-2));
      left: var(--sp-3);
      right: var(--sp-3);
      transform: none;
      max-width: none;
      flex-wrap: wrap;
      gap: var(--sp-2) var(--sp-3);
      padding: var(--sp-2) var(--sp-3);
      font-size: var(--fs-ui);
    }
    .ub-text {
      flex: 1 0 100%;
      white-space: normal;
    }
    .ub-dl {
      flex: 1;
      min-height: var(--tap-min);
      display: flex;
      align-items: center;
      justify-content: center;
      font-size: var(--fs-ui);
    }
    .ub-close {
      display: flex;
      align-items: center;
      justify-content: center;
      min-width: var(--tap-min);
      min-height: var(--tap-min);
      margin-left: var(--sp-2);
    }
    .knock-wait {
      left: var(--sp-3);
      right: var(--sp-3);
      translate: none;
      max-width: none;
      font-size: var(--fs-ui);
    }
    .kw-cancel {
      min-height: var(--tap-min);
      padding: 0 var(--sp-4);
      font-size: var(--fs-compact);
    }
    /* The copy column yields; Cancel keeps its full tap size. The subline
       wraps instead of ellipsizing mid-word — there's vertical room to spare
       on a phone, and "let yo…" read like a bug. */
    .kw-copy {
      flex: 1;
    }
    .kw-sub {
      white-space: normal;
    }
    .ring-card {
      top: calc(10px + var(--safe-top));
      left: 12px;
      right: 12px;
      transform: none;
      flex-wrap: wrap;
      gap: 10px;
      padding: 12px 14px;
    }
    /* Answering is what the card is for: the buttons get their own row, full
       width, rather than squeezing the caller's name into one word per line. */
    .ring-actions {
      flex: 1 0 100%;
    }
    /* The most time-critical taps in the app — they were 34px tall, and "Not
       now" wrapped inside its own button. */
    .ring-btn {
      flex: 1;
      min-height: 44px;
    }
  }
  /* A dashboard's timeline: read only, said once in place of the composer. */
  .dash-readonly {
    margin: 0;
    padding: var(--sp-3) var(--sp-4);
    border-top: 1px solid var(--hairline);
    font-size: var(--fs-small);
    color: var(--text-muted);
    text-align: center;
  }
</style>
