<script>
  import { limitsLine } from "./lib/largefile.js";
  import { edgeFade } from "./lib/edgefade.js";
  import { cleanCopy } from "./lib/cleancopy.js";
  import { strangerLine } from "./lib/contactdevices.js";
  import { systemNote } from "./lib/systemnote.js";
  // The feed: date dividers, consecutive-sender grouping, drag-and-drop
  // attachments, pins/search panels, and the out-of-sync banner.
  import { feedTabs } from "./lib/feedtabs.js";
  import Icon from "./Icon.svelte";
  import { isNotesLike } from "./lib/notes.js";
  import EmptyState from "./EmptyState.svelte";
  import { pushLayer } from "./lib/navstack.svelte.js";
  import Message from "./Message.svelte";
  import PanelStrip from "./PanelStrip.svelte";
  import { isPanelAnchor } from "./lib/panels.js";
  import ArchiveMessage from "./ArchiveMessage.svelte";
  import PendingMessage from "./PendingMessage.svelte";
  import Avatar from "./Avatar.svelte";
  import BottomSheet from "./BottomSheet.svelte";
  import { haptic } from "./lib/touch.js";
  import { tooltip } from "./lib/tooltip.js";
  import { isEmote } from "./lib/emote.js";
  import {
    S,
    activeGuild,
    activeChannel,
    registerFeed,
    registerFeedReveal,
    feedLandsOnNew,
    loadArchiveNewer,
    trimLoadedHistory,
    scrollSoon,
    feedNearBottom,
    jumpToMessage,
    memberByFpr,
    leaveGuildNow,
    nameFor,
    voiceMembersFor,
    nameColorFor,
    flash,
    markRead,
    loadOlder,
    retryHistory,
    clockOpts,
    nudge,
    refreshGuilds,
    selectChannel,
    selectGuild,
    openCallStage,
    archiveChannel,
    loadArchiveOlder,
    toggleMemberPanel,
    postParentOf,
    setPref,
    appLocale,
    openGuildPage,
  } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { PERM, has } from "./lib/perms.js";
  import { evictedCopy } from "./lib/evicted.js";
  import { syncBannerActions, cannotRepairText } from "./lib/syncbanner.js";
  import { seatBannerLines } from "./lib/seatbanner.js";
  import { meetingLifeLine } from "./lib/meetinglife.js";
  import { plainSnippet } from "./lib/snippet.js";
  import { recordText } from "./lib/callflow.js";
  import { deviceNote, DEVICE_VERIFY, DEVICE_VERIFIED } from "./lib/devicenote.js";
  import { gameAt, isGameToken } from "./lib/games.js";
  import { msOf, rangeLabel, archiveRunStarts } from "./lib/chronicle.js";
  import { authorName } from "./lib/mirror.js";
  import { archiveSpot, linkNoteParts, linkNotes, mergeLinkNotes, seamText, showSeam } from "./lib/provenance.js";
  import { mirrorEnded, startedAt } from "./lib/bridgechip.js";
  import { threadsBySource } from "./lib/threadlinks.js";
  import { entriesFor } from "./lib/outbox.svelte.js";
  import { untrack, tick, onDestroy } from "svelte";
  import { pointOf } from "./lib/place.js";
  import { atRest, noScrollAnchor } from "./lib/scrollrest.js";
  import { continuesGroup } from "./lib/grouping.js";
  import { dayLabel } from "./lib/daylabel.js";
  import { refreshReceipts } from "./lib/receipts.svelte.js";
  import { showInspectorTab } from "./lib/inspector.svelte.js";
  // WebKit has no scroll anchoring: older pages go in only at rest (pageBack).
  const waitForRest = noScrollAnchor();

  let { onDropFiles, onJoinVoice } = $props();

  let feedEl = $state(null);
  let atBottom = $state(true);
  let lastScrollTop = 0;
  let layoutHold = 0; // until then, scroll events are the layout settling, not the reader
  $effect(() => registerFeed(feedEl));

  // Below this the full hover bar cannot be reserved without leaving the text a
  // ribbon: 250px of gutter out of a 640px feed still reads at ~45 characters,
  // out of a 483px forum panel it would leave 180px.
  const NARROW_BAR = 640;
  let barNarrow = $state(false);

  // A row the feed keeps in view while the room around it changes: Reply and
  // Edit on a phone ask for it (lib/kbfocus.js keepInView), because the
  // keyboard and the reply strip are about to take a third of the screen.
  // It is decided here, in the passes that would otherwise pin the feed to
  // the newest message, so the conversation has one scroll writer. Two used
  // to take turns: this file pinned to the bottom on every resize, and a
  // frame later kbfocus pulled the replied-to row back down, and the feed
  // shook between the two for the length of the keyboard's arrival.
  //
  // The hold ends after a moment, when its row leaves the DOM, or when the
  // reader touches the feed.
  let held = null; // { row, until }
  function placeHeld() {
    if (!held || !feedEl) return false;
    if (!held.row.isConnected || performance.now() > held.until) {
      held = null;
      return false;
    }
    const ch = feedEl.clientHeight;
    const st = feedEl.scrollTop;
    const max = Math.max(0, feedEl.scrollHeight - ch);
    const f = feedEl.getBoundingClientRect();
    const r = held.row.getBoundingClientRect();
    const top = r.top - f.top + st;
    const bottom = top + r.height;
    // Where the feed would be without the row (the newest message, or where
    // the reader left it), then the least movement that shows the row: its
    // top, or for a row taller than the feed, its last lines, the part
    // nearest the reply.
    let want = atBottom ? max : st;
    if (bottom > want + ch) want = bottom - ch + 8;
    else if (top < want) want = r.height + 16 > ch ? bottom - ch + 8 : top - 8;
    want = Math.round(Math.min(max, Math.max(0, want)));
    // Following the newest message would take the row off the screen at the
    // next resize: the reader is on this row now.
    if (want < max - 1) atBottom = false;
    if (Math.abs(want - st) > 1) {
      feedEl.scrollTop = want;
      lastScrollTop = want;
    }
    return true;
  }

  // Keep the feed pinned to the newest message while the user is at the bottom,
  // even as late-loading content (images, embeds, avatars, custom fonts) grows
  // the thread AFTER the initial scroll. Without this, opening a channel scrolls
  // to "bottom" before images lay out, then the images push the real bottom down
  // and strand the reader above the latest message. A ResizeObserver re-pins on
  // every size change as long as we were already at the bottom.
  $effect(() => {
    if (!feedEl) return;
    let lastW = feedEl.clientWidth;
    let lastH = feedEl.clientHeight;
    viewH = lastH;
    const repin = () => {
      const w = feedEl.clientWidth;
      const h = feedEl.clientHeight;
      viewH = h;
      if (w !== lastW || h !== lastH) {
        layoutHold = performance.now() + 500;
        // Every cached height was measured at the old width. Kept, they
        // described a different layout: crossing the phone breakpoint measured
        // rows at a transient sliver of a width, cached advances of thousands
        // of pixels, and the "known heights" fast path then never looked again
        // — 128,000px of feed with two rows in it.
        if (w !== lastW) {
          const anchor = atBottom ? null : takeAnchor();
          advance.clear();
          guessed.clear();
          typeMean.clear();
          typeSamples.clear();
          measure();
          applyPads();
          settle(atBottom, anchor);
        }
        lastW = w;
        lastH = h;
      }
      // The hover bar's gutter is reserved out of every row, so the pane has to
      // say which of the two reservations it can afford. Its OWN width, not the
      // window's: the same feed is 1290px wide in a maximised window and 483px
      // inside a forum post panel, and clientWidth is in the zoom-local pixels
      // the bar is laid out in, so the app's 125%/150% steps fall out of this
      // for free rather than needing a second rule.
      barNarrow = feedEl.clientWidth < NARROW_BAR;
      if (!placeHeld() && atBottom) feedEl.scrollTop = feedEl.scrollHeight;
      // A row that changed height is a row whose cached advance is now a lie,
      // and the window is sized from those numbers, so the next pass reads
      // them again before it decides anything.
      heightsStale = true;
      scheduleWindow();
    };
    // A fixed-height scroll container's OWN box doesn't change as content grows,
    // so we observe its children (each message row) — an image loading grows a
    // row, which re-pins us. New rows are observed as they're added. The two
    // spacers are skipped deliberately: their height is an OUTPUT of the
    // measure pass, so observing them would feed it back into itself.
    const ro = new ResizeObserver(repin);
    const hold = (e) => {
      e.preventDefault();
      held = { row: e.detail.row, until: performance.now() + e.detail.ms };
      placeHeld();
    };
    const letGo = () => (held = null);
    feedEl.addEventListener("feedhold", hold);
    feedEl.addEventListener("touchstart", letGo, { passive: true });
    feedEl.addEventListener("wheel", letGo, { passive: true });
    ro.observe(feedEl); // container resize (e.g. mobile keyboard opening)
    const watch = () => {
      for (const child of feedEl.children) if (!child.classList.contains("vs")) ro.observe(child);
    };
    watch();
    const mo = new MutationObserver(watch);
    mo.observe(feedEl, { childList: true });
    return () => {
      ro.disconnect();
      mo.disconnect();
      feedEl.removeEventListener("feedhold", hold);
      feedEl.removeEventListener("touchstart", letGo);
      feedEl.removeEventListener("wheel", letGo);
      held = null;
    };
  });

  // An archive card open in a row (ArchiveCard) holds the feed where it is:
  // the reader is looking at that row, as if they had scrolled up to it, so
  // nothing pins the feed to the newest message underneath the card. When the
  // last card closes, the feed is at the bottom again only if it really is.
  $effect.pre(() => {
    const held = S.archiveCardHold > 0;
    untrack(() => {
      if (held) atBottom = false;
      else if (feedEl) atBottom = feedNearBottom();
    });
  });

  // Entrance animation: only a genuinely-APPENDED newest message animates in.
  // Channel switches, history loads, and jump-to-message replacements render
  // statically — old rows never re-animate.
  let animateId = $state("");
  let prevCh = null;
  let prevLastId = "";
  let prevIds = new Set();
  $effect(() => {
    const msgs = S.messages;
    const ch = S.activeChannelId;
    untrack(() => {
      const ids = new Set(msgs.map((m) => m.id));
      const last = msgs[msgs.length - 1];
      // Append = same conversation AND the previous tail is still present
      // (a wholesale replacement — switch/jump — drops it).
      // An empty previous list is a channel loading, not a conversation:
      // the first page arriving after a switch is not "a new message".
      const appended = ch === prevCh && !!prevLastId && ids.has(prevLastId);
      // Your own message has already arrived on screen as its pending row
      // (PendingMessage eases in); the stored row replaces it in place.
      const mine = last?.sender === S.identity.fingerprint;
      if (last && appended && !mine && !prevIds.has(last.id)) animateId = last.id;
      else if (!appended) animateId = "";
      prevCh = ch;
      prevIds = ids;
      prevLastId = last?.id || "";
    });
  });

  function parseInvite(content) {
    try {
      const n = JSON.parse(content);
      if (n && (n.op === "offered" || n.op === "joined") && n.guild) return n;
    } catch {
      /* not an invite card */
    }
    return null;
  }
  async function acceptInvite(note) {
    if (!note?.code) return;
    if (note.guildId && S.guilds.some((g) => g.id === note.guildId)) {
      selectGuild(note.guildId);
      return;
    }
    try {
      const g = await api.joinViaInvite(note.code);
      await refreshGuilds();
      if (g?.id) selectGuild(g.id);
      flash(`Joined ${g?.name || note.guild}`, "success");
    } catch (err) {
      flash(err);
    }
  }

  function fmtTime(iso) {
    try {
      return new Date(iso).toLocaleString(appLocale(), {
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        ...clockOpts(),
      });
    } catch {
      return "";
    }
  }

  // Clicking a pinned message jumps to it in the feed and
  // closes the panel so the flash-highlighted row isn't hidden behind it.
  function jumpToPin(m) {
    S.showPins = false;
    jumpToMessage(S.activeChannelId, m.id);
  }

  // Unpinning is irreversible and changes the channel for everyone, and on a
  // phone it sits under the thumb that was aiming for "jump" — the vibration is
  // the only signal that the wrong one landed.
  // The pinned strip is one list the whole guild reads, so unpinning is the
  // moderator half of Manage messages — the same gate Message.svelte puts on
  // the pin itself. A DM or meeting has no roles in it and stays open.
  const canPin = $derived(!!activeGuild()?.kind || has(activeGuild()?.myPerms || 0, PERM.MANAGE_MESSAGES));

  function unpin(m) {
    haptic("medium");
    api.pinMessage(m.channelId, m.id);
  }

  // Hardware back closes the pins sheet before it reaches drawers or the app
  // itself — Escape already does the equivalent on desktop (lib/shortcuts.js).
  $effect(() => {
    if (!S.showPins || !S.isMobile) return;
    return pushLayer("pins", () => (S.showPins = false));
  });

  // How many peers could actually serve the catch-up. The banner said "as soon
  // as someone comes online" regardless, which is actively wrong when they are.
  const syncPeers = $derived(S.netStatus?.memberPeers ?? 0);

  // Retry is only worth offering while it might work. After two goes that
  // changed nothing, the honest second option appears next to it — the bar must
  // have an exit that is not "wait forever", and this is the one case where the
  // app cannot prove for you that nobody can help.
  let retries = $state(0);
  const retriedInVain = $derived(retries >= 2);
  $effect(() => {
    S.activeGuildId; // a different guild is a different question
    retries = 0;
  });
  async function retrySync() {
    retries += 1;
    await nudge();
  }
  // A refused change of owner (app/ownerpin.go): keep the owner this device
  // knew. There is no other way out here on purpose: one that dropped the
  // pins would hand the guild to the rewrite.
  async function resolveOwnerConflict() {
    try {
      await api.resolveOwnerConflict(S.activeGuildId);
      await refreshGuilds();
      flash("Kept the owner this device knew", "success");
    } catch (err) {
      flash(err);
    }
  }
  // When an instant meeting closes (lib/meetinglife.js). The clock moves on
  // its own, so the line is worked out again every half minute.
  let lifeNow = $state(Date.now());
  $effect(() => {
    if (activeGuild()?.kind !== "meeting") return;
    lifeNow = Date.now();
    const t = setInterval(() => (lifeNow = Date.now()), 30000);
    return () => clearInterval(t);
  });
  const meetingLife = $derived(
    activeGuild()?.kind === "meeting" ? meetingLifeLine(activeGuild()?.meetingExpires || 0, lifeNow) : null,
  );
  // Leaves that carry somebody's identity under a key that is not theirs
  // (lib/seatbanner.js for the wording, app/seatcheck.go for the check).
  const seatLines = $derived(
    seatBannerLines({
      flags: activeGuild()?.seatFlags || [],
      notices: activeGuild()?.seatNotices || [],
      canManage: !!activeGuild()?.canManage,
      guildName: activeGuild()?.name || "this guild",
      owner: activeGuild()?.ownerFingerprint || "",
      name: (f) => nameFor(f),
    }),
  );
  function confirmSeatRemoval(action) {
    const id = S.activeGuildId;
    if (!id) return;
    S.modal = {
      kind: "confirm",
      title: action.title,
      body: action.body,
      confirmLabel: action.confirmLabel,
      onConfirm: async () => {
        try {
          await api.removeSeatDevice(id, action.index, action.deviceKey);
          await refreshGuilds();
        } catch (err) {
          flash(err);
        }
        S.modal = null;
      },
    };
  }
  async function dismissSeatNotices() {
    const id = S.activeGuildId;
    if (!id) return;
    try {
      await api.dismissSeatNotices(id);
    } catch {
      /* the banner simply stays */
    }
    await refreshGuilds();
  }

  async function continueFromHere() {
    const id = S.activeGuildId;
    if (!id) return;
    try {
      await api.resolveSync(id);
    } catch {
      /* the banner is the only thing that changes; a failure just leaves it up */
    }
    retries = 0;
    await refreshGuilds();
  }

  // A pinned panel anchor is already on screen as the channel's panel, so it
  // stays out of the pinned-messages list (docs/CHANNEL-PANELS.md §2).
  const pinned = $derived(S.messages.filter((m) => m.pinned && !m.deleted && !isPanelAnchor(m)));
  // Pins live in the inspector's Pins tab wherever the inspector can show (a
  // guild channel with room beside it). "Show pinned messages" from the
  // palette or a shortcut opens that tab; the popover below remains for the
  // places the inspector does not reach (DMs, a cramped window, the stage).
  $effect(() => {
    if (!S.showPins || S.isMobile || S.cramped || S.callStage || activeGuild()?.kind === "dm") return;
    untrack(() => {
      showInspectorTab("pins");
      if (!S.prefs.memberPanel) toggleMemberPanel();
      S.showPins = false;
    });
  });
  const byId = $derived(new Map(S.messages.map((m) => [m.id, m])));
  const isDMView = $derived(activeGuild()?.kind === "dm");
  // Ticks under our own messages: fetched when a DM opens, then kept current by
  // the "receipts" event (lib/receipts.svelte.js).
  $effect(() => {
    if (isDMView && S.activeChannelId) refreshReceipts(S.activeChannelId);
  });

  // Empty-channel greeting: what to show before the first message exists.
  // Notes and DMs get personal copy; guild channels get "start of #channel".
  const emptyInfo = $derived.by(() => {
    const g = activeGuild();
    if (isNotesLike(g))
      return {
        icon: "edit",
        title: "Your private notes",
        body: "A scratchpad only you can read — drafts, links, reminders. It syncs to your other devices, encrypted the whole way.",
      };
    if (g?.kind === "dm") {
      const group = (g.dmMembers ?? 2) > 2;
      return {
        icon: "smile",
        title: g.name || "New conversation",
        body: group
          ? `This is the start of ${g.name || "this group"}. Everything here is end-to-end encrypted.`
          : `This is the start of your conversation with ${g.name || "your friend"}. It's end-to-end encrypted — just the two of you.`,
      };
    }
    const c = activeChannel();
    const name = c?.name || "this-channel";
    // An empty channel in a guild whose history this device cannot read, or
    // has not received yet, says that instead of "nothing has been said"
    // (app/histsync.go). A new member of a busy guild otherwise read every
    // channel as empty while its history was on the way.
    const voiceRoom = c?.type === "voice";
    if (g?.needsUpdate && !voiceRoom)
      return {
        icon: "download",
        title: "Update Concord to see this guild's history",
        body: "This guild's history uses a newer format than this version of Concord can read.",
        state: "update",
        name,
      };
    if (g?.historyPending && !voiceRoom)
      return g.historyPeers > 0
        ? { icon: "clock", title: "Loading this guild's history", body: "Messages are arriving from other members' devices.", state: "loading", name }
        : {
            icon: "clock",
            title: "Waiting for a member to come online",
            body: "A guild's history comes from its members' devices. It arrives as soon as one of them is online.",
            state: "waiting",
            name,
          };
    // The hash belongs to a TEXT channel — it is the sigil you type to link one.
    // A voice room is not addressed that way and is not named that way either
    // ("Voice Lounge", not "voice-lounge"), so "#Voice Lounge" read as a typo.
    // The icon and the body already branched here; the title was the holdout.
    const voice = c?.type === "voice";
    // One headline for an empty channel and for the top of a full one, the
    // way the room is named everywhere else; no emoji in the app's own voice.
    return {
      icon: voice ? "speaker" : "hash",
      title: voice ? `This is the start of ${name}` : `This is the start of #${name}`,
      body: voice
        ? `The chat alongside the ${name} voice channel. Drop a link or a note for whoever's on the call.`
        : c?.topic || "Nothing has been said here yet.",
      voice,
      name,
    };
  });
  // The same block, compact, where a channel's history begins: it replaced a
  // line of faint italic ("This is the beginning of the channel."), which was
  // a second pattern beside the empty-channel one — and said "channel" about a
  // forum post.
  const startInfo = $derived.by(() => {
    const g = activeGuild();
    if (postParentOf(S.activeChannelId)) return { icon: "forum", title: "This is the start of the discussion", body: "" };
    if (isNotesLike(g)) return { icon: "edit", title: "This is the start of your notes", body: "" };
    if (g?.kind === "dm") return { icon: "smile", title: "This is the start of your conversation", body: "" };
    // Where history begins is the start of the channel, loading or not: the
    // loading line belongs to a channel with nothing in it yet.
    if (emptyInfo.state) {
      const c = activeChannel();
      return { icon: "hash", title: `This is the start of #${c?.name || "this-channel"}`, body: c?.topic || "" };
    }
    return { icon: emptyInfo.icon, title: emptyInfo.title, body: activeChannel()?.topic || "" };
  });
  // A channel you MADE never got the hero a fresh #general gets: CreateChannel
  // posts one "created this channel" system row, `rows.length` stops being 0,
  // and the welcome card gives way to a line of muted italic. A room whose
  // whole content is the announcement that it exists is empty, so the hero
  // asks whether anyone has SAID anything, not whether the array is empty.
  const noConversation = $derived(rows.every((r) => r.m.kind === "system"));
  // …and the thing an owner should do next in a room they just made.
  const canSetTopic = $derived(
    !!activeChannel() &&
      !activeChannel()?.topic &&
      activeChannel()?.type !== "voice" &&
      activeGuild()?.kind !== "dm" &&
      has(activeGuild()?.myPerms || 0, PERM.MANAGE_CHANNELS),
  );

  // Who is in the call this page is the chat alongside — the second half of the
  // answer, under the button.
  const voiceHere = $derived(
    emptyInfo.voice && S.activeChannelId ? voiceMembersFor(S.activeChannelId) : [],
  );

  // The id of the first message newer than where we left off (and not our own),
  // marking where the "New messages" divider goes. "" when nothing is new.

  const newLineId = $derived.by(() => {
    if (!S.readAnchor) return "";
    const m = S.messages.find(
      (x) =>
        (x.kind === "" || x.kind === "guest") &&
        (x.sender !== S.identity.fingerprint || x.kind === "guest") &&
        x.sent > S.readAnchor,
    );
    return m ? m.id : "";
  });

  // rows: messages annotated with divider/grouping info.
  const GROUP_WINDOW_MS = 5 * 60 * 1000;

  // Only a body that is the token and NOTHING else disappears. Somebody who
  // typed words around a move token said something, and words are never folded.
  const foldedGame = (m) =>
    !m.deleted && isGameToken(m.content) && gameAt(S.messages, m)?.kind === "folded";

  // The line a link draws where join lines go (MIGRATION-DISCORD 2.18): in
  // the guild's first channel, at the time the owner confirmed it, for a link
  // the core draws. Nothing is sent; it is read from the signed table.
  const noteChannel = $derived.by(() => {
    const g = activeGuild();
    return g && g.kind !== "dm" ? g.channels?.[0]?.id || "" : "";
  });
  // Once the owner ended the mirror the guild reads as a plain guild with
  // its history (DISCORD-BRIDGE 14.1): no seam and no link lines. Each
  // brought-over row keeps its dotted time.
  const ended = $derived(mirrorEnded(S.bridge?.policy));
  const endedBridges = $derived(
    ended ? new Set([S.bridge?.policy?.bridge, ...(S.bridge?.policy?.former || []).map((f) => f.bridge)].filter(Boolean)) : new Set(),
  );
  const feedMessages = $derived(
    noteChannel && noteChannel === S.activeChannelId && S.chronicle && !ended
      ? mergeLinkNotes(S.messages, linkNotes(S.chronLinks), { reachedStart: S.feedReachedStart })
      : S.messages,
  );

  const rows = $derived.by(() => {
    const out = [];
    let prev = null;
    for (const m of feedMessages) {
      // A deleted message is gone unless you opt in via Settings › "Show deleted
      // messages" — and that toggle is absolute: OFF hides them for EVERYONE,
      // moderators included. (A guild mod who turns it ON also gets a "Show
      // original" button on the tombstone; the capability rides the toggle, it
      // doesn't bypass it.)
      if (m.deleted && !S.prefs.showDeleted) continue;
      // Report -> Hide. Same rule as a block: not drawn here, not removed from
      // the store, and back the moment it is unhidden.
      if (S.hiddenMessages.includes(m.id)) continue;
      // A game move that the fold ACCEPTED is not a row. The board card is one
      // message that updates in place for the whole game, so the eight moves
      // that got it there have already been reported by the thing they changed;
      // drawing them as well cost ten grey one-liners above the board for a
      // short game, and a real one runs twenty to forty. The messages still
      // travel — the game IS the messages — they are just not conversation.
      // A REFUSED proposal keeps its row: it is the only place the app can say
      // why a move did nothing. Filtered here rather than rendered empty, so
      // the window arithmetic never allocates a row with no height.
      if (foldedGame(m)) continue;
      // Once the mirror ended the bridge has left, quietly: its "has
      // joined" line would stand forever with no leave to match, and a
      // member who joined later never knew its name. The guild reads as a
      // plain guild (DISCORD-BRIDGE 14.1), so the line goes, for everyone.
      if (m.kind === "system" && endedBridges.has(m.sender)) continue;
      const day = new Date(m.sent).toDateString();
      const newDay = !prev || new Date(prev.sent).toDateString() !== day;
      const selfEmote = isEmote(m.content, m.senderName);
      const compact = continuesGroup(prev, m, {
        newDay,
        emote: selfEmote || isEmote(prev?.content, prev?.senderName),
        firstUnread: m.id === newLineId,
        windowMs: GROUP_WINDOW_MS,
      });
      // …and an emote carries the actor in its own text, which is the right
      // wire decision and left the name on screen twice, 40px apart, in two
      // weights. The row draws no header: the italic line is the whole message.
      // Not `compact`, which also means "tuck under the row above" — this row
      // still breaks the group in both directions.
      out.push({ m, newDay, day, compact, emote: selfEmote });
      prev = m;
    }
    return out;
  });

  // ---- the imported archive, above the start of live history ----
  //
  // The seam is one divider. Above it is history that was written somewhere
  // else and imported; below it is this channel. Paging past the divider uses
  // the same cursor-and-restore discipline as loadOlder, so scrolling through
  // the join is indistinguishable from scrolling anywhere else.
  const arcChan = $derived(archiveChannel());
  // The welcome card is the room's introduction while nobody has said anything
  // yet: not while it loads, and not over an archive (where "the start of
  // #plans" would be false). The setup card lives in the channel list, so a
  // new guild's first room keeps its welcome.
  const showHero = $derived(noConversation && !S.feedLoading && !S.historyError && !arcChan);
  const arcRange = $derived(arcChan ? rangeLabel(arcChan.firstNano, arcChan.lastNano) : "");
  const showArchive = $derived(S.feedReachedStart && !!arcChan && !S.feedLoading);

  const arcRows = $derived.by(() => {
    const out = [];
    let prev = null;
    for (const m of S.archiveRows) {
      const day = new Date(msOf(m.nano)).toDateString();
      const newDay = !prev || new Date(msOf(prev.nano)).toDateString() !== day;
      // A run is one author speaking without a long pause. Its first row wears
      // the face, the name, the archive chip and the absolute date.
      const first = newDay || archiveRunStarts(prev, m, GROUP_WINDOW_MS);
      out.push({ key: m.id || String(m.nano), m, newDay, day, first });
      prev = m;
    }
    return out;
  });

  // Everything the feed draws between the two spacers, flattened so that one
  // item is exactly one element. Dividers are items in their own right rather
  // than a conditional inside a row, because the window measures by walking
  // siblings and pairing them off against this list — a row that sometimes
  // brings a divider with it and sometimes doesn't would break the pairing.
  // The outbox for THIS channel, with anything the core has already echoed
  // back filtered out — see lib/outbox.svelte.js for why the echo check exists.
  const outbox = $derived(entriesFor(S.activeChannelId));

  const items = $derived.by(() => {
    const out = [];
    let seamDay = "";
    if (showArchive) {
      for (const row of arcRows) {
        if (row.newDay) out.push({ k: `ad:${row.key}`, t: "arcday", day: row.day });
        out.push({ k: `a:${row.key}`, t: "arc", row });
      }
      // A window opened in the middle of the archive (a jump from the Media
      // tab) has later archived messages below it, read on from here.
      if (S.archiveNewerGap) out.push({ k: "arcgap", t: "arcgap" });
      // The seam marks a move under way, never a plain import (provenance.js
      // showSeam), and is gone once the mirror ended.
      if (showSeam(S.bridge?.policy)) {
        out.push({ k: "seam", t: "seam" });
        const sec = startedAt(S.bridge?.policy) || S.chronicle?.created || 0;
        seamDay = sec ? new Date(sec * 1000).toDateString() : "";
      }
    }
    let lastM = null;
    let first = true;
    let carryDay = false;
    for (const row of rows) {
      const m = row.m;
      // A channel made to hold an archive or a mirror announced itself on the
      // day of the import, under years of older history: "created this
      // channel · Today" at the bottom of a 2019 archive. The core no longer
      // posts it there; one posted before that is not drawn, nor its day.
      if (arcChan && m.kind === "system" && m.content === "created this channel") {
        carryDay ||= row.newDay;
        continue;
      }
      // The seam already names its day: a "Today" rule straight under "The
      // move began on 17 December" was two rules for one day (walkthrough
      // 023). The first live day is drawn only when it is another day.
      if ((row.newDay || carryDay) && !(first && seamDay && row.day === seamDay)) out.push({ k: `d:${m.id}`, t: "day", day: row.day });
      carryDay = false;
      first = false;
      if (m.id === newLineId) out.push({ k: "new", t: "new" });
      // A join/create notice in a DM draws nothing at all (noise in a 1:1), and
      // an item that draws nothing has no element to pair with.
      if (m.kind === "system" && isDMView) continue;
      out.push({ k: m.id, t: "row", row });
      lastM = m;
    }
    // Everything this device has handed to the core and not yet seen come back.
    // Always last, because they are always the newest thing in the channel —
    // which is also why they compose with the bottom-anchor logic for free: a
    // pending row is a real item at the end of the list, so "at the bottom"
    // follows it exactly as it follows an arriving message.
    for (let i = 0; i < outbox.length; i++) {
      const e = outbox[i];
      // The first pending row wears the face and the name unless it is
      // continuing a run of ours, by the same rule the real rows use — so
      // promotion does not change the row's shape under the reader's eyes.
      const first =
        i === 0 &&
        !(
          lastM &&
          lastM.sender === S.identity.fingerprint &&
          lastM.kind === "" &&
          !lastM.deleted &&
          Date.now() - new Date(lastM.sent).getTime() < GROUP_WINDOW_MS
        );
      out.push({ k: `o:${e.id}`, t: "pending", entry: e, first });
    }
    return out;
  });

  // ---- the window ----------------------------------------------------------
  //
  // The feed renders a window of its rows, not all of them. Above and below the
  // window sits one spacer each, holding the height of everything not rendered,
  // so the scrollbar still describes the whole thread and every scroll position
  // in it remains reachable.
  //
  // Two decisions are worth stating because they are what make this safe on top
  // of components as stateful as Message.svelte:
  //
  //   * The window is sized in PIXELS, not rows — the viewport plus a screenful
  //     of overscan on each side. A row therefore has to be dragged a whole
  //     screen out of sight before it is unmounted, which is what keeps the
  //     things that live only in a mounted row (a revealed spoiler, an open
  //     seal card, a half-typed edit) from being thrown away under normal
  //     reading. The one that cannot survive it at all — an edit in progress,
  //     whose textarea COMMITS on blur — is pinned into the window explicitly.
  //
  //   * Position is held by an anchor row, not by arithmetic. Before the window
  //     changes we note which row is under the top of the viewport and how far
  //     under; afterwards we put it back exactly there. Heights of rows nobody
  //     has seen are guesses, and a guess is allowed to be wrong: it moves the
  //     scrollbar thumb, never the words.
  const OVERSCAN = 700; // px of rendered-but-offscreen rows on each side
  const MAX_WINDOW = 160; // hard ceiling on rendered items, whatever their size
  let viewH = 0; // the feed's own height, kept by the resize observer below
  const REVEAL_SPAN = 48; // items mounted around a row a jump or a landing reveals

  let lo = $state(0);
  let hi = $state(0);
  let topPad = $state(0);
  let botPad = $state(0);

  // key -> the distance from this item's top to the next item's top. An ADVANCE
  // rather than a height because the feed is a flex column with a gap and
  // grouped rows pull themselves up with a negative margin; the gap between two
  // rows belongs to the row above as far as this arithmetic is concerned.
  const advance = new Map();
  // item type -> the typical measured advance, as the MEDIAN of recent samples.
  // It was a running mean, and one 10,000px message (a pasted log, a 500-line
  // list) dragged every unmeasured row's guess into the thousands: the bottom
  // window then held a single row, the screen above it was spacer, and nothing
  // corrected it until the reader scrolled. A median does not care how tall
  // the outlier was.
  const typeSamples = new Map(); // type -> recent advances (bounded)
  const typeMean = new Map(); // type -> median of typeSamples
  const SAMPLE_CAP = 255;
  let headerH = 0; // the push + the loading/seam markers that sit above the top spacer
  let cum = [0]; // cum[i] = summed advance of items 0..i-1

  const guessFor = (it) =>
    typeMean.get(it.t) ?? (it.t === "row" || it.t === "arc" || it.t === "pending" ? 46 : 30);
  // An unmeasured row keeps the guess it was first given. The median moves as
  // rows are measured, and it used to move every guess with it: hundreds of
  // unread rows above the window each a few pixels taller or shorter at once,
  // so the top spacer jumped by thousands of pixels in one frame, in the
  // middle of a scroll, with nothing on screen to anchor it to (a channel of
  // short lines and long folded posts flips its median between the two). The
  // browser's scroll anchoring chased it, the next window was computed from a
  // scrollTop that no longer meant the same row, and scrolling up skipped
  // dozens of messages at a time. A guess now changes only by being measured,
  // which happens to rows in the window, where the anchor holds the reader.
  // Rows that arrive later (an older page) take the median of their day.
  const guessed = new Map(); // key -> the guess an unmeasured row was given
  const hOf = (it) => {
    const h = advance.get(it.k);
    if (h !== undefined) return h;
    let g = guessed.get(it.k);
    if (g === undefined) guessed.set(it.k, (g = guessFor(it)));
    return g;
  };

  function rebuildCum() {
    const n = items.length;
    const c = new Array(n + 1);
    c[0] = 0;
    for (let i = 0; i < n; i++) c[i + 1] = c[i] + hOf(items[i]);
    cum = c;
  }

  // Where the reader is inside the archive, for the way back: the month of
  // the archived row at the top of the feed, or "" outside the archive. One
  // binary search per scroll event.
  let arcSpot = $state("");
  function checkArcSpot() {
    if (!showArchive || !feedEl || !cum.length) {
      if (arcSpot) arcSpot = "";
      return;
    }
    const it = items[indexAt(Math.max(0, feedEl.scrollTop - headerH))];
    const nano = it?.t === "arc" ? it.row.m.nano : it?.t === "arcday" ? Date.parse(it.day) * 1e6 : 0;
    const next = nano ? archiveSpot(new Date(nano / 1e6), appLocale(), { plain: ended }) : "";
    if (next !== arcSpot) arcSpot = next;
  }

  // Largest index whose top is at or before y.
  function indexAt(y) {
    let a = 0;
    let b = cum.length - 1;
    while (a < b) {
      const m = (a + b + 1) >> 1;
      if (cum[m] <= y) a = m;
      else b = m - 1;
    }
    return a;
  }

  // Whether the newest row's box is actually on screen. The "Viewing older
  // messages · Jump to latest" pill used to appear whenever `atBottom` was
  // false, and `atBottom` is a STICKY reading state left only by scrolling up —
  // which is right for following the conversation and wrong as a test for
  // "would this button take you anywhere". Landing on the NEW divider with
  // three unread messages fully visible and forty pixels of empty feed under
  // them offered to jump you where you already were.
  let lastRowSeen = $state(true);
  function checkLastRow() {
    lastRowSeen = lastRowOnScreen();
  }
  function lastRowOnScreen() {
    if (!feedEl) return true;
    // Rows below the window are not on screen, whatever the geometry of the
    // ones that are rendered says.
    if (hi < items.length) return false;
    const rows = feedEl.querySelectorAll("[data-msg-id], .pmsg");
    const last = rows[rows.length - 1];
    if (!last) return true;
    const fb = feedEl.getBoundingClientRect();
    const r = last.getBoundingClientRect();
    return r.bottom <= fb.bottom + 2 && r.top < fb.bottom;
  }

  function spacers() {
    const top = feedEl?.querySelector(".vs-top");
    const bot = feedEl?.querySelector(".vs-bot");
    return top && bot ? [top, bot] : null;
  }

  // Read back what the browser actually did with the rows we rendered, and fold
  // it into the height table. One layout flush, not one per row.
  function measure() {
    const s = spacers();
    if (!s) return;
    const [top, bot] = s;
    headerH = top.offsetTop;
    const els = [];
    for (let n = top.nextElementSibling; n && n !== bot; n = n.nextElementSibling) els.push(n);
    const touched = new Set();
    // The bottom spacer cancels the gap above itself (see .vs), so the last
    // rendered element measured against it comes out one gap short; the gap is
    // added back. It used to be skipped instead, and a window of ONE row — the
    // shape a single very tall message forces at the bottom of a channel —
    // then measured nothing at all and never corrected itself.
    const gap = parseFloat(getComputedStyle(feedEl).rowGap) || 0;
    for (let i = 0; i < els.length; i++) {
      const it = items[lo + i];
      if (!it) break;
      const next = els[i + 1] || bot;
      const h = next.offsetTop - els[i].offsetTop + (next === bot ? gap : 0);
      if (h <= 0) continue; // mid-transition or display:none; keep the old value
      if (advance.get(it.k) === h) continue;
      advance.set(it.k, h);
      let list = typeSamples.get(it.t);
      if (!list) typeSamples.set(it.t, (list = []));
      list.push(h);
      if (list.length > SAMPLE_CAP) list.shift();
      touched.add(it.t);
    }
    // Guesses for rows nobody has scrolled to yet come from the rows they have.
    for (const t of touched) {
      const sorted = [...typeSamples.get(t)].sort((a, b) => a - b);
      typeMean.set(t, sorted[sorted.length >> 1]);
    }
    rebuildCum();
  }

  function applyPads() {
    const t = cum[lo] ?? 0;
    const b = Math.max(0, (cum[items.length] ?? 0) - (cum[hi] ?? 0));
    if (t === topPad && b === botPad) return;
    topPad = t;
    botPad = b;
    // A spacer that just grew is content that just appeared above or below the
    // viewport. The ResizeObserver deliberately does not watch the spacers (it
    // would feed its own output back in), so the one case that must not be
    // missed is said here: while following the newest message, stay on it.
    if (atBottom || held)
      tick().then(() => {
        if (feedEl && !placeHeld() && atBottom) feedEl.scrollTop = feedEl.scrollHeight;
      });
  }

  // The row under the top of the viewport, and how far under it is.
  //
  // Only a MESSAGE can be an anchor. Day dividers and the NEW line come and go
  // with the rows around them: the divider over the oldest loaded message is
  // exactly the item an older page removes (the day now starts further up), so
  // anchoring on it lost the reader's place on every page-back and parked them
  // at the very top of the new page — where no scroll event can ever fire to
  // ask for the next one.
  const stableItem = (it) => it?.t === "row" || it?.t === "arc" || it?.t === "pending";
  //
  // `pastOldest` passes over the oldest loaded message. An older page is about
  // to go in above it, and the message it lands under can take its name line
  // away (the same sender, minutes apart: it becomes a continuation row), so
  // its top stays put while its words move up by the header. Anchored on it,
  // a reader parked at the top waiting for the page saw the conversation jump
  // by that much when it came in.
  function takeAnchor({ pastOldest = false } = {}) {
    const s = spacers();
    if (!s || !feedEl) return null;
    const [top, bot] = s;
    const st = feedEl.scrollTop;
    const oldest = pastOldest ? items.findIndex(stableItem) : -1;
    let i = lo;
    for (let n = top.nextElementSibling; n && n !== bot; n = n.nextElementSibling, i++) {
      if (n.offsetTop + n.offsetHeight > st && stableItem(items[i]) && i !== oldest)
        return { k: items[i].k, delta: n.offsetTop - st };
    }
    return null;
  }

  function restoreAnchor(a) {
    if (!a?.k || !feedEl) return;
    const i = items.findIndex((x) => x.k === a.k);
    if (i < lo || i >= hi) return;
    const s = spacers();
    if (!s) return;
    let n = s[0].nextElementSibling;
    for (let j = lo; j < i && n && n !== s[1]; j++) n = n.nextElementSibling;
    if (!n || n === s[1]) return;
    const want = n.offsetTop - a.delta;
    // Two pixels of slack. offsetTop is a rounded integer, so a correction of
    // one pixel is usually the rounding and not a movement — and writing
    // scrollTop mid-fling drags the scroll off the compositor and onto the main
    // thread, which costs far more than the pixel was worth.
    if (Math.abs(want - feedEl.scrollTop) > 2) feedEl.scrollTop = want;
  }

  // Which rows should be rendered for where we are now. At the bottom the answer
  // is "the last screenful and a bit", computed from the end rather than from
  // scrollTop — on a channel switch scrollTop is still 0 and the pin to the
  // bottom has not happened yet.
  function windowFor() {
    const n = items.length;
    if (!n) return [0, 0];
    // The viewport height the resize observer last saw, not a fresh read: this
    // runs in the middle of building a newly switched channel, where reading
    // the box forces a whole extra layout of the page.
    const view = viewH || feedEl?.clientHeight || 600;
    let a;
    let b;
    if (atBottom) {
      b = n;
      a = indexAt(Math.max(0, cum[n] - view - OVERSCAN));
    } else {
      const st = (feedEl?.scrollTop || 0) - headerH;
      a = indexAt(Math.max(0, st - OVERSCAN));
      b = Math.min(n, indexAt(st + view + OVERSCAN) + 2);
    }
    if (b - a > MAX_WINDOW) {
      if (atBottom) a = b - MAX_WINDOW;
      else b = a + MAX_WINDOW;
    }
    // An edit in progress must not be unmounted: the half-written text lives
    // only in the mounted row, and scrolling away from it would throw it away.
    const pin = S.editing?.id;
    if (pin) {
      const p = items.findIndex((x) => x.k === pin);
      if (p >= 0) {
        if (p < a) a = p;
        if (p >= b) b = p + 1;
      }
    }
    return [a, b];
  }

  // A rendered row has changed size since the heights were last read. Most
  // passes skip measuring (see updateWindow), which is only sound while the
  // rendered rows keep the heights they were measured at, and they do not: a
  // long message is measured at its full length when it mounts and folds
  // behind "Show more" a frame later, an image or a card lays out late. Kept,
  // the full length counted 2,000px that were not there; the window took the
  // screen to be inside that message, stopped at the next day divider, and
  // left the screen under it blank, the message below never drawn.
  let heightsStale = false;

  let windowPending = false;
  function scheduleWindow() {
    if (windowPending || !feedEl) return;
    windowPending = true;
    requestAnimationFrame(() => {
      windowPending = false;
      updateWindow();
    });
  }

  // A jump has just placed the window somewhere the scroll position does not
  // agree with yet. Recomputing from scrollTop in that gap would snap the window
  // straight back and unmount the row the jump was for.
  let revealHold = 0;
  let heldTimer = 0;
  onDestroy(() => clearTimeout(heldTimer));
  const revealPending = () => performance.now() < revealHold;

  function updateWindow() {
    if (!feedEl || !items.length) {
      if (lo || hi) {
        lo = hi = 0;
        topPad = botPad = 0;
      }
      return;
    }
    if (performance.now() < revealHold) {
      // Asked again when the hold ends. Rows that arrived during it (the
      // reader's own message sent straight after landing on the NEW divider)
      // were otherwise never drawn: nothing else asks, and the feed stayed as
      // it was until the chat was opened again.
      clearTimeout(heldTimer);
      heldTimer = setTimeout(scheduleWindow, revealHold - performance.now() + 16);
      return;
    }
    // Whether we were following the newest message when this pass STARTED. The
    // re-pin below happens a tick later, by which time the growing content can
    // have put the scroller a screen short of the bottom — and a scroll event in
    // that gap would have already answered "no, not at the bottom", turning one
    // frame of lag into a permanent stop just above the newest message.
    const pin = atBottom;
    // Rows that resized are read back first: the question below is asked of
    // the height table, and a stale table gives the wrong answer.
    if (heightsStale) {
      heightsStale = false;
      measure();
    }
    // Otherwise measure only when the answer is about to change. This runs on
    // every scrolled frame, and measuring means reading offsetTop off forty
    // elements — a forced layout, once per frame, for most of a fling that
    // never leaves the window it started in. Without a resize since the last
    // reading, the cached table is good enough to ask the question with.
    let [a, b] = windowFor();
    if (a === lo && b === hi) return;
    // Scrolling back over rows we have already measured needs neither of the
    // expensive halves: every height in the new window is known, so the spacer
    // above it is exact and the rows land where the arithmetic already said they
    // would. Skipping the re-measure and the correction is what keeps a fling
    // back through read history on the compositor.
    let known = true;
    for (let i = a; i < b; i++)
      if (!advance.has(items[i].k)) {
        known = false;
        break;
      }
    if (known) {
      lo = a;
      hi = b;
      applyPads();
      if (pin) settle(pin, null);
      return;
    }
    const anchor = atBottom ? null : takeAnchor();
    measure();
    [a, b] = windowFor();
    lo = a;
    hi = b;
    applyPads();
    settle(pin, anchor);
  }

  // Put the scroller back where it belongs once the new window is on screen AND
  // the spacers have taken their new heights. Two ticks, not one: the second
  // measure feeds applyPads, and a pad written during a tick has not reached the
  // DOM until the tick after it — reading scrollHeight in between measures the
  // page as it was, which left the reader parked a screenful above the newest
  // message and jumps to a row landing several thousand pixels past it.
  async function settle(pin, anchor) {
    await tick();
    if (!feedEl) return;
    measure();
    applyPads();
    await tick();
    if (!feedEl) return;
    if (placeHeld()) {
      // The held row decided.
    } else if (pin) feedEl.scrollTop = feedEl.scrollHeight;
    else restoreAnchor(anchor);
    checkLastRow();
    // The measurements just taken can change the answer to "which rows belong
    // on screen" — a first guess that was far too tall leaves the viewport half
    // empty. Ask again rather than waiting for a scroll that may never come.
    const [a, b] = windowFor();
    if (a !== lo || b !== hi) scheduleWindow();
  }

  // A channel switch has no transition. It had a fade (the new rows stepping
  // down to 0.35 and rising over --dur-quick), which put two frames and 120ms
  // of motion between the click and a feed at full strength — on every switch,
  // the thing a person does a hundred times an hour — and animated opacity
  // over the largest surface in the app, which a software-composited window
  // (the desktop shell without a working GPU) repaints in full every frame.
  // The rows arriving at once is the continuity.

  // A channel switch is a different thread: every measurement is about rows that
  // no longer exist.
  let windowChannel = "";
  $effect(() => {
    const ch = S.activeChannelId;
    if (ch === windowChannel) return;
    windowChannel = ch;
    untrack(() => {
      advance.clear();
      guessed.clear();
      typeMean.clear();
      typeSamples.clear();
      headerH = 0;
      atBottom = true;
      lastScrollTop = 0;
      lo = hi = 0;
      topPad = botPad = 0;
      // A hold placed for the channel we just left must not freeze this one.
      revealHold = 0;
    });
  });

  // Anything that changes the list changes the window.
  $effect(() => {
    const n = items.length;
    void S.editing?.id;
    untrack(() => {
      // An emptied feed ends any reveal hold, as a channel switch does above.
      // Opening the channel you are already in empties it and fills it again
      // under the same id, and a hold left from the first landing made the
      // refill's window wait (updateWindow returns while held) with nothing
      // to ask again when the hold ran out: the feed stayed blank.
      if (!n) revealHold = 0;
      // An empty window being filled (a channel opened, its rows just
      // arrived) is computed now, in this flush, so the rows paint in the
      // same frame as the data. Waiting for the next animation frame here
      // cost one whole frame of blank feed on every switch.
      if (n && !hi && feedEl) {
        rebuildCum();
        // A landing on the NEW divider builds its first window around the
        // divider, not the bottom screenful it would replace a frame later.
        if (!(feedLandsOnNew(S.activeChannelId) && revealKey("new"))) updateWindow();
      } else scheduleWindow();
      checkLastRow();
    });
  });

  // Bring a row that is loaded but outside the window back into it, so the
  // jump-to-message paths (reply refs, pin jumps, search hits, the reading-
  // position stash, the unread divider) still have an element to aim at.
  function revealKey(key) {
    // A deliberate jump (a message sent, Jump to latest, a reply ref) ends a
    // held row: the reader asked to be somewhere else.
    held = null;
    // "follow the newest message again" — the jump-to-latest buttons, a
    // channel switch, a message you just sent. Said out loud rather than
    // inferred from geometry a frame later, because the window is still
    // settling its measurements at that point and the geometry lies.
    if (key === "bottom") {
      // A jump to the newest message ends a reveal's hold too.
      revealHold = 0;
      atBottom = true;
      lastScrollTop = feedEl?.scrollTop ?? 0;
      scheduleWindow();
      return true;
    }
    const arcKey = key.startsWith("arc:") ? key.slice(4) : "";
    const i = items.findIndex((x) =>
      key === "new"
        ? x.t === "new"
        : arcKey
          ? x.t === "arc" && x.row.m.id === arcKey
          : x.t === "row" && x.row.m.id === key,
    );
    if (i < 0) return false;
    if (i >= lo && i < hi) return true;
    atBottom = false;
    // A screenful and a half either side of the row, not the window's
    // ceiling: the reveal is what lands a channel on its NEW divider, and
    // mounting all 160 rows around it made that first frame cost 150-190 ms
    // where a normal landing costs 30. The window grows from here as soon as
    // the reader scrolls, like any other.
    lo = Math.max(0, i - REVEAL_SPAN / 2);
    hi = Math.min(items.length, lo + REVEAL_SPAN);
    applyPads();
    // Hold the window here until the caller has finished scrolling to it.
    revealHold = performance.now() + 700;
    tick().then(() => {
      measure();
      applyPads();
    });
    return true;
  }
  $effect(() => registerFeedReveal(revealKey));

  // ---- keyboard navigation over the rows -------------------------------
  //
  // The feed had no keydown handling at all: a thousand messages, each with a
  // reply/react/edit toolbar, and the only way to reach any of it was a mouse.
  // Tab was not the answer either — walking through every link, avatar and
  // reaction pill of every row is not navigation, it is a marathon.
  //
  // So: one roving tab stop, exactly the pattern ContextMenu uses a hundred
  // lines away. Tab lands on ONE row; ↑/↓ move it; Tab again steps into that
  // row's own controls, which is how the action toolbar becomes reachable
  // without a mouse — including in a narrow desktop window, where S.isMobile is
  // true (it is width-based) and the toolbar is not rendered at all until a row
  // is focused.
  //
  // Composing with the virtualizer is the whole difficulty, and it is solved by
  // NOT holding a DOM reference: the current row is read back from
  // document.activeElement, and `focusKey` is only a fallback for the case where
  // the window has since unmounted the row the user was on. Moving to a row
  // outside the window goes through revealKey(), which re-centres a bounded
  // window on it — deliberately not through windowFor()'s pin, which widens the
  // window without limit and would mount six hundred rows on a Home press.
  let focusKey = $state("");

  // "Mark as read" used to clear S.readAnchor, which deleted the divider row —
  // and with it forty-one pixels out of the middle of what the reader was
  // looking at, so the paragraph they were on jumped up under their eyes. It
  // now keeps its slot and goes quiet instead: the divider is a place marker
  // for the visit, and a place marker that vanishes when you acknowledge it is
  // the one moment it is guaranteed to be in the way. It goes when the channel
  // does, which is what S.readAnchor already meant.
  let newCleared = $state(false);
  $effect(() => {
    void S.activeChannelId;
    untrack(() => (newCleared = false));
  });

  // Not every `row` item becomes a Message: system notices, missed calls and
  // device notes render as their own one-line divs with no data-msg-id, and
  // archived rows are a different component again. Navigating onto one of them
  // is navigating onto nothing — the focus call finds no element, and the tab
  // stop it was pointing at disappears with it. Home landing on a guild's
  // "created this channel" notice is exactly how that happens.
  const NAV_SKIP = new Set(["system", "call-missed", "call", "device", "keychange", "invite"]);
  const rowKeys = () =>
    items.filter((x) => x.t === "row" && !NAV_SKIP.has(x.row.m.kind)).map((x) => x.k);

  function focusRowByKey(key) {
    if (!key) return;
    focusKey = key;
    const sel = `[data-msg-id="${CSS.escape(key)}"]`;
    let tries = 15;
    const land = () => {
      const el = feedEl?.querySelector(sel);
      if (!el) {
        if (tries-- > 0) requestAnimationFrame(land);
        return;
      }
      el.focus({ preventScroll: true });
      el.scrollIntoView({ block: "nearest" });
    };
    if (feedEl?.querySelector(sel)) land();
    else if (revealKey(key)) requestAnimationFrame(land);
  }

  function currentRowKey() {
    const el = document.activeElement?.closest?.("[data-msg-id]");
    if (el && feedEl?.contains(el)) return el.dataset.msgId;
    return focusKey;
  }

  function onFeedKeydown(e) {
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    // ONLY when the row element itself holds focus. Anything focused INSIDE a
    // row — the edit box, its Cancel and Save buttons, a link, a reaction pill,
    // the thread prompt — owns its own keys, and a container handler that reads
    // them anyway is a saboteur: with a first pass that only excluded text
    // fields, Enter on Cancel was swallowed here and turned into a context
    // menu, which moved focus out of the editor, which committed the edit the
    // user had just asked to throw away.
    const active = document.activeElement;
    const row = active?.closest?.("[data-msg-id]");
    if (!row || active !== row || !feedEl?.contains(row)) return;

    const keys = rowKeys();
    if (!keys.length) return;
    const cur = currentRowKey();
    const at = keys.indexOf(cur);

    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      // No row focused yet: Down enters at the oldest loaded, Up at the newest —
      // the direction you pressed is the end you meant to start from.
      const next =
        at < 0
          ? e.key === "ArrowDown"
            ? keys[0]
            : keys[keys.length - 1]
          : keys[Math.min(keys.length - 1, Math.max(0, at + (e.key === "ArrowDown" ? 1 : -1)))];
      if (next === cur) return; // already at the end; let the scroller have it
      e.preventDefault();
      focusRowByKey(next);
      return;
    }
    if (e.key === "Home" || e.key === "End") {
      e.preventDefault();
      focusRowByKey(e.key === "Home" ? keys[0] : keys[keys.length - 1]);
      return;
    }
    // Enter and the menu key open the same context menu a right-click does, at
    // the row's own corner. Synthesising the event rather than reaching into
    // Message.svelte keeps one definition of what that menu contains.
    // Shift+F10 is the menu key's chord on keyboards that have no menu key.
    if ((e.key === "Enter" || e.key === "ContextMenu" || (e.key === "F10" && e.shiftKey)) && at >= 0) {
      const el = feedEl?.querySelector(`[data-msg-id="${CSS.escape(cur)}"]`);
      if (!el) return;
      e.preventDefault();
      const r = el.getBoundingClientRect();
      el.dispatchEvent(
        new MouseEvent("contextmenu", {
          bubbles: true,
          cancelable: true,
          clientX: Math.round(r.left + 24),
          clientY: Math.round(r.top + Math.min(r.height, 40)),
        }),
      );
    }
  }

  // A row focused with the mouse becomes the roving tab stop too, so Tab picks
  // up where the pointer left off instead of at the top of the thread.
  function onFeedFocusIn(e) {
    const el = e.target?.closest?.("[data-msg-id]");
    if (el) focusKey = el.dataset.msgId;
    barSrc = "focus";
  }

  // Pins have one home off the phone: the inspector's Pins tab (docked, or
  // over the feed on a narrower window). A request for "the pins" that used to
  // raise a separate popover on a tablet opens that tab instead.
  $effect(() => {
    if (!S.showPins || S.isMobile) return;
    S.showPins = false;
    showInspectorTab("pins");
    if (!S.prefs.memberPanel) setPref("memberPanel", true);
  });

  // Threads started from messages in this channel, by the message they came
  // from (lib/threadlinks.js): read back from the threads' own openers, the
  // most recently active few only. Re-read when the channel or its set of
  // threads changes.
  let threadsBySrc = $state(new Map());
  const childThreads = $derived.by(() => {
    const id = S.activeChannelId;
    const g = activeGuild();
    if (!id || !g || g.kind === "dm") return [];
    return (g.channels || [])
      .filter((c) => c.parent === id)
      .sort((a, b) => (b.lastActivity || 0) - (a.lastActivity || 0));
  });
  const childKey = $derived(S.activeChannelId + ":" + childThreads.map((c) => c.id + "/" + c.name).join(","));
  $effect(() => {
    void childKey;
    const parent = S.activeChannelId;
    const list = untrack(() => childThreads);
    if (!list.length) {
      threadsBySrc = new Map();
      return;
    }
    let stale = false;
    threadsBySource(list, parent, (cid) => api.messages(cid)).then((m) => {
      if (!stale && S.activeChannelId === parent) threadsBySrc = m;
    });
    return () => (stale = true);
  });

  // One action bar at a time. A row shows its bar while hovered AND while it
  // holds focus, so a focused row (Escape out of the composer lands on one)
  // plus the row under the pointer drew two bars at once. Whichever moved last
  // — the pointer or the focus — owns the bar; Message.svelte hides the other.
  let barSrc = $state("hover");
  function onFeedPointerOver(e) {
    if (e.pointerType !== "touch") barSrc = "hover";
  }

  // The tab stop is chosen from the RENDERED rows, not from the whole thread,
  // and that distinction is load-bearing: scroll far enough away from the row
  // you were on and the window unmounts it, taking the browser's focus with it.
  // Picked from the full list, the tab stop would then be pointing at a row
  // that no longer exists and the feed would have no tab stop at all — Tab
  // would skip the entire conversation. Falling back to the last rendered row
  // means there is always exactly one way in, wherever the reader has scrolled.
  const tabbableKey = $derived.by(() => {
    const vis = items
      .slice(lo, hi)
      .filter((x) => x.t === "row" && !NAV_SKIP.has(x.row.m.kind))
      .map((x) => x.k);
    if (!vis.length) return "";
    return vis.includes(focusKey) ? focusKey : vis[vis.length - 1];
  });

  // ---- arriving messages, spoken -----------------------------------------
  //
  // A live region is the only way a screen reader learns that anything happened:
  // role="log" on the feed announces nothing on its own in most pairings, and a
  // message that arrives while the reader is elsewhere on the page was simply
  // silent. Primed per channel so switching into a busy channel does not read
  // its last message out as if it had just been said.
  let liveAnnounce = $state("");
  let announcePrimed = "";
  let announceLastId = "";
  $effect(() => {
    const ch = S.activeChannelId;
    const last = S.messages[S.messages.length - 1];
    const id = last?.id || "";
    untrack(() => {
      if (announcePrimed !== ch) {
        announcePrimed = ch;
        announceLastId = id;
        liveAnnounce = "";
        return;
      }
      if (id === announceLastId) return;
      announceLastId = id;
      if (!last || last.kind !== "" || last.sender === S.identity.fingerprint) {
        liveAnnounce = "";
        return;
      }
      const who = authorName(last) || nameFor(last.sender);
      // plainSnippet: this is spoken aloud, and previewText leaves the rider
      // tokens (a disappearing timer, a send effect, a sealed timestamp) and any
      // card token in the string. A screen reader was reading out
      // "concord://eph/v1/1787946333" as part of the message.
      liveAnnounce = `${who}: ${plainSnippet(last.content)}`;
    });
  });

  // A scroller only pages backwards when it can be scrolled backwards. A
  // channel whose live history is a handful of rows — every channel the import
  // just created, on the day it created them — has no scrollbar at all, so the
  // divider appeared with nothing above it and nothing the reader could do
  // about it: setting scrollTop to 0 when it is already 0 fires no event.
  //
  // So the feed fills itself until there is something to scroll. The guards are
  // the same three that stop the scroll handler (in flight, exhausted, waiting
  // for a holder), and the effect re-runs on archiveRows, so it walks forward one
  // page at a time and then stops on its own.
  $effect(() => {
    // Deps, read plainly so the effect re-runs as each of them settles.
    void S.archiveRows.length;
    const blocked =
      !feedEl ||
      !arcChan ||
      !S.feedReachedStart ||
      S.feedLoading ||
      S.archiveLoading ||
      S.archiveReachedStart ||
      S.archiveWaiting;
    if (blocked) return;
    untrack(() => {
      // After the frame: the live rows that just arrived have to be laid out
      // before "can this scroll?" means anything.
      tick().then(() => {
        if (!feedEl || S.archiveLoading || S.archiveReachedStart || S.archiveWaiting) return;
        if (feedEl.scrollHeight > feedEl.clientHeight + 240) return;
        pageBack((mark) => loadArchiveOlder(mark));
      });
    });
  });

  // A member connected while the feed was waiting for an archive page: ask
  // again, holding the reader's place as any page back does.
  $effect(() => {
    if (!S.archiveRetry) return;
    untrack(() => {
      if (!S.archiveWaiting || S.archiveLoading || !arcChan) return;
      pageBack((mark) => loadArchiveOlder(mark));
    });
  });

  // "Take me to the archive." A hit in the search panel's archived section
  // lands here: the channel is already open, so all that is left is to get the
  // reader to the seam, which is the top of the live history — from there the
  // paging above walks backwards into the imported pages on its own. It waits
  // for the initial load rather than firing into an empty feed, and gives up
  // after a couple of seconds rather than sitting armed forever.
  $effect(() => {
    const want = S.jumpToArchive;
    if (!want || want !== S.activeChannelId) return;
    let tries = 0;
    const go = () => {
      if (S.jumpToArchive !== want || S.activeChannelId !== want) return;
      if ((!feedEl || S.feedLoading) && tries++ < 20) {
        setTimeout(go, 100);
        return;
      }
      S.jumpToArchive = "";
      if (feedEl) feedEl.scrollTop = 0;
    };
    tick().then(go);
  });

  // pageBack runs a backwards fetch and holds the reader's position across the
  // insert: the prepended rows would otherwise shove the viewport down by
  // however tall they turned out to be. Shared by live history and the archive
  // because there is exactly one right way to do it.
  //
  // It cannot be the old "grew by N, so scroll by N" any more: most of what is
  // prepended is never rendered, so the height it added is an estimate, and an
  // estimate is not good enough to hold somebody's place. Instead the window
  // slides down by however many items appeared above it — the SAME rows stay
  // rendered — and the anchor puts the pixel offset back exactly.
  //
  // Where the reader is gets read when the page goes in, not when it was asked
  // for. The fetch takes a while (two hundred rows through the core) and the
  // reader keeps scrolling meanwhile: an anchor taken at the request put them
  // back where they had been when it went out, a jump the length of however
  // far they had flung in between, at every older page.
  async function pageBack(fetchOlder) {
    if (!feedEl) return 0;
    let anchor = null;
    let firstKey = "";
    let firstAt = 0; // how far into the window that row sat
    const take = () => {
      if (!feedEl) return;
      anchor = takeAnchor({ pastOldest: true });
      firstKey = "";
      for (let i = lo; i < hi && !firstKey; i++)
        if (stableItem(items[i])) {
          firstKey = items[i].k;
          firstAt = i - lo;
        }
    };
    // Without scroll anchoring (WebKit: every iPhone, the app inside Pocket)
    // holding the place means writing scrollTop, and a write during a fling
    // stops it dead or fights it. There the page waits for the scroller to
    // come to rest (lib/scrollrest.js), the "Loading older messages" row
    // standing at the top meanwhile, and the place is read and restored at
    // the moment the rows go in. A fetcher that does not wait (the archive)
    // still gets the place read now.
    const mark = (final) => {
      take();
      if (final || !waitForRest || !feedEl) return;
      return atRest(feedEl);
    };
    take();
    const added = await fetchOlder(mark);
    if (added > 0) {
      await tick();
      if (!feedEl) return added;
      const moved = firstKey ? items.findIndex((x) => x.k === firstKey) : -1;
      if (moved >= 0) {
        const next = Math.max(0, moved - firstAt);
        hi = Math.min(items.length, hi + (next - lo));
        lo = next;
      }
      rebuildCum();
      applyPads();
      // Paging backwards while sitting at the newest message is the eager fill
      // below, on a channel whose whole history is shorter than the screen. The
      // reader has not scrolled anywhere, so there is no position to hold — the
      // bottom is where they are and where they should stay.
      await settle(atBottom, anchor);
      scheduleWindow();
    }
    // Still within reach of the top (a fast fling, or a page that did not
    // fill the screen): carry on. Paging was only ever asked for by a scroll
    // event, and at scrollTop 0 the browser sends none, so the reader sat on
    // the first loaded page believing it was the start of the channel.
    if (feedEl && !atBottom) queueMicrotask(() => pageMore());
    return added;
  }

  // The one place that decides whether to fetch more history above, shared by
  // the scroll handler, the wheel at the very top, and the follow-up after a
  // page lands.
  async function pageMore() {
    // Where to start fetching. Without scroll anchoring the page goes in only
    // at rest, so it is asked for early, a few screens before the top, to be
    // ready by the time the fling ends.
    if (!feedEl || feedEl.scrollTop >= (waitForRest ? Math.max(240, 3 * (viewH || 600)) : 240)) return;
    if (!S.feedLoading && !S.loadingOlder && !S.feedReachedStart && !S.historyError) {
      await pageBack((mark) => loadOlder(mark));
      return;
    }
    // Live history has run out and this channel has an archive above it: keep
    // going, into pages fetched from whoever holds them. While no holder is
    // connected the feed waits; the presence event asks again.
    if (
      S.feedReachedStart &&
      arcChan &&
      !S.archiveLoading &&
      !S.archiveReachedStart &&
      !S.archiveWaiting
    ) {
      await pageBack((mark) => loadArchiveOlder(mark));
    }
  }

  // A feed reaching back past this year writes the year on every date.
  // An archive says where it begins before its older pages are loaded.
  const spansYears = $derived.by(() => {
    const year = new Date().getFullYear();
    const from = arcChan?.firstNano ? new Date(msOf(arcChan.firstNano)) : null;
    if (from && !isNaN(from) && from.getFullYear() !== year) return true;
    const first = items.find((x) => x.t === "arcday" || x.t === "day");
    return !!first && new Date(first.day).getFullYear() !== year;
  });
  const fmtDay = (day) => dayLabel(day, new Date(), appLocale(), spansYears);
  const sysNameFor = (f) => {
    const n = nameFor(f);
    return f && n === f.slice(0, 9) && !memberByFpr(f) ? "A former member" : n;
  };

  // Missed-call lines carry their own small timestamp (regular messages get
  // theirs from Message.svelte; system join notices don't need one).
  function fmtCallTime(iso) {
    try {
      return new Date(iso).toLocaleTimeString(appLocale(), { hour: "2-digit", minute: "2-digit", ...clockOpts() });
    } catch {
      return "";
    }
  }

  // Drag & drop attachments over the feed.
  let dragOver = $state(false);
  let dragDepth = 0;
  // What the drop card promises: what this device can take now (the core's
  // LargeFileLimits, for any file and for a video), read as a drag comes in.
  let dropLimit = $state(undefined);
  function onDragEnter(e) {
    if (![...(e.dataTransfer?.types || [])].includes("Files")) return;
    if (dragDepth === 0)
      api
        .largeFileLimits()
        .then((n) => (dropLimit = n))
        .catch(() => {});
    dragDepth++;
    dragOver = true;
  }
  function onDragLeave() {
    if (--dragDepth <= 0) {
      dragDepth = 0;
      dragOver = false;
    }
  }
  function onDrop(e) {
    e.preventDefault();
    dragDepth = 0;
    dragOver = false;
    onDropFiles?.([...(e.dataTransfer?.files || [])]);
  }

  // Pull-to-refresh: overscroll-behavior-y: contain (mobile .feed rule below)
  // swallows the OS gesture, and the connection pill — the only other manual
  // resync affordance — hides itself while nominally online. So a deliberate
  // drag past the top of loaded history becomes the manual "are we current?"
  // gesture: nudge() (reconnect + resync, same as the banner's "Retry now")
  // plus a refetch of the channel's latest page. Touch-only — mouse users
  // have the pill/banner and no rubber-band instinct.
  let pullDist = $state(0); // dampened indicator travel, px
  let pullRefreshing = $state(false);
  let pullStartY = 0;
  let pullArmed = false;
  let pullBuzzed = false; // one haptic per threshold crossing, not per move
  const PULL_GO = 70;

  function onPullStart(e) {
    // Arm ONLY when the feed is already resting at the very top with nothing
    // in flight — the scroll-up pagination (onscroll's loadOlder under
    // scrollTop 240) owns every gesture before that point, and a pull that
    // fires while older pages are still streaming in would lie about "top".
    pullArmed =
      !!window.matchMedia?.("(pointer: coarse)")?.matches &&
      !!feedEl &&
      feedEl.scrollTop === 0 &&
      !S.feedLoading &&
      !S.loadingOlder &&
      !pullRefreshing;
    pullStartY = pointOf(e.touches[0]).y;
    pullBuzzed = false;
  }
  function onPullMove(e) {
    if (!pullArmed) return;
    // The finger scrolled the feed off the top mid-gesture: that's a scroll,
    // not a pull. Stand down for the rest of this touch.
    if (feedEl.scrollTop > 0) {
      pullArmed = false;
      pullDist = 0;
      return;
    }
    // Layout pixels: pullDist drives a CSS length. See lib/place.js.
    const dy = pointOf(e.touches[0]).y - pullStartY;
    // Half-rate damping: crossing the 70px threshold takes ~140px of real
    // travel, so a stray flick at the top can't trigger a resync.
    pullDist = dy > 0 ? Math.min(dy / 2, 100) : 0;
    if (pullDist >= PULL_GO && !pullBuzzed) {
      pullBuzzed = true;
      haptic("light");
    }
  }
  function onPullCancel() {
    pullArmed = false;
    pullDist = 0;
  }
  async function onPullEnd() {
    if (!pullArmed) return;
    pullArmed = false;
    if (pullDist < PULL_GO) {
      pullDist = 0;
      return;
    }
    pullRefreshing = true;
    pullDist = PULL_GO; // hold at the threshold while working
    await nudge();
    // Re-selecting the channel refetches its latest page — the exact cheap
    // path a channel switch already uses, no bespoke refresh machinery.
    if (S.activeChannelId) await selectChannel(S.activeChannelId);
    pullRefreshing = false;
    pullDist = 0;
  }

  // Copying across messages: the words and who said them when, not the
  // feed's chrome (lib/cleancopy.js). Inside one message the platform's own
  // copy already takes just the words.
  function onFeedCopy(e) {
    const opts = { dateStyle: "short", timeStyle: "short", ...clockOpts() };
    cleanCopy(e, {
      feed: feedEl,
      messages: S.messages,
      nameOf: (m) => nameFor(m.sender, m.senderName),
      timeOf: (t) => {
        const d = new Date(t);
        return Number.isNaN(d.getTime()) ? "" : d.toLocaleString(appLocale(), opts);
      },
    });
  }
