<script>
  // MobileShell is the phone layout: a navigation STACK instead of the desktop
  // 4-column grid. Two places, one on top of the other:
  //
  //   HOME  — the sidebar at full width: the place header, the shortcut
  //           strip, the jump field and the place's list (channels, or your
  //           conversations), with a tab bar along the bottom edge under the
  //           thumb: Guilds / Messages / Inbox / You.
  //   PAGE  — the conversation, pushed in over Home from the right edge.
  //
  // Back (the chevron, the hardware gesture, or a rightward swipe that drags
  // the page itself out of the way) reveals Home; picking a row pushes the
  // page back in. Home moves a little in the opposite direction and dims
  // while it is covered, so the two read as one surface sliding over another
  // rather than a panel appearing.
  //
  // It used to be a drawer: 86% of the width, over a dim scrim, sliding OVER a
  // static chat. That is a desktop sidebar wearing a phone costume, and two
  // real bugs fell out of it — a guild tap dropped you into a channel instead
  // of showing you the guild (the drawer closed on any channel change), and a
  // tap on the channel you were already in did nothing at all (no change, no
  // close). Both are impossible here by construction: selectChannel pushes on
  // every selection, and a guild tap BROWSES (see browsingGuild in
  // state.svelte.js), which is the one selection that does not.
  //
  // `S.drawerOpen` keeps its name and its meaning — "Home is showing" — because
  // App.svelte's back handling and the floating call are written against it.
  //
  // Every child component (GuildRail, ChannelList, MessageList, Composer,
  // MemberPanel, VoicePanel) is the same one the desktop shell uses; only
  // arrangement and navigation differ.
  import {
    S,
    activeGuild,
    channelTypeIcon,
    nudge,
    openContextMenu,
    selectGuild,
    openDMs,
    closePost,
    openCallStage,
    toggleCallStageChat,
    channelShort,
    confirmLeaveGuild,
    leaveGuildLabel,
    openGuildHub,
    openInbox,
    openSocial,
    returnToInbox,
    guildUnread,
    dmList,
    syncReading,
    isMuted,
    toggleMute,
    notifLevel,
    setChannelNotifs,
    markRead,
    voiceMembersFor,
    memberByFpr,
  } from "./lib/state.svelte.js";
  import { mayCreatePanel } from "./lib/panels.js";
  import { headerLine, mirrorOnlyNote } from "./lib/bridgechip.js";
  import { dmCallButton } from "./lib/callbg.js";
  import { LEVELS } from "./lib/notifs.js";
  import { isNotesLike, isPersonDM } from "./lib/notes.js";
  import { untrack } from "svelte";
  import { pushLayer, syncLayer } from "./lib/navstack.svelte.js";
  import { openGuildSwitcher } from "./lib/guildswitch.svelte.js";
  import { api } from "./lib/api.js";
  import { haptic, longpress } from "./lib/touch.js";
  import { focusOnMount } from "./lib/focus.js";
  import { runSearch, closeSearch, queueSearch, registerSearchInput } from "./lib/search.js";
  import ChannelList from "./ChannelList.svelte";
  import MessageList from "./MessageList.svelte";
  import DashboardView from "./DashboardView.svelte";
  import ViewToggle from "./ViewToggle.svelte";
  import PanelsButton from "./PanelsButton.svelte";
  import { gridShown } from "./lib/dashview.svelte.js";
  import PostHeader from "./PostHeader.svelte";
  import Composer from "./Composer.svelte";
  import TransfersStrip from "./TransfersStrip.svelte";
  import Inspector from "./Inspector.svelte";
  import Welcome from "./Welcome.svelte";
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import Badge from "./Badge.svelte";
  import { pointOf, viewport } from "./lib/place.js";
  import { voiceStage, forumBoard, searchTakeover, islandFailed } from "./lib/islands.svelte.js";
  import { reducedMotion } from "./lib/motion.js";

  let {
    composer = $bindable(null),
    onJoinVoice,
    onLeaveVoice,
    onToggleMute,
    onToggleDeafen,
    onToggleShare,
    onToggleCamera,
  } = $props();


  const isDM = $derived(activeGuild()?.kind === "dm");
  // The call, one tap from the conversation's top bar (0.69). It was in the ⋯
  // sheet, two taps and a read away, which is not where a phone keeps "call".
  const callBtn = $derived.by(() => {
    const g = activeGuild();
    const ch = S.activeChannelId;
    if (!g || !ch) return null;
    return dmCallButton({
      kind: g.kind,
      notes: isNotesLike(g),
      evicted: !!g.evicted,
      hasChannel: true,
      activeChannelId: ch,
      voiceChannelId: S.voice?.channelId || "",
      joiningVoice: S.joiningVoice || "",
      peerLive: (voiceMembersFor(ch) || []).some((m) => !m.self),
    });
  });
  function startCall() {
    haptic("light");
    onJoinVoice();
  }
  const hasChannel = $derived(!!S.activeChannelId && !!activeGuild());
  // Forum channels swap the chat feed for the post board.
  const activeChannelObj = $derived(
    activeGuild()?.channels.find((c) => c.id === S.activeChannelId) || null,
  );
  // A dashboard channel showing its grid (lib/dashview.svelte.js).
  const dashObj = $derived(gridShown(activeChannelObj) ? activeChannelObj : null);
  // The tiles are a layer, same as the desktop shell. Joining does not open them.
  // A DM has a page on the right too: its Media tab (Inspector.svelte).
  const canRight = $derived(hasChannel);
  // A forum POST is a channel nested under its board. ChatHeader's breadcrumb
  // says so on desktop, but ChatHeader never renders here — and ChannelList
  // filters posts out of the list — so without this the top-left button is the
  // only exit and it opens a list the post isn't in.
  const parentChannel = $derived(
    activeChannelObj?.parent
      ? activeGuild()?.channels.find((c) => c.id === activeChannelObj.parent) || null
      : null,
  );
  // The panel presentation, mirroring App.svelte: a post slides in over the
  // board, which stays mounted behind it.
  const postObj = $derived(activeChannelObj?.parent ? activeChannelObj : null);
  // The search results are covering the conversation column (SearchPanel draws
  // whenever any of these is set).
  const searchCovers = $derived(!!searchTakeover.C && (S.searchResults !== null || S.searchLoading || !!S.searchHint));
  const boardObj = $derived(
    activeChannelObj?.type === "forum"
      ? activeChannelObj
      : parentChannel?.type === "forum"
        ? parentChannel
        : null,
  );

  // Title bar: the open channel's name (or guild name on the welcome screen).
  // The hash used to be unconditional, so a voice room, a forum board and an
  // announcement channel all wore a text channel's mark on a phone — while the
  // desktop header and the channel list, three inches away, drew the right
  // one. Same icon set, keyed off the same `ch.type`.
  const title = $derived.by(() => {
    const g = activeGuild();
    if (!g) return "Concord";
    if (g.kind === "dm") return g.name;
    const ch = g.channels?.find((c) => c.id === S.activeChannelId);
    if (S.callStage) return channelShort(S.voice?.channelId || S.joiningVoice) || ch?.name || "Call";
    return ch ? ch.name : g.name;
  });
  // Where this conversation lives. Who can be reached is the guild header's
  // dot (ChannelList), said once, not again under every channel's name.
  const subtitle = $derived.by(() => {
    const g = activeGuild();
    if (!g || g.kind === "dm" || !hasChannel || S.callStage) return "";
    // A mirrored channel whose copy is not healthy says so here, under the
    // title, in place of the guild's name (MIGRATION-DISCORD 2.18).
    if (S.bridge) {
      const who = g.isOwner ? "you" : memberByFpr(S.bridge.policy?.signer)?.name || "The owner";
      const line = headerLine(S.bridge.policy, S.bridge.status, S.activeChannelId, Date.now(), who);
      if (line) return line;
    }
    return g.name;
  });
  const titleIcon = $derived.by(() => {
    const g = activeGuild();
    if (!g || g.kind === "dm") return "";
    if (S.callStage) return "speaker";
    const ch = g.channels?.find((c) => c.id === S.activeChannelId);
    return ch ? channelTypeIcon(ch.type, ch.view) : "";
  });

  // ---- the stack ----
  // `home` is how far Home is showing: 0 = the page covers it, 1 = the page is
  // parked off the right edge. The member panel keeps a fraction of its own.
  // The fractions are the single source of truth for rendering; S.drawerOpen /
  // S.membersOpen mirror the settled state so the rest of the app (Android
  // back handling, the floating call) keeps working unchanged.
  let home = $state(S.drawerOpen ? 1 : 0);
  let rightFrac = $state(0);
  let dragging = $state(false); // a claimed horizontal drag is in progress
  // Layout pixels: these become CSS widths and translate distances, and
  // window.innerWidth is visual — at 125% the panels were drawn a quarter
  // wider than the screen. See lib/place.js.
  let vw = $state(viewport().w);

  // moving stays true for the whole of a travel — the tracked drag AND the
  // settle that follows it, AND a plain tap with no drag at all. It is what
  // puts `will-change` on the two pages: the layer has to exist before the
  // movement starts and has to survive the release, or the settle repaints
  // every frame with nothing left to say so.
  let moving = $state(false);
  let moveTimer;
  function holdLayer(ms = 420) {
    moving = true;
    clearTimeout(moveTimer);
    moveTimer = setTimeout(() => (moving = false), ms);
  }

  // The inspector is a pushed page of its own on a phone (§2.6), the full
  // width, with the same swipe-back as the conversation.
  const rightW = $derived(vw);

  // Landscape with the keyboard up. A phone on its side is about 390 CSS px
  // tall, and a tall IME (a half-open foldable reaches 336px) leaves the page
  // less than its own chrome: the top bar alone took most of what was left,
  // and the composer — the thing being typed into — was barely on screen.
  // While the keyboard is up and the page has less room than the bar, one
  // message and the composer need, the bar folds away to its status-bar inset,
  // the way the bar of a phone messenger scrolls off while you type. It comes
  // back the moment the keyboard goes. Gated on the keyboard because without
  // one a short page is a split screen, where the bar's back button is the
  // only way out.
  // Measured on the page, not computed from the viewport: the page's box is
  // what the shell's --kb padding actually left, whatever the zoom. The page
  // is inset into the stack, so folding its own bar never changes its height
  // and cannot feed back into the observer.
  const CRAMPED_BELOW = 160;
  let pageEl = $state();
  let cramped = $state(false);
  $effect(() => {
    if (!pageEl || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([entry]) => {
      const css = getComputedStyle(document.documentElement);
      // The keyboard or the composer's dock in its place: either one leaves
      // the page this short.
      const kb = Math.max(parseFloat(css.getPropertyValue("--kb")) || 0, parseFloat(css.getPropertyValue("--dock-h")) || 0);
      cramped = kb > 0 && entry.contentRect.height < CRAMPED_BELOW;
    });
    ro.observe(pageEl);
    return () => ro.disconnect();
  });

  // External opens/closes (the chevron, the back gesture, a row picked) sync
  // the fractions — but never mid-drag, where the finger owns them.
  $effect(() => {
    const open = S.drawerOpen;
    if (!dragging && home !== (open ? 1 : 0)) {
      home = open ? 1 : 0;
      untrack(holdLayer);
    }
  });
  $effect(() => {
    const open = S.membersOpen;
    if (!dragging && rightFrac !== (open ? 1 : 0)) {
      rightFrac = open ? 1 : 0;
      untrack(holdLayer);
    }
  });

  // The conversation page settling over Home is the moment its channel starts
  // being read (lib/readstate.js): while Home covers it, messages that land in
  // the open channel stay unread — that is the phone's landing state.
  $effect(() => {
    if (!S.drawerOpen) untrack(syncReading);
  });

  // Pushing the page is selectChannel's job (state.svelte.js): every
  // selection pushes, a browsed guild switch does not. Nothing here watches
  // the channel id — a shell that pushed on CHANGE missed every re-selection
  // of the channel you were already in.

  // The islands (lib/islands.svelte.js): fetched the moment they are wanted.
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

  // No conversation to show: Home is the only place there is.
  $effect(() => {
    if (!hasChannel && !S.drawerOpen) S.drawerOpen = true;
  });

  // No conversation, no right page: clear its state too, or a stale
  // membersOpen=true pops it unbidden on the next channel.
  $effect(() => {
    if (!canRight) S.membersOpen = false;
  });
  // A DM's right page is its media, a guild channel's the inspector: moving
  // between the two closes it rather than carrying it across.
  let wasDM = untrack(() => isDM);
  $effect(() => {
    if (isDM !== wasDM) {
      wasDM = isDM;
      untrack(() => (S.membersOpen = false));
    }
  });

  // Toasts pin themselves to --mchrome, so it has to describe the chrome that
  // is ACTUALLY on screen: the top bar, plus the search row while it is open,
  // plus the connection bar. Otherwise a toast lands on "Catching up…" and on
  // the search field being typed into — the two states a phone user sees most.
  //
  // On :root, not on .mshell. Custom properties inherit, and Toasts renders at
  // the app root as a SIBLING of this shell, so the careful value written here
  // never reached it and every toast was placed by app.css's bare default. The
  // default is restored on unmount, for the desktop layout that has no shell.
  $effect(() => {
    const rows = (searchOpen ? 46 : 0) + (conn.show ? 30 : 0);
    document.documentElement.style.setProperty(
      "--mchrome",
      `calc(56px + var(--safe-top) + ${rows}px)`,
    );
    return () => document.documentElement.style.removeProperty("--mchrome");
  });

  // The member drawer covers the conversation you are reading, so back takes
  // it away. Home deliberately does not register: it is a PLACE the
  // conversation sits inside, and popping it is exactly the move that made
  // back oscillate. See handleBack in App.svelte.
  syncLayer("drawer", () => S.membersOpen, () => (S.membersOpen = false));

  // ---- the tab bar ----
  // Which tab is lit is a fact about where you are, not a second piece of
  // state to keep in step: an open Inbox or You page is that tab, the DM area
  // is the Messages tab, anything else is Home. Inbox and You used to open a
  // sheet and a dialog OVER the tab bar, lighting nothing, with a × where the
  // tab should have been — four tabs, two navigation models. They are pages
  // now: the dialog is stamped `tab`, Modal draws it as a page that stops at
  // the tab bar, and the bar stays visible and says where you are.
  const tab = $derived(S.modal?.tab || (isDM ? "messages" : "home"));
  function openTab(which) {
    // The tab you are on: back to its own first page from wherever you
    // drilled to inside it, the way Guilds scrolls its list back to the top.
    if (S.modal?.tab === which) {
      const root = S.modalStack.find((m) => m.tab === which);
      if (root && S.modal !== root) {
        S.modal = root;
        S.modalStack = [];
      } else if (which === "social") openSocial({ tab: true }); // its views are inside its page
      return;
    }
    if (which === "inbox") openInbox({ tab: true });
    else if (which === "social") openSocial({ tab: true });
    else {
      S.modalStack = [];
      S.modal = { kind: "settings", tab: "you" };
    }
  }
  // Leaving a tab page for Guilds or Messages closes it; it is not a layer
  // the next tab should be opened on top of.
  function leaveTabPage() {
    if (!S.modal?.tab) return false;
    S.modal = null;
    S.modalStack = [];
    return true;
  }
  // The tab bar's measured height, for Modal's tab pages to stop above.
  let tabbarH = $state(0);
  $effect(() => {
    document.documentElement.style.setProperty("--tabbar-h", `${tabbarH}px`);
  });
  // The guild to go back to from Messages: the last non-DM one you stood in,
  // else the first in the rail. Remembered here, not persisted — the app's
  // own last-place memory already decides where a launch lands.
  let lastGuildId = "";
  $effect(() => {
    const g = activeGuild();
    if (g && g.kind !== "dm") lastGuildId = g.id;
  });
  function goHome() {
    if (leaveTabPage() && !isDM) return;
    // Tapping the tab you are on takes its list back to the top, as tab bars
    // do; the switcher is the long-press.
    if (tab === "home") {
      document.querySelector(".home-list .scroll")?.scrollTo({ top: 0, behavior: reducedMotion() ? "auto" : "smooth" });
      return;
    }
    const g = S.guilds.find((x) => x.id === lastGuildId) || S.guilds.find((x) => x.kind !== "dm");
    if (g) selectGuild(g.id, { browse: true });
    // No guild to go to yet: the tab is where you would make or join one, and
    // a tap that did nothing at all was the first thing a new account met.
    else openGuildSwitcher(null);
  }
  function goMessages() {
    if (leaveTabPage() && isDM) return;
    if (tab === "messages") return;
    openDMs({ browse: true });
  }
  // Badges: mentions are a number, anything else unread is a dot. The rail's
  // bubbles already carry per-guild counts; the tab says only whether there is
  // anything to go and look at.
  const homeUnread = $derived.by(() => {
    let count = 0;
    let mentions = 0;
    for (const g of S.guilds) {
      if (g.kind === "dm" || g.evicted) continue;
      const u = guildUnread(g);
      count += u.count;
      mentions += u.mentions;
    }
    return { count, mentions };
  });
  const dmUnread = $derived.by(() => {
    let count = 0;
    for (const d of dmList()) {
      if (!isPersonDM(d)) continue;
      count += guildUnread(d).count;
    }
    return count;
  });

  // ---- "⋯" top-bar menu ----
  // Everything ChatHeader offers on desktop (search, pins, call, invite, guild
  // management) is reachable here — ChatHeader itself never renders on phones.
  // openContextMenu presents these as a bottom action sheet on mobile.
  let searchOpen = $state(false);
  // Handed to lib/search.js so a filter chip in the results panel can type its
  // prefix into this field and put the caret back after it.
  let searchEl = $state(null);
  $effect(() => registerSearchInput(searchEl));
  // The search row is component-local, so the hardware-back ladder in App.svelte
  // cannot see it. Registering it as an overlay is what makes back close the row
  // instead of walking past it and exiting the app.
  $effect(() => {
    if (!searchOpen) return;
    return pushLayer("search", () => {
      closeSearch();
      searchOpen = false;
    });
  });

  function moreMenu(e) {
    const g = activeGuild();
    if (!g) return;
    const dm = g.kind === "dm";
    const inCall = S.voice && S.voice.channelId === S.activeChannelId;
    const chan = g.channels?.find((c) => c.id === S.activeChannelId);
    const muted = isMuted(S.activeChannelId, g.id);
    haptic("light"); // the sheet slides up from the far end of the screen; say it opened
    openContextMenu(
      e,
      [
        // The channel sheet (§2.6): the quick row above is what it is opened
        // for; this is the long tail. Jump to… is the field on the Guilds page.
        { label: "Notifications", header: true },
        ...LEVELS.map((l) => ({
          label: l.label,
          icon: l.id === "none" ? "bellOff" : "bell",
          active: notifLevel(S.activeChannelId, g.id) === l.id,
          onClick: () => setChannelNotifs(S.activeChannelId, l.id),
        })),
        { sep: true },
        { label: "Scheduled messages", icon: "clock", onClick: () => (S.modal = { kind: "scheduled" }) },
        { label: "Events", icon: "calendar", onClick: () => (S.modal = { kind: "events" }) },
        { label: "Disappearing messages", icon: "clock", onClick: () => (S.modal = { kind: "disappear", channelId: S.activeChannelId }) },
        !dm && g.canManage && chan && chan.type !== "voice" && {
          label: "Channel settings",
          icon: "gear",
          onClick: () => (S.modal = { kind: "channelTopic", channel: chan }),
        },
        { label: "Mark as read", icon: "check", onClick: () => markRead(S.activeChannelId) },
        // A panel's anchor is a message: offered where this account may post,
        // never to a bot-marked one (docs/CHANNEL-PANELS.md §4, §7).
        mayCreatePanel({
          guild: g,
          channel: chan,
          bot: !!memberByFpr(S.identity?.fingerprint)?.bot,
          mirrorNote: S.bridge && chan ? mirrorOnlyNote(S.bridge.policy, chan.id, !!g?.isOwner) : "",
        }) && { label: "New panel", icon: "list", onClick: () => (S.modal = { kind: "newPanel", channelId: chan.id }) },
        S.voice && !S.callStage && { label: "Open the call", icon: "screen", onClick: () => openCallStage() },
        !isNotesLike(g) &&
          !(dm && g.dmLeft && !inCall) &&
          (inCall
            ? { label: dm ? "End call" : "Leave the call", icon: "door", onClick: () => onLeaveVoice() }
            : { label: dm ? "Start a call" : "Join voice", icon: dm ? "phone" : "speaker", onClick: () => onJoinVoice() }),
        !dm && { sep: true },
        !dm && { label: "Guild settings", icon: "gear", onClick: openGuildHub },
        !isNotesLike(g) && { sep: true },
        !isNotesLike(g) && {
          label: leaveGuildLabel(g),
          icon: g.isOwner ? "trash" : "door",
          danger: true,
          onClick: () => confirmLeaveGuild(activeGuild()),
        },
      ],
      {
        title,
        actions: [
          { label: "Search", icon: "search", onClick: () => (searchOpen = true) },
          { label: "Pins", icon: "pin", onClick: () => (S.showPins = !S.showPins) },
          {
            label: muted ? "Unmute" : "Mute",
            icon: muted ? "bell" : "bellOff",
            onClick: () => toggleMute(S.activeChannelId),
          },
          !dm && g.canManage && {
            label: "Invite",
            icon: "personPlus",
            onClick: async () => (S.modal = { kind: "invite", code: await api.inviteCode(S.activeGuildId) }),
          },
        ],
      },
    );
  }

  // One drag at a time: claimed once the movement is clearly horizontal, then
  // the page (or the member panel) follows the finger.
  let drag = null; // {startX, startY, claimed, target, startFrac, prevX, prevT, vel}

  // Walk up from the touch target looking for something that scrolls sideways
  // under its own steam — a wide code block, a table. touch-action can't express
  // this (an ancestor's pan-y is intersected with every descendant), and the
  // page gesture would otherwise eat the only way to read the rest of the line.
  function inHScroller(el) {
    for (let n = el; n && n !== document.body; n = n.parentElement) {
      if (n.scrollWidth > n.clientWidth + 1) {
        const ov = getComputedStyle(n).overflowX;
        if (ov === "auto" || ov === "scroll") return true;
      }
    }
    return false;
  }

  function onTouchStart(e) {
    if (e.touches.length !== 1) return;
    // A lone finger means any earlier gesture is over, even if its touchend
    // never reached the shell (its target re-rendered away mid-drag). Drop the
    // old start point whether or not that drag was claimed: a touch that begins
    // in a textarea or sheet returns below before replacing it, and a stale
    // start would let its sideways move claim the page. A claimed drag is also
    // stood down, so the sync effects settle the page instead of leaving it
    // mid-slide.
    drag = null;
    if (dragging) {
      dragging = false;
      holdLayer();
    }
    // Don't hijack swipes that start in text inputs or overlays (sheets,
    // profile card, emoji picker) or on the floating call window, which runs its
    // own pointer drag — touch-action:none stops the BROWSER panning, not an
    // ancestor's touchmove listener, so without .dock here moving the call
    // window sideways dragged the page in behind it. The tab bar is a row of
    // buttons; a sideways slip across it is not a navigation.
    if (e.target.closest("textarea, input, .bs-sheet, .pop, .picker, .dock, .tabbar")) return;
    if (inHScroller(e.target)) return;
    const t = pointOf(e.touches[0]);
    drag = {
      startX: t.x,
      startY: t.y,
      claimed: false,
      target: null,
      startFrac: 0,
      prevX: t.x,
      prevT: performance.now(),
      vel: 0,
      // Message rows own leftward drags (swipe-to-reply); direction isn't
      // known yet, so just remember where the touch landed and decide at
      // claim time. The attribute is set by Message.svelte's action, touch
      // devices only.
      fromMsg: !!e.target.closest?.("[data-swipe-reply]"),
    };
  }

  function onTouchMove(e) {
    if (!drag) return;
    if (!e.touches[0]) return;
    const t = pointOf(e.touches[0]);
    const dx = t.x - drag.startX;
    const dy = t.y - drag.startY;
    if (!drag.claimed) {
      // Mostly-vertical movement is a scroll — let it go and stand down.
      if (Math.abs(dy) > 14 && Math.abs(dy) > Math.abs(dx)) {
        drag = null;
        return;
      }
      if (Math.abs(dx) < 12 || Math.abs(dx) < Math.abs(dy) * 1.4) return;
      // Swipe-to-reply (Message.svelte) owns leftward drags that start on a
      // message row — same shape as the .dock / inHScroller stand-downs, just
      // decided here because it needs the direction. Only while the page is
      // fully in and the member panel shut: a leftward drag with either
      // partly out is how it comes back, from anywhere. If the row's own
      // threshold never fires it just snaps back; the drag is not handed back
      // to us and that's fine.
      if (drag.fromMsg && dx < 0 && home === 0 && rightFrac === 0) {
        drag = null;
        return;
      }
      // Claim. Something already part-way owns the gesture; otherwise, from
      // the page a rightward swipe drags it out (back), a leftward one pulls
      // the member panel in; from Home a leftward swipe pulls the page back.
      drag.target =
        home > 0 ? (hasChannel ? "page" : null)
        : rightFrac > 0 ? "right"
        : dx > 0 ? "page"
        : canRight ? "right"
        : null;
      if (!drag.target) {
        drag = null;
        return;
      }
      drag.claimed = true;
      drag.startFrac = drag.target === "page" ? home : rightFrac;
      dragging = true;
      moving = true;
      clearTimeout(moveTimer);
    }
    const now = performance.now();
    if (now > drag.prevT) {
      // Exponentially-smoothed velocity so the release fling test isn't at the
      // mercy of one noisy final sample.
      const inst = (t.x - drag.prevX) / (now - drag.prevT);
      drag.vel = drag.vel * 0.7 + inst * 0.3;
    }
    drag.prevX = t.x;
    drag.prevT = now;
    const clamp = (v) => Math.max(0, Math.min(1, v));
    // The page travels the whole width; Home is revealed by exactly as much of
    // the page as has left.
    if (drag.target === "page") home = clamp(drag.startFrac + dx / vw);
    else rightFrac = clamp(drag.startFrac - dx / rightW);
  }

  // After a claimed drag, browsers can still synthesize a click at the touch
  // point — which would "tap" whatever row ended up under the finger. Belt
  // (preventDefault on touchend) and suspenders (a brief capture-phase click
  // eater) kill it.
  let ghostGuardUntil = 0;
  function onClickCapture(e) {
    if (performance.now() < ghostGuardUntil) {
      e.stopPropagation();
      e.preventDefault();
    }
  }

  function onTouchEnd(e) {
    if (!drag) return;
    if (drag.claimed) {
      if (e.cancelable) e.preventDefault();
      ghostGuardUntil = performance.now() + 400;
      const target = drag.target;
      dragging = false;
      holdLayer();
      // Deliberately NO haptic on the settle. Going back and forth is the
      // single most frequent gesture in the app and it is already fully
      // visible — the page is tracking your finger. A buzz on something you
      // do dozens of times an hour reads as a twitchy phone, not as feedback.
      // Haptics are kept for things you cannot see happen or cannot undo: a
      // long-press registering, a destructive confirm, a call ending.
      if (target === "page") {
        // Rightward velocity reveals Home. A page is a whole screen of travel,
        // so a third of the way is already a decision; asking for half made
        // every back-swipe a workout.
        const reveal = Math.abs(drag.vel) > 0.35 ? drag.vel > 0 : home > 0.34;
        home = reveal ? 1 : 0;
        S.drawerOpen = reveal;
      } else {
        // Opening-direction velocity for the member panel (leftward opens).
        const vel = -drag.vel;
        const open = Math.abs(vel) > 0.35 ? vel > 0 : rightFrac > 0.5;
        rightFrac = open ? 1 : 0;
        S.membersOpen = open;
      }
    }
    drag = null;
  }

  // Connection pill: a compact status line under the top bar. Hidden once
  // we're solidly online (peers connected, nothing healing) to stay quiet.
  const conn = $derived.by(() => {
    const n = S.netStatus;
    // App.svelte raises a full-width "Reconnecting…" bar when the core itself
    // has stopped answering, and everything this bar could say in that state is
    // a stale reading from the process that died. One of them wins, and it is
    // the one that knows.
    if (S.offline) return { show: false, cls: "offline", text: "" };
    if (!n) return { show: true, cls: "connecting", text: "Connecting…" };
    if (n.outOfSyncGuilds > 0)
      // Only when the feed is NOT already saying it. MessageList shows a full
      // out-of-sync banner for the open guild, and the pill floats over the top
      // of the feed — so both appeared at once, saying the same two words, with
      // the pill landing squarely on the banner's own sentence. The banner is
      // the more useful of the two (it explains what to do), so it wins; the
      // pill still covers the case where the guild you are LOOKING at is fine
      // and some other one is catching up.
      return {
        show: !activeGuild()?.outOfSync,
        cls: "syncing",
        text: "Catching up…",
      };
    if (n.peers > 0)
      return {
        show: false,
        cls: "online",
        text: `Online · ${n.peers} peer${n.peers === 1 ? "" : "s"}`,
      };
    // No peers: offline, unless we have no rendezvous configured at all (LAN-only).
    return {
      show: true,
      cls: "offline",
      text: n.hasBootstrap ? "Offline — reconnecting…" : "No peers yet",
    };
  });

  // Neither the shell nor the stack scrolls (both clip; see .stack). On an
  // engine without overflow:clip a script's scrollIntoView can still scroll
  // them sideways mid-slide, which offsets both pages from where their
  // transforms put them: snap it back the moment it happens.
  function onStrayScroll(e) {
    const el = e.currentTarget;
    if (el.scrollLeft || el.scrollTop) {
      el.scrollLeft = 0;
      el.scrollTop = 0;
    }
  }

  // Settled states, for the two things a transform cannot say: an element
  // that is entirely off screen or entirely covered should be invisible to
  // assistive tech and to focus, and — the containing-block trap — an element
  // at rest must carry NO transform, or every position:fixed sheet raised from
  // inside it is caged to its box instead of the viewport.
  const pageParked = $derived(home === 1 && !dragging);
  const homeCovered = $derived(home === 0 && !dragging);