</script>

{#if activeGuild()?.evicted}
  <!-- Terminal, and it says so. This is not the sync bar in another colour:
       nothing here spins, nothing retries, and there is no affordance implying
       the app is still working on it. The guild is not gone — the history is on
       this device and the rail still holds it — but it has stopped being a place
       you can speak in, and the composer below has been replaced to match. -->
  {@const gone = evictedCopy(activeGuild()?.evicted)}
  <div class="gone-banner" role="status">
    <span class="gone-text">
      {gone.lead} <strong>{activeGuild()?.name}</strong>.
      {#if activeGuild()?.evictedReason}
        <span class="gone-why">“{activeGuild().evictedReason}”</span>
      {/if}
      {gone.next}
    </span>
    <!-- The history stays on this device until the person says otherwise; this
         is how they say it, from the place that told them. -->
    <button class="oos-act" onclick={() => leaveGuildNow(activeGuild())}>Remove from my list</button>
  </div>
{:else if activeGuild()?.outOfSync}
  <!-- A slim strip, not a wall of red. This appears while the app is WORKING —
       it is a progress state, not an error — and it used to shout the same three
       sentences at you whether it had been two seconds or two days, including
       "as soon as someone comes online" while the person you were talking to was
       demonstrably online. Say what is actually true right now.

       And "right now" includes the case where the answer is never. A guild whose
       only other members have been removed has nobody who could ever bring the
       missing updates, and a bar that promises to wait for them is a permanent
       red flag on your own community — which is how people learn to ignore every
       warning the app raises. When there is nothing to wait for, say that
       instead, and offer the only honest action left. -->
  {@const alone = activeGuild()?.alone}
  {@const acts = syncBannerActions({ alone, cannotRepair: activeGuild()?.cannotRepair, retriedInVain })}
  <div class="oos-banner" class:waiting={!syncPeers && !alone} class:settled={alone}>
    <span class="oos-dot" class:spin={syncPeers > 0 && !alone}></span>
    <span class="oos-text">
      {#if alone}
        This device is missing an update nobody else has — you're the only member
        left. The guild continues from here.
      {:else if syncPeers > 0}
        Catching up with {syncPeers} {syncPeers === 1 ? "peer" : "peers"}…
      {:else}
        Waiting for someone with the missing updates to come online
      {/if}
    </span>
    {#if acts.retry}
      <button class="oos-act" onclick={retrySync}>Retry now</button>
    {/if}
    {#if acts.cannotRepair}
      <span class="oos-stuck">{cannotRepairText(activeGuild()?.kind)}</span>
    {/if}
    {#if acts.continueHere}
      <button class="oos-act" onclick={continueFromHere}>Continue from here</button>
    {/if}
  </div>
{:else if activeGuild()?.ownerUnverified}
  <!-- This device could not confirm the guild's founder from its group, so the
       core gives nobody owner powers here and sends no owner. It ends by itself
       when a member's copy that does match arrives; Retry asks for one now. -->
  <div class="oos-banner" role="status">
    <span class="oos-dot"></span>
    <span class="oos-text">
      This device couldn't confirm who owns this guild, so nobody has owner powers here for now.
      It fixes itself when it reaches another member.
    </span>
    <button class="oos-act" onclick={retrySync}>Retry now</button>
  </div>
{:else if activeGuild()?.ownerConflict}
  <!-- The core refused an ownership op dated before a handover its signer
       had already made (app/ownerpin.go): someone tried to rewrite who owns
       this guild. Members who joined since may disagree about the owner. -->
  <div class="oos-banner" role="status">
    <span class="oos-dot"></span>
    <span class="oos-text">
      This device turned down a change of owner dated before an earlier handover, signed by the member who handed the guild on.
      Until you decide, channels with access settings are closed to everyone here. Check with the other members who owns the guild;
      if this device has the wrong owner, leave the guild and join it again.
    </span>
    <button class="oos-act" onclick={resolveOwnerConflict}>Keep the owner I know</button>
  </div>
{:else if activeGuild()?.doorOpen}
  <!-- The door is shut (app/door.go), but someone besides the owner may
       still admit members, or, on the owner's client, one of the owner's
       devices runs a version that does not know the door. Either lets
       anyone with the guild's address in. -->
  <div class="oos-banner" role="status">
    <span class="oos-dot"></span>
    <span class="oos-text" title="This guild admits only people it invited, but someone can still let anyone in.">
      The door is open in effect
    </span>
    <button class="oos-act" onclick={() => openGuildPage("door")}>See why</button>
  </div>
{:else if activeGuild()?.heldLate}
  <!-- For the owner: access records signed by a former owner reached this
       device after the handover (app/ownerpin.go). They hold channels closed
       until the owner keeps or discards them in the channel access editor. -->
  <div class="oos-banner" role="status">
    <span class="oos-dot"></span>
    <span class="oos-text">
      {activeGuild().heldLate === 1 ? "A channel access setting" : `${activeGuild().heldLate} channel access settings`} from a former owner
      arrived after you became owner. Those channels are closed until you keep or discard them in the channel's access settings.
    </span>
  </div>
{/if}

{#if meetingLife}
  <div class="oos-banner life-banner" class:settled={!meetingLife.warn} class:warn={meetingLife.warn} role="status">
    <span class="oos-text">{meetingLife.text}</span>
  </div>
{/if}

{#if seatLines.length && !activeGuild()?.evicted}
  <div class="oos-banner seat-banner" role="status">
    <span class="oos-text">
      {#each seatLines as line (line.key)}
        <span class="seat-line">
          {line.text}
          {#if line.action}
            <button class="oos-act" onclick={() => confirmSeatRemoval(line.action)}>{line.action.label}</button>
          {/if}
        </span>
      {/each}
    </span>
    {#if activeGuild()?.seatNotices?.length}
      <button class="oos-act" onclick={dismissSeatNotices}>Dismiss</button>
    {/if}
  </div>
{/if}

{#snippet plainRow(m)}
  <!-- A row whose drawing failed: its words as plain text (cut short), so a
       body built to break the renderer costs its one row and no more. -->
  <div class="msg msg-plain-fallback" data-msg-id={m?.id || undefined} data-testid="msg-plain-fallback">
    <div class="msg-plain-text">{String(m?.content ?? "").slice(0, 2000)}</div>
  </div>
{/snippet}

{#snippet pinRows()}
  {#each pinned as m (m.id)}
    {@const mem = memberByFpr(m.sender)}
    <div class="pin-item">
      <button class="pin-jump" title="Jump to message" onclick={() => jumpToPin(m)}>
        <Avatar
          name={nameFor(m.sender, m.senderName)}
          emoji={mem?.emoji}
          color={mem?.color}
          image={mem?.avatar}
          size={28}
        />
        <span class="pin-body">
          <span class="pin-meta">
            <strong style={S.prefs.roleNameColors && nameColorFor(m.sender) ? `color:${nameColorFor(m.sender)}` : ""}
              >{nameFor(m.sender, m.senderName)}</strong
            >
            <span class="muted tiny">{fmtTime(m.sent)}</span>
          </span>
          <span class="pin-text">{plainSnippet(m.content, 160) || "(empty message)"}</span>
        </span>
      </button>
      {#if canPin}
        <button class="mini unpin" title="Unpin" aria-label="Unpin message" onclick={() => unpin(m)}>
          <Icon name="close" size={11} />
        </button>
      {/if}
    </div>
  {:else}
    <div class="pins-empty">
      <span class="pins-empty-badge"><Icon name="pin" size={18} /></span>
      <strong>No pinned messages yet</strong>
      <!-- Telling a member to hover and hit a pin they are not offered is worse
           than saying nothing: they hunt for a control that isn't there. -->
      <span class="muted small">
        {#if canPin}
          {S.isMobile ? "Long-press a message and hit Pin" : "Hover a message and hit the pin"} — it'll
          show up here for everyone.
        {:else}
          Anyone here who can manage messages can pin one, and it shows up here for everyone.
        {/if}
      </span>
    </div>
  {/each}
{/snippet}

{#if S.showPins}
  {#if S.isMobile}
    <!-- The phone's presentation of the pins (elsewhere they are the
         inspector's Pins tab, see the effect above): a sheet under the thumb
         that closes by backdrop tap or swipe-down. -->
    <BottomSheet title="Pinned messages" onClose={() => (S.showPins = false)}>
      <div class="pins-list sheet">{@render pinRows()}</div>
    </BottomSheet>
  {/if}
{/if}

{#if S.activeChannelId}<PanelStrip channelId={S.activeChannelId} />{/if}

<!-- The keydown listener is delegation, not an interactive element: the rows
     inside are what focus lands on (role=article, roving tabindex), and one
     handler on the container is how ↑/↓ can move between rows that mount and
     unmount under it as the window slides. -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="feed"
  class:bar-narrow={barNarrow}
  bind:this={feedEl}
  role="log"
  aria-label="Messages"
  use:feedTabs
  use:edgeFade
  onkeydown={onFeedKeydown}
  oncopy={onFeedCopy}
  onfocusin={onFeedFocusIn}
  onpointerover={onFeedPointerOver}
  data-bar-src={barSrc}
  ondragenter={onDragEnter}
  ondragleave={onDragLeave}
  ondragover={(e) => e.preventDefault()}
  ondrop={onDrop}
  ontouchstart={onPullStart}
  ontouchmove={onPullMove}
  ontouchend={onPullEnd}
  ontouchcancel={onPullCancel}
  onscroll={async () => {
    // Following the newest message is something the reader LEAVES, by scrolling
    // up; it is not something content growing underneath them can take away.
    // Re-deciding it from geometry on every event meant that a window still
    // settling its measurements — which grows the thread by a few hundred pixels
    // a frame after the jump — read as "they are not at the bottom any more",
    // and parked them a screenful above the newest message with nothing left to
    // correct it. So: only an upward scroll can end it.
    //
    // A jump in progress owns the scroller until it lands; the intermediate
    // positions it passes through are not the reader deciding anything.
    if (!revealPending()) {
      const st = feedEl?.scrollTop ?? 0;
      // A scroll the LAYOUT caused — the pane resized (a rotation, a window
      // dragged across the phone breakpoint) and the content reflowed under a
      // clamped scrollTop — is not the reader scrolling up.
      if (performance.now() >= layoutHold && !(S.archiveCardHold > 0))
        atBottom = st < lastScrollTop - 2 ? feedNearBottom() : atBottom || feedNearBottom();
      lastScrollTop = st;
    }
    if (S.newBelow && atBottom) S.newBelow = false;
    checkLastRow();
    checkArcSpot();
    scheduleWindow();
    // Back at the bottom with a long afternoon of paged-in history above us:
    // let it go. Everything dropped is far off the top of the screen and the
    // scroller stays exactly where it is; scrolling up fetches it again.
    if (atBottom && trimLoadedHistory()) return;
    // Near the top: page in older history and hold the reader's position — the
    // prepended rows would otherwise jump the viewport.
    await pageMore();
  }}
  onwheel={(e) => {
    // Already at the very top, a wheel moves nothing and fires no scroll —
    // the one gesture that most plainly means "older, please".
    if (e.deltaY < 0 && feedEl && feedEl.scrollTop <= 0) pageMore();
  }}
>
  {#if pullDist > 0 || pullRefreshing}
    <!-- Transform-only travel (plus compositor-cheap opacity), so the drag
         never touches layout. Absolute at the feed's top edge: the pull can
         only exist at scrollTop 0, where absolute-top IS the visible top. -->
    <div
      class="pull-hint"
      aria-hidden="true"
      style="transform: translate(-50%, {pullDist - 44}px); opacity: {Math.min(pullDist / PULL_GO, 1)}"
    >
      <span class="ol-spin"></span>
    </div>
  {/if}
  <!-- The bottom anchor. A conversation is read upward from the composer, so a
       short one rests ON the composer rather than hanging from the ceiling with
       half a screen of nothing under it. This spacer eats whatever room is left
       over and collapses to nothing the moment the thread is taller than the
       pane, which is why it is a flex spacer and not `justify-content: flex-end`
       on the scroller — that idiom makes the top of an overflowing column
       unreachable.
       It sits ABOVE the "beginning of the channel" line, not below it. Below it
       the caption stayed pinned to the ceiling while the thing it announces sat
       at the floor, and the reader got a line of italic text, a quarter-screen
       of nothing, then the conversation — 678px of it in #announcements. The
       caption is the first item OF the conversation, not a page header, so the
       void belongs above everything: empty room, then "this is the beginning",
       then the messages, which is the order the sentence assumes. -->
  <div class="vs vs-push" aria-hidden="true"></div>
  <!-- The room's one introduction, at the top of what it introduces. It used to
       sit below the rows, so a new channel read "This is the beginning of the
       channel", then TODAY and the join notice, and only then "Welcome to
       #general" — two intros, the second one after the history it opens. When
       the welcome shows, it is the beginning line, and the italic one is not
       drawn. -->
  {#if showHero}
    <!-- …but not when an archive sits above: "this is the start of #plans"
         under two thousand imported messages is simply false, and it is the
         channels an import has just created that are most likely to have no
         live history at all. -->
    <div class="empty" data-history-state={emptyInfo.state || undefined}>
      <EmptyState icon={emptyInfo.icon} headline={emptyInfo.title} sub={emptyInfo.body} center={!!emptyInfo.voice}>
        {#snippet actions()}
          {#if canSetTopic}
            <button
              class="set-topic"
              onclick={() => (S.modal = { kind: "channelTopic", channel: activeChannel() })}
            >
              <Icon name="edit" size={14} />
              Set a topic
            </button>
          {/if}
          {#if emptyInfo.voice}
            <!-- The landing page of a voice room used to end at a sentence:
                 "this is the chat alongside the Study Hall voice channel",
                 and then nothing. The only way in was a small button in the
                 header, fifty pixels from the channel name that had just
                 told you this was a voice room. -->
            {#if !S.callStage && ((S.voice && S.voice.channelId === S.activeChannelId) || S.joiningVoice === S.activeChannelId)}
              <button class="join-call" onclick={() => openCallStage()}>
                <Icon name="screen" size={15} />
                Open the call
              </button>
            {:else if !S.callStage && !activeGuild()?.evicted}
              <button class="join-call" onclick={() => onJoinVoice?.(S.activeChannelId)}>
                <Icon name="speaker" size={15} />
                Join {emptyInfo.name}
              </button>
            {/if}
            <span class="who-in">
              {#if voiceHere.length}
                <span class="who-faces">
                  {#each voiceHere.slice(0, 4) as vm (vm.peerId)}
                    {@const m = memberByFpr(vm.fingerprint)}
                    <span class="who-face">
                      <Avatar
                        name={nameFor(vm.fingerprint)}
                        image={m?.avatar || ""}
                        emoji={m?.emoji || ""}
                        color={m?.color || ""}
                        size={22}
                      />
                    </span>
                  {/each}
                </span>
                {voiceHere.length === 1
                  ? `${nameFor(voiceHere[0].fingerprint)} is in there`
                  : `${voiceHere.length} people are in there`}
              {:else}
                Nobody's in there yet
              {/if}
            </span>
          {/if}
        {/snippet}
      </EmptyState>
    </div>
  {/if}
  {#if S.historyError}
    <!-- Not the empty-channel welcome: a channel whose history failed to load
         is not a channel nobody has spoken in. -->
    <div class="feed-error" role="alert">
      <span class="fe-text">
        {S.historyError.older ? "Couldn't load older messages." : "Couldn't load this conversation's messages."}
        <span class="fe-why">{S.historyError.msg}</span>
      </span>
      <button
        type="button"
        class="fe-retry"
        onclick={async () => {
          const older = S.historyError?.older;
          await retryHistory();
          if (older) pageMore();
        }}
      >
        Try again
      </button>
    </div>
  {:else if S.loadingOlder}
    <div class="older-loading"><span class="ol-spin"></span> Loading older messages…</div>
  {:else if waitForRest && !S.feedReachedStart && S.messages.length > 0}
    <!-- The loading row's room, held while nothing loads. Without scroll
         anchoring a row appearing above the reader pushes everything under
         them down by its height, mid-fling; held empty, it only fills in. -->
    <div class="older-loading" aria-hidden="true" style="visibility:hidden"><span class="ol-spin"></span> Loading older messages…</div>
  {:else if showArchive}
    <!-- Above the seam: whatever of the archive has been paged in so far, and
         the state of the fetch that would bring more. -->
    {#if S.archiveLoading}
      <div class="older-loading"><span class="ol-spin"></span> Loading archived messages…</div>
    {:else if S.archiveWaiting}
      <!-- Not a failure: the page exists, and the member who holds it is not
           connected. It loads by itself when one is. -->
      <div class="arc-waiting" data-testid="archive-waiting" role="status">
        <span class="aw-dot" aria-hidden="true"></span>
        Waiting for a member who holds this part of the archive
      </div>
    {:else if S.archiveReachedStart}
      <div class="feed-start arc">This is the beginning of the archive.</div>
    {/if}
  {:else if S.feedReachedStart && S.messages.length > 0 && !S.feedLoading && !showHero}
    <div class="feed-start">
      <EmptyState compact icon={startInfo.icon} headline={startInfo.title} sub={startInfo.body} />
    </div>
  {/if}
  <!-- Everything between the two spacers is the window; the spacers hold the
       height of the rows on either side of it that are not rendered. -->
  <div class="vs vs-top" style:height="{topPad}px" aria-hidden="true"></div>
  {#each items.slice(lo, hi) as it (it.k)}
    {#if it.t === "arcday"}
      <div class="day-divider archived"><span>{fmtDay(it.day)}</span></div>
    {:else if it.t === "arc"}
      <svelte:boundary>
        <ArchiveMessage m={it.row.m} first={it.row.first} channelId={S.activeChannelId} />
        {#snippet failed()}{@render plainRow(it.row.m)}{/snippet}
      </svelte:boundary>
    {:else if it.t === "arcgap"}
      <div class="arc-gap">
        <button class="ghost" disabled={S.archiveLoading} onclick={() => loadArchiveNewer()} data-testid="archive-later">
          {#if S.archiveLoading}<span class="spin"></span>{/if} Show later archived messages
        </button>
      </div>
    {:else if it.t === "seam"}
      <!-- The seam itself. Everything above it was imported; everything below
           was said here. -->
      <div class="arc-divider" data-testid="arc-seam">
        <span use:tooltip={S.chronicle?.source ? `${S.chronicle.source}${arcRange ? ` · ${arcRange}` : ""}` : arcRange}
          >{seamText(startedAt(S.bridge?.policy) || S.chronicle?.created, appLocale())}</span
        >
      </div>
    {:else if it.t === "day"}
      <div class="day-divider"><span>{fmtDay(it.day)}</span></div>
    {:else if it.t === "pending"}
      <svelte:boundary>
        <PendingMessage entry={it.entry} first={it.first} />
        {#snippet failed()}{@render plainRow({ id: "", content: it.entry?.body })}{/snippet}
      </svelte:boundary>
    {:else if it.t === "new"}
      <div class="new-divider" class:cleared={newCleared}>
        <span>{newCleared ? "Read up to here" : "New"}</span>
        {#if !newCleared}
          <button
            class="mark-read"
            onclick={() => {
              markRead(S.activeChannelId);
              newCleared = true;
            }}
          >
            Mark as read
          </button>
        {/if}
      </div>
    {:else if it.row.m.kind === "linknote"}
      <div class="system-msg link-note" data-testid="link-note">
        <span>
          <Icon name="spark" size={11} />
          {#each linkNoteParts(it.row.m.notes, (f) => nameFor(f)) as p, i (i)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}
        </span>
      </div>
    {:else if it.row.m.kind === "system"}
      <!-- Someone this device never knew by name and who has since gone (a
           bridge that left quietly when its mirror ended) is not drawn as a
           fingerprint stub ("UT3R DYUH has joined the guild"). -->
      {@const note = systemNote(it.row.m, { nameOf: (f) => sysNameFor(f), guildName: activeGuild()?.name || "", channel: activeChannel() })}
      <div class="system-msg" class:enter={it.row.m.id === animateId}>
        <span>
          <Icon name="spark" size={11} />
          <!-- systemnote.js: the authenticated sender's name, never the
               row's own; authorless only for the two guest shapes. -->
          {#if note.actor}
            <strong>{note.actor}</strong>
          {/if}
          {note.text}
        </span>
      </div>
    {:else if it.row.m.kind === "invite"}
      {@const note = parseInvite(it.row.m.content)}
      {#if note}
        {@const mine = it.row.m.sender === S.identity.fingerprint}
        {@const what = note.what === "meeting" ? "meeting" : "guild"}
        <div class="system-msg invite-note" class:enter={it.row.m.id === animateId}>
          <span>
            <span class="inv-ic"><Icon name={what === "meeting" ? "speaker" : "hash"} size={11} /></span>
            {#if note.op === "joined"}
              {#if mine}
                <strong>{note.who || "They"}</strong> has joined the {what} <strong>{note.guild}</strong>
              {:else}
                You have joined the {what} <strong>{note.guild}</strong>
              {/if}
            {:else if mine}
              You invited them to the {what} <strong>{note.guild}</strong>
            {:else}
              <strong>{nameFor(it.row.m.sender)}</strong>
              invited you to the {what} <strong>{note.guild}</strong>
            {/if}
          </span>
          {#if note.op === "offered" && !mine && note.code}
            <button
              class="inv-join"
              onclick={() => acceptInvite(note)}
            >
              Join
            </button>
          {/if}
        </div>
      {/if}
    {:else if it.row.m.kind === "call-missed" || it.row.m.kind === "call"}
      <!-- A call record, worded for this side (lib/callflow.js recordText).
           "call-missed" travels — a ring nobody answered, or a decline — and
           the caller's client emits it; "call" is this device's own record
           and never left it. Neither pings (non-"" kinds are unread-exempt). -->
      {@const mineCall = it.row.m.sender === S.identity.fingerprint}
      <div class="system-msg call-missed" class:enter={it.row.m.id === animateId}>
        <span>
          <span class="call-ic"><Icon name="phone" size={11} /></span>
          {recordText({
            kind: it.row.m.kind,
            content: it.row.m.content,
            mine: mineCall,
            // The other side: the sender when it was them; in a 1:1 we
            // posted, the person the conversation is with.
            other: mineCall
              ? isDMView && (activeGuild()?.dmMembers ?? 2) <= 2
                ? activeGuild()?.name
                : ""
              : nameFor(it.row.m.sender),
            nameOf: (f) => nameFor(f),
          })}
          <span class="call-time">{fmtCallTime(it.row.m.sent)}</span>
        </span>
      </div>
    {:else if it.row.m.kind === "keychange"}
      <!-- A key in this 1:1 that the contact's account did not sign
           (internal/app/devicewatch.go). The one device change that is said;
           devices linked through the account are not. Local, never synced,
           and the core takes no "keychange" from the wire; still, the words
           are ours (strangerLine), never the row's content. -->
      {@const peer = activeGuild()?.dmPeer || ""}
      <div class="system-msg device-note keychange" role="note" class:enter={it.row.m.id === animateId}>
        <span>
          <span class="dev-ic warn"><Icon name="alert" size={11} /></span>
          {strangerLine(peer ? nameFor(peer) : activeGuild()?.name)}
          {#if peer}
            <button
              type="button"
              class="dev-verify tap-hit"
              onclick={() => (S.modal = { kind: "verify", fingerprint: peer, name: nameFor(peer) })}
              >{DEVICE_VERIFY}</button
            >
          {/if}
        </span>
      </div>
    {:else if it.row.m.kind === "device"}
      <!-- Written locally when a contact links a device (internal/app/
           devicewatch.go), as a system line rather than a message from them.
           It never travelled: the sync ingest drops every kind but ""/"system",
           so our observation stays on this machine. -->
      <!-- Its wording per state is in lib/devicenote.js: "Verified" names the
           person, and a verified contact's device is still marked not checked. -->
      {@const devName = it.row.m.senderName || nameFor(it.row.m.sender)}
      {@const note = deviceNote({
        content: it.row.m.content,
        verified: !!memberByFpr(it.row.m.sender)?.verified,
        name: devName,
      })}
      <div class="system-msg device-note" class:enter={it.row.m.id === animateId}>
        <span>
          <span class="dev-ic"><Icon name="devices" size={11} /></span>
          {note.text}
          {#if note.action === "verified"}
            <span class="dev-tag">{note.tag}</span>
            <span class="dev-verified" title={note.markTitle}
              ><Icon name="check" size={11} />{DEVICE_VERIFIED}<span class="sr-only">. {note.markTitle}</span></span
            >
          {:else}
            <button
              type="button"
              class="dev-verify tap-hit"
              onclick={() => (S.modal = { kind: "verify", fingerprint: it.row.m.sender, name: devName })}
              >{DEVICE_VERIFY}</button
            >
          {/if}
        </span>
      </div>
    {:else}
      <!-- One row that fails to draw (a body built to break the renderer)
           is shown as its plain text, and the rest of the channel stays. -->
      <svelte:boundary>
        <Message
          m={it.row.m}
          compact={it.row.compact}
          emote={it.row.emote}
          entering={it.row.m.id === animateId}
          tabbable={it.k === tabbableKey}
          replyRef={it.row.m.replyTo ? byId.get(it.row.m.replyTo) : null}
          threads={threadsBySrc.get(it.row.m.id) || null}
        />
        {#snippet failed()}{@render plainRow(it.row.m)}{/snippet}
      </svelte:boundary>
    {/if}
  {/each}
  <div class="vs vs-bot" style:height="{botPad}px" aria-hidden="true"></div>
  <!-- What just arrived, for anyone who cannot see it arrive. Outside the
       window so the virtualizer never unmounts the region mid-announcement,
       which would swallow it. -->
  <span class="sr-only" role="status" aria-live="polite" aria-atomic="true">{liveAnnounce}</span>
  {#if noConversation}
    {#if S.feedLoading}
      <!-- Channel switch in flight: shimmer rows instead of a misleading
           "start of channel" welcome (or the old channel's messages). -->
      <div class="feed-skeleton" aria-hidden="true">
        {#each [72, 46, 88, 58, 34] as w, i (i)}
          <div class="sk-row">
            <span class="sk-av"></span>
            <span class="sk-lines">
              <span class="sk-line" style="width:{w + 40}px"></span>
              <span class="sk-line body" style="width:{w * 3}px"></span>
            </span>
          </div>
        {/each}
      </div>
    {/if}
  {/if}

  {#if dragOver}
    <div class="drop-overlay">
      <div class="drop-card">
        <Icon name="attach" size={28} />
        <strong>Drop to send</strong>
        <span class="muted">{limitsLine(dropLimit, "Files") ? `${limitsLine(dropLimit, "Files")}, end-to-end encrypted` : "End-to-end encrypted"}</span>
      </div>
    </div>
  {/if}
</div>

<!-- The return-to-latest cluster. Sticky inside the feed it was a plate over
     whatever line sat at the viewport's lower edge, normally the one you
     scrolled up to read. It floats over the feed's bottom fade instead (see
     .feed-dock below), where the content under it is already dissolving.
     The feed's height never changes when it appears, so nothing jumps. -->
<div class="feed-dock">
  {#if S.newBelow}
    <!-- A plain button keeps its control semantics; the live announcement lives
         in a separate visually-hidden region (below) so AT hears "new messages"
         without the button being demoted to a passive status region. -->
    <button class="new-below" data-toast-clear aria-label="New messages below — jump to latest" onclick={scrollSoon}>
      New messages <span class="arrow" aria-hidden="true"><Icon name="down" size={12} /></span>
    </button>
    <span class="sr-only" role="status" aria-live="polite">New messages below</span>
  {:else if !atBottom && !lastRowSeen && arcSpot}
    <!-- Inside the archive, the way back says where you are (2.18). -->
    <button class="older-bar" data-toast-clear data-testid="archive-spot" aria-label="{arcSpot} — jump to latest" onclick={scrollSoon}>
      <span class="ob-cta">{arcSpot}</span> <span class="arrow" aria-hidden="true"><Icon name="down" size={12} /></span>
    </button>
  {:else if !atBottom && !lastRowSeen}
    <button class="older-bar" data-toast-clear aria-label="Viewing older messages — jump to latest" onclick={scrollSoon}>
      <span class="ob-cta">Jump to latest</span> <span class="arrow" aria-hidden="true"><Icon name="down" size={12} /></span>
    </button>
  {/if}
</div>

<style>
  .msg-plain-fallback {
    padding: 4px 16px 4px 72px;
  }
  .msg-plain-text {
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    color: var(--text-muted, inherit);
    max-height: 12em;
    overflow: hidden;
  }
  /* Empty, it is nothing: no height, no line box, nothing between the feed and
     the composer. */
  /* A zero-height layer on the feed's bottom edge: the pill floats in the
     feed's bottom fade (app.css .edge-fade), so the feed runs all the way
     down to the composer and dissolves right above it. A band here took the
     pill's height off the feed and left the fade hanging 70px above the
     composer, where nobody saw it. The pill still never sits on a line being
     read: what is under it is already dissolving. */
  .feed-dock {
    position: relative;
    flex: none;
    height: 0;
    line-height: 0;
  }
  .feed-dock > button {
    position: absolute;
    right: var(--sp-edge);
    bottom: 6px;
    z-index: 2;
  }
  .oos-banner {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    border-bottom: 1px solid var(--border);
    /* Accent, not danger: nothing is broken, the app is fetching. The red block
       read as an error and took four lines to say so. */
    background: var(--accent-soft);
    color: var(--text);
    padding: 6px var(--sp-edge);
    font-size: var(--fs-compact);
  }
  /* A warning, not progress: something was done to this guild by a member. */
  .seat-banner {
    background: var(--warn-soft);
  }
  .seat-line {
    display: block;
  }
  .seat-line + .seat-line {
    margin-top: var(--sp-1);
  }
  /* A meeting's expiry: a settled fact while there is time, a warning in
     its last hour. */
  .life-banner.warn {
    background: var(--warn-soft);
  }
  .oos-banner.waiting {
    background: color-mix(in srgb, var(--warn) 16%, transparent);
  }
  /* Nothing is pending any more, so it stops wearing the colour of something
     in flight: a settled fact, stated once, in the surface's own ink. */
  .oos-banner.settled {
    background: var(--bg-2);
    color: var(--text-muted);
  }
  .oos-banner.settled .oos-dot {
    background: var(--text-dim, var(--text-muted));
  }
  /* The terminal state gets its own band rather than a variant of the sync one,
     because it must never read as "still working on it". Warn, not danger: this
     is a boundary, not a fault. */
  .gone-banner {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    border-bottom: 1px solid var(--border);
    background: color-mix(in srgb, var(--warn) 16%, transparent);
    color: var(--text);
    padding: 6px var(--sp-edge);
    font-size: var(--fs-compact);
  }
  .gone-text {
    flex: 1;
    min-width: 0;
  }
  .gone-why {
    display: block;
    margin-top: var(--sp-1);
    font-style: italic;
    color: var(--text-muted);
  }
  .oos-text {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* The one sentence that replaces "Continue from here" when nothing here can
     repair the copy: it must be read whole, so it wraps rather than truncates. */
  .oos-stuck {
    flex: 1;
    min-width: 0;
  }
  .oos-dot {
    width: 7px;
    height: 7px;
    flex-shrink: 0;
    border-radius: 50%;
    background: var(--warn);
  }
  .oos-dot.spin {
    background: var(--accent);
    animation: oos-pulse 1.1s ease-in-out infinite;
  }
  @keyframes oos-pulse {
    50% {
      opacity: 0.3;
    }
  }
  .oos-act {
    flex-shrink: 0;
    padding: 3px 10px;
    border-radius: 999px;
    background: transparent;
    border: 1px solid var(--border);
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    font-weight: 600;
  }
  @media (pointer: coarse), (max-width: 768px) {
    .oos-act {
      min-height: var(--tap-min);
      padding-inline: var(--sp-3);
    }
  }
  :global(:root[data-motion="reduced"]) .oos-dot.spin {
    animation: none;
  }
  .side-panel {
    border-bottom: 1px solid var(--border);
    background: var(--bg-1);
    padding: var(--sp-2) var(--sp-4);
    display: flex;
    flex-direction: column;
    gap: 6px;
    max-height: 200px;
    overflow-y: auto;
  }
  .pins-list {
    overflow-y: auto;
    padding: 6px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  /* Inside a BottomSheet the sheet body is already the scroller — nesting a
     second one strands the list halfway. */
  .pins-list.sheet {
    overflow: visible;
    padding: 2px 0 4px;
    gap: var(--sp-2);
  }
  .pin-item {
    display: flex;
    align-items: flex-start;
    gap: 2px;
    font-size: var(--fs-ui);
    border-radius: var(--radius-sm);
  }
  .pin-item .unpin {
    margin-top: 6px;
    transition: opacity var(--dur-quick) ease;
  }
  /* Hidden until the row is pointed at — a reveal only a mouse can perform, so
     the phone block below keeps it visible instead. */
  @media (pointer: fine) {
    .pin-item .unpin {
      opacity: 0;
    }
    .pin-item:hover .unpin,
    .pin-item:focus-within .unpin {
      opacity: 1;
    }
    .pin-item .unpin:hover {
      background: var(--danger-soft);
      color: var(--danger-text);
    }
  }
  .pin-item .unpin:active {
    background: var(--danger-soft);
    color: var(--danger-text);
  }
  .pin-text {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-muted);
  }
  @media (pointer: fine) {
    .pin-jump:hover .pin-text {
      color: var(--text);
    }
  }
  .pins-empty {
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: var(--sp-1);
    padding: 22px 18px;
  }
  .pins-empty-badge {
    width: 40px;
    height: 40px;
    border-radius: var(--radius-lg);
    display: grid;
    place-items: center;
    background: var(--accent-soft);
    color: var(--accent-hover);
    margin-bottom: var(--sp-1);
  }
  .pins-empty strong {
    font-size: var(--fs-ui);
  }
  .pins-empty .small {
    line-height: 1.45;
  }
  .mini {
    padding: 2px 6px;
    background: transparent;
    color: var(--text-muted);
    display: grid;
    place-items: center;
  }
  @media (pointer: fine) {
    .mini:hover {
      background: var(--bg-3);
      color: var(--text);
    }
  }
  .feed {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    /* Never let one long unbroken string (URL, fingerprint, code) give the
       whole chat a horizontal scrollbar — content wraps or scrolls inside its
       own box (pre/code have their own overflow-x). */
    overflow-x: hidden;
    /* Spacing tracks the density vars (Appearance: Cozy/Compact) in app.css.
       The gap is named so the two window spacers can cancel their own share of
       it — see .vs. */
    padding: var(--feed-pad, 16px);
    padding-bottom: calc(var(--feed-pad, 16px) + var(--typing-h, 24px));
    display: flex;
    flex-direction: column;
    /* No gap between rows: a group's space is carried by the row that starts
       it (Message.svelte), and dividers carry their own, so a continuation row
       sits flush under the one above without pulling against anything. */
    --feed-gap: 0px;
    gap: var(--feed-gap);
    position: relative;
    /* Room at the right edge of every row for the hover action bar, so the bar
       is never over text. Sized to the widest bar the row can build (three quick
       emoji, add reaction, reply, thread, ⋯ — 238px measured) plus its inset.
       Message.svelte carries the reasoning. */
    --act-gutter: 250px;
  }
  /* One ⋯ button: 26px of glyph, 3px of padding either side, a hairline either
     side, and the 4px the bar is inset from the row's edge. */
  .feed.bar-narrow {
    --act-gutter: 40px;
  }
  /* A touch device has no hover bar at all — Message.svelte does not render one
     (long-press opens the action sheet instead), so there is nothing to reserve
     room for and reserving it would cost a 390px screen 40px of every line. */
  @media (pointer: coarse), (max-width: 768px) {
    .feed,
    .feed.bar-narrow {
      --act-gutter: 0px;
    }
  }
  /* The window spacers: the height of the rows above and below the rendered
     window. Every direct child of a flex column earns a gap on both sides, and
     these two are not rows — a zero-height spacer would still push the thread
     down by a full gap at each end. Cancelling the gap ABOVE each spacer leaves
     exactly the one gap that would have been there without it. */
  .vs {
    flex: none;
    margin-top: calc(-1 * var(--feed-gap));
    pointer-events: none;
  }
  /* Grows into the free space and into nothing else: with a flex-basis of 0 and
     no content there is nothing for a negative free space to take away, so an
     overflowing thread measures this at exactly 0px and every number the
     virtualizer keeps stays what it was. It carries `.vs` for the gap
     cancellation and because the ResizeObserver skips that class — its height
     is an output of layout, and observing it would feed the pin back into
     itself. */
  .vs-push {
    flex: 1 1 0;
    min-height: 0;
  }
  /* Placement only. The illustration itself — badge, dashed orbit, drifting
     satellite, entrance — was extracted into EmptyState.svelte for the other
     panels and then left duplicated here, which is how the two drifted: this
     copy's headline sat at a literal 18px while the shared one was on the type
     scale. Positioning is the parent's job and the only job left here. */
  /* Rests on the rows below it (the push spacer above takes the slack), so
     the welcome reads straight into the day divider and the join notice. */
  .empty {
    padding-bottom: var(--sp-4);
  }
  /* The way in, at the size of a decision. */
  /* The nudge, not a call to action: quieter than Join, because the room is
     usable without it and the person reading this made the room. */
  .set-topic {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 8px 15px;
    background: var(--bg-3);
    border: 1px solid var(--border);
    color: var(--text-muted);
    border-radius: 999px;
    font-size: var(--fs-compact);
    font-weight: 600;
    min-height: var(--tap-min);
  }
  .set-topic:hover {
    background: var(--bg-2);
    color: var(--text);
    border-color: var(--accent);
  }
  .join-call {
    padding: 10px 18px;
    background: var(--accent);
    color: var(--accent-fg);
    border-radius: 999px;
    font-size: var(--fs-ui);
    font-weight: 650;
    min-height: var(--tap-min);
  }
  .join-call:hover {
    background: var(--accent-hover);
  }
  /* Who is already in there, under it. "Nobody's in there yet" is worth saying
     out loud too: it is the difference between a room and a decision. */
  .who-in {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    flex: 1 0 100%;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .who-faces {
    display: flex;
  }
  /* Overlapped, the way a roster of faces reads as one group rather than a row
     of separate people. */
  .who-face + .who-face {
    margin-left: -8px;
  }
  .who-face :global(.avatar) {
    border: 2px solid var(--bg-2);
  }
  /* Dividers are left-aligned labels with a hairline to the right — sentence
     case, never a pill. Each carries its own space above (the feed has no
     gap; see .feed), and a new group always starts under one. */
  /* 0.63: the day is a small centred plate on a hairline that runs both
     ways, in the display face (which has no italic to lean on). */
  .day-divider {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    color: var(--text-muted);
    font-family: var(--display-font);
    font-size: var(--fs-small);
    font-weight: 600;
    letter-spacing: 0.01em;
    margin: 20px 0 4px;
  }
  .day-divider::before,
  .day-divider::after {
    content: "";
    flex: 1;
    height: 1px;
    background: var(--hairline);
  }
  /* The date is type on the rule, not a pill: no border, no ground. */
  .day-divider > span {
    padding: 0 2px;
  }
  /* The New line is YOUR accent, as ink, at every size and in both themes:
     a hairline across and the word at the end. */
  .new-divider {
    display: flex;
    align-items: center;
    gap: 10px;
    color: var(--accent-hover);
    font-size: var(--fs-tiny);
    font-weight: 600;
    margin: 14px 0 0;
    /* Its Mark as read is a real control and outranks any hover chrome that
       reaches for the same pixels. */
    position: relative;
    z-index: 6;
  }
  .new-divider::before {
    content: "";
    flex: 1;
    height: 1px;
    background: color-mix(in srgb, var(--accent-hover) 70%, transparent);
  }
  /* Acknowledged: same slot, same height, no jump — just quieter. */
  .new-divider.cleared {
    color: var(--text-faint);
  }
  .new-divider.cleared::before {
    background: var(--hairline);
  }
  .new-divider .mark-read {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    border: none;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    font-weight: 500;
    padding: 1px 5px;
    border-radius: var(--radius-sm);
    cursor: pointer;
  }
  .new-divider .mark-read:hover,
  .new-divider .mark-read:active {
    background: var(--bg-3);
    color: var(--text);
  }
  /* Loading shimmer while a channel switch fetches history. It waits 150ms
     (--dur-standard)
     before it shows: most switches have their rows by then, and a skeleton
     that flashed for two frames before them read as a blink. */
  .feed-skeleton {
    animation: sk-late var(--dur-standard) var(--ease-out) var(--dur-standard) both;
    display: flex;
    flex-direction: column;
    gap: 18px;
    padding: 18px 4px;
  }
  .sk-row {
    display: flex;
    gap: var(--sp-3);
    align-items: flex-start;
  }
  .sk-av {
    width: 36px;
    height: 36px;
    border-radius: 50%;
    flex: none;
  }
  .sk-lines {
    display: flex;
    flex-direction: column;
    gap: 7px;
    padding-top: 3px;
  }
  .sk-line {
    height: 10px;
    border-radius: var(--radius-sm);
  }
  .sk-line.body {
    height: 12px;
  }
  .sk-av,
  .sk-line {
    background: linear-gradient(90deg, var(--bg-2) 25%, var(--bg-3) 45%, var(--bg-2) 65%);
    background-size: 220% 100%;
    animation: sk-shimmer 1.3s ease infinite;
  }
  @keyframes sk-shimmer {
    from {
      background-position: 120% 0;
    }
    to {
      background-position: -120% 0;
    }
  }
  :global(:root[data-motion="reduced"]) .sk-av,
  :global(:root[data-motion="reduced"]) .sk-line {
    animation: none;
  }
  @keyframes new-pulse {
    0% {
      box-shadow: 0 0 0 0 color-mix(in srgb, var(--accent) 55%, transparent);
    }
    100% {
      box-shadow: 0 0 0 9px transparent;
    }
  }
  /* System rows read as a line of the conversation, not a banner: the icon
     sits right-aligned in the avatar column and the sentence starts where a
     message's text starts. */
  .system-msg {
    text-align: start;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    padding: 4px 0;
    margin-top: 10px;
  }
  /* Newest appended system row slides in like a message (zeroed under the
     global reduced-motion override in app.css). */
  .system-msg.enter {
    animation: row-in var(--dur-standard) var(--ease-out) backwards;
  }
  @keyframes sk-late {
    from {
      opacity: 0;
    }
  }
  @keyframes row-in {
    from {
      opacity: 0;
      translate: 0 3px;
    }
  }
  .system-msg > span {
    display: block;
    position: relative;
    padding-left: 48px;
  }
  .system-msg > span > :first-child {
    position: absolute;
    left: 20px;
    top: 2px;
    width: 16px;
    height: 16px;
    display: grid;
    place-items: center;
    color: var(--text-faint);
    background: none;
  }
  .system-msg strong {
    color: var(--text);
    font-weight: 600;
  }
  /* Missed-call line: same quiet centered stripe as system notices, with a
     red-tinted phone badge so it reads as a call event at a glance. */
  .call-missed .call-ic {
    display: inline-grid;
    place-items: center;
    width: 18px;
    height: 18px;
    border-radius: 50%;
  }
  .call-missed .call-time {
    color: var(--text-faint);
    font-size: var(--fs-tiny);
    margin-left: 2px;
  }
  .invite-note {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
  }
  .invite-note .inv-ic {
    display: inline-grid;
    place-items: center;
    width: 18px;
    height: 18px;
    border-radius: 50%;
  }
  .inv-join {
    padding: 2px 10px;
    border-radius: var(--radius-sm);
    border: none;
    background: var(--bg-3);
    color: var(--text);
    font-size: var(--fs-small);
    font-weight: 600;
  }
  .inv-join:hover {
    filter: brightness(1.08);
  }
  /* The new-device line's Verify: the same quiet button as the invite line's
     Join, the one other action that sits inside a system line. */
  .device-note.keychange {
    color: var(--warn-text);
  }
  .device-note .dev-ic.warn {
    color: var(--warn-text);
  }
  .device-note .dev-verify {
    margin-inline-start: var(--sp-2);
    padding: 2px 10px;
    border-radius: var(--radius-sm);
    border: none;
    background: var(--bg-3);
    color: var(--text);
    font-size: var(--fs-small);
    font-weight: 600;
  }
  .device-note .dev-verify:hover {
    filter: brightness(1.08);
  }
  /* A verified contact's new device. The tag is about the device and comes
     first, in the warn tone; "Verified" is about the person, in the quiet ok
     tone the other verified marks use, so it never reads as covering the
     device. */
  .device-note .dev-tag {
    margin-inline-start: var(--sp-2);
    padding: 1px 8px;
    border-radius: var(--radius-sm);
    background: var(--warn-soft);
    color: var(--warn-text);
    font-size: var(--fs-small);
    font-weight: 600;
    white-space: nowrap;
  }
  .device-note .dev-verified {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    margin-inline-start: var(--sp-2);
    color: var(--ok-text);
    font-size: var(--fs-small);
    font-weight: 600;
    white-space: nowrap;
  }
  /* A contact's new device: worth noticing, not worth alarming. The warn tint
     says "read this" without claiming their identity changed — it didn't. */
  .device-note .dev-ic {
    display: inline-grid;
    place-items: center;
    width: 18px;
    height: 18px;
    border-radius: 50%;
  }

  /* The return-to-latest cluster: both buttons share the accent-gradient
     "floating" look — a soft colored glow instead of the old flat chip. */
  /* The return-to-now chip: right-aligned, one quiet lifted surface. */
  .new-below,
  /* The way back is a line of type in the feed's bottom fade, not a pill:
     no border, no plate, no shadow. The fade under it keeps it legible. */
  .older-bar {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 30px;
    padding: 0 6px;
    border: 0;
    border-radius: var(--radius-sm);
    /* The feed's own ground under the words, feathered out: no visible
       plate, but a message passing beneath never shows through the type
       (phone, walkthrough 082). */
    background: var(--bg);
    box-shadow: 0 0 10px 8px var(--bg);
    color: var(--accent-hover);
    font-size: var(--fs-compact);
    font-weight: 600;
    z-index: 15;
    animation: float-in var(--dur-quick) var(--ease-spring);
  }
  .older-bar:hover {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  @media (pointer: fine) {
    .new-below:hover {
      background: var(--bg-3);
    }
  }
  .new-below .arrow {
    font-size: var(--fs-ui);
  }
  .feed-error {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-4) 12px;
    text-align: center;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .fe-text {
    display: flex;
    flex-direction: column;
    gap: 2px;
    color: var(--text);
  }
  .fe-why {
    color: var(--text-muted);
  }
  .fe-retry {
    padding: 6px 14px;
    border-radius: var(--radius-sm);
    background: var(--accent);
    color: var(--accent-fg);
    font: inherit;
    font-weight: 600;
  }
  .older-loading,
  .feed-start.arc {
    display: flex;
    align-items: center;
    justify-content: flex-start;
    gap: var(--sp-2);
    padding: 14px 0 6px;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .ol-spin {
    width: 13px;
    height: 13px;
    border: 2px solid color-mix(in srgb, var(--border) 60%, transparent);
    border-top-color: var(--accent);
    border-radius: 50%;
    animation: att-spin 0.7s linear infinite;
  }
  .feed-start {
    padding-top: var(--sp-3);
  }
  .feed-start :global(.empty) {
    padding-inline: 0;
  }
  /* The seam between imported history and this channel's own. A day divider
     wearing a different coat: same centred rule, but the pill is filled and
     carries the span so the reader knows what they are about to scroll into
     before they scroll into it. */
  .arc-divider {
    display: flex;
    align-items: center;
    gap: 10px;
    color: var(--text-faint);
    font-size: var(--fs-small);
    margin: var(--sp-3) 0 var(--sp-1);
  }
  .arc-divider::before,
  .arc-divider::after {
    content: "";
    flex: 1;
    height: 1px;
    background: linear-gradient(to right, transparent, var(--border));
  }
  .arc-divider::after {
    background: linear-gradient(to left, transparent, var(--border));
  }
  /* A label on the rule, not a pill: the seam is wayfinding, and the day
     dividers on either side of it already carry the weight. */
  .arc-divider span {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-micro);
    font-weight: 500;
    text-align: center;
  }
  /* Day dividers inside the archive are quieter than live ones: they are
     wayfinding through seven years, not "today". */
  .day-divider.archived span {
    color: var(--text-faint);
    font-weight: 500;
  }
  /* Waiting for a holder. One quiet line where the next page will appear:
     not red and not a card, because nothing is wrong and nothing is asked of
     the reader. The dot breathes so the line reads as live, not stuck. */
  .arc-waiting {
    margin: var(--sp-3) var(--sp-4) var(--sp-1);
    text-wrap: balance;
    color: var(--text-faint);
    font-size: var(--fs-small);
    text-align: center;
  }
  .aw-dot {
    display: inline-block;
    vertical-align: middle;
    margin: 0 var(--sp-2) 2px 0;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--text-faint);
    animation: aw-breathe 2.4s ease-in-out infinite;
  }
  @keyframes aw-breathe {
    50% {
      opacity: 0.25;
    }
  }
  :global(:root[data-motion="reduced"]) .aw-dot {
    animation: none;
  }
  @keyframes att-spin {
    to {
      transform: rotate(360deg);
    }
  }
  :global(:root[data-motion="reduced"]) .ol-spin {
    animation: none;
  }
  /* Pull-to-refresh chip: reuses .ol-spin, floats on a small elevated disc so
     it reads over message text. Position comes from an inline transform that
     tracks the finger — no transition, because a spring that lags the drag
     feels broken; the chip simply vanishes when the pull resolves. */
  .pull-hint {
    position: absolute;
    top: 0;
    left: 50%;
    z-index: 3;
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    border-radius: 50%;
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--border);
    box-shadow: var(--shadow-pop);
    pointer-events: none;
    will-change: transform, opacity;
  }
  .ob-cta {
    white-space: nowrap;
  }
  @keyframes float-in {
    from {
      opacity: 0;
      transform: translateY(4px);
    }
  }
  @media (max-width: 768px) {
    .older-bar {
      height: 40px;
    }
  }
  .pin-jump {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: flex-start;
    gap: var(--sp-2);
    background: transparent;
    color: var(--text);
    text-align: left;
    padding: 4px 6px;
    border-radius: var(--radius-sm);
  }
  @media (pointer: fine) {
    .pin-jump:hover {
      background: var(--bg-3);
    }
  }
  .pin-jump:active {
    background: var(--bg-3);
  }
  .pin-body {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
  }
  .pin-meta {
    display: flex;
    align-items: baseline;
    gap: 6px;
  }
  .tiny {
    font-size: var(--fs-tiny);
  }
  .drop-overlay {
    position: fixed;
    inset: 0;
    display: grid;
    place-items: center;
    background: color-mix(in srgb, var(--bg-0) 72%, transparent);
    z-index: 60;
    pointer-events: none;
  }
  .drop-card {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 6px;
    border: 2px dashed var(--accent);
    border-radius: var(--radius-lg);
    background: var(--bg-1);
    color: var(--accent-hover);
    padding: 26px 42px;
    font-size: var(--fs-ui);
  }
  .small {
    font-size: var(--fs-compact);
  }
  /* ---- phone ---- */
  @media (pointer: coarse), (max-width: 768px) {
    /* The return-to-now control is the most-tapped floating thing in any chat
       app, and both of these landed ~8px under the minimum. They are already
       pill-shaped, so the height costs nothing visually. */
    .new-below {
      height: 40px;
    }
    /* A touch more air between message groups at arm's length — but the SIDE
       gutter caps at --sp-edge, because an airy theme pack's 22px on both sides
       of a 360px screen is 12% of the viewport spent displaying nothing. The
       vertical value still tracks the pack, so its rhythm survives. */
    .feed {
      padding: var(--feed-pad, 16px) min(var(--feed-pad, 16px), var(--sp-edge));
      padding-bottom: calc(var(--feed-pad, 16px) + var(--typing-h, 24px));
      /* Keep a flick inside the feed instead of handing it to the page (which
         is where pull-to-refresh and rubber-banding come from). */
      overscroll-behavior-y: contain;
      -webkit-overflow-scrolling: touch;
    }
    .day-divider {
      margin: 16px 0 4px;
    }
    /* Clearing unread is one of the highest-frequency actions there is, and it
       was a 13px sliver of 10px uppercase wedged between two hairlines. */
    .new-divider {
      margin: 6px 0 0;
    }
    .new-divider .mark-read {
      min-height: 36px;
      padding: var(--sp-2) var(--sp-3);
      font-size: var(--fs-tiny);
    }
    /* Unpin is hover-revealed on desktop — hover doesn't exist here, so keep it
       visible. It is the DESTRUCTIVE control sitting where a right-handed thumb
       lands, so the benign jump row it shares a line with gets the taller target
       and a real gap between them, rather than the two being 2px apart. */
    .pin-item {
      gap: var(--sp-3);
    }
    .pin-item .unpin {
      padding: var(--sp-2);
    }
    .pin-jump {
      min-height: 56px;
      align-items: center;
      padding: var(--sp-2);
    }
    /* Close-pins was a 24×16 glyph. An invisible overlay would have spilled
       outside the panel's rounded edge, so the button itself takes the 44px
       and the header grows with it. */
    .mini {
      min-width: var(--tap-min);
      min-height: var(--tap-min);
    }
  }
  .arc-gap {
    display: flex;
    justify-content: center;
    padding: var(--sp-2) 0;
  }
</style>