</script>

<svelte:window onresize={() => (vw = viewport().w)} />

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="mshell"
  class:offline-shift={S.offline}
  onscroll={onStrayScroll}
  ontouchstart={onTouchStart}
  ontouchmove={onTouchMove}
  ontouchend={onTouchEnd}
  ontouchcancel={onTouchEnd}
  onclickcapture={onClickCapture}
>
  <div class="stack" onscroll={onStrayScroll}>
    <!-- HOME: the rail and the list, under the page. It slides a little the
         other way and dims as the page covers it — the parallax every native
         stack draws, and what makes the page read as ON TOP rather than
         beside. `style:` directives, not a style="" template: a template
         attribute is written back WHOLE on every change and invalidates the
         subtree under it sixty times a second. -->
    <section
      class="home"
      class:moving
      class:drag={dragging}
      class:covered={homeCovered}
      style:transform={home === 1 && !dragging ? "none" : `translateX(${-(1 - home) * 22}%)`}
      inert={homeCovered}
      aria-label="Guilds"
    >
      <div class="home-body">
        {#if activeGuild()}
          <div class="home-list">
            <ChannelList
              {onJoinVoice}
              {onLeaveVoice}
              {onToggleMute}
              {onToggleDeafen}
              {onToggleShare}
              {onToggleCamera}
            />
          </div>
        {:else}
          <!-- Nothing to list yet: the welcome cards live where the list will. -->
          <div class="home-list"><Welcome /></div>
        {/if}
      </div>
      <nav class="tabbar" aria-label="Sections" bind:offsetHeight={tabbarH}>
        <!-- A long-press on Guilds opens the switcher sheet, within thumb
             reach (§2.6). -->
        <button
          class="tab"
          class:on={tab === "home"}
          aria-current={tab === "home" ? "page" : undefined}
          onclick={goHome}
          use:longpress={{ handler: () => openGuildSwitcher(null) }}
        >
          <span class="tab-pill">
          <span class="tab-ic">
            <Icon name="hash" size={22} />
            {#if homeUnread.mentions > 0}<span class="tab-badge"><Badge count={homeUnread.mentions} ring="var(--bg-1)" /></span>
            {:else if homeUnread.count > 0}<span class="tab-dot"><Badge dot ring="var(--bg-1)" /></span>{/if}
          </span>
          <span class="tab-lbl">Guilds</span></span>
        </button>
        <button class="tab" class:on={tab === "messages"} aria-current={tab === "messages" ? "page" : undefined} onclick={goMessages}>
          <span class="tab-pill">
          <span class="tab-ic">
            <Icon name="bubble" size={22} />
            {#if dmUnread > 0}<span class="tab-badge"><Badge count={dmUnread} ring="var(--bg-1)" /></span>{/if}
          </span>
          <span class="tab-lbl">Messages</span></span>
        </button>
        <button
          class="tab"
          class:on={tab === "inbox"}
          aria-current={tab === "inbox" ? "page" : undefined}
          aria-label={S.inbox.unread > 0 ? `Inbox — ${S.inbox.unread} unread` : "Inbox"}
          onclick={() => openTab("inbox")}
        >
          <span class="tab-pill">
          <span class="tab-ic">
            <Icon name="bell" size={22} />
            {#if S.inbox.unread > 0}<span class="tab-badge"><Badge count={S.inbox.unread} ring="var(--bg-1)" /></span>{/if}
          </span>
          <span class="tab-lbl" aria-hidden="true">Inbox</span></span>
        </button>
        {#if S.socialOn}
          <button
            class="tab"
            class:on={tab === "social"}
            aria-current={tab === "social" ? "page" : undefined}
            onclick={() => openTab("social")}
          >
            <span class="tab-pill">
            <span class="tab-ic"><Icon name="members" size={22} /></span>
            <span class="tab-lbl">Social</span></span>
          </button>
        {/if}
        <button
          class="tab"
          class:on={tab === "you"}
          aria-current={tab === "you" ? "page" : undefined}
          aria-label="You — profile and settings"
          onclick={() => openTab("you")}
        >
          <span class="tab-pill">
          <span class="tab-ic tab-me">
            <Avatar
              name={S.displayName}
              emoji={S.identity.emoji}
              color={S.identity.color}
              image={S.identity.avatar}
              size={24}
            />
          </span>
          <span class="tab-lbl" aria-hidden="true">You</span></span>
        </button>
      </nav>
      <div class="home-dim" style:opacity={(1 - home) * 0.45}></div>
    </section>

    <!-- PAGE: the conversation. Pushed in from the right; at rest it carries
         no transform (see pageParked). -->
    <div
      class="page"
      class:moving
      class:drag={dragging}
      class:parked={pageParked}
      class:cramped
      bind:this={pageEl}
      style:transform={home === 0 && !dragging ? "none" : `translateX(${home * 100}%)`}
      inert={pageParked}
    >
      <header class="mtopbar">
        {#if parentChannel}
          <!-- Inside a forum post the left slot is a way OUT of it, not back to
               Home: the post isn't in the channel list. Home is still one
               swipe, or one more back, away. -->
          <button class="icon-btn" aria-label="Back to {parentChannel.name}" onclick={closePost}>
            <Icon name="back" size={20} />
          </button>
        {:else}
          <button
            class="icon-btn"
            aria-label={isDM ? "Back to messages" : "Back to channels"}
            onclick={() => returnToInbox() || (S.drawerOpen = true)}
          >
            <Icon name="back" size={20} />
          </button>
        {/if}
        <!-- The title is tappable, which is where a thumb goes first: same sheet as ⋯.
             The chevron is the only thing that says so before you tap it. -->
        <button class="mtitle" onclick={hasChannel ? moreMenu : undefined} disabled={!hasChannel}>
          {#if titleIcon}<span class="mtitle-ic"><Icon name={titleIcon} size={13} /></span>{/if}
          <span class="mtitle-block">
            <span class="mtitle-line">
              <span class="mtitle-text">{title}</span>
              {#if hasChannel}<span class="chev-down"><Icon name="chevron" size={12} /></span>{/if}
            </span>
            {#if subtitle}<span class="mtitle-sub">{subtitle}</span>{/if}
          </span>
        </button>
        {#if callBtn === "start"}
          <button class="icon-btn call-btn" aria-label="Call {title}" onclick={startCall}>
            <span class="call-disc"><Icon name="phone" size={20} /></span>
          </button>
        {:else if callBtn === "join"}
          <!-- They are on already: the same one tap, saying so. -->
          <button class="call-join" aria-label="Join the call with {title}, it's live" onclick={startCall}>
            <span class="live-dot" aria-hidden="true"></span>
            <Icon name="phone" size={16} />
            <span>Join</span>
          </button>
        {/if}
        {#if hasChannel && activeChannelObj && !S.callStage}<ViewToggle channel={activeChannelObj} compact />{/if}
        {#if hasChannel && activeChannelObj && !S.callStage}<PanelsButton channel={activeChannelObj} compact />{/if}
        {#if canRight && isDM}
          <!-- A DM's page from the right is its media; a guild channel's is
               the whole inspector. -->
          <button class="icon-btn" aria-label="Media and files" onclick={() => (S.membersOpen = true)}>
            <Icon name="image" />
          </button>
        {:else if canRight}
          <button class="icon-btn" aria-label="Members" onclick={() => (S.membersOpen = true)}>
            <Icon name="members" />
          </button>
        {/if}
        {#if hasChannel}
          <button class="icon-btn" aria-label="More options" onclick={moreMenu}>
            <Icon name="dots" size={18} />
          </button>
        {/if}
      </header>

      {#if searchOpen}
        <form class="msearch" onsubmit={(e) => runSearch(e)}>
          <Icon name="search" size={14} />
          <!-- type/enterkeyhint/autocapitalize: without them Android opens a
               capitalised keyboard with predictive text and an unlabelled return
               key, so searching for a handle or a code fragment autocorrects into
               something else and there is no visible way to run it. -->
          <input
            type="search"
            enterkeyhint="search"
            autocapitalize="none"
            autocorrect="off"
            spellcheck="false"
            placeholder="Search messages…"
            aria-label="Search messages"
            bind:this={searchEl}
            bind:value={S.searchQuery}
            oninput={() => queueSearch()}
            use:focusOnMount
          />
          <button
            type="button"
            class="icon-btn"
            aria-label="Close search"
            onclick={() => {
              closeSearch();
              searchOpen = false;
            }}
          >
            <Icon name="close" size={15} />
          </button>
        </form>
      {/if}

      <!-- A slim bar in the chrome, not a pill floating over the conversation.
           It used to sit at about a seventh of the way down the screen, centred,
           permanently, on top of whatever message was underneath it — a full line
           of text you could not read and could not dismiss. The reason it floated
           was that appearing and disappearing in normal flow shifted the feed; up
           here it shrinks the pane instead, and the feed is pinned to its newest
           message, so what moves is the history above rather than the line being
           read. -->
      {#if conn.show}
        <button class="conn {conn.cls}" onclick={nudge} aria-label="Reconnect">
          <span class="conn-dot"></span>
          <span class="conn-text">{conn.text}</span>
        </button>
      {/if}

      <main class="mchat" class:staging={S.callStage} class:with-chat={S.callStage && S.callStageChat}>
        {#if S.callStage && voiceStage.C}
          {@const VoicePanel = voiceStage.C}
          <VoicePanel
            {onLeaveVoice}
            {onToggleMute}
            {onToggleDeafen}
            {onToggleShare}
            {onToggleCamera}
          />
        {/if}
        {#if hasChannel}
          <!-- Mounted per-pane, not inside MessageList: a forum channel renders
               ForumView instead, and search results had nowhere to land there. And
               over the pane rather than above it, for the reason spelled out in
               App.svelte — a band in the flow slices the row underneath its bottom
               edge in half. -->
          <div class="chat-col" class:aside={S.callStage && S.callStageChat} class:behind={S.callStage && !S.callStageChat}>
          {#if S.callStage && S.callStageChat}
            <div class="stage-chat-head">
              <Icon name="hash" size={14} />
              <span class="stage-chat-name">{channelShort(S.voice?.channelId || S.joiningVoice) || "Chat"}</span>
              <button type="button" class="stage-chat-hide" aria-label="Hide chat" onclick={() => toggleCallStageChat()}>
                <Icon name="close" size={14} />
              </button>
            </div>
          {/if}
          <div class="pane-body">
            <!-- The covered view in its own stacking context, under the search
                 results: see the desktop shell. -->
            <div class="pane-view" inert={searchCovers}>
            {#if boardObj && forumBoard.C}
              {@const ForumView = forumBoard.C}
              <ForumView forum={boardObj} />
            {/if}
            {#if !boardObj || postObj}
              <!-- Same panel presentation as the desktop shell, always covering
                   here: a phone has no room to show a board beside a post. -->
              <div
                class="feedwrap"
                class:aspanel={!!postObj}
                class:folding={!!postObj && S.postFolding === postObj.id}
              >
                {#if postObj}
                  <PostHeader channel={postObj} />
                {/if}
                {#if dashObj}
                  <!-- One column of panel rows, each opening its sheet: see
                       the desktop shell. -->
                  <DashboardView channel={dashObj} />
                {:else}
                  <MessageList {onJoinVoice} onDropFiles={(files) => files.forEach((f) => composer?.attachFile(f))} />
                {/if}
                <TransfersStrip />
              <Composer bind:this={composer} />
              </div>
            {/if}
            </div>
            {#if searchTakeover.C}
              {@const SearchPanel = searchTakeover.C}
              <SearchPanel />
            {/if}
          </div>
          </div>
        {/if}
      </main>
    </div>
  </div>

  <!-- Scrim for the member panel: opacity tracks how far it is pulled in.
       `style:` rather than a style="" template, and pointer-events moved to a
       class: a template style attribute is written back WHOLE on every change,
       and replacing an element's entire inline declaration invalidates it and
       everything under it — sixty times a second. A style: directive writes the
       one property through the CSSOM instead, and opacity is not inherited, so
       nothing below it is touched. -->
  <button
    class="scrim"
    class:drag={dragging}
    class:moving
    class:lit={rightFrac > 0}
    style:opacity={rightFrac}
    aria-label="Close members"
    tabindex={rightFrac > 0 ? 0 : -1}
    onclick={() => (S.membersOpen = false)}
  ></button>

  <!-- Member panel: a drawer from the right edge, over the page. -->
  <!-- At rest fully open the transform is dropped entirely: a transformed
       ancestor becomes the containing block for position:fixed descendants,
       which would cage any bottom sheet opened from inside it (the profile
       card) into the drawer's box instead of the viewport. -->
  {#if canRight}
    <aside
      class="drawer right"
      class:drag={dragging}
      class:moving
      class:hidden={rightFrac === 0 && !dragging}
      style:width="{rightW}px"
      style:transform={rightFrac === 1 && !dragging
        ? "none"
        : `translateX(${(1 - rightFrac) * rightW}px)`}
      role="dialog"
      aria-label="Members"
      aria-hidden={rightFrac === 0}
    >
      <header class="mtopbar insp-bar">
        <button class="icon-btn" aria-label="Back to the conversation" onclick={() => (S.membersOpen = false)}>
          <Icon name="back" size={20} />
        </button>
        <span class="mtitle static"><span class="mtitle-text">{title}</span></span>
      </header>
      <Inspector docked={true} onClose={() => (S.membersOpen = false)} />
    </aside>
  {/if}
</div>

<style>
  /* Room for App.svelte's offline bar, which is fixed to the top of the
     viewport. Without this it would sit straight on top of the phone's own top
     bar — the channel name and the back arrow — for as long as the connection
     is down, which is exactly the mistake it was moved out of the way to fix on
     the desktop. */
  .mshell.offline-shift {
    --ob-total: calc(var(--offline-bar-h) + max(var(--safe-top), var(--sa-top, 0px)));
    margin-top: var(--ob-total);
    height: calc(100% - var(--ob-total));
  }
  /* The bar has ALREADY cleared the status bar — that inset is inside
     --ob-total, which is why the shell is pushed down by it — so neither page
     may clear it a second time. It did, and the phone showed a 52px band of
     nothing between the reconnect bar and the header: measured on the device,
     the bar ended at y=87, the shell began at 86, and the header's own content
     did not start until 138. */
  .mshell.offline-shift .mtopbar,
  .mshell.offline-shift .home {
    padding-top: 0;
  }
  .mshell {
    display: flex;
    flex-direction: column;
    height: 100%;
    overflow: hidden;
    /* clip, not just hidden: see .stack. */
    overflow: clip;
    background: var(--bg-2);
    /* Sit above the animated theme backdrop (App.svelte .theme-bg). */
    position: relative;
    z-index: 1;
    /* --sa-* / --kb come from MainActivity's inset bridge; env() is the iOS
       side of the same values. The Android WebView resolves env() to 0 for
       system bars, so on the phone this app actually ships to, env() alone
       meant the composer sat under the gesture pill and the whole feed sat
       under the keyboard. max() takes whichever platform answered.
       The shell pays only the keyboard. The gesture-bar inset is paid by the
       page that reaches the bottom edge, inside its own ground: paid here, it
       was a 24px strip of the shell's --bg-2 under Home's --bg-1 tab bar, a
       seam where the bar visibly stopped short of the screen's edge. */
    --inset-b: max(var(--safe-bottom), var(--sa-bottom, 0px));
    /* The keyboard, or the composer's dock panel in its place
       (ComposerDock.svelte), whichever is taller: the swap between the two
       then moves nothing above them. */
    padding-bottom: max(var(--kb, 0px), var(--dock-h, 0px));
    padding-left: max(var(--safe-left), var(--sa-left, 0px));
    padding-right: max(var(--safe-right), var(--sa-right, 0px));
  }
  /* The two pages fill THIS, not the shell: an absolutely positioned child
     of the shell would stretch over the shell's own padding — the keyboard
     and the gesture bar — and the composer would be back under the IME. */
  /* While the dock is up it pays the gesture bar inside itself, as the
     keyboard does; the page paying it again would sit the composer that much
     higher over the panel than over the keyboard. */
  :global(:root[data-dock]) .mshell {
    --inset-b: 0px;
  }
  .stack {
    position: relative;
    flex: 1;
    min-height: 0;
    overflow: hidden;
    /* overflow:hidden still makes a scroll container — one a user cannot
       scroll but a script can, and scrollIntoView scrolls every ancestor
       sideways as well as down. Opening a channel with unread messages lands
       the feed on its NEW divider while the page is still sliding in, from a
       box translated most of a screen to the right; the stack was scrolled
       that far to bring the divider into view. Desktop Chromium unwound it as
       the slide shrank the overflow; the Android WebView, running the slide
       on the compositor, left the page short of the left edge with Home
       showing beside it and the feed unpainted. clip makes the stack no
       scroll container at all, so there is nothing to scroll; `hidden` above
       stays for any engine without clip, where onStrayScroll snaps it back. */
    overflow: clip;
  }
  /* Press feedback for lib/touch.js's longpress action: until the sheet opens
     ~400ms later there is otherwise no sign the press registered, and on
     messages/channels/members the long-press is the ONLY route to the menu.
     Global because the nodes wearing it live in other components' scopes;
     mounted only inside the phone shell, which is exactly its audience. */
  :global(.lp-press) {
    transition: transform var(--dur-quick) ease, filter var(--dur-quick) ease;
    transform: scale(0.985);
    filter: brightness(1.18);
  }
  :global(:root[data-motion="reduced"]) :global(.lp-press) {
    transform: none;
  }
  /* Under an animated pack, let the backdrop show through: the outer shell goes
     transparent so only the inner panels (translucent bg-*) tint it — no
     double-dark stacking. */
  :global(:root[data-anim-bg]) .mshell {
    background: transparent;
  }

  /* ---- the two pages -------------------------------------------------- */
  .home,
  .page {
    position: absolute;
    inset: 0;
    display: flex;
    flex-direction: column;
    /* A slide across the whole pane is travel, not a state change, and sits
       above the motion tokens' band on purpose: at 150ms a full-width page
       teleports, at 320ms it arrives. Same figure the forum post panel uses. */
    transition: transform 320ms var(--ease-out);
  }
  .home {
    z-index: 1;
    background: var(--bg-1);
    padding-top: max(var(--safe-top), var(--sa-top, 0px));
  }
  .page {
    z-index: 2;
    background: var(--bg-2);
    /* Under the composer: the page's own ground runs to the screen's edge. */
    padding-bottom: var(--inset-b);
    /* The page's left edge is where the depth is read: a contact shadow plus a
       wide falloff onto the dimmed Home behind it. */
    box-shadow:
      -1px 0 4px rgba(0, 0, 0, 0.28),
      -12px 0 40px rgba(0, 0, 0, 0.45);
  }
  :global(:root[data-anim-bg]) .page {
    background: transparent;
  }
  /* A page at rest off screen and a Home at rest covered are gone, not
     merely elsewhere: invisible to focus and to screen readers (inert above)
     and skipped by the compositor. The delayed-visibility trick hides them
     only once the slide has landed, never on the way in. */
  .page.parked,
  .home.covered {
    visibility: hidden;
    transition:
      transform 320ms var(--ease-out),
      visibility 0s linear 320ms;
  }
  .home.drag,
  .page.drag {
    transition: none;
  }
  /* Promote both to their own compositor layer for the duration of a travel —
     and only for that duration. An untransformed page moving under a finger
     is repainted at its new position on every frame; on its own layer the
     same movement is the compositor re-placing a texture. will-change is left
     OFF at rest deliberately: a permanent layer costs its texture in video
     memory on every phone, awake or not, and there are two of these. */
  .home.moving,
  .page.moving {
    will-change: transform;
  }
  .home-dim {
    position: absolute;
    inset: 0;
    background: var(--scrim);
    pointer-events: none;
    z-index: 3;
  }
  :global(:root[data-motion="reduced"]) .home,
  :global(:root[data-motion="reduced"]) .page,
  :global(:root[data-motion="reduced"]) .page.parked,
  :global(:root[data-motion="reduced"]) .home.covered {
    transition: none;
  }

  /* ---- Home ------------------------------------------------------------ */
  .home-body {
    flex: 1;
    min-height: 0;
    display: flex;
  }
  .home-rail {
    flex-shrink: 0;
    width: 64px;
    border-right: 1px solid var(--border);
    /* GuildRail is only as tall as its guild buttons, so below them Home's
       --bg-1 showed through where --bg-0 should be — a seam down the strip at
       any height. Make the rail fill its column. */
    display: flex;
  }
  .home-rail > :global(.rail) {
    flex: 1;
  }
  .home-list {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  /* The desktop grid gives these panels their size; inside Home they must be
     told to fill, or the channel column collapses to its content height and
     the member panel shrinks to content width (leaving a dead, unclickable
     strip). */
  .home-list > :global(.cols) {
    flex: 1;
    min-height: 0;
    border-right: none;
  }
  /* The row at the foot of the channel list — your face, your name, the gear
     — is what the You tab is. Two bottom bars saying the same thing is one
     too many, and the tab is the one under the thumb. */
  .home-list :global(.me-row) {
    display: none;
  }
  .home-list > :global(.welcome) {
    overflow-y: auto;
  }

  /* The tab bar. Four destinations along the bottom edge, where a thumb rests,
     instead of a hamburger at the far top-left where it does not. The bar's
     own ground is opaque so the list scrolls under it cleanly, and it runs
     on under the gesture-bar inset to the screen's edge: the bar owns the
     strip beneath it rather than leaving it to whatever is behind. Content
     box, so the inset adds to the 62px rather than coming out of the tabs. */
  .tabbar {
    flex: none;
    display: flex;
    align-items: stretch;
    box-sizing: content-box;
    /* 62: room for the pill (icon over label, 50 high) with air above and
       below it, inside the bar. */
    height: 62px;
    background: var(--bg-1);
    border-top: 1px solid var(--border);
    padding: 0 var(--sp-1) var(--inset-b);
  }
  /* Each tab is the full quarter of the bar (the touch target); what is drawn
     is the icon over its label, centred. The current section is told by ink
     and weight: its symbol and its word turn accent and the word goes to 650.
     Nothing is drawn round it. It used to sit in a filled, edged box, which
     is the box-round-the-selection the rest of the app no longer draws
     (Segmented, lib/flat.test.mjs). `.tab-pill` is only the layout box now;
     the name stays because the spec addresses it. */
  .tab {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-micro);
    font-weight: 500;
    -webkit-user-select: none;
    user-select: none;
    -webkit-tap-highlight-color: transparent;
  }
  .tab:focus-visible {
    outline: none;
  }
  .tab-pill {
    position: relative;
    isolation: isolate;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 3px;
    box-sizing: border-box;
    /* One width for every pill, so moving between sections does not change
       the shape; it narrows only on a screen whose tabs are narrower. */
    width: 84px;
    max-width: calc(100% - 6px);
    padding: 6px 8px;
    border-radius: var(--radius-lg);
    transition:
      color var(--dur-quick) ease,
      transform var(--dur-quick) ease;
  }
  .tab:active .tab-pill {
    color: var(--text);
    transform: scale(var(--press-scale));
  }
  .tab.on .tab-pill {
    color: var(--accent-hover);
    font-weight: 650;
  }
  .tab:focus-visible .tab-pill {
    box-shadow: 0 0 0 2px var(--accent);
  }
  :global(:root[data-motion="reduced"]) .tab-pill {
    transform: none;
    transition: none;
  }
  .tab-ic {
    position: relative;
    display: grid;
    place-items: center;
    width: 28px;
    height: 24px;
  }
  .tab-lbl {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    line-height: 1.1;
    letter-spacing: 0.01em;
  }
  /* Where the unread mark sits on a tab's icon; the mark itself is <Badge>,
     an accent count (never red) or the quiet dot, cut out of the bar's own
     ground so it reads as a sticker on the icon. */
  .tab-badge {
    position: absolute;
    top: -4px;
    left: 16px;
    display: flex;
  }
  .tab-dot {
    position: absolute;
    top: 0;
    right: 0;
    display: flex;
  }

  /* ---- the page's chrome ---------------------------------------------- */
  .mtopbar {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    /* Kit's bar: 56. */
    height: 56px;
    flex-shrink: 0;
    padding: 0 6px;
    padding-top: max(var(--safe-top), var(--sa-top, 0px));
    box-sizing: content-box;
    background: var(--bg-1);
    border-bottom: 1px solid var(--hairline);
    position: relative;
    z-index: 5;
  }
  .mtitle {
    display: flex;
    align-items: center;
    gap: 5px;
    flex: 1;
    min-width: 0;
    font-weight: 600;
    font-size: var(--fs-body);
    /* It's a button now (opens the channel sheet) — keep the plain-text look. */
    background: transparent;
    color: var(--text);
    text-align: left;
    padding: 10px 4px;
    min-height: var(--tap-min);
    border-radius: var(--radius-sm);
  }
  .mtitle-ic {
    display: flex;
    flex-shrink: 0;
    color: var(--text-faint);
  }
  .mtitle-block {
    display: flex;
    flex-direction: column;
    min-width: 0;
    flex: 1;
  }
  .mtitle-line {
    display: flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
  }
  .mtitle-sub {
    color: var(--text-muted);
    font-size: var(--fs-small);
    font-weight: 400;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .mtitle.static {
    pointer-events: none;
  }
  .mtitle-text {
    font-family: var(--display-font);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .chev-down {
    display: flex;
    flex-shrink: 0;
    color: var(--text-faint);
    transform: rotate(90deg);
  }
  .mtitle:active:not(:disabled) {
    background: var(--bg-3);
  }
  .mtitle:disabled {
    color: var(--text);
    opacity: 1;
  }
  .icon-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: max(44px, var(--tap-min));
    height: max(44px, var(--tap-min));
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text-muted);
    flex-shrink: 0;
    position: relative;
  }
  .icon-btn:active {
    background: var(--bg-3);
  }
  /* The call: a 48px target around a 40px accent disc. The one tinted thing on
     the bar, because it is the one thing on it a phone is for; the accent ink
     on its own soft fill clears 4.5:1 in both themes. */
  .icon-btn.call-btn {
    width: max(48px, var(--tap-min));
    height: max(48px, var(--tap-min));
    flex-shrink: 0;
    padding: 0;
    border-radius: 50%;
    color: var(--accent);
  }
  .icon-btn.call-btn:active {
    background: transparent;
  }
  .call-disc {
    display: grid;
    place-items: center;
    flex: none;
    width: 40px;
    height: 40px;
    border-radius: 50%;
    background: var(--accent-soft);
    transition: scale var(--dur-quick) var(--ease-out), background var(--dur-quick) ease;
  }
  .icon-btn.call-btn:active .call-disc {
    scale: var(--press-scale);
    background: color-mix(in srgb, var(--accent) 26%, transparent);
  }
  /* They are already on: the live red the desktop's "Live · Join" wears. */
  .call-join {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
    position: relative;
    height: 36px;
    padding: 0 14px;
    margin: 0 2px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--danger) 12%, transparent);
    border: 1px solid color-mix(in srgb, var(--danger) 50%, transparent);
    color: var(--danger-text);
    font-size: var(--fs-compact);
    font-weight: 600;
    background-clip: padding-box;
  }
  /* A 36px pill on the bar, a 48px target under the thumb. */
  .call-join::after {
    content: "";
    position: absolute;
    inset: -6px -2px;
  }
  .call-join:active {
    scale: var(--press-scale);
  }
  .call-join .live-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--danger);
    animation: m-live-pulse 1.4s ease-in-out infinite;
  }
  @keyframes m-live-pulse {
    50% {
      opacity: 0.35;
    }
  }
  :global(:root[data-motion="reduced"]) .call-join .live-dot {
    animation: none;
  }
  .pane-body {
    position: relative;
    isolation: isolate;
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
  }
  .pane-view {
    position: relative;
    isolation: isolate;
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
  }
  .feedwrap {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
  }
  /* A post covers here — a phone has no room for a board beside one. Transform
     and opacity only: this slides over a mounted board. */
  .feedwrap.aspanel {
    position: absolute;
    inset: 0;
    /* Above everything the board paints, including its own sticky toolbar and
       floating controls — a panel that a search field shows through is not a
       panel. .pane-view isolates so this stays local. */
    z-index: var(--z-raised);
    background: var(--bg-1);
    animation: post-in 0.32s var(--ease-spring) both;
  }
  /* The same journey, backwards. See the note on the desktop shell's copy. */
  .feedwrap.aspanel.folding {
    /* 220ms — POST_FOLD_MS in state.svelte.js. Change both or neither. */
    animation: post-out 220ms var(--ease-out) both;
    pointer-events: none;
  }
  @keyframes post-in {
    from {
      opacity: 0;
      transform: translateX(22px);
    }
  }
  @keyframes post-out {
    to {
      opacity: 0;
      transform: translateX(22px);
    }
  }
  :global(:root[data-motion="reduced"]) .feedwrap.aspanel,
  :global(:root[data-motion="reduced"]) .feedwrap.aspanel.folding {
    animation: none;
  }
  /* Mobile search row (under the top bar): feeds the shared search pipeline;
     results render in the SearchPanel inside the feed. */
  .msearch {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-shrink: 0;
    padding: 6px 10px 6px 14px;
    background: var(--bg-1);
    border-bottom: 1px solid var(--border);
    color: var(--text-muted);
    transition: border-color var(--dur-standard) ease;
  }
  /* A phone with a keyboard attached still tabs through this. The input drops
     its own border so the global focus rule has nothing to draw on; the row
     carries the state instead. */
  .msearch:focus-within {
    border-bottom-color: var(--accent);
    color: var(--accent-hover);
  }
  .msearch input {
    flex: 1;
    min-width: 0;
    background: transparent;
    border: none;
    font-size: 16px; /* stops iOS focus zoom */
    padding: 8px 0;
    color: var(--text);
  }
  .msearch input:focus {
    outline: none;
    box-shadow: none;
  }
  /* type="search" draws the engine's own clear glyph — a blue × beside the
     row's ×, two crosses with two meanings in one field. The row's × closes
     the search and clears it with it, so it is the only one. */
  .msearch input::-webkit-search-cancel-button {
    -webkit-appearance: none;
    appearance: none;
    display: none;
  }
  .mchat {
    flex: 1;
    display: flex;
    flex-direction: column;
    min-height: 0;
    overflow: hidden;
    /* The connection pill anchors to this box. */
    position: relative;
    /* Was pan-y. touch-action intersects down the ancestor chain, so pan-y here
       made every descendant unpannable sideways — including Message's
       `pre { overflow-x: auto }`, whose scrollbar was physically impossible to
       move, leaving the rest of every long code line unreadable. Both axes,
       still no pinch-zoom; the page gesture does its own axis discrimination
       in JS (onTouchMove) and stands down inside a horizontal scroller. */
    touch-action: pan-x pan-y;
  }
  .mchat.staging {
    flex-direction: row;
  }
  /* On a phone the tiles take the glass. Minimize is the way back; a swipe
     can still walk out to Home from here. */
  .mchat.staging :global(.voice-panel) {
    position: fixed;
    inset: 0;
    z-index: 50;
    flex: 1;
    min-width: 0;
    min-height: 0;
    max-height: none;
    border-bottom: none;
    padding-top: max(14px, var(--safe-top), var(--sa-top, 0px));
    padding-bottom: max(14px, var(--safe-bottom), var(--sa-bottom, 0px));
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
    width: var(--tap-min);
    height: var(--tap-min);
    padding: 0;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
  }
  /* Connection bar: a slim strip under the header, tappable to force a
     reconnect. Full width and in flow, so it can never sit on a message. */
  .conn {
    flex: none;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 7px;
    width: 100%;
    /* Short on purpose — it is a status line, not a control worth a 48px row,
       and every pixel it takes is a pixel of conversation. The whole strip is
       the tap target, which is far wider than the floor asks for even if it is
       shorter than it. */
    min-height: 30px;
    padding: 0 16px;
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
    border: none;
    border-bottom: 1px solid var(--border);
    border-radius: 0;
  }
  .conn-text {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* Kit's status mark, 12px: the shape carries the meaning, so colour never
     does alone. Working is a ring with a gap in ink2 that steps round at ten a
     second; a fault is a danger square. */
  .conn-dot {
    width: 12px;
    height: 12px;
    box-sizing: border-box;
    flex-shrink: 0;
  }
  .conn.connecting,
  .conn.syncing {
    background: color-mix(in srgb, var(--accent) 22%, var(--bg-1));
  }
  .conn.connecting .conn-dot,
  .conn.syncing .conn-dot {
    border: 2px solid var(--text-muted);
    border-top-color: transparent;
    border-radius: var(--radius-pill);
    animation: conn-tick 1s steps(10) infinite;
  }
  .conn.offline {
    background: color-mix(in srgb, var(--danger, #d9534f) 24%, var(--bg-1));
  }
  .conn.offline .conn-dot {
    width: 10px;
    height: 10px;
    margin: 1px;
    background: var(--danger, #d9534f);
  }
  @keyframes conn-tick {
    to {
      rotate: 1turn;
    }
  }

  /* ---- the member panel ---------------------------------------------- */
  /* A scrim whose opacity tracks the drag. Deliberately a plain dim, NOT a
     full-screen backdrop-filter blur: this element is live while a finger
     drags at 60fps, and blurring the whole viewport every frame is what melted
     the GPU last time. A solid scrim composites for free. */
  .scrim {
    position: fixed;
    inset: 0;
    background: var(--scrim);
    z-index: 60;
    border: none;
    transition: opacity var(--dur-calm) ease;
    /* Fully transparent and out of the way unless the panel is showing. This
       is a class rather than an inline pointer-events value because it changes
       exactly twice per gesture, while opacity changes every frame — keeping
       them apart is what lets the per-frame write be opacity alone. */
    pointer-events: none;
  }
  .scrim.lit {
    pointer-events: auto;
  }
  .drawer {
    position: fixed;
    top: 0;
    bottom: 0;
    z-index: 61;
    display: flex;
    background: var(--bg-1);
    /* Contact shadow + wide ambient falloff: the panel floats OVER the page
       rather than abutting it. */
    box-shadow:
      0 0 4px rgba(0, 0, 0, 0.3),
      0 0 40px rgba(0, 0, 0, 0.55);
    /* Slide via inline transform; hide the fully-closed panel only after the
       slide-out finishes (the delayed-visibility trick), never on the way in. */
    transition:
      transform var(--dur-calm) var(--ease-out),
      visibility 0s linear var(--dur-calm);
  }
  .drawer:not(.hidden) {
    transition: transform var(--dur-calm) var(--ease-out);
    visibility: visible;
  }
  .drawer.hidden {
    visibility: hidden;
  }
  .drawer.drag,
  .scrim.drag {
    transition: none;
  }
  .drawer.moving {
    will-change: transform;
  }
  .scrim.moving {
    will-change: opacity;
  }
  /* The panel is position:fixed, so the shell's own insets don't reach it:
     it pads itself. Without the bottom one the last member rows sit under the
     gesture nav bar. */
  .drawer {
    padding-top: max(var(--safe-top), var(--sa-top, 0px));
    padding-bottom: calc(max(var(--safe-bottom), var(--sa-bottom, 0px)) + max(var(--kb, 0px), var(--dock-h, 0px)));
  }
  /* A hairline edge highlight so the panel's rim catches the light. */
  .drawer.right {
    right: 0;
    padding-right: max(var(--safe-right), var(--sa-right, 0px));
    border-left: 1px solid color-mix(in srgb, var(--text) 8%, transparent);
  }
  .drawer.right {
    flex-direction: column;
    border-left: none;
  }
  /* The drawer pads the status bar itself (above); its bar must not again. */
  .drawer .insp-bar {
    padding-top: 0;
  }
  .drawer.right > :global(.insp),
  .drawer.right > :global(.panel) {
    flex: 1;
    min-width: 0;
    border-left: none;
  }
  /* Landscape on a handset: ~393px of height, of which the top bar and the
     composer's two-row tray already claim half. Trim the chrome rather than
     leave two messages visible. (The app doesn't lock orientation — people
     rotate to read a wide code block or watch a shared screen.) */
  @media (max-width: 768px) and (max-height: 500px) {
    .mtopbar {
      height: 44px;
    }
    .conn {
      top: 4px;
      min-height: 32px; /* still a real target; the pill is not a primary action */
      font-size: var(--fs-compact);
    }
    .home-rail {
      width: 56px;
    }
    .tabbar {
      height: 48px;
    }
    .tab {
      flex-direction: row;
      gap: 6px;
    }
  }
  /* See `cramped`. Folded to the status-bar inset, not removed: in landscape
     the status bar is usually still drawn, and the page has no inset of its
     own above the feed. */
  .page.cramped .mtopbar {
    height: 0;
    border-bottom-width: 0;
    box-shadow: none;
  }
  .page.cramped .mtopbar > * {
    display: none;
  }
  /* The rest of what stands between the feed and the composer goes with it:
     the connection bar is still one tap away once the keyboard is down, and the
     typing line reserves its height even when nobody is typing. */
  .page.cramped .conn,
  .page.cramped :global(.typing-line) {
    display: none;
  }
  /* What is left can still be shorter than the composer itself. Overflow then
     spills off the top — the history — instead of off the bottom, where the
     text being typed is. */
  .page.cramped .feedwrap {
    justify-content: flex-end;
  }
  /* And the composer's own bottom gutter, which sits on the keyboard here:
     those 8px are what the input box was missing to fit a 336px keyboard. */
  .page.cramped :global(.composer.mobile) {
    padding-bottom: 0;
  }
  /* The narrow floor: at 360px a guild channel shows back/title/members/⋯, and
     at an 8px gap the title ellipsises to about two words.
     LONGHAND, deliberately. This used to be `padding: 0 2px`, and the shorthand
     reset the bar's padding-top — the status-bar inset set above — to 0 on
     every phone 400px wide or narrower. A Galaxy S24+ is 384; the emulator
     the fix was measured on is 412. That is the whole story of "the header
     touches the status bar", and tokens.test.mjs now refuses the shorthand. */
  @media (max-width: 400px) {
    .mtopbar {
      gap: var(--sp-1);
      padding-inline: 2px;
    }
  }
</style>
