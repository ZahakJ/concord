<script>
  import { insets } from "./lib/kbinset.js";
  import { acct } from "./lib/pagestore.js";
  import { draftDir } from "./lib/bidi.js";
  // The message composer: draft, :emoji: / @mention / @role / #channel /
  // slash-command
  // autocomplete, emoji picker, image attach (button/paste/drop via parent),
  // typing signals, reply banner, and ArrowUp-in-empty-composer to edit your
  // last message.
  import BotBadge from "./BotBadge.svelte";
  import { mutedNote, muteHasNoEnd } from "./lib/muteend.js";
  import Icon from "./Icon.svelte";
  import QuoteLine from "./QuoteLine.svelte";
  import FormatBar from "./FormatBar.svelte";
  import { applyFormat as formatField, chordFor, isFormatBarChord, replaceRange } from "./lib/mdformat.js";
  import { uneditableReason } from "./lib/tokenbody.js";
  import { setPostLocked } from "./lib/postactions.svelte.js";
  import { mirrorOnlyNote, twoWayNote, ownerMirrorNote, ownerMirrorNotes } from "./lib/bridgechip.js";
  import { mayCreatePanel } from "./lib/panels.js";
  import { sendText as outSendText, sendAttachment as outSendAttachment, sendAlbum as outSendAlbum } from "./lib/outbox.svelte.js";
  import { ALBUM_MAX } from "./lib/album.js";
  import { nativePicture } from "./lib/postdraft.js";
  import { makePoster } from "./lib/poster.js";
  import { roving } from "./lib/roving.js";
  import { pushLayer } from "./lib/navstack.svelte.js";
  import EmojiPicker from "./EmojiPicker.svelte";
  import ComposerDock from "./ComposerDock.svelte";
  import ExpressPanel from "./ExpressPanel.svelte";
  import AttachPanel from "./AttachPanel.svelte";
  import ChipStrip from "./ChipStrip.svelte";
  import GifBrowser from "./GifBrowser.svelte";
  import { gifFileName } from "./lib/gifgrid.js";
  import PickerSlot from "./PickerSlot.svelte";
  import { embedPlugin, EmbedPicker } from "./lib/embedpicker.js";
  import { next as dockNext, isPanel, isSearch, isExpress, isAttach, expressTab, KB_MIN } from "./lib/dock.js";
  import Menu from "./Menu.svelte";
  import { untrack, onDestroy, flushSync } from "svelte";
  import { replaceShortcodes, activeShortcode, searchEmoji } from "./lib/emoji.js";
  import { haptic } from "./lib/touch.js";
  import { emoteText } from "./lib/emote.js";
  import { plainSnippet } from "./lib/snippet.js";
  import { S, activeChannel, activeGuild, react, flash, flashSlot, nameColorFor, memberByFpr, mentionRefs, customEmojiMap, setPref, channelMembers } from "./lib/state.svelte.js";
  import { media, mediaReady, MEDIA_OUTSIDE_NOTE } from "./lib/mediasupport.svelte.js";
  import { humanError } from "./lib/errors.js";

  import { PERM, has } from "./lib/perms.js";
  import { api } from "./lib/api.js";
  import { typingSignal } from "./lib/typing.js";
  import { tooltip } from "./lib/tooltip.js";
  import { scheduleMessage } from "./lib/scheduled.svelte.js";
  import { stampEphemeral, channelTTL, ttlLabel } from "./lib/ephemeral.svelte.js";
  import { stampTimestamp } from "./lib/timestamp.js";
  import { askAboutCards, cardLink, bodyLink, CARD_QUESTION, CARD_PREF, cardChoice, sendingCards, LINK_CARDS } from "./lib/linkcard.js";
  import { youtubeID, instagramID } from "./lib/embeds.js";
  import { linkDomain } from "./lib/regdomain.js";
  import { playSend } from "./lib/sounds.js";
  import { resampleEnvelope, voiceFileName } from "./lib/voicemsg.js";
  import { encodeFx, FX_EFFECTS } from "./lib/fxtoken.js";
  import { noteDraft } from "./lib/drafts.svelte.js";
  import { stashStaged, takeStaged, addStaged, stagedCount, isBlankText } from "./lib/compose.js";
  import Avatar from "./Avatar.svelte";
  import { isNotesLike } from "./lib/notes.js";
  import { stagedImage, dataUrlBytes, sentAsIs, AS_IS_NOTE, sentSize, canSendOriginal, SCALE_IN_MAX_BYTES } from "./lib/attachopts.js";
  import { editable } from "./lib/photoedit.js";
  import { displayFileName } from "./lib/attachments.js";
  import { fmtBytes } from "./lib/chronicle.js";
  import { midTrunc, fileLabel } from "./lib/attachments.js";
  import { isLargeFile, LARGE_MAX, limitsLine } from "./lib/largefile.js";
  import { stageLarge } from "./lib/transfers.svelte.js";
  import { makeLoad, followLoad, inTurns, letGoItem, needsRestage, stageState, lostLine } from "./lib/stageload.js";
  import { nativePicker, pickAndStage, stageShare, PICK_MAX } from "./lib/pickmedia.js";
  import { parseShare, skippedNote } from "./lib/sharein.js";
  import { CAPTURE, captureRefusal } from "./lib/capture.js";
  import { openSystemSettings } from "./lib/notify.js";
  import { deferredLine } from "./lib/chips.js";
  import { cachedAttachment } from "./lib/attachments.js";
  import { voiceMembersFor, startDM, saveEdit } from "./lib/state.svelte.js";
  import { editSeed, editSave } from "./lib/editbody.js";
  import {
    recentStrip,
    recentRequest,
    recentFileName,
    recentMime,
    dataUrlToFile,
    isPhoto,
    recentAllowed,
    recentKeyOf,
    stillOffered,
    RECENT_MAX,
  } from "./lib/recent.js";
  import { wantsTypeToFocus } from "./lib/typetofocus.js";
  import { isPttKey } from "./lib/shortcuts.js";

  let draft = $state("");
  // Where the link's card (or a video's player) goes in the message being
  // written: under the words (the default) or over them. Chosen on the link
  // chip; it lasts for this draft's link and is carried by the order of the
  // message's lines (lib/linkcard.js withCard), so every reader draws the same.
  let linkAbove = $state(false);
  // The link the chip is about: one that will get a card, or a video that
  // gets a player, in a draft that has words besides it (a link alone has
  // nothing to sit above or below).
  const draftLink = $derived.by(() => {
    if (!LINK_CARDS) return "";
    const url = bodyLink(draft);
    if (!url || draft.trim() === url) return "";
    return sendingCards(cardChoice(S.prefs)) || youtubeID(url) || instagramID(url) ? url : "";
  });
  $effect(() => {
    if (!draftLink) linkAbove = false;
  });
  // Link cards are fetched when a message is SENT (lib/outbox.svelte.js), never
  // while it is typed: a fetch per pause in typing spent one-time links (a
  // magic sign-in link is used up by the GET) and told sites about URLs nobody
  // sent, half-typed prefixes included. With SEND_DEFAULT "ask", the first
  // link sent before any choice goes out as typed and raises this question.
  let cardAsk = $state(false);
  function answerCardAsk(yes) {
    cardAsk = false;
    setPref(CARD_PREF, yes);
  }
  // The draft's BASE DIRECTION, when the writer has asked for one: "" (decide
  // per line, the default and almost always right), "rtl", or "ltr".
  //
  // It exists because the per-line rule cannot be argued with. `unicode-bidi:
  // plaintext` reads the first strong character of each line and fixes that
  // line's direction from it, so a line begun in English is left-to-right for
  // good — and an Arabic phrase added afterwards lands to the RIGHT of the
  // English, where a writer of Arabic does not want it. There is no key that
  // moves it: the only way to change a line's base direction today is to
  // delete back to its start and type it the other way round.
  //
  // What this does NOT fix, and cannot: which arrow key extends a selection
  // which way. Chrome moves the caret VISUALLY for a bare arrow key and
  // LOGICALLY for a word-wise Ctrl+arrow, so in a right-to-left line
  // Ctrl+Shift+Left selects the run sitting on the right. That is the
  // browser's text-editing layer, below anything a page can reach; the only
  // way past it is to give up <textarea> for a contenteditable with
  // hand-written caret handling, which costs IME, mobile keyboards,
  // spellcheck, native undo and accessibility. Not a trade worth making.
  let dirMode = $state("");
  // With no direction chosen, a draft whose lines all read one way by the
  // majority of their letters takes that direction (lib/bidi.js): "ميزان for
  // a scale app" is English, though it starts with an Arabic word, and the
  // per-line CSS rule alone would lay it out right to left. Lines that
  // disagree keep the per-line rule: a textarea has one direction.
  const autoDir = $derived(dirMode ? "" : draftDir(draft));
  const draftDirection = $derived(dirMode || autoDir);
  let uploading = $state(0); // a voice clip on its way out (brief)
  // Staged attachments: pasting/dropping/picking a file adds a PREVIEW to the
  // composer, sent together with the text on submit.
  // Each: { id, dataUrl, w, h, name, isImage }, and until it is read
  // { loading, load, preview } (lib/stageload.js).
  // A tray parked by an earlier mount of the composer (the phone and desktop
  // shells each have one, and a forum board has none) comes back with it.
  let pending = $state(takeStaged(S.activeChannelId));
  let composerEl = $state(null);
  let fileInput = $state(null);
  let cameraInput = $state(null);
  let videoInput = $state(null);
  let suggest = $state(null); // { kind:"emoji"|"mention"|"channel"|"slash", start, items, sel }
  let lastTypingSent = 0;

  // A composer placeholder that reads like the conversation you're in — never
  // the internal "#dm" channel name.
  // What a screen reader hears: the whole sentence, channel included, where
  // a phone's placeholder has room only for "Not sent to Discord".
  // The longest of the owner's placeholder forms that fits the box, by the
  // box's own font and width (kept by a resize observer below).
  let boxW = $state(0);
  let measureCtx = null;
  function fitNote(forms) {
    if (!forms.length) return "";
    if (!composerEl || !boxW) return S.isMobile ? forms[forms.length - 1] : forms[0];
    measureCtx ??= document.createElement("canvas").getContext("2d");
    const cs = getComputedStyle(composerEl);
    measureCtx.font = `${cs.fontWeight} ${cs.fontSize} ${cs.fontFamily}`;
    const room = boxW - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0) - 4;
    return forms.find((f) => measureCtx.measureText(f).width <= room) || forms[forms.length - 1];
  }
  $effect(() => {
    if (!composerEl) return;
    const ro = new ResizeObserver(() => (boxW = composerEl?.clientWidth || 0));
    ro.observe(composerEl);
    return () => ro.disconnect();
  });
  const composerLabel = $derived.by(() => {
    const g = activeGuild();
    const c = activeChannel();
    const full = S.bridge && c ? ownerMirrorNote(S.bridge.policy, c.id, c.name, !!g?.isOwner) : "";
    return (slowLeft <= 0 && full) || composerPlaceholder;
  });
  const composerPlaceholder = $derived.by(() => {
    if (!ch) return "Select a channel";
    // While the wait is running, the box says so. Nothing warned before Enter:
    // the placeholder stayed "Message #requests…", the Send button was the only
    // thing that knew, and the refusal arrived afterwards from the core.
    if (slowLeft > 0) return `Slow mode — you can send in ${slowLeft}s`;
    const g = activeGuild();
    if (isNotesLike(g)) return "Write a note to yourself";
    if (g?.kind === "dm") return `Message ${g.name || "your friend"}`;
    // A post is not a channel you message: "Message #Weekly meetup logistics
    // thread…" put a channel sigil on a sentence and then truncated it. What
    // you are doing in a post is replying to it — and in a thread started from
    // a message, replying in it, because a thread is a side conversation
    // rather than a question somebody asked.
    if (ch.parent) {
      const parent = (g?.channels || []).find((c) => c.id === ch.parent);
      return parent?.type === "forum" ? "Reply to this post" : "Reply in this thread";
    }
    // Words written here also go to the old guild, outside encryption: the
    // box says so for as long as it is true (MIGRATION-DISCORD 2.18).
    const twoWay = S.bridge ? twoWayNote(S.bridge.policy, ch.id, ch.name) : "";
    // The owner writing in a mirror-only channel, live or paused: it stays
    // here, unsent. The short form on a phone, where the long one was cut.
    const paused = S.bridge ? fitNote(ownerMirrorNotes(S.bridge.policy, ch.id, ch.name, !!g?.isOwner)) : "";
    return twoWay || paused || `Message #${ch.name}`;
  });

  const ch = $derived(activeChannel());

  // The two states where there is no composer to draw, only a line explaining
  // why. Both are enforced in Go — this is presentation, not the gate. Saying so
  // matters: in a network with no server the sender's own client is the one
  // place a restriction cannot be enforced, so what is here has to be the
  // explanation of a rule kept elsewhere, never the rule.
  const evicted = $derived(activeGuild()?.evicted || "");
  // A 1:1 the other person left (GuildView.dmLeft): nothing typed here would
  // reach them, so the strip says so and offers to message them again in a
  // fresh conversation (they cannot be invited back into this one).
  const leftDM = $derived(activeGuild()?.kind === "dm" && activeGuild()?.dmLeft ? activeGuild() : null);
  let reinviting = $state(false);
  async function messageAgain() {
    if (!leftDM?.dmPeer || reinviting) return;
    reinviting = true;
    try {
      await startDM(leftDM.dmPeer, "", { afterLeave: true });
    } catch (err) {
      flash(err);
    } finally {
      reinviting = false;
    }
  }
  const canPostHere = $derived.by(() => {
    if (ch?.type !== "announcement") return true;
    const g = activeGuild();
    if (!g) return true;
    return (
      !!g.isOwner || has(g.myPerms || 0, PERM.MANAGE_MESSAGES) || has(g.myPerms || 0, PERM.MANAGE_CHANNELS)
    );
  });
  // A CLOSED post. "Close post" used to be an action with no observable
  // effect from inside the thread: the composer stayed enabled and cheerfully
  // offered to send into a post every honest client would drop.
  // A thread here. The message context menu has always offered "Start thread"
  // — the backend's CreateThread took a text parent from the day it was
  // written — but only from a message, so starting one about something nobody
  // has said yet meant saying it first and then threading it.
  const canStartThread = $derived(
    activeGuild()?.kind !== "dm" && (ch?.type || "text") === "text" && !ch?.parent,
  );

  const closedPost = $derived(!!ch?.parent && !!ch?.locked);
  async function reopenPost() {
    const g = activeGuild();
    if (!g || !ch) return;
    await setPostLocked(g, { id: ch.id, title: ch.name }, false);
  }
  const canReopen = $derived(
    !!activeGuild() && (activeGuild().isOwner || has(activeGuild().myPerms || 0, PERM.MANAGE_MESSAGES)),
  );
  // A mute you are under yourself.
  //
  // The rule is kept in Go on both legs — SendMessage refuses, and honest
  // receivers drop a muted member's messages — but the composer said nothing,
  // so being muted looked exactly like not being muted until you had typed a
  // whole message and watched it bounce off a toast. Driven live: sixty seconds
  // muted, composer enabled the entire time, placeholder unchanged.
  //
  // The clock is local and the deadline is absolute, so nothing has to arrive
  // for this to lapse: mutedNow ticks itself at the exact instant, the same
  // self-rescheduling shape a poll's close time uses, and stops costing
  // anything the moment there is no mute to wait out.
  const myMutedUntil = $derived(Number(activeGuild()?.myMutedUntil) || 0);
  let mutedNow = $state(Math.floor(Date.now() / 1000));
  let muteTimer = null;
  $effect(() => {
    clearTimeout(muteTimer);
    const until = myMutedUntil;
    if (!until) return;
    // A mute with no end lifts only by an unmute, which arrives as a new
    // myMutedUntil and re-runs this; there is nothing to count down to.
    if (muteHasNoEnd(until)) {
      mutedNow = Math.floor(Date.now() / 1000);
      return;
    }
    const tick = () => {
      mutedNow = Math.floor(Date.now() / 1000);
      const left = until * 1000 - Date.now();
      if (left <= 0) return;
      // Once the strip is counting in seconds it has to count in seconds; a
      // thirty-second beat leaves "59 seconds" on screen for half a minute.
      // Above that the wording is minutes or hours and a slow beat is right.
      muteTimer = setTimeout(tick, Math.min(Math.max(left, 250), left > 90_000 ? 30_000 : 1_000));
    };
    tick();
    return () => clearTimeout(muteTimer);
  });
  const muted = $derived(myMutedUntil > mutedNow);
  const mirrorNote = $derived(S.bridge ? mirrorOnlyNote(S.bridge.policy, ch?.id, !!activeGuild()?.isOwner) : "");
  // "New panel" (docs/CHANNEL-PANELS.md §4): the posting rule, and never for a
  // bot-marked account. The core refuses both; this only keeps the offer honest.
  const canPanel = $derived(
    mayCreatePanel({
      guild: activeGuild(),
      channel: ch,
      bot: !!memberByFpr(S.identity?.fingerprint)?.bot,
      now: mutedNow,
      mirrorNote,
    }),
  );
  const lockedNote = $derived.by(() => {
    if (evicted === "banned") return "You were banned from this guild.";
    if (evicted) return "You're no longer a member of this guild.";
    if (leftDM) return `${leftDM.name} left this conversation`;
    if (closedPost)
      return ch.lockedName ? `This post is closed — ${ch.lockedName} closed it.` : "This post is closed.";
    if (muted) return mutedNote(myMutedUntil, mutedNow);
    // The channel's posting rule leaves this account out (app/chanaccess.go):
    // every honest app refuses the post, so the composer does not pretend.
    if (ch?.readOnly) return "You can read but not post here";
    if (!canPostHere) return "Only moderators can post here";
    // Mirrored from Discord and not open to posting here (DISCORD-BRIDGE 9.4).
    return mirrorNote;
  });

  // Touch layout: hide the desktop formatting toolbar (it can't hover-reveal on
  // touch and just eats a row), send with an explicit button instead of Enter
  // (Enter is a newline on a phone keyboard), and roomier tap targets.
  // `mobile` drives LAYOUT (S.isMobile also matches a narrow desktop window);
  // Enter behavior keys off actual pointer coarseness so a physical keyboard
  // in a narrow window keeps Enter-to-send.
  const mobile = $derived(S.isMobile);
  const coarse = window.matchMedia?.("(pointer: coarse)")?.matches ?? false;
  const androidApp = window.Capacitor?.getPlatform?.() === "android";
  // "There is something to send" and "it may be sent now" are two different
  // states, and only the first used to exist: the desktop Send button appears
  // with a draft and vanishes without one, which meant that during a slow-mode
  // wait there was no button, no countdown and no explanation — only a
  // placeholder that still said "Message #requests…" and an Enter that went
  // straight into the core's refusal.
  const hasDraft = $derived((!!draft.trim() || pending.length > 0) && !!ch);
  const canSend = $derived(hasDraft && slowLeft <= 0);

  // Slow mode countdown. The backend is the contract (a too-soon send errors);
  // this keeps honest fingers off the wall and says how long. Managers are
  // exempt on both sides. Channel switches clear the count — each channel's
  // interval is its own.
  // Same cap the sent reply strip uses: enough to tell two of somebody's
  // messages apart, not enough to become a second draft box.

  const slowSecs = $derived(Number(ch?.slowMode) || 0);
  let slowLeft = $state(0);
  let slowTimer = null;
  $effect(() => {
    S.activeChannelId;
    slowLeft = 0;
    clearInterval(slowTimer);
  });
  function armSlowMode(secs = slowSecs) {
    if (!secs || canModerate) return;
    slowLeft = Math.max(slowLeft, Math.ceil(secs));
    clearInterval(slowTimer);
    slowTimer = setInterval(() => {
      slowLeft -= 1;
      if (slowLeft <= 0) clearInterval(slowTimer);
    }, 1000);
  }
  // …and adopt the wait the CORE knows about. The composer's own count starts
  // when this session sends something, so it knew nothing about a message sent
  // a moment ago from a linked device, or before a reload, or about the
  // interval already running when the channel was opened. The refused row
  // carries the moment the wait lifts; this reads it back and takes ownership,
  // so the Send button and the countdown chip tell the truth about a refusal
  // this composer did not cause.
  $effect(() => {
    const soonest = S.outbox
      .filter((e) => e.channelId === S.activeChannelId && e.retryAt > Date.now())
      .reduce((a, e) => Math.max(a, e.retryAt), 0);
    if (soonest) armSlowMode((soonest - Date.now()) / 1000);
  });
  // Disappearing-messages timer for this channel (0 = off). channelTTL reads the
  // reactive per-channel store, so this updates the moment you change it.
  const ephTTL = $derived(ch ? channelTTL(S.activeChannelId) : 0);
  // The formatting bar is off by default and remembered per device. Selecting
  // text raises the selection toolbar and the chords work either way; the bar
  // is for whoever wants every mark in view, and once they turn it on it
  // stays on. It used to be session state behind + → Formatting alone, so it
  // was two clicks away, forgotten on every reload, and nothing in the box
  // said it existed. The Aa beside emoji, + → Formatting and Ctrl+Shift+F
  // all flip this one pref, so they can never disagree about whether it is on.
  const showFmtBar = $derived(!!S.prefs.formatBar);
  const isMac = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || "");
  function toggleFmtBar() {
    setPref("formatBar", !S.prefs.formatBar);
    composerEl?.focus();
  }
  // Whether the draft has a non-empty selection — what raises the selection
  // toolbar. Read off the textarea on the events that can change it.
  let hasSel = $state(false);
  // Names are ink unless the reader turned on "Colour names by role".
  const inkFor = (f) => (S.prefs.roleNameColors ? nameColorFor(f) : "");
  function trackSel() {
    const el = composerEl;
    hasSel = !!el && document.activeElement === el && el.selectionEnd > el.selectionStart;
  }
  // The phone composer is ONE row — "+", the text, emoji, and mic-or-send.
  // Everything else "+" offers is in the dock's Attach panel (below). Eight
  // 44px targets came to 352px, which wrapped to a second row at 393px and a
  // third at 360px, and the row's height then changed on the first keystroke
  // as the mic dropped out.
  // Height of the mobile emoji panel while it's open, so the composer can sit ON
  // TOP of it like a keyboard accessory instead of behind it.
  let pickerH = $state(0);

  // ---- the phone's dock (ComposerDock, lib/dock.js) ----
  //
  // On a phone "+" and the emoji button open a panel in the keyboard's place
  // instead of a sheet over the conversation. `dock` is which of them (or the
  // keyboard, or nothing) owns the space under the composer; every change
  // goes through dockEv, so the rules live in one table (lib/dock.js).
  //
  // While a panel is open the field keeps focus with inputmode="none": the
  // caret stays where it was, emoji land at it, and no keyboard comes up.
  // Tapping the field gives the keyboard back inside the same tap.
  let dock = $state("none");
  let lastExpress = "emoji";
  let fieldQuiet = $state(false); // inputmode="none" on the field
  // Picks from Android's embedded picker: what each staged item came from (its
  // key, and a video's still and length), kept beside `pending` rather than
  // in it, so nothing of the picker can reach the attachment token.
  // pickStaging: taps whose copy is still being made or read.
  let pickMeta = $state({});
  let pickStaging = $state([]);
  // The Attach panel grown to about 60% of the screen (ComposerDock's grip);
  // let down again on Send, close, and any other panel.
  let pickTall = $state(false);
  const panelOpen = $derived(mobile && isPanel(dock));
  let kbFallback = 0;
  const kbNow = () => insets.read("--kb");
  function dockEv(ev) {
    const was = dock;
    const n = dockNext(was, ev, { lastExpress });
    if (n === was) return n;
    // The photo picker is a system surface over the panel and does not move
    // with it: take it off first, then move (lib/embedpicker.js).
    if (was === "attach" && embed?.showing) {
      embed.cover({ idle: true }).then(() => {
        if (dock === was) applyDock(was, n);
      });
      return n;
    }
    // Back to the photos from Express, the More page or the keyboard: the
    // hidden picker draws first, off screen, so it is there the moment the
    // panel is (a few frames, at most PRIME_WAIT_MS).
    if (n === "attach" && was !== "none" && embed?.state === "open") {
      embed.prime().then(() => {
        if (dock === was) applyDock(was, n);
        else if (dock !== "attach") embed.cover({ idle: true });
      });
      return n;
    }
    applyDock(was, n);
    return n;
  }
  function applyDock(was, n) {
    if (isExpress(n)) lastExpress = expressTab(n);
    dock = n;
    // The panel grows only while it shows the photos.
    if (n !== "attach") pickTall = false;
    // The dock closed: the picker's session ends with it.
    if (n === "none") embed?.release();
    if (isPanel(n) && !isPanel(was)) quietField();
    else if (n === "none" && isPanel(was)) releaseField();
    return n;
  }
  // Into a panel: the field stays focused if it was (the keyboard goes down
  // under inputmode="none"), and is not focused if it was not, so opening a
  // panel from rest never raises a keyboard first.
  function quietField() {
    fieldQuiet = true;
    flushSync();
    clearTimeout(kbFallback);
    // A WebView that ignores a change of inputmode keeps its keyboard up. Then
    // the field lets go of focus instead; its selection survives, so a pick
    // still lands where the caret was.
    kbFallback = setTimeout(() => {
      if (!isPanel(dock) || isSearch(dock)) return;
      if (kbNow() > KB_MIN && document.activeElement === composerEl) composerEl.blur();
    }, 450);
  }
  // Out to nothing: blur first, so dropping inputmode="none" cannot raise
  // the keyboard on its way out.
  function releaseField() {
    clearTimeout(kbFallback);
    if (document.activeElement === composerEl) composerEl.blur();
    fieldQuiet = false;
  }
  // The keyboard, from inside a tap (the field's own, or the keyboard glyph).
  function raiseKeyboard() {
    clearTimeout(kbFallback);
    fieldQuiet = false;
    flushSync();
    const el = composerEl;
    if (!el) return;
    // A field already focused under inputmode="none" does not show the
    // keyboard when the mode changes; a fresh focus inside the tap does.
    if (document.activeElement === el) el.blur();
    el.focus({ preventScroll: true });
  }
  let fieldWasFocused = false;
  function onFieldPointerDown() {
    fieldWasFocused = document.activeElement === composerEl;
    if (panelOpen) {
      // Before the browser's own focus, so it raises the keyboard.
      fieldQuiet = false;
      flushSync();
    }
  }
  function onFieldClick() {
    if (!panelOpen) return;
    if (fieldWasFocused) raiseKeyboard();
    dockEv("tapField");
  }
  function onFieldFocus() {
    if (mobile && !fieldQuiet && dock === "none") dock = "keyboard";
  }
  function onFieldBlur() {
    if (dock === "keyboard") dock = "none";
  }
  // Hardware back (and Escape) closes a panel before anything under it.
  // Keyed on the search strip too: back there returns to the full panel,
  // which then needs a layer of its own. Closing the dock leaves it at rest
  // with no keyboard (releaseField), so the layer hands no focus back.
  const dockLayer = $derived(panelOpen ? (isSearch(dock) ? "strip" : "panel") : "");
  $effect(() => {
    if (dockLayer) return pushLayer("panel", () => dockEv("systemBack"), { restore: false });
  });
  // A dialog opened from anywhere closes the dock first.
  $effect(() => {
    if (S.modal && panelOpen) untrack(() => dockEv("openModal"));
  });

  // Publish the composer's height as --composer-h, so the toast stack can sit
  // ABOVE it instead of on top of it. Toasts were pinned to the bottom-right
  // corner, which on every desktop window is precisely where the composer's
  // icon row is — "Joined voice" and "Failed to fetch" both landed on the
  // buttons and clipped the overflow chevron through the middle of its glyph.
  // A ResizeObserver rather than a measured constant: the composer grows with
  // the draft, with a reply banner, with attachments, and with the emoji panel.
  let wrapEl = $state(null);
  $effect(() => {
    const el = wrapEl;
    if (!el || typeof ResizeObserver === "undefined") return;
    const root = document.documentElement;
    const ro = new ResizeObserver(() => {
      root.style.setProperty("--composer-h", `${Math.round(el.offsetHeight)}px`);
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
      // The composer unmounts on a forum board and in the empty state; leaving
      // a stale height behind would park every toast in mid-air.
      root.style.removeProperty("--composer-h");
    };
  });

  export function focus() {
    composerEl?.focus();
  }

  // ---- per-channel drafts (survive reloads + channel switches) ----
  const draftKey = (id) => `concord.draft.${id}`;
  function saveDraft(id, text) {
    if (!id) return;
    // The edit's words are not a draft (the draft is held aside, below).
    if (phoneEdit && id === phoneEdit.held.ch) return;
    // The sidebar reads the index, not storage — but it must be told here, on
    // the one path every save already goes through, or a mark and a draft can
    // disagree about whether there is anything unsent.
    noteDraft(id, text);
    try {
      if (text) acct.setItem(draftKey(id), text);
      else acct.removeItem(draftKey(id));
    } catch {
      /* storage blocked */
    }
  }
  function loadDraft(id) {
    try {
      return (id && acct.getItem(draftKey(id))) || "";
    } catch {
      return "";
    }
  }

  // Send was pressed while a pick or a share was still being copied out of the
  // phone: there is no file yet to put in a message, so it goes once
  // there is (send). A file that is here but still being read does not hold a
  // send back: the outbox waits for it, with the message already in the chat.
  // `sendQueued` is the conversation it was pressed in, or "". Typing again,
  // an edit, a switch of conversation or a pick that came to nothing lets
  // it go: what was in the box when Send was pressed is not what is there
  // now, and nothing is sent the person did not just send.
  let sendQueued = $state("");
  // fetching: how many batches (the full photo picker's, a share's) are on
  // their way into the tray.
  let fetching = $state(0);
  const trayLoading = $derived(pickStaging.length > 0 || fetching > 0);
  function dropQueuedSend() {
    sendQueued = "";
  }
  // holdSend makes a Send wait for the files the caller is about to attach.
  // The caller calls what it answers once they are in the tray, with false when
  // some did not make it: a Send already pressed is let go of then, so the
  // message does not go short of a file without the person choosing it.
  export function holdSend() {
    fetching++;
    let holding = true;
    return (whole = true) => {
      if (!holding) return;
      holding = false;
      if (!whole) dropQueuedSend();
      fetching--;
    };
  }
  $effect(() => {
    if (!sendQueued || trayLoading) return;
    untrack(() => {
      const ch = sendQueued;
      sendQueued = "";
      if (ch === S.activeChannelId && ch === prevChannel && !phoneEdit && (draft.trim() || pending.length)) send();
    });
  });

  let prevChannel = S.activeChannelId;
  draft = loadDraft(prevChannel);
  // On channel switch: stash the outgoing draft, restore the incoming one.
  $effect(() => {
    const cur = S.activeChannelId;
    untrack(() => {
      if (cur === prevChannel) return;
      // Leaving with a typing line up: end it now, not on the 4 s timer.
      if (lastTypingSent && prevChannel) api.stopTyping(prevChannel).catch(() => {});
      lastTypingSent = 0;
      saveDraft(prevChannel, draft);
      draft = loadDraft(cur);
      // The tray travels with the text: see lib/compose.js for what sending
      // it into whichever conversation came next cost.
      stashStaged(prevChannel, pending);
      pending = takeStaged(cur);
      pending.forEach(followStaged);
      dockEv("reset");
      // The picker's session is this conversation's; the stashed chips keep
      // their copies but not their ticks.
      embed?.release();
      pickMeta = {};
      pickStaging = [];
      editingAtt = "";
      sendQueued = "";
      prevChannel = cur;
      queueAutosize();
    });
  });

  $effect(() => () => untrack(() => stashStaged(prevChannel, pending)));
  // A tray this composer took over at mount may still be reading its files.
  pending.forEach(followStaged);

  // Size to a restored draft once the textarea mounts.
  $effect(() => {
    if (composerEl) queueAutosize();
  });

  // ---- auto-growing textarea ----
  // How tall the draft may grow. A flat 200px is right on a desktop and wrong on
  // a phone: 200px of text plus the composer chrome is ~260px, and a 640px
  // handset with the IME open has about 320px of app left — writing a paragraph
  // erased the conversation you were replying to. On touch it's a share of what
  // the keyboard actually leaves, which is why this is read (not a constant) on
  // every autosize. The CSS max-height is only the pre-mount default.
  const DRAFT_MAX_H = 200;
  function draftCap() {
    if (!mobile) return DRAFT_MAX_H;
    const vh = window.visualViewport?.height || window.innerHeight;
    return Math.max(76, Math.min(DRAFT_MAX_H, Math.round(vh * 0.32)));
  }

  // Where the browser will do it for us. `field-sizing: content` makes the
  // textarea size itself to its value, which is the whole of what autosize()
  // was for — and it does it inside the same layout pass that the keystroke
  // already costs, instead of the write/read/write straddle below, which forces
  // a synchronous re-layout of the entire document on every character typed.
  // Chrome 123+ / WebView 123+; everything older keeps the measuring path.
  const AUTOFIT = typeof CSS !== "undefined" && !!CSS.supports?.("field-sizing", "content");
  let lastCap = -1;

  function autosize() {
    if (!composerEl) return;
    const cap = draftCap();
    if (AUTOFIT) {
      // Only the cap is ours, and it moves with the viewport (keyboard up,
      // rotation) — not with the text. Writing it unconditionally would put a
      // style invalidation back on the keystroke path for no reason.
      if (cap !== lastCap) {
        lastCap = cap;
        composerEl.style.maxHeight = cap + "px";
      }
      return;
    }
    composerEl.style.maxHeight = cap + "px";
    composerEl.style.height = "auto";
    const full = composerEl.scrollHeight;
    composerEl.style.height = Math.min(full, cap) + "px";
    // The scrollbar appears only once the draft genuinely outgrows the cap.
    // Left on `overflow-y: auto`, the height we just assigned can land a
    // fraction of a pixel under the scrollHeight it came from — enough for the
    // browser to render a permanent, tiny scrollbar in a composer with nothing
    // typed in it at all. (Under field-sizing the browser picks the height, so
    // there is no rounding of ours to trip over and the CSS says `auto`.)
    composerEl.style.overflowY = full > cap ? "auto" : "hidden";
  }
  // Coalescing: several of these can be queued by one gesture (input, then a
  // suggestion accepted, then a paste), and they would each have re-measured.
  let autosizeQueued = false;
  const queueAutosize = () => {
    if (autosizeQueued) return;
    autosizeQueued = true;
    requestAnimationFrame(() => {
      autosizeQueued = false;
      autosize();
    });
  };

  // ---- the software keyboard ----
  // Android (adjustResize) and iOS/WKWebView disagree about what an open IME
  // does: one shrinks the layout viewport, so the composer rides up by itself;
  // the other leaves the page exactly as it was and simply draws the keyboard
  // over the bottom of it. Nothing in this app read visualViewport, so on the
  // second — which is also what Android 15's enforced edge-to-edge produces on
  // several OEM builds — the composer sat behind the keyboard with no fallback.
  //
  // --kb-inset is how many CSS px of the LAYOUT viewport the keyboard covers,
  // and it is 0 whenever the platform already resized for us. The composer
  // reserves exactly that much beneath itself (see .composer-wrap.mobile), which
  // both guarantees clearance and drops the gesture-bar padding the IME has
  // already covered.
  function syncKbInset() {
    const vv = window.visualViewport;
    if (!vv) return;
    // If the native bridge is reporting the IME, IT is the source of truth and
    // the shell already reserves that space (.mshell pads by --kb). Measuring
    // the same keyboard again here and adding our own margin reserved it TWICE
    // — on a phone the IME is nearly half the screen, so the feed collapsed to a
    // sliver above a huge grey band. Yield instead.
    // Read and written through the one inset writer (lib/kbinset.js): the
    // latest native value even if it is still pending, and at most one write
    // per frame however many resize and scroll events a slide fires.
    // The reverse holds too: a native report SMALLER than what the visual
    // viewport says is covered (a keyboard whose toolbar or a floating part
    // the system leaves out of its inset) leaves the difference to here.
    // Both are screen px (lib/kbinset.js divides by the UI zoom on write).
    const covered = window.innerHeight - vv.height - vv.offsetTop;
    const native = insets.read("--kb");
    if (native > 0) {
      const extra = covered - native;
      insets.set({ "--kb-inset": (extra > 24 ? Math.round(extra) : 0) + "px" });
      queueAutosize();
      return;
    }
    // A collapsing browser toolbar moves this by ~50px and is not a keyboard;
    // no IME is under ~150px tall. Anything below the threshold is chrome.
    insets.set({ "--kb-inset": (covered > 90 ? Math.round(covered) : 0) + "px" });
    queueAutosize(); // the cap above is a share of the remaining height
  }
  $effect(() => {
    const vv = window.visualViewport;
    // One writer only: a second Composer (or a future shell-level tracker) would
    // fight this one over the same variable.
    if (!vv || window.__concordKbInset) return;
    window.__concordKbInset = true;
    syncKbInset();
    vv.addEventListener("resize", syncKbInset);
    vv.addEventListener("scroll", syncKbInset);
    return () => {
      window.__concordKbInset = false;
      vv.removeEventListener("resize", syncKbInset);
      vv.removeEventListener("scroll", syncKbInset);
      insets.clear("--kb-inset");
    };
  });

  // ---- slash commands (client-side text expansion) ----
  // One registry drives both the "/" autocomplete menu and applySlash(), so
  // the menu can never drift out of sync with what actually expands. `args`
  // controls whether accepting a command leaves the caret after "/cmd ".
  const kaomoji = (face) => (rest) => (rest ? rest + " " : "") + face;
  const fxExpand = (name) => (rest) => `${rest || FX_EFFECTS[name].body} ${encodeFx(name)}`;
  // A sealed timestamp is per-message intent: you arm it, you send, it disarms.
  // Leaving it latched would silently stamp every later message, and a marker
  // that appears when you did not ask for it is worse than no marker.
  let sealNext = $state(false);
  $effect(() => {
    S.activeChannelId; // re-run on channel switch
    sealNext = false;
  });

  const SLASH_COMMANDS = [
    { name: "shrug", usage: "/shrug [message]", desc: "Appends ¯\\_(ツ)_/¯", args: true, expand: kaomoji("¯\\_(ツ)_/¯") },
    { name: "tableflip", usage: "/tableflip [message]", desc: "Appends (╯°□°)╯︵ ┻━┻", args: true, expand: kaomoji("(╯°□°)╯︵ ┻━┻") },
    { name: "unflip", usage: "/unflip [message]", desc: "Appends ┬─┬ ノ( ゜-゜ノ)", args: true, expand: kaomoji("┬─┬ ノ( ゜-゜ノ)") },
    // House joke. Mirror-symmetric on purpose: the right half is the standard
    // flip, the left half is that same flip reflected, and "fa me" sits exactly
    // between them — two people flipping tables away from the phrase.
    { name: "fa", usage: "/fa [message]", desc: "┻━┻ ︵╰(°□°╰) fa me (╯°□°)╯︵ ┻━┻", args: true, expand: kaomoji("┻━┻ ︵╰(°□°╰) fa me (╯°□°)╯︵ ┻━┻") },
    // The actor rides IN the text — see lib/emote.js. "*waves*" grouped under
    // whatever came before it and left the whole grammar of the command with no
    // subject on screen.
    {
      name: "me",
      usage: "/me <action>",
      desc: "An action, in your name",
      args: true,
      expand: (rest, text) => (rest ? emoteText(S.displayName || "", rest) : text),
    },
    { name: "spoiler", usage: "/spoiler <text>", desc: "Hides text until clicked", args: true, expand: (rest, text) => (rest ? `||${rest}||` : text) },
    // Arms the seal and leaves the text alone, so "/timestamp on my way" sends
    // "on my way" with the mark rather than the command word.
    {
      name: "timestamp",
      usage: "/timestamp [message]",
      desc: "Seal the exact send time onto this message",
      args: true,
      expand: (rest, text) => {
        sealNext = true;
        return rest || text.replace(/^\/timestamp\s*/i, "");
      },
    },
    // Send effects: the token rides the message itself (lib/fxtoken.js), so
    // every peer's client plays the burst as it arrives, out of the message's
    // emoji. Sent bare, the effect's emoji stands in as the body — a message
    // that is pure fireworks still needs a row to live in.
    { name: "confetti", usage: "/confetti [message]", desc: "Send with a confetti burst", args: true, expand: fxExpand("confetti") },
    { name: "fireworks", usage: "/fireworks [message]", desc: "Send with fireworks", args: true, expand: fxExpand("fireworks") },
    { name: "hearts", usage: "/hearts [message]", desc: "Send with floating hearts", args: true, expand: fxExpand("hearts") },
    // ACTIONS, not text expansions: these run instead of sending (see runAction).
    { name: "meme", usage: "/meme", desc: "Open the meme editor", expand: (_, text) => text },
    { name: "gif", usage: "/gif", desc: "This guild's GIF pack", expand: (_, text) => text },
    { name: "doodle", usage: "/doodle", desc: "Draw something", expand: (_, text) => text },
    { name: "sound", usage: "/sound", desc: "Send a sound, or build one", expand: (_, text) => text },
    { name: "game", usage: "/game", desc: "Start a game in this channel", expand: (_, text) => text },
    { name: "clear", usage: "/clear <n>", desc: "Delete the last n messages (moderators)", args: true, mod: true, expand: (_, text) => text },
  ];

  const canModerate = $derived(has(activeGuild()?.myPerms || 0, PERM.MANAGE_MESSAGES));
  const slashCommands = $derived(SLASH_COMMANDS.filter((c) => !c.mod || canModerate));

  // Action commands do something instead of sending text. Returns true if the
  // draft was consumed.
  async function runAction(text) {
    if (/^\/meme\s*$/i.test(text)) {
      S.modal = { kind: "meme" };
      return true;
    }
    if (/^\/gif\s*$/i.test(text)) {
      S.modal = { kind: "gifs" };
      return true;
    }
    if (/^\/doodle\s*$/i.test(text)) {
      S.modal = { kind: "doodle" };
      return true;
    }
    if (/^\/sound\s*$/i.test(text)) {
      S.modal = { kind: "soundboard" };
      return true;
    }
    if (/^\/game\s*$/i.test(text)) {
      S.modal = { kind: "game" };
      return true;
    }
    const m = text.match(/^\/clear(?:\s+(\d+))?\s*$/i);
    if (!m) return false;
    if (!canModerate) {
      flash("You need the Manage messages permission to clear messages");
      return true;
    }
    const n = parseInt(m[1] || "", 10);
    if (!n) {
      flash("How many? e.g. /clear 10");
      return true;
    }
    try {
      const cleared = await api.purgeMessages(S.activeChannelId, n);
      flash(`Cleared ${cleared} message${cleared === 1 ? "" : "s"}`, "success");
    } catch (err) {
      flash(err);
    }
    return true;
  }

  function applySlash(text) {
    const m = text.match(/^\/(\w+)(?:\s+([\s\S]*))?$/);
    const cmd = m && SLASH_COMMANDS.find((c) => c.name === m[1]);
    return cmd ? cmd.expand((m[2] || "").trim(), text) : text;
  }

  // ---- autocomplete (emoji + mentions + slash commands share one popover) ----

  // Only while the caret is still inside the first "/word" token — once a
  // space is typed the command is committed and the menu stays out of the way.
  function activeSlash(text, caret) {
    const m = text.match(/^\/(\w*)/);
    if (!m || caret < 1 || caret > m[0].length) return null;
    return { query: text.slice(1, caret).toLowerCase() };
  }

  function activeMention(text, caret) {
    const upto = text.slice(0, caret);
    const at = upto.lastIndexOf("@");
    if (at < 0 || (at > 0 && /[\w@]/.test(upto[at - 1]))) return null;
    const query = upto.slice(at + 1);
    if (/\s[\s]/.test(query) || query.length > 24) return null;
    return { start: at, query };
  }

  // The role and #channel tables, shared with the renderer so what you pick
  // here is exactly what the sent message will resolve to.
  const refs = $derived(mentionRefs());

  const SUGGEST_HEADS = {
    slash: "Commands",
    emoji: "Emoji",
    mention: "Members and roles",
    channel: "Channels",
  };

  // Roles carry a colour; the same strict hex check the renderer uses, so the
  // list can't be the one place a bad value reaches a style attribute.
  const roleTint = (item) =>
    item.kind === "role" && /^#[0-9a-fA-F]{3,6}$/.test(item.color || "")
      ? `color:${item.color}`
      : "";

  // #channel. Same shape as a mention, with one extra job: a markdown header
  // also starts with "#", so any whitespace in the query closes the list — by
  // the time you've typed "# " you're writing a heading, not naming a channel.
  function activeChannelRef(text, caret) {
    const upto = text.slice(0, caret);
    const at = upto.lastIndexOf("#");
    if (at < 0 || (at > 0 && /[\w#]/.test(upto[at - 1]))) return null;
    const query = upto.slice(at + 1);
    if (/\s/.test(query) || query.length > 32) return null;
    return { start: at, query };
  }

  function updateSuggest() {
    const caret = composerEl?.selectionStart ?? draft.length;
    const slash = activeSlash(draft, caret);
    if (slash) {
      const items = slashCommands.filter((c) => c.name.startsWith(slash.query));
      suggest = items.length ? { kind: "slash", start: 0, items, sel: 0 } : null;
      return;
    }
    const emoji = activeShortcode(draft, caret);
    if (emoji) {
      const items = searchEmoji(emoji.query, 8, customEmojiMap());
      suggest = items.length
        ? { kind: "emoji", start: emoji.start, items, sel: 0 }
        : null;
      return;
    }
    const mention = activeMention(draft, caret);
    if (mention) {
      const q = mention.query.toLowerCase();
      const hit = (name) => name && name.toLowerCase().includes(q);
      // People first, then roles. Same order the renderer resolves them in, so
      // what the list offers is what the message will actually mean.
      const items = [
        // Only who can read this channel: mentioning someone it keeps out
        // would ping nobody.
        ...channelMembers()
          .filter((m) => !m.isSelf && hit(m.name))
          // The picker draws a face, so it carries what a face is made of.
          // Same fields the member panel passes, so the two cannot drift.
          .map((m) => ({
            key: `m:${m.fingerprint}`,
            name: m.name,
            kind: "member",
            bot: !!m.bot,
            emoji: m.emoji,
            colour: m.color,
            image: m.avatar,
          })),
        ...refs.roles
          .filter((r) => hit(r.name))
          .map((r) => ({ key: `r:${r.name}`, name: r.name, kind: "role", color: r.color })),
      ].slice(0, 6);
      // @everyone is synthetic — no member or role backs it — and appended
      // AFTER the slice so a full list can't hide it, and last so a broadcast
      // is never the accidental default selection when someone was reaching
      // for a member. Offered only while the query is still a prefix of
      // "everyone" (covers the bare "@" too).
      if ("everyone".startsWith(q)) {
        items.push({ key: "e:everyone", name: "everyone", kind: "everyone" });
      }
      if (items.length) {
        suggest = { kind: "mention", start: mention.start, items, sel: 0 };
        return;
      }
      // Nobody matches, so this "@" is not a mention being typed — a query may
      // run on past spaces (names have them), and "@Ali see #ran" read as one
      // long @-query that ended the search here before the #channel after it
      // was ever looked at. Fall through to the later trigger.
    }
    const chref = activeChannelRef(draft, caret);
    if (chref) {
      const q = chref.query.toLowerCase();
      const items = refs.channels
        .filter((c) => c.name.toLowerCase().includes(q))
        .map((c) => ({ key: `c:${c.id}`, name: c.name }))
        .slice(0, 6);
      suggest = items.length ? { kind: "channel", start: chref.start, items, sel: 0 } : null;
      return;
    }
    suggest = null;
  }

  function accept(idx = null) {
    if (!suggest) return;
    const caret = composerEl?.selectionStart ?? draft.length;
    const item = suggest.items[idx ?? suggest.sel];
    const insert =
      suggest.kind === "emoji"
        ? item[1] + " "
        : suggest.kind === "mention"
          ? `@${item.name} `
          : suggest.kind === "channel"
            ? `#${item.name} `
            : `/${item.name}` + (item.args ? " " : "");
    const pos = suggest.start + insert.length;
    const before = draft;
    draft = draft.slice(0, suggest.start) + insert + draft.slice(caret);
    suggest = null;
    // Accepting a suggestion that changes NOTHING means the command was
    // already fully typed — "/gif" + Enter used to merely close the popover
    // and demand a second, unguessable Enter ("/gif doesn't work"). When the
    // accept is a no-op on an argless slash command, that Enter meant SEND.
    if (draft === before && before.trim().startsWith("/") && !item?.args) {
      send();
      return;
    }
    composerEl?.focus();
    queueAutosize();
    // Land the caret right after what we inserted (e.g. after "/spoiler ") so
    // the user can keep typing the args — bind:value alone parks it at the end.
    // As soon as the new value is in the textarea, before any further input
    // can arrive: a select-all and Delete right after the completion must find
    // the caret already placed, or the move collapses their selection, the
    // Delete removes nothing, and the next Enter sends the cleared draft.
    // flushSync writes the new value now, so the caret is placed in this same
    // handler rather than in whatever turn tick() would resolve on.
    flushSync();
    composerEl?.setSelectionRange(pos, pos);
  }

  // ---- markdown formatting (toolbar buttons + Ctrl/Cmd shortcuts) ----
  //
  // The engine is lib/mdformat.js, shared with the edit box. It edits the
  // textarea THROUGH the browser (execCommand insertText) rather than by
  // assigning `draft`, which is what keeps Ctrl+Z alive — see the module header
  // for why that matters and what it cost before.
  function applyFormat(kind) {
    if (!composerEl || !ch) return;
    suggest = null;
    formatField(composerEl, kind, (next, selStart, selEnd) => {
      // Fallback only: no engine Concord ships on takes this path.
      draft = next;
      requestAnimationFrame(() => composerEl?.setSelectionRange(selStart, selEnd));
    });
    // execCommand fires a real input event, so bind:value has already caught
    // up; persist and re-measure the same way a keystroke would.
    draft = composerEl.value;
    saveDraft(S.activeChannelId, draft);
    queueAutosize();
  }

  // The direction cycle: per-line → RTL → LTR → per-line. A cycle rather than
  // two bindings because the third state is the one people want back, and a
  // single key that returns to the default is easier to trust than remembering
  // which of two undoes the other.
  function cycleDir() {
    dirMode = dirMode === "" ? "rtl" : dirMode === "rtl" ? "ltr" : "";
    composerEl?.focus();
  }

  // Some bodies ARE a content token — a poll, a game, a doodle, a sound recipe.
  // There is no text in them to correct: the editor would show base64, and one
  // stray keystroke would corrupt a poll three people have already voted in. So
  // ArrowUp refuses those and says why, rather than opening an editor on a
  // payload.
  function editLastOwnMessage() {
    const own = [...S.messages].reverse().find(
      (m) => m.sender === S.identity.fingerprint && !m.deleted && m.kind === "",
    );
    if (!own) return;
    const why = uneditableReason(own.content);
    if (why) flash(why, "info");
    else S.editing = own;
  }

  // ---- editing a sent message, on a phone ----
  //
  // On a phone the edit happens here, in the box at the bottom of the screen,
  // and not in a second box inside the message row trailed by Cancel and Save
  // buttons. The words of the message (lib/editbody.js: tokens stay out of the
  // box) replace the draft while the edit lasts; an "Editing" bar quotes the
  // original and is the way out, with Back; the send button saves. Whatever
  // was being written before comes back afterwards, and is never overwritten
  // in storage by the edit's words. Leaving the box does nothing, as before:
  // only the check saves.
  let phoneEdit = $state(null); // { id, seed, held: {ch, draft, dirMode, linkAbove} }
  const editingHere = $derived(mobile && !!S.editing);
  $effect.pre(() => {
    const m = mobile ? S.editing : null;
    const id = m?.id || "";
    untrack(() => {
      if (id && phoneEdit?.id !== id) beginPhoneEdit(m);
      else if (!id && phoneEdit) endPhoneEdit();
    });
  });
  function beginPhoneEdit(m) {
    dropQueuedSend();
    const held = phoneEdit?.held || { ch: S.activeChannelId, draft, dirMode, linkAbove };
    if (lastTypingSent && S.activeChannelId) api.stopTyping(S.activeChannelId).catch(() => {});
    lastTypingSent = 0;
    const seed = editSeed(m.content);
    phoneEdit = { id: m.id, seed, dir: m.dir || "", held };
    draft = seed.text;
    dirMode = m.dir || "";
    linkAbove = false;
    suggest = null;
    wrapOffer = null;
    queueAutosize();
  }
  function endPhoneEdit() {
    const { held } = phoneEdit;
    phoneEdit = null;
    draft = held.draft;
    dirMode = held.dirMode;
    linkAbove = held.linkAbove;
    suggest = null;
    wrapOffer = null;
    queueAutosize();
  }
  function commitPhoneEdit() {
    const m = S.editing;
    if (!m || !phoneEdit) return;
    const body = editSave(replaceShortcodes(draft), phoneEdit.seed);
    const dir = dirMode === phoneEdit.dir ? "" : dirMode === "" ? "auto" : dirMode;
    // saveEdit closes the edit (and offers to delete a message left empty).
    saveEdit(m, body, dir);
  }
  function cancelPhoneEdit() {
    S.editing = null;
  }

  function onKeydown(e) {
    // Formatting shortcuts first — they all carry Ctrl/Cmd, so they can't
    // collide with autocomplete nav, Enter-send, or ArrowUp-edit below.
    if ((e.ctrlKey || e.metaKey) && !e.altKey) {
      const k = e.key.toLowerCase();
      const kind = chordFor(e);
      if (kind) {
        e.preventDefault();
        applyFormat(kind);
        return;
      }
      if (isFormatBarChord(e)) {
        e.preventDefault();
        toggleFmtBar();
        return;
      }
      // Ctrl/Cmd+Shift+L cycles the draft's base direction. It was Ctrl+Shift+D
      // — the same chord the keymap answers with "toggle deafen", which is on
      // the allowlist that survives a focused text field precisely so it works
      // mid-sentence. preventDefault does not stop propagation, so both fired:
      // an Arabic writer in a call deafened themselves every time they flipped
      // the composer's direction, and undeafened themselves flipping it back.
      // L is free in the keymap and stays free — a composer chord that only the
      // composer answers cannot collide with anything. `e.code` alongside `k`
      // so a non-Latin keyboard layout — exactly the layout someone writing
      // Arabic is on — still matches.
      if (e.shiftKey && (k === "l" || e.code === "KeyL")) {
        e.preventDefault();
        cycleDir();
        return;
      }
    }
    // Tab accepts the wall-of-text offer, and ONLY while that offer is
    // standing — which is the keystroke immediately after the paste and no
    // other, because any input clears it. Tab keeps meaning "leave the
    // composer" every other moment of its life.
    if (wrapOffer && e.key === "Tab" && !e.shiftKey) {
      e.preventDefault();
      acceptWrap();
      return;
    }
    if (suggest) {
      // Tab cycles for emoji/mentions (long-standing behavior) but accepts for
      // slash commands, where there's a single obvious completion.
      const tabAccepts = suggest.kind === "slash";
      if (e.key === "ArrowDown" || (e.key === "Tab" && !e.shiftKey && !tabAccepts)) {
        e.preventDefault();
        suggest = { ...suggest, sel: (suggest.sel + 1) % suggest.items.length };
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        suggest = { ...suggest, sel: (suggest.sel - 1 + suggest.items.length) % suggest.items.length };
      } else if (e.key === "Enter" || (e.key === "Tab" && !e.shiftKey && tabAccepts)) {
        e.preventDefault();
        accept();
      } else if (e.key === "Escape") {
        // Consumed here, so it never reaches the keymap's window listener and
        // pops a layer as well — dismissing the completion list and cancelling
        // the reply you were writing on one keypress.
        e.stopPropagation();
        suggest = null;
      }
      return;
    }
    // Physical keyboard: Enter sends, Shift+Enter is a newline. Touch: Enter is
    // always a newline (you send with the button) — matches every phone
    // messenger and avoids firing off half-typed messages on the on-screen
    // keyboard. Keyed on pointer coarseness, not layout: a narrow desktop
    // window keeps Enter-to-send. Ignore Enter mid-IME-composition so CJK
    // candidate selection doesn't send.
    if (!coarse && e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      send();
    } else if (e.key === "ArrowUp" && !draft) {
      e.preventDefault();
      editLastOwnMessage();
    }
    // Escape while replying is not handled here any more: the reply is a layer
    // like everything else, and the keymap pops whichever layer is on top —
    // which may well be a picker this composer opened.
  }

  function onInput(e) {
    // Words changed after Send was pressed: they are not what was sent.
    if (sendQueued) dropQueuedSend();
    // The wall-of-text offer lives exactly as long as the paste is the last
    // thing you did. That is what makes Tab safe to borrow for it below.
    if (wrapPending) {
      const to = composerEl?.selectionStart ?? draft.length;
      wrapOffer = { ...wrapPending, range: [Math.max(0, to - wrapPending.len), to] };
      wrapPending = null;
    } else {
      wrapOffer = null;
    }
    // What this edit tells the channel (lib/typing.js): insertions start the
    // line, emptying the draft ends it, deleting alone says nothing.
    const signal = S.activeChannelId && !phoneEdit
      ? typingSignal({ inputType: e?.inputType || "", draft, sentAt: lastTypingSent })
      : null;
    if (signal === "start") {
      lastTypingSent = Date.now();
      api.sendTyping(S.activeChannelId).catch(() => {});
    } else if (signal === "stop") {
      lastTypingSent = 0;
      api.stopTyping(S.activeChannelId).catch(() => {});
    }
    saveDraft(S.activeChannelId, draft);
    queueAutosize();
    updateSuggest();
  }

  // Send-button launch: the paper plane flies off and glides back in. State
  // toggles the CSS animation; cleared on a timer so rapid sends replay it.
  let launching = $state(false);
  let launchTimer;
  function playLaunch() {
    clearTimeout(launchTimer);
    launching = false;
    requestAnimationFrame(() => {
      launching = true;
      launchTimer = setTimeout(() => (launching = false), 450);
    });
  }

  async function send(e) {
    e?.preventDefault();
    if (phoneEdit) {
      commitPhoneEdit();
      return;
    }
    const raw = draft.trim();
    if (raw.startsWith("/") && S.activeChannelId && (await runAction(raw))) {
      draft = "";
      saveDraft(S.activeChannelId, "");
      suggest = null;
      queueAutosize();
      return;
    }
    const typed = replaceShortcodes(applySlash(raw).trim());
    // Only invisible characters is nothing typed — see lib/compose.js.
    const text = isBlankText(typed) ? "" : typed;
    const atts = pending;
    if ((!text && atts.length === 0) || !S.activeChannelId) return;
    // A large file Concord cannot clean goes only on the person's word, given
    // on its chip; nothing of the message goes until then.
    if (atts.some((a) => a.large && a.ls.route === "held" && !a.asIs)) {
      flash("Choose “Send as it is” on the file first, or remove it", "info");
      return;
    }
    // A share held for a tap goes only once tapped in (attachDeferred).
    const waiting = atts.find((a) => a.large && a.ls.deferred);
    if (waiting) {
      flash(`Tap ${waiting.name} to attach it first, or remove it`, "info");
      return;
    }
    // A pick the phone is still copying is part of this message, and has no
    // file to send yet. Sending now sent the words alone and left the picture
    // behind, so the send waits for it.
    if (trayLoading) {
      if (!sendQueued) flash("Sending once the picture has loaded", "info");
      sendQueued = S.activeChannelId;
      return;
    }
    sendQueued = "";
    const above = linkAbove && !!draftLink;
    // The Send button has been disabled all along; Enter went straight past it
    // into a refusal the core then had to explain. Nothing is thrown away —
    // the draft is still in the box, because this returns before it is cleared.
    if (slowLeft > 0) {
      flashSlot("slowmode", `Slow mode — you can send in ${slowLeft}s`, "info");
      return;
    }
    // Plane animation, every platform. Deliberately NO vibration: sending is
    // the single most frequent action in the app and it is already confirmed
    // on screen. A buzz on every send reads as the phone twitching in your
    // hand. The two-note tick is off unless the soundOnSend pref is on, for
    // the same reason: a sound on every message sent grates.
    playLaunch();
    if (S.prefs.soundOnSend) playSend();
    const chId = S.activeChannelId;
    // The message itself ends the line on every receiver (lib/typing.js).
    lastTypingSent = 0;
    draft = "";
    linkAbove = false;
    pending = [];
    // The picker unticks what was just sent, so it starts the next message clear.
    if (Object.keys(pickMeta).length) embed?.reset();
    pickMeta = {};
    pickTall = false;
    saveDraft(chId, "");
    suggest = null;
    wrapOffer = null;
    queueAutosize();
    // The reply attaches to the FIRST message we send; the rest are plain.
    let rt = S.replyingTo?.id || "";
    const nextReply = () => {
      const r = rt;
      rt = "";
      return r;
    };
    S.replyingTo = null;
    // Everything below is HANDED OFF rather than awaited. The rows appear now,
    // at the bottom of the feed, dimmed and clocked; the outbox promotes them
    // when the core echoes them back and marks them failed — in place, with a
    // Retry — when it does not. This function used to await the round trip with
    // nothing on screen and hand the draft back on failure, which is the only
    // moment anything was said at all.
    //
    // Pictures and their caption are ONE message: the caption rides after the
    // attachments' tokens, so it sits under them and lives, renders and
    // disappears with them. (Pictures without a caption get the channel's
    // timer in lib/api.js, like every other send.)
    let body = "";
    if (text) {
      // Seal before the ephemeral stamp so both tokens sit at the front in a
      // stable order; each strips independently at render.
      const sealed = sealNext ? stampTimestamp(text) : text;
      // The direction travels with the message. Laid out one way as it was
      // written and the other way as it is read is not the message anyone
      // wrote — and the reader's client has no way to recover the intent,
      // because the per-line rule is exactly what the writer overrode.
      // A link card, if this device sends them, is fetched by the outbox when
      // a text message is sent, which waits for it briefly and never holds up
      // what is sent next. A caption under pictures gets no card: the message
      // already carries its pictures.
      body = stampEphemeral(chId, sealed);
      sealNext = false;
    }
    // Two or more attachments are ONE message, an album: every file, then the
    // caption under them (lib/outbox.svelte.js sendAlbum). It is held as one
    // pending row until every file is ready, large uploads included, and
    // lands whole.
    // A single one, large or not, is a row of its own the same way.
    if (atts.length > 1) outSendAlbum(chId, atts, nextReply(), text ? body : "", dirMode, text);
    else if (atts.length === 1) {
      const a = atts[0];
      if (text) outSendAttachment(chId, a, nextReply(), body, dirMode, text);
      else outSendAttachment(chId, a, nextReply());
    }
    if (text) {
      if (!atts.length) {
        outSendText(chId, body, nextReply(), dirMode, above);
        if (askAboutCards(cardChoice(S.prefs)) && cardLink(body)) cardAsk = true;
      }
      if (chId === S.activeChannelId) armSlowMode();
    }
  }

  // ---- attachments ----
  // Images go out as encrypted blobs (see lib/attachments.js): up to 5 MB,
  // sent as-is when already png/jpeg/gif/webp (keeps GIF animation), anything
  // else (HEIC/AVIF/SVG/...) is canvas-normalized to JPEG — which is also what
  // fixes "my image arrived as a wall of text" for exotic formats.

  const MAX_IMAGE_BYTES = 5 * 1024 * 1024;
  const NATIVE_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp"];

  function readAsDataURL(blob) {
    return new Promise((res, rej) => {
      const r = new FileReader();
      r.onload = () => res(r.result);
      // The event says nothing a person can read; the reader's own error is
      // about a file moved or deleted since it was picked.
      r.onerror = () => rej(new Error("Couldn't read that file. It may have been moved or deleted."));
      r.readAsDataURL(blob);
    });
  }

  async function decodeBitmap(file) {
    try {
      return await createImageBitmap(file);
    } catch {
      // Fallback for formats createImageBitmap rejects but <img> can decode.
      const url = URL.createObjectURL(file);
      try {
        return await new Promise((res, rej) => {
          const img = new Image();
          img.onload = () => res(img);
          img.onerror = rej;
          img.src = url;
        });
      } finally {
        URL.revokeObjectURL(url);
      }
    }
  }

  async function normalizeToJpeg(file) {
    const bmp = await decodeBitmap(file);
    const w = bmp.width || bmp.naturalWidth;
    const h = bmp.height || bmp.naturalHeight;
    const canvas = document.createElement("canvas");
    canvas.width = w;
    canvas.height = h;
    canvas.getContext("2d").drawImage(bmp, 0, 0);
    for (const q of [0.85, 0.7]) {
      const dataUrl = canvas.toDataURL("image/jpeg", q);
      if (dataUrl.length * 0.75 <= MAX_IMAGE_BYTES) return { dataUrl, w, h };
    }
    throw new Error("still too large after compression");
  }

  async function imageDims(dataUrl) {
    return new Promise((res) => {
      const img = new Image();
      img.onload = () => res({ w: img.naturalWidth, h: img.naturalHeight });
      img.onerror = () => res({ w: 0, h: 0 });
      img.src = dataUrl;
    });
  }

  const MAX_FILE_BYTES = 25 * 1024 * 1024;

  // Per-attachment controls: mark as spoiler, edit the name and
  // description, or drop it. Only one editor is open at a time — `editingAtt`
  // holds its id.
  let editingAtt = $state("");
  function setAtt(id, key, value) {
    pending = pending.map((p) => (p.id === id ? { ...p, [key]: value } : p));
  }
  // The picture editor, open on one staged picture (PhotoEditor.svelte). Its
  // result replaces the staged bytes; the name, description and spoiler stay.
  let editingPic = $state("");
  // Loaded on first use: most sends never open it.
  let PhotoEditor = $state(null);
  $effect(() => {
    if (editingPic && !PhotoEditor) import("./PhotoEditor.svelte").then((m) => (PhotoEditor = m.default));
  });
  function applyPicEdit(id, { dataUrl, w, h }) {
    pending = pending.map((p) => (p.id === id ? { ...p, dataUrl, w, h, bytes: dataUrlBytes(dataUrl) } : p));
    editingPic = "";
  }
  function toggleSpoiler(id) {
    pending = pending.map((p) => (p.id === id ? { ...p, spoiler: !p.spoiler } : p));
  }
  // "Send original": this picture goes at its own size instead of scaled to
  // 2048 (lib/attachopts.js). Per picture, per send; metadata is removed
  // either way.
  function toggleOriginal(id) {
    pending = pending.map((p) => (p.id === id ? { ...p, original: !p.original } : p));
  }
  // What a card says while its file is being read, or when it could not be;
  // "" once there is something better to say.
  function stageLine(p) {
    return { loading: "Reading…", failed: "Couldn't be read" }[stageState(p)] || "";
  }
  // The size line under a staged picture: what goes out, not what was picked.
  function sizeLine(p) {
    const s = sentSize(p);
    if (!p.w) return fmtBytes(p.bytes);
    if (s.scaled) return `${s.w}×${s.h} · from ${p.w}×${p.h}`;
    return `${p.w}×${p.h} · ${fmtBytes(p.bytes)}${p.original && canSendOriginal(p) ? " · original" : ""}`;
  }

  function removePending(id) {
    haptic("light"); // destructive and undoable by nothing — confirm it by feel
    letGoItem(pending.find((p) => p.id === id));
    // Removed from the chips: unticked in the picker too.
    const key = pickMeta[id]?.key;
    if (key) {
      embed?.deselect(key);
      delete pickMeta[id];
    }
    pending = pending.filter((p) => p.id !== id);
    if (editingAtt === id) editingAtt = "";
  }
  // Reading a file takes a moment; the conversation may have changed by the
  // time it is done, and the file belongs to the one it was picked in.
  // Several files go as one message, an album, which holds ALBUM_MAX
  // (lib/album.js): the tray stops there.
  const trayCount = (channelId) => (channelId === prevChannel ? pending.length : stagedCount(channelId));
  function trayFull(channelId) {
    if (trayCount(channelId) < ALBUM_MAX) return false;
    flash(`One message holds up to ${ALBUM_MAX} files. Send these, then add the rest.`, "info");
    return true;
  }
  function stageInto(channelId, item) {
    if (trayFull(channelId)) {
      letGoItem(item);
      return;
    }
    if (channelId === prevChannel) {
      pending = [...pending, item];
      followStaged(item);
    } else addStaged(channelId, item);
  }
  const uid = () =>
    (crypto?.randomUUID?.() ?? String(Date.now()) + Math.random());

  // followStaged keeps a card in the tray up to date with its file: read, or
  // failed. Nothing is taken off the tray for failing; the card says so and
  // offers to try again. An item sent or removed meanwhile is not here to change.
  const changeStaged = (id, change) => (pending = pending.map((p) => (p.id === id ? change(p) : p)));
  const tray = {
    find: (id) => pending.find((p) => p.id === id),
    change: changeStaged,
    ready: (now) => {
      const lost = lostLine(now);
      if (lost) {
        changeStaged(now.id, (p) => ({ ...p, lost: null }));
        flash(lost, "info");
      }
      if (now.large) followStaged(now);
    },
    failed: (id, err) => {
      changeStaged(id, (p) => ({ ...p, loadErr: humanError(err) }));
      flash(err);
    },
  };
  function followStaged(item) {
    if (item.large && !item.loading) {
      if (item.ls.deferred || item.ls.err) return;
      item.ls.done.catch((err) => {
        if (String(err?.message || err).includes("cancelled")) return;
        if (tray.find(item.id)) flash(err);
      });
    } else followLoad(item, tray);
  }
  function retryStaged(id) {
    const p = pending.find((x) => x.id === id);
    if (!p) return;
    const next = needsRestage(p) ? { ...p, ls: p.restage() } : { ...p, loadErr: "" };
    changeStaged(id, () => next);
    followStaged(next);
  }

  // readPicture: a picture ready to send, or null when the file calls itself
  // one and this renderer cannot draw it, or cannot make it small enough:
  // it goes as a plain file then, rather than not at all.
  async function readPicture(file) {
    // The bytes decide, not the name (see pictureType): an AVIF saved as
    // .jpg goes through the canvas, which the core does not refuse, and a
    // JPEG typed image/jpg is read as image/jpeg.
    const native = await nativePicture(file, SCALE_IN_MAX_BYTES);
    let pic;
    if (native) {
      const dataUrl = await readAsDataURL(native);
      pic = { dataUrl, ...(await imageDims(dataUrl)) };
      // A truncated or corrupt PNG loads as 0x0 here and used to be staged
      // anyway: no dimensions on the chip, and a broken picture on everyone
      // else's screen after the send. The bytes are still worth delivering,
      // so it goes down the file path instead of being thrown away.
      if (!pic.w || !pic.h) return null;
    } else {
      try {
        pic = await normalizeToJpeg(file);
      } catch {
        // A picture this renderer cannot draw (HEIC, AVIF, TIFF, camera
        // raw…), or one still too large after compression: the core removes
        // the location and device details its index stores
        // (internal/bmffmeta), or holds it and says it would go as it is
        // (lib/mediastrip.js).
        return null;
      }
    }
    return { ...pic, bytes: dataUrlBytes(pic.dataUrl) };
  }

  // readStaged: what a picked file turns out to be once it is read, as the
  // fields of its tray item.
  async function readStaged(file) {
    if (file.type.startsWith("image/")) {
      const pic = await readPicture(file);
      if (pic) return pic;
    }
    if (file.size > MAX_FILE_BYTES) return largeItem(file);
    return { isImage: false, name: displayFileName(file.name) || "file", dataUrl: await readAsDataURL(file), bytes: file.size };
  }
  // Streamed to the core from here; nothing of it is read into the page.
  function largeItem(file) {
    const name = displayFileName(file.name) || "file";
    const restage = () => stageLarge(file, name);
    return { large: true, ls: restage(), restage, name, isImage: false, bytes: file.size };
  }

  // learnStaged: what takes longer than reading the file, for its item in the
  // tray (stageload.js facts). Neither holds up a send: one sent before the
  // core has said whether the file goes as it is goes under the same rules,
  // and a video without its poster shows the reader's player its first frame.
  function learnStaged(file, got) {
    const facts = [];
    if (got.isImage === false && got.dataUrl) facts.push(sentAsIs(got.dataUrl, api.fileGoesAsIs).then((asIs) => ({ asIs })));
    // A poster frame for the video (lib/poster.js), drawn while it sits in
    // the tray. It needs a <video> element, which an engine without an audio
    // sink must never be handed (lib/mediasupport.svelte.js).
    if (file.type.startsWith("video/")) {
      facts.push(
        mediaReady()
          .then((ok) => (ok ? makePoster(file) : null))
          .then((p) => p && { poster: p.dataUrl, vw: p.w, vh: p.h, durMs: p.durMs }),
      );
    }
    return facts;
  }
  const readTurn = inTurns(2);

  // attachFile: the general entry point (paste / drop / file button). Images and
  // other files alike are STAGED; nothing sends until submit. The file is in
  // the tray, in the order it was picked, before a byte of it is read, and
  // nobody waits for the reading: its card says how that goes.
  export function attachFile(file) {
    if (!file || !S.activeChannelId) return;
    // An empty file reads as a data URL with nothing in it, which the core
    // refuses ("attachment must be a data URL") — after the row was already in
    // the feed, with a Retry that could only fail the same way. Said here,
    // before anything is staged.
    if (file.size === 0) {
      flash(`${displayFileName(file.name) || "That file"} is empty — there's nothing in it to send`, "error");
      return;
    }
    if (file.size > MAX_FILE_BYTES && !isLargeFile(file.size)) {
      flash(`That file is over the ${LARGE_MAX / 1024 ** 3} GB a file can be`, "error");
      return;
    }
    const into = S.activeChannelId;
    if (trayFull(into)) return;
    const id = uid();
    const isImage = file.type.startsWith("image/");
    const isVideo = file.type.startsWith("video/");
    if (!isImage && file.size > MAX_FILE_BYTES) {
      stageInto(into, { id, isVideo, asIs: false, ...largeItem(file) });
      return;
    }
    const preview = isImage ? URL.createObjectURL(file) : "";
    const load = makeLoad(
      () => readTurn(() => readStaged(file)),
      () => preview && URL.revokeObjectURL(preview),
      (got) => learnStaged(file, got),
    );
    // Defaults come from stagedImage (lib/attachopts.js), which keeps `name`
    // empty so an unedited image still goes out as the v1 token older peers
    // can render. See that file for why prefilling it here is a trap.
    const item = isImage
      ? stagedImage({ id, dataUrl: "", w: 0, h: 0, fileName: displayFileName(file.name) })
      : { id, dataUrl: "", name: displayFileName(file.name) || "file", isImage: false, isVideo, asIs: false };
    stageInto(into, { ...item, bytes: file.size, loading: true, load, preview });
  }
  // attachStaged holds a file the Android side already streamed into the
  // core's large-file store (a pick or a share over 25 MB, ShareIntake): it
  // sits in the tray as a large file that is ready, as one this composer
  // staged itself would. Answers false when it is not held (no conversation)
  // and "full" when the tray is full (said here, so the caller adds no note
  // of its own); either way the caller drops it from the core.
  export function attachStaged(entry) {
    const into = S.activeChannelId;
    if (!into || !entry?.staged) return false;
    if (trayCount(into) >= ALBUM_MAX) {
      trayFull(into);
      return "full";
    }
    const st = { id: entry.staged, size: entry.size, route: entry.route };
    const ls = { pct: 100, stagedId: st.id, route: st.route, err: "", done: Promise.resolve(st), abort: () => api.discardStagedFile(st.id).catch(() => {}) };
    const name = displayFileName(entry.name) || "file";
    stageInto(into, { id: uid(), large: true, ls, name, isImage: false, isVideo: String(entry.type || "").startsWith("video/"), asIs: false, bytes: entry.size });
    return true;
  }
  const discardStaged = (id) => api.discardStagedFile(id);

  // attachDeferred holds a share another app made that is over what may be
  // sealed without the person (the store's ceiling, counting what is
  // staged; ShareIntake): a chip saying "<name>, 3.2 GB: tap to attach",
  // read into the store only on that tap, through take(token) (the native
  // side, answering a share-shaped result). Sending waits until it is
  // attached or removed. drop(token) tells the native side the chip was
  // removed, so the share is not offered again after a restart. One turned
  // away by a full tray stays held there, and comes back at the next load.
  // `into` is the conversation whose tray takes the chip (the open one unless
  // said: a held share restored after a restart goes back where it was), and
  // place(token, channel) tells the native side which, so the next restart
  // does the same.
  export function attachDeferred(entry, take, drop = () => {}, into = S.activeChannelId, place = () => {}) {
    if (!into || !entry?.deferred || typeof take !== "function") return false;
    if (trayCount(into) >= ALBUM_MAX) {
      trayFull(into);
      return "full";
    }
    const ls = { pct: 0, stagedId: "", route: "", err: "", deferred: entry.deferred, take, busy: false, done: new Promise(() => {}), abort: () => drop(entry.deferred) };
    const name = displayFileName(entry.name) || "file";
    stageInto(into, { id: uid(), large: true, ls, name, isImage: false, isVideo: String(entry.type || "").startsWith("video/"), asIs: false, bytes: entry.size });
    place(entry.deferred, into);
    return true;
  }
  async function tapDeferred(id) {
    const p = pending.find((x) => x.id === id);
    if (!p?.ls?.deferred || p.ls.busy) return;
    pending = pending.map((x) => (x.id === id ? { ...x, ls: { ...x.ls, busy: true } } : x));
    let share;
    try {
      share = parseShare(await p.ls.take(p.ls.deferred));
    } catch {
      share = { files: [], skipped: [{ reason: "unreadable" }] };
    }
    const f = share.files.find((x) => x.staged);
    if (!pending.some((x) => x.id === id)) {
      if (f) api.discardStagedFile(f.staged).catch(() => {});
      return;
    }
    if (!f) {
      pending = pending.filter((x) => x.id !== id);
      flash(skippedNote(share.skipped.length ? share.skipped : [{ reason: "unreadable" }]), "error");
      return;
    }
    const st = { id: f.staged, size: f.size, route: f.route };
    const ls = { pct: 100, stagedId: st.id, route: st.route, err: "", done: Promise.resolve(st), abort: () => api.discardStagedFile(st.id).catch(() => {}) };
    pending = pending.map((x) => (x.id === id ? { ...x, ls, bytes: f.size } : x));
  }

  // Kept for callers that expect the old name; now stages too.
  export const attachImage = attachFile;

  // ---- voice messages ----
  // Record a clip and ship it through the same encrypted-file path as any
  // attachment (SendFile), tagged audio/* so the feed renders it as a player.
  const canRecord =
    typeof MediaRecorder !== "undefined" && !!navigator.mediaDevices?.getUserMedia;
  let recording = $state(false);
  let recSecs = $state(0);
  let mediaRec = null;
  let recChunks = [];
  let recTimer = null;
  let recStream = null;
  // Which conversation the clip is FOR: fixed when recording starts and
  // carried into the preview. Sending used to read the active channel at the
  // moment Send was pressed, so a clip recorded in a DM, previewed, and then
  // left behind while you glanced at a guild went to the guild.
  let recChannel = null;
  // A getUserMedia in flight. A double tap on the mic used to open two
  // streams and orphan the first, still live, and a channel switch or an
  // unmount during the permission prompt left the microphone open with no
  // recording row to stop it.
  let recStarting = false;
  let recGen = 0;
  let destroyed = false;

  // ---- what the microphone is actually picking up ----
  //
  // The recording row was a red dot and a clock, and neither of them moves when
  // the mic is muted at the OS, plugged into the wrong socket, or pointed at a
  // closed laptop lid. The first time you found out was after you had sent
  // silence. The analyser is the same one the device dialog's meter uses.
  //
  // The samples are kept as well as displayed: folded into forty-two buckets at
  // stop time they become the message's REAL waveform, which costs the reader
  // nothing to draw and, unlike the barcode it replaces, means something.
  let recLevel = $state(0);
  let recCtx = null;
  let recMeter = null;
  let recSamples = [];

  function startMeter(stream) {
    try {
      recCtx = new (window.AudioContext || window.webkitAudioContext)();
      const analyser = recCtx.createAnalyser();
      analyser.fftSize = 512;
      recCtx.createMediaStreamSource(stream).connect(analyser);
      const data = new Uint8Array(analyser.frequencyBinCount);
      recSamples = [];
      recMeter = setInterval(() => {
        analyser.getByteTimeDomainData(data);
        let sum = 0;
        for (let i = 0; i < data.length; i++) {
          const v = (data[i] - 128) / 128;
          sum += v * v;
        }
        const rms = Math.sqrt(sum / data.length);
        // Store the raw RMS (the envelope is normalised later); show it scaled
        // and smoothed, fast attack and slow release, so the bar reads like a
        // meter rather than strobing.
        recSamples.push(rms);
        const next = Math.min(1, rms * 4);
        recLevel = next > recLevel ? next : recLevel * 0.75 + next * 0.25;
      }, 50);
    } catch {
      /* metering is best-effort: the recording itself is unaffected */
    }
  }

  function stopMeter() {
    clearInterval(recMeter);
    recMeter = null;
    recLevel = 0;
    recCtx?.close().catch(() => {});
    recCtx = null;
  }

  // ---- the preview ----
  //
  // Stopping used to be the same button as sending, so a voice message went
  // into the channel unheard, and you found out what you had said at the same
  // moment everybody else did. Stop now lands here: play it, scrub it, record
  // it again, or send it.
  let preview = $state(null); // { url, blob, ext, secs, env }
  let prevAudio = null;
  let prevPlaying = $state(false);
  let prevAt = $state(0);
  let prevBar = $state(null);

  function clearPreview() {
    prevAudio?.pause();
    prevAudio = null;
    prevPlaying = false;
    prevAt = 0;
    if (preview?.url) URL.revokeObjectURL(preview.url);
    preview = null;
  }

  async function togglePreview() {
    if (!preview) return;
    if (!prevAudio) {
      // No <audio> on an engine it would crash (lib/mediasupport.svelte.js);
      // the clip can still be sent and played elsewhere.
      if (!(await mediaReady())) {
        flash(media.inline === false ? MEDIA_OUTSIDE_NOTE : "Concord isn't responding — trying to reconnect", "error");
        return;
      }
      if (!preview || prevAudio) return togglePreview();
      // The element is captured in a local: a `timeupdate` can still be in
      // flight when Send or Discard has already dropped our reference, and
      // reading `prevAudio.currentTime` from the handler then throws.
      const a = new Audio(preview.url);
      prevAudio = a;
      a.addEventListener("timeupdate", () => (prevAt = a.currentTime));
      a.addEventListener("play", () => (prevPlaying = true));
      a.addEventListener("pause", () => (prevPlaying = false));
      a.addEventListener("ended", () => {
        prevPlaying = false;
        prevAt = 0;
      });
    }
    if (prevAudio.paused) prevAudio.play().catch(() => {});
    else prevAudio.pause();
  }

  function seekPreview(e) {
    if (!prevAudio || !prevBar) return;
    const r = prevBar.getBoundingClientRect();
    const f = Math.max(0, Math.min(1, (e.clientX - r.left) / r.width));
    // The recorded duration is the one we trust: a webm from MediaRecorder
    // reports Infinity for `duration` until it has been seeked to the end,
    // which is a browser quirk older than this app.
    const d = prevAudio.duration && isFinite(prevAudio.duration) ? prevAudio.duration : preview.secs;
    prevAudio.currentTime = f * d;
    prevAt = prevAudio.currentTime;
  }

  async function startRecording() {
    if (!ch || recording || recStarting || !canRecord) return;
    clearPreview();
    const gen = ++recGen;
    const chId = S.activeChannelId;
    recStarting = true;
    let stream;
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    } catch {
      if (gen === recGen && !destroyed) flash("Microphone permission denied", "error");
      return;
    } finally {
      if (gen === recGen) recStarting = false;
    }
    // Superseded while the prompt was up: the composer unmounted, or the
    // conversation it was opened for is no longer the one on screen.
    if (gen !== recGen || destroyed || S.activeChannelId !== chId) {
      stream.getTracks().forEach((t) => t.stop());
      return;
    }
    recStream = stream;
    recChannel = chId;
    recChunks = [];
    const pref = ["audio/webm;codecs=opus", "audio/webm", "audio/ogg;codecs=opus"].find(
      (t) => MediaRecorder.isTypeSupported?.(t),
    );
    mediaRec = new MediaRecorder(recStream, pref ? { mimeType: pref } : undefined);
    mediaRec.ondataavailable = (e) => e.data.size && recChunks.push(e.data);
    mediaRec.start();
    recording = true;
    startMeter(recStream);
    // You hold the phone to your face to record; the tap is the only signal that
    // the mic went live that you don't have to look at the screen for.
    haptic("medium");
    recSecs = 0;
    recTimer = setInterval(() => {
      if (++recSecs >= 300) stopRecording(true); // 5-minute cap
    }, 1000);
  }

  function teardownRec() {
    clearInterval(recTimer);
    recTimer = null;
    recStream?.getTracks().forEach((t) => t.stop());
    recStream = null;
    recording = false;
  }

  // `keep` false discards; true stops and offers the preview.
  function stopRecording(keep) {
    haptic("medium"); // …and the one that says it stopped
    const rec = mediaRec;
    mediaRec = null;
    const secs = recSecs;
    const env = resampleEnvelope(recSamples);
    stopMeter();
    if (!rec) {
      teardownRec();
      return;
    }
    rec.onstop = () => {
      teardownRec();
      if (!keep || !recChunks.length) return;
      // Clean type (no ;codecs=…) so SendFile's data-URL regex matches.
      const ogg = (rec.mimeType || "").includes("ogg");
      const blob = new Blob(recChunks, { type: ogg ? "audio/ogg" : "audio/webm" });
      if (blob.size > MAX_FILE_BYTES) {
        flash("Voice message too large", "error");
        return;
      }
      // The composer may have gone, or moved to another conversation, between
      // stop() and this callback; a preview nobody can see is a leaked URL.
      if (destroyed || recChannel !== S.activeChannelId) return;
      preview = { url: URL.createObjectURL(blob), blob, ext: ogg ? "ogg" : "webm", secs, env, chId: recChannel };
    };
    rec.stop();
  }

  async function sendPreview() {
    if (!preview?.chId) return;
    const { blob, ext, secs, env, chId } = preview;
    clearPreview();
    uploading++;
    try {
      const dataUrl = await readAsDataURL(blob);
      // The length and the shape ride in the filename, so the chip in the feed
      // can say "0:12" and draw the real thing without fetching a byte.
      await api.sendVoiceClip(chId, dataUrl, voiceFileName(ext, secs, env));
    } catch (err) {
      flash(err);
    } finally {
      uploading--;
    }
  }

  // Leaving the conversation abandons what was being said in it. The row and
  // the preview belong to the box they were recorded in; carrying them into
  // the next channel is how a clip lands in the wrong place.
  function abandonRecording() {
    recGen++; // a getUserMedia still in flight stops its own stream on arrival
    recStarting = false;
    if (recording || mediaRec) stopRecording(false);
    clearPreview();
  }
  $effect(() => {
    const id = S.activeChannelId;
    untrack(() => {
      if ((recording || recStarting || preview) && recChannel !== id) abandonRecording();
    });
  });
  onDestroy(() => {
    destroyed = true;
    abandonRecording();
  });

  const recClock = $derived(
    `${Math.floor(recSecs / 60)}:${(recSecs % 60).toString().padStart(2, "0")}`,
  );
  const prevClock = $derived.by(() => {
    const t = Math.floor(prevPlaying || prevAt ? prevAt : preview?.secs || 0);
    return `${Math.floor(t / 60)}:${(t % 60).toString().padStart(2, "0")}`;
  });
  const prevFrac = $derived(preview?.secs ? Math.min(1, prevAt / preview.secs) : 0);

  // ---- scheduled send ----
  // With a draft: pick a time and queue it (see lib/scheduled). Empty: open the
  // manager so the clock is also the way to see/cancel what's queued.
  function scheduleSend() {
    if (!S.activeChannelId) return;
    const text = replaceShortcodes(draft.trim());
    if (!text) {
      S.modal = { kind: "scheduled" };
      return;
    }
    const chId = S.activeChannelId;
    const replyTo = S.replyingTo?.id || "";
    S.modal = {
      kind: "when",
      title: "Send later",
      cta: "Schedule",
      onPick: (at) => {
        scheduleMessage(chId, text, replyTo, at);
        draft = "";
        saveDraft(chId, "");
        S.replyingTo = null;
        queueAutosize();
        flash("Message scheduled", "success");
      },
    };
  }

  // ---- paste ----
  //
  // Paste used to special-case exactly one thing — an image — and let the
  // browser have everything else. Two of the misses are worth catching here;
  // the third, converting pasted rich HTML to markdown, is deliberately NOT in
  // this batch: an HTML→markdown pass is a parser with its own failure modes
  // and it wants its own work, not a corner of this function.

  // A single bare URL, which is the only thing a masked link can be built from.
  const URL_RE = /^https?:\/\/[^\s<>"']+$/i;

  // The offer to fence a wall of text, while it is still the last thing you
  // did. `range` is where the paste landed, so accepting can fence exactly that
  // and not whatever else is in the draft.
  let wrapOffer = $state(null); // { range: [from, to], lines, chars }
  // Set by the paste, promoted by the input event it causes. The offer CANNOT
  // be raised in the paste handler: the browser inserts the text afterwards and
  // fires `input`, and that is where the caret finally says where the paste
  // landed. Raising it early also meant onInput's "any typing clears the offer"
  // rule cleared the offer the paste had just raised, one event later.
  let wrapPending = null;
  const WRAP_LINES = 15;
  const WRAP_CHARS = 2000;

  function acceptWrap() {
    const off = wrapOffer;
    wrapOffer = null;
    if (!off || !composerEl) return;
    composerEl.focus();
    composerEl.setSelectionRange(off.range[0], Math.min(off.range[1], composerEl.value.length));
    applyFormat("codeblock");
  }

  function onPaste(e) {
    const item = [...(e.clipboardData?.items || [])].find((i) => i.type.startsWith("image/"));
    if (item) {
      e.preventDefault();
      // The picker's door, guards included: an empty image says so, and one
      // that will not decode goes on as a file instead of vanishing.
      attachFile(item.getAsFile());
      return;
    }
    const text = e.clipboardData?.getData("text/plain") ?? "";
    if (!text || !composerEl) return;
    const start = composerEl.selectionStart ?? 0;
    const end = composerEl.selectionEnd ?? start;

    // A URL dropped over a selection turns that selection into the link's
    // label. Pasting a URL over a word to link it is what every editor built in
    // the last decade does; here it replaced the word with the address, which
    // is the one outcome nobody was after. Only over a real selection, and only
    // for a bare URL — a paste with any other shape is still a paste.
    if (end > start && URL_RE.test(text.trim())) {
      e.preventDefault();
      const label = composerEl.value.slice(start, end);
      const insert = `[${label}](${text.trim()})`;
      const caret = start + insert.length;
      if (!replaceRange(composerEl, start, end, insert, caret, caret)) {
        draft = composerEl.value.slice(0, start) + insert + composerEl.value.slice(end);
        requestAnimationFrame(() => composerEl?.setSelectionRange(caret, caret));
      }
      draft = composerEl.value;
      saveDraft(S.activeChannelId, draft);
      queueAutosize();
      wrapOffer = null;
      return;
    }

    // A wall of text. Pasting two hundred lines silently made a two-hundred
    // line message; in a client where people paste logs and stack traces that
    // is the common case, not the odd one. The paste itself is untouched — the
    // offer is a one-key upgrade sitting beside it, and ignoring it costs
    // nothing because the next keystroke takes it away.
    // Newlines are normalised on the way into a textarea, so the length that
    // matters for finding the pasted span again is the normalised one.
    const norm = text.replace(/\r\n?/g, "\n");
    const lines = norm.split("\n").length;
    wrapPending =
      lines > WRAP_LINES || norm.length > WRAP_CHARS
        ? { len: norm.length, lines, chars: norm.length }
        : null;
    wrapOffer = null;
  }

  // Typing anywhere focuses the composer — the pressed character lands in the
  // box naturally (focus moves during keydown, before the char is inserted).
  // Skips modifier chords, modals/menus, and anything already editable, so
  // shortcuts and other inputs keep working untouched.
  //
  // S.keySurfaces is the guard that was missing. The target-tag test only ever
  // caught surfaces built out of inputs; a soundboard whose caption says "press
  // 1–6" is a grid of buttons, so typing at it stole the caret and the second
  // digit onwards went into the message. Any surface that has claimed the
  // printable keys says so (see keySurface in state.svelte.js) and this stands
  // down for as long as it is open — one rule, not one exception per surface.
  function typeToFocus(e) {
    if (!ch || S.modal || S.contextMenu || S.editing || S.keySurfaces) return;
    // Which keys may pull the caret in, and from where: lib/typetofocus.js.
    if (!wantsTypeToFocus(e, e.target, { ptt: isPttKey(e) })) return;
    composerEl?.focus();
  }

  // Focus follows intent: switching channels or starting a reply puts the
  // caret in the box (desktop only — popping the keyboard on the phone for a
  // mere channel switch would be rude).
  //
  // On the frame after, not inside the switch: focusing forces a full layout
  // of a page that is half way through being rebuilt for the new channel, and
  // then it is laid out again once the rebuild is done. Measured at about a
  // fifth of a switch's main-thread time; the caret a frame later is invisible.
  //
  // A switch, not a refresh: `ch` is a new object every time the guild list is
  // read again (a channel made, a member joined), and reading it here took the
  // caret back from wherever the person had put it. Only whether there is a
  // channel counts, and a boolean that stays true changes nothing.
  const hasCh = $derived(!!ch);
  $effect(() => {
    S.activeChannelId;
    if (mobile || !hasCh) return;
    const id = requestAnimationFrame(() => composerEl?.focus({ preventScroll: true }));
    return () => cancelAnimationFrame(id);
  });
  $effect(() => {
    if (S.replyingTo && !mobile) composerEl?.focus();
  });

  function pickEmoji(e) {
    if (S.pickerTarget !== "composer") {
      if (S.pickerTarget) react(S.pickerTarget, e);
      S.pickerTarget = null;
      return;
    }
    insertEmoji(e);
  }
  function insertEmoji(e) {
    // Insert at the caret the way accept() does. `draft += e` put the emoji at
    // the END of the message however far back you'd moved to fix a typo.
    const start = composerEl?.selectionStart ?? draft.length;
    const end = composerEl?.selectionEnd ?? start;
    draft = draft.slice(0, start) + e + draft.slice(end);
    const pos = start + e.length;
    saveDraft(S.activeChannelId, draft); // was only persisted on the next keystroke
    queueAutosize(); // …and the box didn't grow when a run of emoji wrapped
    // Before any further input, for the same reason as in accept().
    flushSync();
    composerEl?.setSelectionRange(pos, pos);
    if (mobile) {
      // The panel stays up for a run of emoji. Closing after every pick was
      // sheet down, keyboard up, sheet up again — four viewport resizes to type
      // two emoji. Deliberately no focus() either: the panel IS the keyboard
      // here, and refocusing would raise the IME underneath it.
      haptic("light");
      return;
    }
    composerEl?.focus();
    S.pickerTarget = null;
  }

  function toggleEmojiPicker() {
    if (mobile) {
      // The dock's Express panel; while it is open this is the keyboard key.
      haptic("light");
      if (isExpress(dock)) raiseKeyboard();
      dockEv("tapEmoji");
      return;
    }
    if (S.pickerTarget === "composer") {
      S.pickerTarget = null;
      return;
    }
    // Drop the IME first: on a phone the panel and the keyboard would otherwise
    // stack, and the panel is what was asked for.
    if (mobile) composerEl?.blur();
    S.pickerTarget = "composer";
  }

  // ---- "+" on the phone: the dock's Attach panel ----
  function openMore() {
    haptic("light");
    dockEv("tapPlus");
  }
  // An action from the panel. One that opens a dialog closes the dock first
  // (the S.modal effect above), so no panel stands under the dialog; a switch
  // (seal, formatting) flips and the panel stays, lit; the pickers leave the
  // panel up for the next pick.
  async function runDockAction(it) {
    if (it.disabled) return;
    haptic("light");
    // A dialog over the panel would open under the picker's surface.
    if (embed?.showing) await embed.cover({ idle: true });
    it.run();
  }
  // "Recent" on the More page: asked for when that page opens.
  $effect(() => {
    if (dock === "attach.more") untrack(loadRecent);
  });

  // ---- "Recent": what this account sent or received lately, anywhere ----
  // Asked of the core only when the menu or the sheet opens (lib/recent.js),
  // and forgotten when it closes: the items, the decrypted thumbnails, the
  // ticks. Never drawn while this screen is shared or a guest is in the call.
  // A tile draws a picture only when its blob is already on this device; the
  // network is used for a pick and nothing else. A pick is checked against a
  // fresh listing, then staged like a file from disk, so the send seals it
  // again under a new key. Nothing leaves the device until Send.
  let recent = $state([]);
  let recentThumbs = $state({}); // blobId -> data URL, this opening only
  let recentAdded = $state({}); // itemKey -> true, staged from this opening
  let recentGen = 0;
  const recentKey = recentKeyOf;
  const recentOk = $derived(
    recentAllowed({ sharing: S.sharing, callMembers: S.voice?.channelId ? voiceMembersFor(S.voice.channelId) : [] }),
  );
  function clearRecent() {
    recentGen++;
    recent = [];
    recentThumbs = {};
    recentAdded = {};
  }
  // Sharing starting, or a guest arriving, while the menu is open.
  $effect(() => {
    if (!recentOk) untrack(clearRecent);
  });
  // The phone's panel closing.
  $effect(() => {
    if (!isAttach(dock)) untrack(clearRecent);
  });
  // Sharing starting, or a guest arriving: the panel closes, and with it every
  // thumbnail it held.
  $effect(() => {
    if (!recentOk && panelOpen) untrack(() => dockEv("reset"));
  });
  async function listRecent() {
    try {
      return recentStrip(await api.recentMedia(RECENT_MAX), Date.now() / 1000);
    } catch {
      return [];
    }
  }
  // How large a file this device can send now (the core's LargeFileLimits:
  // the store's room, or the free space beside what it keeps free, for any
  // file and for a video, which is on disk twice while it is cleaned), read
  // whenever the + menu or the phone's panel opens. Unknown: no number.
  let sendLimit = $state(undefined);
  function refreshLimit() {
    api
      .largeFileLimits()
      .then((n) => (sendLimit = n))
      .catch(() => {});
  }
  $effect(() => {
    if (attachOpen) untrack(refreshLimit);
  });
  async function loadRecent() {
    refreshLimit();
    clearRecent();
    if (!recentOk) return;
    const g = recentGen;
    const items = await listRecent();
    if (g !== recentGen || !recentOk) return;
    const thumbs = {};
    for (const it of items) if (isPhoto(it) && cachedAttachment(it.blobId)) thumbs[it.blobId] = cachedAttachment(it.blobId);
    recentThumbs = thumbs;
    recent = items;
    // After the sheet's open animation, so no decode lands in it.
    setTimeout(() => fillRecentThumbs(g), 320);
  }
  // Local blobs only, one at a time, decrypted for this opening and not put
  // in the feed's cache: a picture from another conversation stays out of it.
  async function fillRecentThumbs(g) {
    for (const it of recent) {
      if (g !== recentGen) return;
      if (!isPhoto(it) || !it.local || recentThumbs[it.blobId]) continue;
      try {
        const src = await api.fetchAttachment(it.channelId, it.blobId, it.keys, it.subtype);
        if (g === recentGen) recentThumbs = { ...recentThumbs, [it.blobId]: src };
      } catch {
        // The tile keeps its glyph.
      }
    }
  }
  async function pickRecent(it) {
    const k = recentKey(it);
    const into = S.activeChannelId;
    if (recentAdded[k] || !ch || !into || !recentOk) return;
    const g = recentGen;
    recentAdded = { ...recentAdded, [k]: true };
    const unmark = () => {
      if (g !== recentGen) return;
      const rest = { ...recentAdded };
      delete rest[k];
      recentAdded = rest;
    };
    try {
      const fresh = await listRecent();
      if (!stillOffered(fresh, it)) {
        unmark();
        if (g === recentGen) recent = fresh;
        flash(`${recentFileName(it)} can no longer be added`, "error");
        return;
      }
      const r = recentRequest(it);
      const url = await api[r.method](...r.args);
      // Staged into the conversation it was picked for, or not at all.
      if (S.activeChannelId !== into) {
        unmark();
        return;
      }
      await attachFile(dataUrlToFile(url, recentFileName(it), recentMime(it)));
    } catch (err) {
      unmark();
      flash(`Couldn't add ${recentFileName(it)}: ${humanError(err)}`, "error");
    }
  }

  // Everything + offers, ONCE: the desktop menu and the phone's sheet both
  // read this list. They used to be two hand-written lists that had drifted
  // into two vocabularies ("Upload a file" here, "Photo or file" there;
  // "Start a thread" / "Thread"; seal and voice only on one of them).
  // `glyph` is a text tile for the sheet; `pressed` marks a switch.
  function toggleSeal() {
    sealNext = !sealNext;
    if (sealNext) haptic("light");
    composerEl?.focus();
  }
  // The Android app opens the system photo picker from a "Photos and videos"
  // tile at the top of the sheet (lib/pickmedia.js): the system shows the
  // library, the app gets only what is picked, and no permission is asked.
  // "Photo or file" is then "Files", the document picker it always was.
  const picker = nativePicker(typeof window !== "undefined" ? window.Capacitor : null);
  // ---- Android's embedded photo picker (lib/embedpicker.js, PickerPlugin) ----
  //
  // The Attach panel's photo area is Android's own picker, drawn by the
  // system over the panel. Concord asks for no permission: it gets only what
  // is tapped there, and each tap is a chip at once. A phone without the
  // embedded picker (before Android 14, or an older photo picker module), or
  // one where it fails, gets a button for Android's full picker instead.
  // The session opens on the first "+" in a conversation and stays warm
  // while the conversation is open, so the panel comes back at once; it is
  // let go on a channel switch, in the background, on lock, and after three
  // minutes with the panel shut.
  const embedPlug = embedPlugin(typeof window !== "undefined" ? window.Capacitor : null);
  let embedOk = $state(false);
  let embedState = $state("idle");
  embedPlug
    ?.available?.()
    .then((r) => (embedOk = !!r?.embedded))
    .catch(() => {});
  // Devtools: window.__concordPickerForce = "picker" | "fallback" | "web" |
  // "hidden", read each time the panel opens (for screenshots).
  let pickForce = $state("");
  const attachView = $derived.by(() => {
    if (["picker", "fallback", "web", "hidden"].includes(pickForce)) return pickForce;
    if (!recentOk) return "hidden";
    if (!picker) return "web";
    return embedOk && embedState !== "error" ? "picker" : "fallback";
  });
  let pickNight = $state(true);
  const readNight = () => document.documentElement.getAttribute("data-theme") !== "light";
  const pickKeys = () => Object.values(pickMeta).map((m) => m.key);

  let pickQueue = Promise.resolve();
  const pickCancel = new Set();
  const embed = embedPlug
    ? new EmbedPicker(embedPlug, {
        onState: (st) => (embedState = st),
        // The grown picker's Done: the panel comes down with the picks.
        onDone: () => (pickTall = false),
        // A tap: the chip appears at once, with a ring, while the copy is made.
        onPicking: (key, kind) => {
          if (pending.length + pickStaging.length >= PICK_MAX) {
            pickCancel.add(key);
            embed.deselect(key);
            haptic("light");
            flash(`${PICK_MAX} at most per message`, "error");
            return;
          }
          pickStaging = [...pickStaging, { key, kind, thumb: "" }];
        },
        onPicked: (ev) => {
          pickQueue = pickQueue.then(() => stagePicked(ev));
        },
        // Unticked in the picker: its chip goes.
        onUnpicked: (keys) => {
          for (const key of keys) {
            if (pickStaging.some((x) => x.key === key)) {
              pickCancel.add(key);
              pickStaging = pickStaging.filter((x) => x.key !== key);
            }
            for (const [id, m] of Object.entries(pickMeta)) {
              if (m.key !== key) continue;
              delete pickMeta[id];
              // A large one is staged in the core: it goes there too.
              letGoItem(pending.find((p) => p.id === id));
              pending = pending.filter((p) => p.id !== id);
              if (editingAtt === id) editingAtt = "";
            }
          }
        },
      }).listen()
    : null;
  // One at a time, in tap order, so each lands as its own chip in that order.
  async function stagePicked({ key, files, skipped, thumb, durMs }) {
    const cancelled = () => !key || pickCancel.has(key);
    try {
      const before = new Set(pending.map((p) => p.id));
      let got = false;
      // What the pick put in the tray is known by its key from here on, and
      // its own card takes over from the one with the ring.
      const tag = () => {
        for (const p of pending) {
          if (before.has(p.id) || pickMeta[p.id]) continue;
          pickMeta[p.id] = { key, thumb, durMs };
          got = true;
        }
        if (got) pickStaging = pickStaging.filter((x) => x.key !== key);
      };
      const r = await stageShare({
        res: { files, skipped },
        core: picker,
        cap: window.Capacitor,
        attach: async (f) => {
          if (cancelled()) return;
          // Not waited for: the picks behind this one get their cards too,
          // and Send is free.
          attachFile(f);
          tag();
        },
        attachStaged: (e) => !cancelled() && attachStaged(e),
        discard: discardStaged,
      });
      if (!got) tag();
      // Nothing staged from it (refused, unreadable, or unticked meanwhile):
      // the picker should not show it ticked either.
      if (!got && key && !pickCancel.has(key)) embed?.deselect(key);
      if (!got) dropQueuedSend();
      if (r.note && !cancelled()) flash(r.note, "error");
    } catch (err) {
      dropQueuedSend();
      embed?.deselect(key);
      flash(`Couldn't add that photo: ${humanError(err)}`, "error");
    } finally {
      pickStaging = pickStaging.filter((x) => x.key !== key);
      pickCancel.delete(key);
    }
  }
  // The panel opening reads the force hook and the theme, and gives a picker
  // that failed one more try.
  const attachOpen = $derived(mobile && isAttach(dock));
  $effect(() => {
    if (!attachOpen) return;
    untrack(() => {
      pickForce = (typeof window !== "undefined" && window.__concordPickerForce) || "";
      pickNight = readNight();
      embed?.retry();
    });
  });
  // In the background, and on lock, the native side ends the session itself
  // (PickerPlugin) and says so ("closed"); picks still staged are kept as
  // keys there, so a session reopened after a pause shows them ticked.
  $effect(() => () => embed?.destroy());
  $effect(() => {
    if (!recentOk) untrack(() => embed?.release());
  });

  // A GIF from the panel's GIF tab: staged as a chip like any picture, so
  // text can follow it before Send. It goes through attachFile's cleaning.
  async function stageGif({ dataUrl, name }) {
    if (pending.length + pickStaging.length >= PICK_MAX) {
      haptic("light");
      flash(`${PICK_MAX} at most per message`, "error");
      return;
    }
    const mime = /^data:([^;,]+)/.exec(dataUrl || "")?.[1] || "image/gif";
    const ext = mime === "image/gif" ? "" : `.${mime.split("/")[1] || "bin"}`;
    await attachFile(dataUrlToFile(dataUrl, ext ? gifFileName({ name }).replace(/\.gif$/, ext) : gifFileName({ name }), mime));
    haptic("light");
    dockEv("pick");
  }
  let picking = $state(false);
  async function pickPhotos() {
    if (picking) return;
    picking = true;
    let release;
    let whole = false;
    try {
      const r = await pickAndStage({ core: picker, cap: window.Capacitor, attach: attachFile, attachStaged, discard: discardStaged, onBack: () => (release = holdSend()) });
      whole = !r.note;
      if (r.note) flash(r.note, "error");
    } catch (err) {
      flash(`Couldn't open your photos: ${humanError(err)}`, "error");
    } finally {
      picking = false;
      release?.(whole);
    }
  }
  // A capture came back with nothing: the person backed out of the camera
  // app, or Android refused the camera (lib/capture.js). Only the refusal is
  // said, with the way to the app's settings.
  async function captureCancelled(kind) {
    const core = window.Capacitor?.Plugins?.ConcordCore;
    if (!androidApp || !core?.cameraStatus) return;
    let status;
    try {
      status = await core.cameraStatus();
    } catch {
      return;
    }
    const r = captureRefusal(kind, status);
    if (r) flash(r.text, "error", { label: r.action, run: openSystemSettings });
  }
  const addItems = $derived(
    [
      picker && { id: "media", row: true, label: "Photos and videos", icon: "image", wide: true, title: "Pick up to 10 from your photos — Concord sees only what you pick", disabled: !ch || uploading > 0 || picking, run: pickPhotos },
      { id: "file", row: true, label: picker ? "Files" : "Photo or file", icon: "attach", title: limitsLine(sendLimit) || "Any file", disabled: !ch || uploading > 0, run: () => fileInput.click() },
      // coarse, not mobile: the sheet also shows in a narrowed desktop window,
      // where "take a photo" would open a file picker and shrug. The Android
      // app always has a camera: an emulator, or a phone with a mouse paired,
      // reports a fine pointer.
      (coarse || androidApp) && { id: "camera", row: true, ...CAPTURE.camera, disabled: !ch, run: () => cameraInput.click() },
      (coarse || androidApp) && { id: "video", ...CAPTURE.video, disabled: !ch, run: () => videoInput.click() },
      // No vendor named: which service the Search tab reaches is the
      // rendezvous operator's choice, and the picker reports it.
      { id: "gif", label: "GIF", icon: "image", glyph: "GIF", title: "This guild's pack, or a search via your rendezvous", disabled: !ch, run: () => (mobile ? dockEv("openGif") : (S.modal = { kind: "gifs" })) },
      // The phone records from the bar's own mic button.
      canRecord && !mobile && { id: "voice", label: "Voice message", icon: "mic", disabled: !ch, run: startRecording },
      { id: "poll", row: true, label: "Poll", icon: "poll", disabled: !ch, run: () => (S.modal = { kind: "poll" }) },
      canStartThread && { id: "thread", row: true, label: "Thread", icon: "forum", title: "A side conversation with its own unread count", run: () => (S.modal = { kind: "newPost", forum: ch }) },
      canPanel && { id: "panel", label: "New panel", icon: "list", title: "A live status list for this channel", run: () => (S.modal = { kind: "newPanel", channelId: ch.id }) },
      { id: "doodle", label: "Doodle", icon: "edit", title: "Draw — sent as strokes, not a picture", disabled: !ch, run: () => (S.modal = { kind: "doodle" }) },
      { id: "sound", label: "Sound", icon: "speaker", title: "A recipe, not a file — a few dozen bytes each", disabled: !ch, run: () => (S.modal = { kind: "soundboard" }) },
      { id: "game", label: "Game", icon: "die", title: "Play in the channel — the board is folded from the messages", disabled: !ch, run: () => (S.modal = { kind: "game" }) },
      { id: "later", label: draft.trim() ? "Send later" : "Scheduled", icon: "clock", title: draft.trim() ? "Pick a time for this message" : "See what's queued", disabled: !ch, run: scheduleSend },
      { id: "seal", label: "Seal time", icon: "stamp", title: "Prove when it was sent: seal the send time onto the next message", pressed: sealNext, disabled: !ch, run: toggleSeal },
      { id: "fmt", label: "Formatting", icon: "bold", glyph: "Aa", title: "Bold, italics, code, quotes, links", pressed: showFmtBar, disabled: !ch, run: toggleFmtBar },
      { id: "advanced", label: "Advanced", icon: "docpen", title: "Colours, rich embeds, preview", disabled: !ch, run: openAdvanced },
    ].filter(Boolean),
  );
  // The desktop menu leads with what people add most — pictures and files,
  // GIFs, polls, a voice note — as large tiles; the rest follow as a quieter
  // list. The phone's panel reads the same list in its own order: the five
  // marked `row` in its bottom row, the others on its More page.
  const PRIMARY = ["media", "file", "camera", "gif", "voice", "poll"];
  const primaryItems = $derived(addItems.filter((it) => PRIMARY.includes(it.id)).slice(0, 4));
  const restItems = $derived(addItems.filter((it) => !primaryItems.includes(it)));

  function openAdvanced() {
    S.modal = {
      kind: "compose",
      initial: draft,
      // The modal seeds from the inline draft; once IT sends, the seed must go
      // too — otherwise the same text sits in the one-line box waiting for a
      // stray Enter to post it twice.
      onSent: () => {
        draft = "";
        saveDraft(S.activeChannelId, "");
        queueAutosize();
      },
    };
  }
</script>

<svelte:window onkeydown={typeToFocus} />

{#snippet retryTool(p)}
  {#if stageState(p) === "failed"}
    <button type="button" class="att-tool asis" onclick={() => retryStaged(p.id)}>Retry</button>
  {/if}
{/snippet}

<div class="typing-line muted">
  {#if uploading > 0}
    <span class="up-dot"></span> Adding {uploading > 1 ? `${uploading} attachments` : "attachment"}…
  {:else if S.typingList.length > 0}
    <span class="t-dots" aria-hidden="true"><span></span><span></span><span></span></span>
    {#if S.typingList.length === 1}
      <span
        class="typer"
        style={inkFor(S.typingList[0].from) ? `color:${inkFor(S.typingList[0].from)}` : ""}
        >{S.typingList[0].label}</span
      > is typing…
    {:else if S.typingList.length === 2}
      <span
        class="typer"
        style={inkFor(S.typingList[0].from) ? `color:${inkFor(S.typingList[0].from)}` : ""}
        >{S.typingList[0].label}</span
      > and <span
        class="typer"
        style={inkFor(S.typingList[1].from) ? `color:${inkFor(S.typingList[1].from)}` : ""}
        >{S.typingList[1].label}</span
      > are typing…
    {:else}
      Several people are typing…
    {/if}
  {/if}
</div>

<!-- "Recent", at the top of the desktop + menu and the phone's sheet; absent
     when there is nothing recent. One row that scrolls sideways, fixed-size
     tiles, so a picture arriving late changes no layout. -->
{#snippet recentRow(inMenu)}
  {#if recent.length}
    <div class="recent" class:in-menu={inMenu} role="group" aria-label="Recent in Concord">
      <div class="recent-head">
        <span>Recent</span>
        <span class="recent-sub">Sealed again when you send</span>
      </div>
      <div class="recent-strip" class:grid={inMenu}>
        {#each inMenu ? recent.slice(0, 10) : recent as it (recentKey(it))}
          {@const added = !!recentAdded[recentKey(it)]}
          <button
            type="button"
            class="recent-tile"
            class:menu-item={inMenu}
            class:added
            class:pic={isPhoto(it) && !!recentThumbs[it.blobId]}
            disabled={!ch}
            aria-pressed={inMenu ? undefined : added}
            aria-label={`Add ${recentFileName(it)} again${it.senderName ? `, from ${it.senderName}` : ""}`}
            title={recentFileName(it)}
            onclick={() => pickRecent(it)}
          >
            {#if isPhoto(it) && recentThumbs[it.blobId]}
              <img src={recentThumbs[it.blobId]} alt="" decoding="async" draggable="false" />
            {:else}
              <span class="recent-ic"><Icon name={isPhoto(it) ? "image" : it.kind === 2 ? "play" : "attach"} size={18} /></span>
              {#if !isPhoto(it)}<span class="recent-name">{recentFileName(it)}</span>{/if}
            {/if}
            {#if added}<span class="recent-check"><Icon name="check" size={14} /></span>{/if}
          </button>
        {/each}
      </div>
    </div>
  {/if}
{/snippet}

{#snippet phonePhotos(active)}
  <PickerSlot ctl={embed} {active} expanded={pickTall} night={pickNight} keep={pickKeys} />
{/snippet}

{#snippet dockGifs({ query, strip })}
  <GifBrowser {query} {strip} onPick={stageGif} onAbout={() => (S.modal = { kind: "gifs" })} />
{/snippet}

{#snippet phoneRecent()}
  {@render recentRow(false)}
{/snippet}

<!-- One textarea, two layouts. A snippet rather than a copy in each branch: two
     copies mean two `bind:this`, and whichever mounted last silently owned the
     caret-restoring code. -->
{#snippet draftBox()}
  <!-- Direction is handled in CSS, not by a dir attribute here — see the bidi
       section of app.css. dir="auto" was tried first and is subtly wrong for a
       draft box: it resolves ONE direction for the whole control, so the second
       line of a two-language message gets laid out by the first line's script,
       and it caches that answer on the element. Clearing the draft after a send
       assigns the value programmatically, which does not always re-run the
       heuristic, so the box stayed right-to-left with the caret on the wrong
       side of an empty composer. -->
  <!-- dir is set only when the writer asked for one. Left off, the textarea
       keeps `unicode-bidi: plaintext` from app.css and resolves each line on
       its own, which is what every draft did before this existed. The style
       override has to switch unicode-bidi back to `isolate` as well: plaintext
       ignores the element's direction by definition, so setting dir alone
       would do exactly nothing. -->
  <textarea
    bind:this={composerEl}
    class="draft"
    class:autofit={AUTOFIT}
    dir={draftDirection || null}
    style={draftDirection ? "unicode-bidi:isolate" : null}
    rows="1"
    placeholder={composerPlaceholder}
    aria-label={composerLabel}
    bind:value={draft}
    disabled={!ch}
    oninput={onInput}
    onkeydown={onKeydown}
    onpaste={onPaste}
    onselect={trackSel}
    onkeyup={trackSel}
    onmouseup={trackSel}
    onblur={() => {
      hasSel = false;
      setTimeout(() => (suggest = null), 150);
      onFieldBlur();
    }}
    inputmode={fieldQuiet ? "none" : undefined}
    onpointerdown={onFieldPointerDown}
    onclick={onFieldClick}
    onfocus={onFieldFocus}
  ></textarea>
  <!-- Shown only while an override is in force. Off by default it costs the
       people who never write bidirectional text nothing at all, and the ones
       who do need to be able to see which way the next line will start
       WITHOUT typing a character to find out — that guess is the whole
       problem this fixes. Clicking it cycles, so the feature is reachable
       once it has been found, and the tooltip carries the shortcut for getting
       back to it. -->
  {#if dirMode}
    <button
      type="button"
      class="dir-pill"
      use:tooltip={{
        text: `Text direction: ${dirMode === "rtl" ? "right to left" : "left to right"} — Ctrl+Shift+L to change`,
      }}
      aria-label="Text direction: {dirMode === 'rtl' ? 'right to left' : 'left to right'}. Activate to change."
      tabindex="-1"
      onclick={() => {
        dirMode = dirMode === "rtl" ? "ltr" : "";
        composerEl?.focus();
      }}
    >
      {dirMode === "rtl" ? "رل" : "LR"}
    </button>
  {/if}
{/snippet}

<div class="composer-wrap" class:mobile bind:this={wrapEl} style="--ep-h:{pickerH}px">
  {#if suggest}
    <div class="suggest-pop">
      <div class="suggest-head">
        {SUGGEST_HEADS[suggest.kind]}
      </div>
      {#each suggest.items as item, i (suggest.kind === "emoji" ? item[0] : suggest.kind === "slash" ? item.name : item.key)}
        <button class="suggest-item" class:sel={i === suggest.sel} onclick={() => accept(i)}>
          {#if suggest.kind === "emoji"}
            {#if item[2]}
              <img class="s-emoji s-cemoji" src={item[2]} alt="" />
            {:else}
              <span class="s-emoji">{item[1]}</span>
            {/if}
            :{item[0]}:
          {:else if suggest.kind === "slash"}
            <span class="s-slash" aria-hidden="true"><Icon name="code" size={13} /></span>
            <span class="s-cmd">{item.usage}</span>
            <span class="s-desc">{item.desc}</span>
          {:else if suggest.kind === "channel"}
            <span class="s-emoji">#</span>{item.name}
          {:else if item.kind === "member"}
            <!-- A face, because this is the most-used affordance in a chat
                 composer and a name in monospace with a stray space after the
                 @ is not how anybody recognises a person. -->
            <span class="s-face"
              ><Avatar name={item.name} emoji={item.emoji} color={item.colour} image={item.image} size={20} /></span
            >
            <span class="s-who">{item.name}</span>
            {#if item.bot}<BotBadge />{/if}
          {:else}
            <span class="s-emoji">@</span><span style={roleTint(item)}>{item.name}</span>
            {#if item.kind === "role"}<span class="s-desc">role</span>{/if}
            {#if item.kind === "everyone"}<span class="s-desc">notifies the whole channel</span>{/if}
          {/if}
          <kbd class="s-enter" aria-hidden="true">Enter</kbd>
        </button>
      {/each}
    </div>
  {/if}
  <!-- On a phone the composer's own emoji picker is the dock's Express panel;
       a reaction picker (pickerTarget is a message) keeps the sheet, since
       there is no composer to dock it under. -->
  {#if S.pickerTarget && !(mobile && S.pickerTarget === "composer")}
    <!-- onHeight: on a phone the picker is a fixed panel at the bottom edge, so
         it covered the very box it types into. Reporting its height lets the
         composer sit on top of it, the way a keyboard accessory bar does. -->
    <EmojiPicker
      onPick={pickEmoji}
      onClose={() => (S.pickerTarget = null)}
      onHeight={(h) => (pickerH = h)}
    />
  {/if}

  {#if lockedNote}
    <!-- Not a disabled composer: a disabled control still reads as "this could
         work", and in an announcement channel it never will for you. The row it
         replaces is the same height, so the feed does not jump when you walk
         into one. -->
    <div class="locked-strip" role="status">
      <Icon name={evicted || leftDM ? "door" : closedPost ? "lock" : muted ? "micOff" : ch?.readOnly || mirrorNote ? "eye" : "megaphone"} size={14} />
      <span>{lockedNote}</span>
      {#if closedPost && canReopen}
        <button class="primary reopen" onclick={reopenPost}>Reopen</button>
      {:else if leftDM && !evicted && leftDM.dmPeer}
        <button class="primary reopen" onclick={messageAgain} disabled={reinviting}>Message {leftDM.name}</button>
      {/if}
    </div>
  {:else}
  <form class="composer" class:mobile onsubmit={send}>
    <input
      type="file"
      multiple
      bind:this={fileInput}
      style="display:none"
      onchange={(e) => {
        // Every file, not files[0]: the picker allows a multi-select, and the
        // drop path already feeds each one through attachFile — mirror it.
        [...(e.currentTarget.files ?? [])].forEach((f) => attachFile(f));
        // Reset so picking the same file twice still fires change.
        e.currentTarget.value = "";
      }}
    />
    <!-- capture="environment" routes straight to the rear camera on phones.
         Desktop never sees this input: the attach button there clicks the
         plain picker directly, and the camera row lives in the coarse-pointer
         sheet only. -->
    <input
      type="file"
      accept="image/*"
      capture="environment"
      bind:this={cameraInput}
      style="display:none"
      oncancel={() => captureCancelled("camera")}
      onchange={(e) => {
        [...(e.currentTarget.files ?? [])].forEach((f) => attachFile(f));
        e.currentTarget.value = "";
      }}
    />
    <!-- The same for a video. Its own input: the Android shell records video
         whenever the accepted types name video at all, so one input for both
         would never take a photo. -->
    <input
      type="file"
      accept="video/*"
      capture="environment"
      bind:this={videoInput}
      style="display:none"
      oncancel={() => captureCancelled("video")}
      onchange={(e) => {
        [...(e.currentTarget.files ?? [])].forEach((f) => attachFile(f));
        e.currentTarget.value = "";
      }}
    />
    {#if ephTTL > 0}
      <button type="button" class="eph-banner" onclick={() => (S.modal = { kind: "disappear", channelId: S.activeChannelId })}>
        <Icon name="clock" size={13} />
        <span>Messages disappear after <strong>{ttlLabel(ephTTL)}</strong></span>
        <span class="eph-change">change</span>
      </button>
    {/if}
    {#if cardAsk && askAboutCards(cardChoice(S.prefs))}
      <!-- Asked once, after the first link you send while undecided. That link
           went out as typed; the answer applies from the next one, and
           Settings › Privacy changes it later. A choice made in Settings
           while the question is up answers it, so it goes. -->
      <div class="card-ask" role="dialog" aria-label="Preview cards for links you send">
        <span>{CARD_QUESTION}</span>
        <span class="ca-btns">
          <button type="button" class="ca-yes" onclick={() => answerCardAsk(true)}>Yes</button>
          <button type="button" class="ca-no" onclick={() => answerCardAsk(false)}>No thanks</button>
        </span>
      </div>
    {/if}
    {#if wrapOffer}
      <!-- Beside the paste, not on top of it: the text is already in the box
           and sending it as-is stays the default. -->
      <div class="wrap-offer" role="status">
        <Icon name="codeblock" size={13} />
        <span>
          Pasted {wrapOffer.lines > 1 ? `${wrapOffer.lines} lines` : `${wrapOffer.chars} characters`}.
          Wrap it in a code block?
        </span>
        <button type="button" class="wo-yes" onclick={acceptWrap}>Wrap <kbd>Tab</kbd></button>
        <button type="button" class="wo-no" aria-label="Leave it as it is" onclick={() => (wrapOffer = null)}>
          <Icon name="close" size={11} />
        </button>
      </div>
    {/if}
    <div class="input-shell" class:active={!!ch}>
    {#if draftLink && !pending.length}
      <!-- The link chip: which link the message will carry a preview of, and
           where that preview sits. Two choices, so a segmented pair, each a
           real toggle button; the order of the message's lines carries it. -->
      <div class="link-chip" role="group" aria-label="Link preview placement">
        <span class="lc-what">
          <Icon name={youtubeID(draftLink) || instagramID(draftLink) ? "play" : "link"} size={12} />
          <span class="lc-dom" dir="ltr">{linkDomain(draftLink)}</span>
          <span class="lc-sub">preview</span>
        </span>
        <span class="lc-seg">
          <button type="button" class="lc-opt" aria-pressed={linkAbove} title="Preview above the text" onmousedown={(e) => e.preventDefault()} onclick={() => (linkAbove = true)}>
            <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><rect x="2.5" y="2.5" width="11" height="6" rx="1.5" /><path d="M3 11.5h10M3 14h6.5" /></svg>
            <span>Above</span>
          </button>
          <button type="button" class="lc-opt" aria-pressed={!linkAbove} title="Preview below the text" onmousedown={(e) => e.preventDefault()} onclick={() => (linkAbove = false)}>
            <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M3 2.5h10M3 5h6.5" /><rect x="2.5" y="7.5" width="11" height="6" rx="1.5" /></svg>
            <span>Below</span>
          </button>
        </span>
      </div>
    {/if}
    {#if editingHere}
      <!-- The edit, said once over the box it is happening in: what is being
           changed, quoted as the feed quotes it, and the way out. Back cancels
           too (App.svelte's "edit" layer). -->
      <div class="reply-banner edit-banner">
        <span class="rb-label">
          <span class="rb-icon"><Icon name="edit" size={14} /></span>
          <span class="rb-to eb-to">Editing</span>
          <!-- Your own message: the words, without your name and face. -->
          <span class="eb-quote" dir="auto">{plainSnippet(S.editing.content)}</span>
        </span>
        <button
          type="button"
          class="eb-cancel"
          aria-label="Cancel edit"
          onpointerdown={(e) => e.preventDefault()}
          onmousedown={(e) => e.preventDefault()}
          onclick={cancelPhoneEdit}
        >
          <Icon name="close" size={18} />
        </button>
      </div>
    {:else if S.replyingTo}
      <div
        class="reply-banner"
        style={memberByFpr(S.replyingTo.sender)?.color ? `--spine:${memberByFpr(S.replyingTo.sender).color}` : ""}
      >
        <!-- The name alone cannot tell you WHICH message you picked, and in a
             channel where somebody has just said three things in a row that is the
             only question the banner is asked. The reply is committed before you
             find out. Same snippet the sent quote strip prints, from the same
             function, so the banner and the result cannot disagree. -->
        <span class="rb-label">
          <span class="rb-icon"><Icon name="reply" size={14} /></span>
          <span class="rb-to">Replying to</span>
          <QuoteLine
            ref={S.replyingTo}
            kind={S.replyingTo.deleted ? "deleted" : "ok"}
            note="Original message was deleted"
            face={18}
          />
        </span>
        <button type="button" class="mini" aria-label="Cancel reply" onclick={() => (S.replyingTo = null)}>
          <Icon name="close" size={11} />
        </button>
        {#if mobile}
          <!-- Swipe-to-reply is the gesture people trigger by accident, and Escape —
               the only other way out — isn't on a phone keyboard. The whole banner
               cancels, so the 23x15 pill isn't the sole escape. -->
          <button
            type="button"
        class="rb-cancel-all"
            aria-hidden="true"
            tabindex="-1"
            onclick={() => (S.replyingTo = null)}
          ></button>
        {/if}
      </div>
    {/if}
    {#if !editingHere && (pending.length || uploading > 0 || pickStaging.length)}
      {#if mobile}
        <!-- The phone: one row of chips, the picture itself with a cross at
             its corner; a tap opens the options below (att-edit). -->
        <ChipStrip
          items={pending}
          staging={pickStaging}
          loading={Math.max(0, uploading - pickStaging.length)}
          max={PICK_MAX}
          editing={editingAtt}
          thumbOf={(p) => pickMeta[p.id]?.thumb || ""}
          durOf={(p) => pickMeta[p.id]?.durMs || 0}
          onOpen={(id) => (pending.find((x) => x.id === id)?.ls?.deferred ? tapDeferred(id) : stageState(pending.find((x) => x.id === id)) === "failed" ? retryStaged(id) : (editingAtt = editingAtt === id ? "" : id))}
          onRemove={removePending}
        />
      {:else}
      <div class="attach-tray">
        {#each pending as p (p.id)}
          <!-- One card per staged file, the shape it will have once sent: the
               picture (or the file's card) on top, and under it what it is and
               what can be done to it, in one row. The row's FIRST slot is the
               picture's own Edit (PhotoEditor: crop, turn, size, mark up),
               which opens on the staged picture and hands back a new data URL
               in place of p.dataUrl. -->
          <div class="att-wrap" class:img={p.isImage}>
          <div class="att-chip" class:file={!p.isImage} class:spoilered={p.spoiler} class:loading={stageState(p) === "loading"} class:broken={stageState(p) === "failed"}>
            {#if p.large}
              <!-- A large file: the posted card's ring, filling while the core
                   seals it ("Preparing"). Sending waits for it to finish. -->
              <span class="att-file att-large" title={p.name} style={`--p:${Math.floor(p.ls.pct)}`}>
                <span class="af-tile af-ring" class:ready={p.ls.stagedId}>
                  <svg viewBox="0 0 36 36" aria-hidden="true"><circle class="trk" cx="18" cy="18" r="16" /><circle class="arc" cx="18" cy="18" r="16" pathLength="100" /></svg>
                  <Icon name={p.ls.stagedId ? "check" : p.isVideo ? "play" : "attach"} size={14} />
                </span>
                <span class="af-meta">
                  <span class="att-name"><bdi>{midTrunc(p.name, 30)}</bdi></span>
                  {#if p.ls.deferred}
                    <button type="button" class="af-sub att-tool" disabled={p.ls.busy} onclick={() => tapDeferred(p.id)}>{p.ls.busy ? "Adding…" : deferredLine(p)}</button>
                  {:else if p.ls.err}
                    <span class="af-sub">Couldn't be added</span>
                  {:else}
                    <span class="af-sub">{p.ls.stagedId ? (p.ls.route === "held" && !p.asIs ? "Concord can't remove its details" : `${fmtBytes(p.bytes)} · Ready to send`) : `Preparing ${Math.floor(p.ls.pct)}% · ${fmtBytes(p.bytes)}`}</span>
                  {/if}
                </span>
              </span>
              <span class="att-tools" role="toolbar" aria-label="Attachment actions">
                {@render retryTool(p)}
                {#if p.ls.route === "held"}
                  <button type="button" class="att-tool asis" class:on={p.asIs} aria-pressed={!!p.asIs} onclick={() => setAtt(p.id, "asIs", !p.asIs)}>
                    Send as it is
                  </button>
                {/if}
                <button type="button" class="att-tool danger" aria-label="Remove attachment" use:tooltip={"Remove"} onclick={() => removePending(p.id)}>
                  <Icon name="trash" size={14} />
                </button>
              </span>
            {:else if p.isImage}
              <span class="att-pic" class:fill={!p.spoiler} style:--pic={`url("${p.dataUrl || p.preview}")`}>
                <img src={p.dataUrl || p.preview} alt="" class:blur={p.spoiler} />
                {#if stageState(p) === "loading"}<span class="att-shade"><span class="att-spin"></span></span>{/if}
                {#if p.spoiler}<span class="att-tag"><Icon name="spoiler" size={12} /> Spoiler</span>{/if}
                {#if mobile}
                  <!-- Touch gets ONE target — the picture itself — instead of
                       small buttons over a thumbnail, where aiming at one
                       regularly hit its neighbour. The actions move into the
                       panel below, at a size a finger can actually hit. -->
                  <button
                    type="button"
                    class="att-open"
                    aria-label="Attachment options for {p.name || p.origName || 'image'}"
                    aria-expanded={editingAtt === p.id}
                    onclick={() => (editingAtt = editingAtt === p.id ? "" : p.id)}
                  ></button>
                {/if}
              </span>
              <!-- What is about to be sent, before it is sent: "how big is
                   this?" is a question to answer BEFORE Enter, not after the
                   send fails. Shape before weight: the dimensions decide
                   whether the picture lands as a postage stamp or eats the
                   pane, and the size whether it goes through at all. -->
              <span class="att-foot">
                <span class="att-meta" title={p.name || p.origName || ""}>
                  <span class="am-name">{p.name || p.origName || "image"}</span>
                  <span class="am-num" data-testid="att-size">{stageLine(p) || sizeLine(p)}</span>
                </span>
                {#if !mobile}
                  <span class="att-tools" role="toolbar" aria-label="Attachment actions">
                    {@render retryTool(p)}
                    <!-- Slot 1: the picture editor (crop, turn, size, mark up). -->
                    {#if editable(p.dataUrl)}
                      <button
                        type="button"
                        class="att-tool"
                        aria-label="Edit picture"
                        use:tooltip={"Crop, turn, resize or mark up"}
                        onclick={() => (editingPic = p.id)}
                      >
                        <Icon name="edit" size={14} />
                      </button>
                    {/if}
                    <button
                      type="button"
                      class="att-tool"
                      class:on={p.spoiler}
                      aria-label={p.spoiler ? "Not a spoiler" : "Mark as spoiler"}
                      aria-pressed={!!p.spoiler}
                      use:tooltip
                      onclick={() => toggleSpoiler(p.id)}
                    >
                      <Icon name="spoiler" size={14} />
                    </button>
                    {#if canSendOriginal(p)}
                      <button
                        type="button"
                        class="att-tool orig"
                        class:on={p.original}
                        aria-label="Send original"
                        aria-pressed={!!p.original}
                        data-testid="att-original"
                        use:tooltip={p.original ? "Sending at full size. Click to send it smaller" : `Send original (${p.w}×${p.h}) instead of ${sentSize({ ...p, original: false }).w}×${sentSize({ ...p, original: false }).h}`}
                        onclick={() => toggleOriginal(p.id)}
                      >
                        <span class="orig-lbl">HD</span>
                      </button>
                    {/if}
                    <button
                      type="button"
                      class="att-tool"
                      class:on={editingAtt === p.id}
                      aria-label="Edit name and description"
                      use:tooltip={"Name and description"}
                      onclick={() => (editingAtt = editingAtt === p.id ? "" : p.id)}
                    >
                      <Icon name="docpen" size={14} />
                    </button>
                    <button
                      type="button"
                      class="att-tool danger"
                      aria-label="Remove attachment"
                      use:tooltip={"Remove"}
                      onclick={() => removePending(p.id)}
                    >
                      <Icon name="trash" size={14} />
                    </button>
                  </span>
                {/if}
              </span>
            {:else}
              <!-- The posted file card's own shape (FileAttachment): a 36px
                   tile, the name once on one line cut from the middle so the
                   extension survives, and "TXT · 13 B" under it. -->
              <span class="att-file" title={p.name}>
                {#if p.poster}
                  <span class="af-tile af-poster" style:--pic={`url("${p.poster}")`}><Icon name="play" size={14} /></span>
                {:else}
                  <span class="af-tile"><Icon name={p.isVideo ? "play" : "attach"} size={16} /></span>
                {/if}
                <span class="af-meta">
                  <span class="att-name"><bdi>{midTrunc(p.name, 30)}</bdi></span>
                  <span class="af-sub">{stageLine(p) || fileLabel(p.name, p.bytes)}</span>
                </span>
              </span>
              {#if mobile}
                <button
                  type="button"
                  class="att-open"
                  aria-label="Attachment options for {p.name || p.origName || 'file'}"
                  aria-expanded={editingAtt === p.id}
                  onclick={() => (editingAtt = editingAtt === p.id ? "" : p.id)}
                ></button>
              {:else}
                <span class="att-tools" role="toolbar" aria-label="Attachment actions">
                  {@render retryTool(p)}
                  <button
                    type="button"
                    class="att-tool"
                    class:on={editingAtt === p.id}
                    aria-label="Edit name and description"
                    use:tooltip={"Name and description"}
                    onclick={() => (editingAtt = editingAtt === p.id ? "" : p.id)}
                  >
                    <Icon name="docpen" size={14} />
                  </button>
                  <button
                    type="button"
                    class="att-tool danger"
                    aria-label="Remove attachment"
                    use:tooltip={"Remove"}
                    onclick={() => removePending(p.id)}
                  >
                    <Icon name="trash" size={14} />
                  </button>
                </span>
              {/if}
            {/if}
          </div>
          </div>
        {/each}
        {#if uploading > 0}<div class="att-chip blank loading"><span class="att-spin"></span></div>{/if}
      </div>
      {/if}
      {#if pending.some((p) => p.asIs)}
        <!-- Said before the send, for a file the core sends unchanged (a
             document, most audio): pictures, videos and M4A audio are
             cleaned, and what cannot be cleaned is held on its own row. -->
        <p class="as-is-note" data-testid="as-is-note">{AS_IS_NOTE}</p>
      {/if}
      {#if editingPic && PhotoEditor && pending.some((p) => p.id === editingPic)}
        {@const p = pending.find((x) => x.id === editingPic)}
        <PhotoEditor
          src={p.dataUrl}
          name={p.name || p.origName || ""}
          maxBytes={MAX_IMAGE_BYTES}
          onDone={(r) => applyPicEdit(p.id, r)}
          onClose={() => (editingPic = "")}
        />
      {/if}
      {#if editingAtt && pending.some((p) => p.id === editingAtt)}
        {@const p = pending.find((x) => x.id === editingAtt)}
        <!-- Inline rather than a dialog: you're mid-message, and a modal over
             the composer to rename a file is a heavier interruption than the
             edit is worth. -->
        {#if p.large}
          <!-- A large file: its name is the file's own, and the one choice
               is for a format Concord cannot clean. -->
          <div class="att-edit large">
            <span class="lf-line">{p.name} · {p.ls.stagedId ? (p.ls.route === "held" && !p.asIs ? "Concord can't remove its details" : `${fmtBytes(p.bytes)} · Ready to send`) : `Preparing ${Math.floor(p.ls.pct)}%`}</span>
            {#if p.ls.route === "held"}
              <button type="button" class="att-tool asis" class:on={p.asIs} aria-pressed={!!p.asIs} onclick={() => setAtt(p.id, "asIs", !p.asIs)}>Send as it is</button>
            {/if}
            <button type="button" class="att-done" onclick={() => (editingAtt = "")}>Done</button>
          </div>
        {:else}
        <div class="att-edit">
          <label>
            <span>File name</span>
            <!-- Placeholder, not value: an unedited field must stay empty so the
                 send path can still use the v1 token older clients understand. -->
            <input
              value={p.name || ""}
              oninput={(e) => setAtt(p.id, "name", e.currentTarget.value)}
              placeholder={p.origName || "image.png"}
            />
          </label>
          {#if p.isImage}
            <label>
              <span>Description</span>
              <input
                value={p.desc || ""}
                oninput={(e) => setAtt(p.id, "desc", e.currentTarget.value)}
                maxlength="500"
                placeholder="Describe it for people who can't see it"
              />
            </label>
          {/if}
          {#if mobile}
            <!-- The actions the card does not carry on touch. Full-width rows,
                 with the destructive one last and visually apart; the first
                 row is the picture editor's Edit. -->
            <div class="att-acts">
              {#if p.isImage && editable(p.dataUrl)}
                <button
                  type="button"
                  class="att-act"
                  onclick={() => {
                    editingPic = p.id;
                    editingAtt = "";
                  }}
                >
                  <Icon name="edit" size={16} /> Edit picture
                </button>
              {/if}
              {#if p.isImage}
                <button type="button" class="att-act" class:on={p.spoiler} aria-pressed={!!p.spoiler} onclick={() => toggleSpoiler(p.id)}>
                  <Icon name="spoiler" size={16} /> {p.spoiler ? "Not a spoiler" : "Mark as spoiler"}
                </button>
              {/if}
              {#if p.isImage && canSendOriginal(p)}
                <button type="button" class="att-act" class:on={p.original} aria-pressed={!!p.original} data-testid="att-original" onclick={() => toggleOriginal(p.id)}>
                  <span class="orig-lbl">HD</span>
                  {p.original ? `Sending original · ${p.w}×${p.h}` : `Send original · ${p.w}×${p.h}`}
                </button>
              {/if}
              <button type="button" class="att-act danger" onclick={() => removePending(p.id)}>
                <Icon name="trash" size={16} /> Remove
              </button>
            </div>
          {/if}
          <button type="button" class="att-done" onclick={() => (editingAtt = "")}>Done</button>
        </div>
        {/if}
      {/if}
    {/if}
    {#if showFmtBar}
      <FormatBar onFormat={applyFormat} disabled={!ch} {dirMode} onCycleDir={cycleDir} onAdvanced={openAdvanced} />
    {:else if hasSel && !mobile}
      <!-- Over the composer's top edge, never over the feed's last line: it
           floats into the reserved typing strip above the surface. -->
      <div class="sel-pop">
        <FormatBar
          selection
          label="Format the selection"
          onFormat={(k) => {
            applyFormat(k);
            trackSel();
          }}
        />
      </div>
    {/if}
    <div class="input-box" class:focused={ch} class:recording={recording || !!preview}>
      {#if recording}
        <!-- Recording a voice message: the whole row becomes the transport.
             The level bar is the point — a clock proves time is passing, and
             nothing else in this row proved the microphone was picking you up. -->
        <span class="rec-dot" aria-hidden="true"></span>
        <span class="rec-label">Recording… <span class="rec-clock">{recClock}</span></span>
        <span class="rec-meter" role="presentation">
          <span class="rec-fill" style="width:{Math.round(recLevel * 100)}%"></span>
        </span>
        <button
          type="button"
          class="iconbtn rec-cancel"
          use:tooltip={"Discard"}
          aria-label="Discard recording"
          onclick={() => stopRecording(false)}
        >
          <Icon name="trash" size={18} />
        </button>
        <button
          type="button"
          class="sendbtn"
          use:tooltip={"Stop — you can hear it back before sending"}
          aria-label="Stop recording"
          onclick={() => stopRecording(true)}
        >
          <Icon name="stop" size={15} />
        </button>
      {:else if preview}
        <!-- Stopped, not sent. Hear it, scrub it, do it again, or send it. -->
        <button
          type="button"
          class="iconbtn prev-play"
          aria-label={prevPlaying ? "Pause" : "Play back your recording"}
          onclick={togglePreview}
        >
          <Icon name={prevPlaying ? "pause" : "play"} size={18} />
        </button>
        <!-- svelte-ignore a11y_no_static_element_interactions -->
        <span
          class="prev-wave"
          bind:this={prevBar}
          onpointerdown={seekPreview}
          title="Drag to seek"
        >
          {#each preview.env || [] as h, i (i)}
            <span
              class="prev-bar"
              class:on={i / (preview.env.length || 1) <= prevFrac}
              style="height:{Math.round(h * 22)}px"
            ></span>
          {/each}
        </span>
        <span class="rec-clock">{prevClock}</span>
        <button
          type="button"
          class="iconbtn rec-cancel"
          use:tooltip={"Record again"}
          aria-label="Record again"
          onclick={startRecording}
        >
          <Icon name="undo" size={18} />
        </button>
        <button
          type="button"
          class="iconbtn rec-cancel"
          use:tooltip={"Discard"}
          aria-label="Discard recording"
          onclick={clearPreview}
        >
          <Icon name="trash" size={18} />
        </button>
        <button
          type="button"
          class="sendbtn"
          use:tooltip
          aria-label="Send voice message"
          onclick={sendPreview}
        >
          <Icon name="send" size={17} />
        </button>
      {:else if mobile}
        <!-- The phone row: "+", the text, emoji, and mic-or-send. Four targets,
             one line, at any width from 360px up — and the fourth slot is always
             occupied, so the composer no longer changed height on the first
             keystroke as the mic dropped out from under the text. -->
        <!-- Turns into a cross while the Attach panel is open, and closes it.
             Gone while an edit is open: an edit changes words, and the box
             takes the room. -->
        {#if !editingHere}
        <button
          type="button"
          class="iconbtn morebtn"
          class:open={isAttach(dock)}
          use:tooltip={isAttach(dock) ? "Close" : "Add"}
          aria-label="Add photos and more"
          aria-expanded={isAttach(dock)}
          aria-controls="composer-dock"
          disabled={!ch}
          onpointerdown={(e) => e.preventDefault()}
          onmousedown={(e) => e.preventDefault()}
          onclick={openMore}
        >
          <span class="morebtn-ic"><Icon name="plus" size={22} /></span>
        </button>
        {/if}
        {@render draftBox()}
        <!-- While Express is open this is the way back to the keyboard, and
             says so with its glyph. Neither it nor "+" takes focus from the
             field: the caret, and whichever of keyboard or panel is up, stay. -->
        <button
          type="button"
          class="iconbtn xbtn"
          class:on={isExpress(dock)}
          use:tooltip={isExpress(dock) ? "Keyboard" : "Emoji"}
          aria-label={isExpress(dock) ? "Back to the keyboard" : "Emoji and GIFs"}
          aria-expanded={isExpress(dock)}
          aria-controls="composer-dock"
          disabled={!ch}
          onpointerdown={(e) => e.preventDefault()}
          onmousedown={(e) => e.preventDefault()}
          onclick={toggleEmojiPicker}
        >
          {#key isExpress(dock)}
            <span class="xbtn-ic"><Icon name={isExpress(dock) ? "keyboard" : "smile"} size={22} /></span>
          {/key}
        </button>
        {#if editingHere}
          <!-- An edit saves; it does not send. Always there, empty or not: an
               emptied edit offers to delete the message (saveEdit). -->
          <button
            type="submit"
            class="sendbtn savebtn"
            aria-label="Save edit"
            onpointerdown={(e) => e.preventDefault()}
            onmousedown={(e) => e.preventDefault()}
          >
            <Icon name="check" size={22} />
          </button>
        {:else if canRecord && !hasDraft}
          <!-- Mic and send share one slot, the way every phone messenger does
               it: nothing to send means the thing you'd want is the mic. A
               slow-mode wait is not "nothing to send" — the draft is right
               there — so it keeps the disabled Send and the countdown beside
               it rather than swapping in a mic that would record into the same
               wait. -->
          <button
            type="button"
            class="iconbtn mic-round"
            use:tooltip
            aria-label="Record a voice message"
            disabled={!ch}
            onclick={startRecording}
          >
            <Icon name="mic" size={22} />
          </button>
        {:else}
          {#if slowLeft > 0}
            <!-- role=img so the label is actually exposed: aria-label on a bare
                 span is prohibited and ignored, and the visible text here is a
                 bare countdown that names nothing on its own. -->
            <span
              class="slow-chip"
              role="img"
              use:tooltip={{ text: `Slow mode — one message per ${slowSecs}s` }}
              aria-label="Slow mode — you can send in {slowLeft} seconds"
            >
              <Icon name="clock" size={11} /> {slowLeft}s
            </span>
          {/if}
          <!-- The tap must not take focus from the text box: a phone drops its
               keyboard the moment the textarea blurs, and the button itself
               unmounts once the draft is empty (the mic takes its place), so
               focus would end on <body>. The press still submits; the caret,
               and the keyboard with it, stay in the box for the next message. -->
          <button
            type="submit"
            class="sendbtn"
            class:ready={canSend}
            class:launch={launching}
            aria-label="Send"
            disabled={!canSend}
            onpointerdown={(e) => e.preventDefault()}
            onmousedown={(e) => e.preventDefault()}
          >
            <Icon name="send" size={22} />
          </button>
        {/if}
      {:else}
        <!-- One calm surface: the + menu at the start (everything you can add
             or do), the text, then emoji and Send. Attach, GIF and the voice
             message moved into + with the rest; the chords and drag-and-drop
             still attach directly. -->
        <Menu label="Add to your message" icon="plus" align="left" up onOpen={loadRecent} onClose={clearRecent}>
          <div class="picker">
            {@render recentRow(true)}
            <div class="pick-prime">
              {#each primaryItems as it, i (it.id)}
                <button
                  type="button"
                  class="menu-item pick-tile hue-{i + 1}"
                  disabled={it.disabled}
                  aria-pressed={it.pressed ?? undefined}
                  title={it.title}
                  onclick={it.run}
                >
                  <span class="pick-well" aria-hidden="true">
                    {#if it.glyph}<span class="pick-glyph">{it.glyph}</span>{:else}<Icon name={it.icon} size={20} />{/if}
                  </span>
                  <span class="pick-lbl">{it.label}</span>
                </button>
              {/each}
            </div>
            <div class="pick-rest">
              {#each restItems as it (it.id)}
                <button
                  type="button"
                  class="menu-item pick-row"
                  disabled={it.disabled}
                  aria-pressed={it.pressed ?? undefined}
                  title={it.title}
                  onclick={it.run}
                >
                  <Icon name={it.icon} size={16} />
                  <span class="pick-row-lbl">{it.label}</span>
                  {#if it.pressed}<span class="add-on"><Icon name="check" size={14} /></span>{/if}
                </button>
              {/each}
            </div>
          </div>
        </Menu>
        {@render draftBox()}
        <!-- One tab stop, not several: ←/→ walk the cluster, Tab leaves it. -->
        <div
          class="icon-cluster"
          role="toolbar"
          aria-label="Composer actions"
          tabindex="-1"
          use:roving
        >
          <!-- Armed seal stays VISIBLE. Folding it into the menu is right while
               it is off — it is a rare control — but once it is armed it is a
               claim being made about the next message you send, and a claim you
               cannot see is a claim you will forget you made. -->
          {#if sealNext}
            <button
              type="button"
              class="iconbtn sealbtn armed"
              use:tooltip={{ text: "Sealing the send time onto this message — click to cancel" }}
              aria-label="Seal timestamp"
              aria-pressed="true"
              onclick={() => { sealNext = false; composerEl?.focus(); }}
            >
              <Icon name="stamp" size={18} />
            </button>
          {/if}
        <!-- The way to the formatting bar, in the box itself: two quiet
             letters, the same "Aa" the New post dialog trails in its field.
             Without it the bar existed only as one row of a menu, and the
             box gave nobody a reason to look there. -->
        <button
          type="button"
          class="iconbtn aabtn"
          class:on={showFmtBar}
          use:tooltip={{ text: `${showFmtBar ? "Hide" : "Show"} the formatting bar (${isMac ? "⌘" : "Ctrl+"}Shift+F)` }}
          aria-label="Formatting bar"
          aria-pressed={showFmtBar}
          disabled={!ch}
          onmousedown={(e) => e.preventDefault()}
          onclick={toggleFmtBar}
        >Aa</button>
        <button
          type="button"
          class="iconbtn"
          use:tooltip={"Emoji"}
          aria-label="Emoji picker"
          disabled={!ch}
          onclick={toggleEmojiPicker}
        >
          <Icon name="smile" size={20} />
        </button>
        {#if slowLeft > 0}
          <!-- role=img so the label is actually exposed: aria-label on a bare
               span is prohibited and ignored, and the visible text is a bare
               countdown that names nothing on its own. -->
          <span
            class="slow-chip"
            role="img"
            use:tooltip={{ text: `Slow mode — one message per ${slowSecs}s` }}
            aria-label="Slow mode — you can send in {slowLeft} seconds"
          >
            <Icon name="clock" size={11} /> {slowLeft}s
          </span>
        {/if}
        <!-- A send button on the desktop too: Enter is the fast path, but it
             must not be the only one. It is a control the size of emoji and
             Aa, not a filled bubble: a faint glyph while there is nothing to
             send, the accent only once there is (text or a staged file), and
             always in the same place, so the row does not shift on the first
             keystroke. It stays disabled while slow mode is counting, because
             "wait" is a state worth drawing. -->
        <button type="submit" class="sendbtn" class:ready={canSend} class:launch={launching} use:tooltip={"Send (Enter)"} aria-label="Send" disabled={!canSend}>
          <Icon name="send" size={20} />
        </button>
        </div>
      {/if}
    </div>
    </div>
  </form>
  {/if}
</div>

{#if mobile}
  <ComposerDock mode={dock} anchor={wrapEl} tall={pickTall} onTall={(v) => (pickTall = v)} cover={(grow) => (embed ? embed.cover(grow === undefined ? {} : { expanded: grow }) : null)} onKbHidden={() => dockEv("kbHidden")}>
    {#snippet attach(m, resting, grip)}
      <AttachPanel
        mode={m}
        actions={addItems}
        view={attachView}
        {resting}
        {grip}
        onGrip={() => (embed?.showing ? embed.cover() : null)}
        busy={picking}
        recent={phoneRecent}
        photos={phonePhotos}
        onEvent={dockEv}
        onRun={runDockAction}
        onPicker={() => (picker ? pickPhotos() : fileInput?.click())}
      />
    {/snippet}
    {#snippet express(m, { strip, cramped })}
      <ExpressPanel
        mode={m}
        {strip}
        {cramped}
        gif={dockGifs}
        onEvent={(ev) => {
          dockEv(ev);
          if (ev === "searchBack" && composerEl && document.activeElement !== composerEl) {
            // The caret comes back to the field, quietly.
            composerEl.focus({ preventScroll: true });
          }
        }}
        onEmoji={(e) => {
          insertEmoji(e);
          dockEv("pick");
        }}
      />
    {/snippet}
  </ComposerDock>
{/if}


<style>
  .card-ask {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2) var(--sp-3);
    padding: var(--sp-2) var(--sp-3);
    margin-bottom: var(--sp-1);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--bg-2);
    color: var(--text);
    font-size: var(--fs-compact);
    line-height: 1.4;
  }
  .card-ask > span:first-child {
    flex: 1 1 16em;
  }
  .ca-btns {
    display: inline-flex;
    gap: var(--sp-2);
    margin-left: auto;
  }
  .ca-yes,
  .ca-no {
    min-height: 30px;
    padding: 4px 12px;
    border-radius: var(--radius-sm);
    font-size: var(--fs-compact);
  }
  .ca-yes {
    background: var(--accent);
    color: var(--accent-fg);
    font-weight: 600;
  }
  .ca-no {
    background: var(--bg-3);
    color: var(--text);
  }
  .wrap-offer {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: 5px var(--sp-3);
    margin-bottom: var(--sp-1);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--bg-2);
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  .wrap-offer span {
    margin-right: auto;
  }
  .wo-yes {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 2px 8px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    color: var(--text);
    font-size: var(--fs-compact);
  }
  .wo-yes kbd {
    padding: 0 4px;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--text-faint);
    font-size: var(--fs-tiny);
  }
  .wo-no {
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    padding: 0;
    background: transparent;
    color: var(--text-faint);
    border-radius: var(--radius-sm);
  }
  .wo-no:hover {
    color: var(--text);
    background: var(--bg-3);
  }
  .eph-banner {
    display: flex;
    align-items: center;
    gap: 7px;
    width: 100%;
    padding: 6px 12px;
    margin-bottom: var(--sp-1);
    font-size: var(--fs-compact);
    color: var(--text-muted);
    background: color-mix(in srgb, var(--accent) 8%, var(--bg-input));
    border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
    border-radius: var(--radius-md);
    text-align: left;
  }
  .eph-banner :global(svg) {
    color: var(--accent-hover);
    flex-shrink: 0;
  }
  .eph-banner strong {
    color: var(--text);
    font-weight: 600;
  }
  .eph-change {
    margin-left: auto;
    color: var(--accent-hover);
    font-weight: 600;
  }
  .eph-banner:hover .eph-change {
    text-decoration: underline;
  }
  /* Touch: the banner is the only route to the disappearing-timer settings, and
     its "change" affordance announced itself with a hover underline no finger
     can produce — so it read as static text. Underline it always, and give the
     row a real target. */
  @media (pointer: coarse) {
    .eph-banner {
      min-height: var(--tap-min);
      font-size: var(--fs-ui);
    }
    .eph-change {
      text-decoration: underline;
    }
  }
  /* Inside the composer's own surface, above the text, with a hairline under
     it: the reply is part of what you are writing, not a banner over it. */
  /* The link chip sits where the reply banner does, in the same hairline
     strip, so the composer does not grow a second kind of bar. */
  .link-chip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    min-height: 34px;
    padding: 0 6px 0 10px;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    border-bottom: 1px solid var(--hairline);
    animation: rb-in 160ms var(--ease-out, ease-out);
  }
  .lc-what {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    overflow: hidden;
    white-space: nowrap;
  }
  .lc-what :global(svg) {
    flex: none;
    color: var(--accent-hover);
  }
  .lc-dom {
    color: var(--text);
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .lc-seg {
    display: inline-flex;
    flex: none;
    padding: 2px;
    gap: 2px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--text) 7%, transparent);
  }
  .lc-opt {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-height: 26px;
    padding: 0 10px;
    border: none;
    border-radius: 999px;
    background: transparent;
    color: var(--text-muted);
    font: inherit;
    font-size: var(--fs-small);
    font-weight: 600;
    cursor: pointer;
  }
  .lc-opt svg {
    fill: none;
    stroke: currentColor;
    stroke-width: 1.4;
    stroke-linecap: round;
  }
  .lc-opt svg rect {
    fill: currentColor;
    fill-opacity: 0.18;
  }
  .lc-opt:hover {
    color: var(--text);
  }
  .lc-opt[aria-pressed="true"] {
    background: var(--bg-elevated, var(--bg));
    color: var(--text);
    box-shadow: 0 1px 2px rgb(0 0 0 / 0.18);
  }
  .lc-opt:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }
  :root[data-motion="reduced"] .link-chip {
    animation: none;
  }
  @media (max-width: 380px) {
    .lc-sub {
      display: none;
    }
  }
  /* The message you are answering, as a card inside the well above the
     text: the same quote line the sent reply will carry, on a spine in the
     quoted person's colour, with room around it so it is a thing you are
     replying TO rather than a header stuck to the field. */
  .reply-banner {
    position: relative; /* anchors the phone-wide cancel overlay and the spine */
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: var(--sp-2);
    min-height: 36px;
    margin: 6px 6px 0;
    padding: 5px 4px 5px 14px;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    background: color-mix(in srgb, var(--text) 4.5%, transparent);
    border-radius: var(--radius-sm);
    border-start-start-radius: 3px;
    border-end-start-radius: 3px;
    animation: rb-in 160ms var(--ease-out, ease-out);
  }
  .reply-banner::before {
    content: "";
    position: absolute;
    inset-block: 5px;
    inset-inline-start: 0;
    width: 3px;
    border-radius: 3px;
    background: color-mix(in srgb, var(--spine, var(--accent)) 80%, transparent);
  }
  :global(:root[data-motion="reduced"]) .reply-banner {
    animation: none;
  }
  @keyframes rb-in {
    from {
      opacity: 0;
      transform: translateY(4px);
    }
  }
  /* The edit's bar: the reply bar's shape, the accent's spine, and a cross
     at full tap size, because it is the only way out on a screen without an
     Escape key. */
  .edit-banner {
    padding-inline-end: 0;
    background: color-mix(in srgb, var(--accent) 8%, transparent);
  }
  .edit-banner .rb-icon,
  .edit-banner .eb-to {
    color: var(--accent);
    font-weight: 600;
  }
  /* The one action while editing, drawn as one: the accent, solid. */
  .sendbtn.savebtn {
    background: var(--accent);
    color: var(--accent-fg);
  }
  @media (max-width: 420px) {
    .edit-banner .eb-to {
      display: inline;
    }
  }
  .eb-quote {
    flex: 0 1 auto;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-faint);
    font-size: var(--fs-small);
  }
  .eb-cancel {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 40px;
    height: 36px;
    margin: -5px 0;
    padding: 0;
    border: none;
    background: transparent;
    color: color-mix(in srgb, var(--text) 80%, transparent);
    border-radius: var(--radius-sm);
  }
  .eb-cancel:active {
    background: color-mix(in srgb, var(--text) 8%, transparent);
  }
  .rb-label {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
    flex: 1;
  }
  /* The verb gives way first on a narrow composer: the face and the name are
     what say which message this is. */
  .rb-to {
    flex-shrink: 0;
    color: var(--text-faint);
    white-space: nowrap;
  }
  .rb-label > :global(.ql) {
    flex: 0 1 auto;
  }
  @media (max-width: 420px) {
    .rb-to {
      display: none;
    }
  }
  .rb-icon {
    display: inline-flex;
    flex-shrink: 0;
    color: var(--accent-hover);
  }
  /* Covers the banner's dead space so the whole strip cancels; the pill sits
     above it (position:relative below) and keeps its own focus ring. */
  .rb-cancel-all {
    position: absolute;
    inset: 0;
    background: transparent;
    border: none;
    border-radius: 0;
    padding: 0;
  }
  .rb-label,
  .reply-banner .mini {
    /* Both are earlier siblings than the overlay, so without a lift the overlay
       paints over them and the pill's own focus/hover would never fire. */
    position: relative;
    z-index: 1;
  }
  /* Fixed height, not min-height: the strip is always in the DOM, so anything
     that grows with its content shifts the whole composer the moment someone
     starts typing. The phone value is the larger --fs-compact plus its padding. */
  /* A reserved strip between the feed and the composer: empty, it keeps its
     24px, so a typing notice never pushes the conversation or covers it. */
  /* It rides over the feed's bottom edge, not in a band of its own: the feed
     runs down to the composer and fades out under this line (app.css
     .edge-fade), and keeps --typing-h of room beneath its last message so at
     rest nothing is under it. */
  .typing-line {
    height: var(--typing-h, 24px);
    margin-top: calc(-1 * var(--typing-h, 24px));
    position: relative;
    z-index: 1;
    pointer-events: none;
    flex: none;
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: var(--fs-small);
    color: var(--text-muted);
    padding: 0 var(--sp-edge);
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  @media (pointer: coarse), (max-width: 768px) {
    .typing-line {
      height: 24px;
      padding-left: var(--sp-edge);
      padding-right: var(--sp-edge);
    }
  }
  .typing-line .typer {
    color: var(--text);
    font-weight: 600;
    font-style: normal;
    /* Truncate the NAME, not the sentence. The line already ellipsed as a
       whole, which on a long display name ate "is typing…" and left a name
       hanging there with no verb after it. */
    display: inline-block;
    max-width: 15ch;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    vertical-align: bottom;
  }
  /* Three staggered bouncing dots ahead of "X is typing…". */
  .t-dots {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    margin-right: 5px;
    vertical-align: middle;
  }
  .t-dots span {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: currentColor;
    animation: t-bounce 1.2s ease-in-out infinite;
  }
  .t-dots span:nth-child(2) {
    animation-delay: var(--dur-standard);
  }
  .t-dots span:nth-child(3) {
    animation-delay: 0.3s;
  }
  @keyframes t-bounce {
    0%,
    55%,
    100% {
      transform: none;
      opacity: 0.35;
    }
    28% {
      transform: translateY(-3px);
      opacity: 1;
    }
  }
  /* The global reduced-motion rule only shortens durations — an infinite loop
     would still churn, so stop the dots entirely and hold a steady frame. */
  :global(:root[data-motion="reduced"]) .t-dots span,
  :global(:root[data-motion="reduced"]) .up-dot {
    animation: none;
    opacity: 0.7;
  }
  .up-dot {
    display: inline-block;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--accent);
    animation: up-pulse 0.9s ease-in-out infinite;
    vertical-align: middle;
  }
  @keyframes up-pulse {
    50% {
      opacity: 0.3;
    }
  }
  .composer-wrap {
    position: relative;
  }
  .suggest-pop {
    position: absolute;
    /* Anchor to the wrap's top edge, not a fixed offset — the mobile input is
       taller than desktop's, and a hardcoded bottom overlapped it. */
    bottom: calc(100% + 6px);
    left: 60px;
    /* OPAQUE. It was a 90% fill leaning entirely on a 12px backdrop blur for
       separation, and the blur is exactly the thing that cannot be relied on
       here: the shipping desktop renders in software, where blur surfaces come
       back corrupt, and in a headless capture the computed backdrop-filter read
       `none` and a poll behind the panel printed "0%" straight through the
       :smirk: row. The ground does the separation now; the blur is a bonus
       where it lands. --bg-elevated rather than --bg-1 finishes that argument:
       --bg-1 is itself translucent in thirty-one of the packs, so "opaque" was
       only true on the default palette. */
    background: var(--bg-elevated, var(--bg-1));
    backdrop-filter: blur(12px);
    -webkit-backdrop-filter: blur(12px);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--sp-1);
    display: flex;
    flex-direction: column;
    min-width: 240px;
    box-shadow: var(--shadow-pop);
    z-index: 50;
    transform-origin: bottom left;
    animation: sg-pop var(--dur-quick) var(--ease-out);
  }
  @keyframes sg-pop {
    from {
      opacity: 0;
      transform: translateY(4px) scale(0.98);
    }
  }
  /* On a phone the popover docks to both edges instead of floating: left:60px
     was measured against the desktop composer's attach button, which the phone
     layout no longer has anywhere near there, and min-width:240px with no
     max-width ran a long member name off the right edge of a 360px screen.
     Rows get the touch floor too — they sit directly above the keyboard, where
     a mis-tap inserts the wrong mention into the message. */
  .composer-wrap.mobile .suggest-pop {
    left: var(--sp-2);
    right: var(--sp-2);
    min-width: 0;
  }
  .composer-wrap.mobile .suggest-item {
    min-height: var(--tap-min);
    padding: 10px 12px;
  }
  .suggest-item {
    display: flex;
    align-items: center;
    background: transparent;
    color: var(--text);
    text-align: left;
    padding: 6px 10px;
    border-radius: var(--radius-sm);
    font-size: var(--fs-ui);
    /* NOT monospace. A person's name set as a code identifier is the wrong
       claim about what it is, and it was applied to the emoji, slash and
       channel rows too — the only one of the four that is genuinely code is
       the slash command's usage line, which keeps it below. */
    gap: 6px;
    /* A long display name used to push the panel past the right edge — nothing
       here wrapped or truncated, and .suggest-pop has a min-width. */
    min-width: 0;
    overflow: hidden;
    white-space: nowrap;
    transition:
      background var(--dur-quick) ease,
      transform var(--dur-quick) ease;
  }
  .suggest-item.sel,
  .suggest-item:hover {
    background: var(--bg-3);
    transform: translateX(2px);
  }
  .suggest-item.sel {
    background: color-mix(in srgb, var(--accent) 12%, var(--bg-3));
    box-shadow: inset 2px 0 0 var(--accent);
  }
  /* ↵ affordance on the selected row only (matches the command palette). */
  .s-enter {
    margin-left: auto;
    padding-left: var(--sp-3);
    font-family: inherit;
    font-size: var(--fs-small);
    color: var(--accent-hover);
    opacity: 0;
    transition: opacity var(--dur-quick) ease;
  }
  .suggest-item.sel .s-enter {
    opacity: 0.9;
  }
  .s-emoji {
    font-size: 16px;
  }
  .s-cemoji {
    width: 18px;
    height: 18px;
    object-fit: contain;
  }
  .s-face {
    display: inline-flex;
    flex: none;
  }
  .s-who {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    unicode-bidi: plaintext;
  }
  .s-slash {
    display: inline-flex;
    color: var(--accent-hover);
    margin-right: 7px;
    opacity: 0.9;
  }
  .suggest-head {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
    padding: 4px 10px 3px;
  }
  .s-cmd {
    font-weight: 600;
    font-family: ui-monospace, monospace;
  }
  /* Description trails the command in the UI font (the command stays mono). */
  .s-desc {
    flex: 1;
    min-width: 0;
    margin-left: 14px;
    font-family:
      system-ui,
      -apple-system,
      sans-serif;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .composer {
    padding: 0 var(--sp-4) var(--sp-4);
  }
  /* Sits in the composer's own well so the column keeps its shape, but reads as
     a label rather than a field: no caret, no focus ring, nothing to click. */
  .reopen {
    margin-left: auto;
    padding: 4px 11px;
    font-size: var(--fs-small);
    font-weight: 600;
  }
  .locked-strip {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    /* One calm line over a hairline, where the composer would be: no box,
       no dashes, the same height so the feed does not jump. */
    margin: 0 var(--sp-4) var(--sp-4);
    padding: var(--sp-3) var(--sp-4);
    border-top: 1px solid var(--hairline);
    color: var(--text-muted);
    font-size: var(--fs-compact);
    text-align: center;
  }
  /* Formatting toolbar: a whisper-quiet row above the input that comes up to
     full strength while the composer is hovered or focused. No transforms, so
     the global reduced-motion duration-zeroing covers it. */
  /* One seamless input shell: toolbar, attach, text, and emoji all live
     INSIDE a single rounded well — no borders between the pieces. */
  .input-shell {
    position: relative;
    background: var(--bg-input);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    transition:
      border-color var(--dur-standard) ease,
      background var(--dur-standard) ease,
      box-shadow var(--dur-standard) ease;
  }
  /* The composer is the default focus target, so a ring would be permanent:
     focus only firms up the edge. */
  .input-shell.active:focus-within {
    border-color: var(--text-faint);
  }
  .as-is-note {
    margin: 2px var(--sp-2) 4px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .attach-tray {
    display: flex;
    gap: var(--sp-2);
    padding: var(--sp-3) var(--sp-3) var(--sp-2);
    border-bottom: 1px solid color-mix(in srgb, var(--border) 45%, transparent);
    /* One row that scrolls sideways: a tray of eight pictures is a strip, not
       a wall that pushes the text box off the screen. */
    overflow-x: auto;
    scrollbar-width: thin;
    /* Several staged files make this row scroll; without containment the flick
       that runs out of tray carries on into the conversation behind it. */
    overscroll-behavior: contain;
  }
  .att-wrap {
    flex: none;
    display: flex;
    flex-direction: column;
    min-width: 0;
    max-width: min(214px, 100%);
    animation: att-stage-in var(--dur-move) var(--ease-out);
  }
  /* A picked file arrives in the tray with a short rise, transform only. */
  @keyframes att-stage-in {
    from {
      opacity: 0;
      transform: translateY(6px) scale(0.97);
    }
  }
  .att-chip {
    position: relative;
    display: flex;
    flex-direction: column;
    border-radius: var(--radius-lg);
    overflow: hidden;
    background: var(--bg-2);
    border: 1px solid var(--border);
    box-shadow: var(--shadow-rest);
  }
  .att-chip.spoilered {
    border-color: color-mix(in srgb, var(--warn-text) 55%, var(--border));
  }
  .att-pic {
    position: relative;
    display: grid;
    place-items: center;
    overflow: hidden;
    background: color-mix(in srgb, var(--bg-0) 70%, black);
  }
  /* Fixed height, free width: a cover-crop showed the middle of every staged
     picture, which is the one thing that cannot tell you whether you picked
     the right file. The row still lines up — every card is the same height —
     and each preview is recognisably its own image. */
  /* The bars beside a narrow picture carry the picture itself, blurred and
     dimmed, so the card reads as one piece instead of a photo on black. */
  .att-pic.fill::before {
    content: "";
    position: absolute;
    inset: -16px;
    background: var(--pic) center / cover;
    filter: blur(14px) saturate(1.2);
    opacity: 0.55;
  }
  .att-chip img {
    position: relative;
    display: block;
    height: 96px;
    width: auto;
    max-width: 212px;
    min-width: 176px;
    object-fit: contain;
  }
  /* The staged preview blurs too, so "spoiler" is a state you can see before
     you send rather than a promise about what the other side will get. */
  .att-chip img.blur {
    filter: blur(10px);
  }
  .att-tag {
    position: absolute;
    left: 50%;
    top: 50%;
    display: inline-flex;
    align-items: center;
    gap: 3px;
    padding: 2px var(--sp-2);
    border-radius: 999px;
    background: rgba(0, 0, 0, 0.62);
    color: #fff;
    font-size: var(--fs-small);
    font-weight: 600;
    transform: translate(-50%, -50%);
    pointer-events: none;
  }
  /* Under the picture: what it is on the left, what can be done on the right. */
  .att-foot {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    min-width: 0;
    padding: var(--sp-2) var(--sp-2) var(--sp-2) 10px;
    border-top: 1px solid var(--hairline);
  }
  .att-meta {
    flex: 1;
    display: flex;
    flex-direction: column;
    min-width: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
    line-height: 1.3;
  }
  .am-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text);
    font-weight: 500;
    unicode-bidi: plaintext;
  }
  .am-num {
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  /* The actions, always drawn: "how do I take this one back off?" is the
     question a staged attachment actually raises, and a keyboard user must
     find every control at full strength. */
  .att-tools {
    flex: none;
    display: flex;
    gap: 2px;
  }
  .att-tool {
    width: 28px;
    height: 28px;
    display: grid;
    place-items: center;
    padding: 0;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
  }
  @media (pointer: fine) {
    .att-tool:hover {
      background: var(--bg-3);
      color: var(--text);
    }
    .att-tool.danger:hover {
      background: color-mix(in srgb, var(--danger) 16%, transparent);
      color: var(--danger-text);
    }
  }
  .att-tool.on {
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .att-open {
    position: absolute;
    inset: 0;
    background: transparent;
    border: none;
    border-radius: 0;
    padding: 0;
  }
  .att-open[aria-expanded="true"] {
    box-shadow: inset 0 0 0 2px var(--accent);
  }
  /* The picture IS the control on touch, so it has to be a target. */
  .composer.mobile .att-chip img {
    height: 104px;
    min-width: 104px;
  }
  .composer.mobile .att-chip.blank {
    width: 104px;
    height: 104px;
  }
  .composer.mobile .att-file {
    min-height: var(--tap-min);
  }
  /* Full-width rows in the edit panel — spoiler and, last and tinted, remove. */
  .att-acts {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-2);
    width: 100%;
  }
  .att-act {
    flex: 1 1 140px;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    min-height: var(--tap-min);
    padding: 0 12px;
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
    background: var(--bg-input);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
  }
  .att-act.on {
    background: var(--accent);
    color: var(--accent-fg);
    border-color: transparent;
  }
  .att-act.danger {
    color: var(--danger-text);
    border-color: color-mix(in srgb, var(--danger) 45%, var(--border));
  }
  .att-edit {
    display: flex;
    align-items: flex-end;
    gap: var(--sp-2);
    flex-wrap: wrap;
    margin: 6px 0 2px;
    padding: var(--sp-2);
    border-radius: var(--radius-md);
    background: var(--bg-3);
  }
  .att-edit.large {
    align-items: center;
  }
  .lf-line {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-muted);
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
  }
  .att-edit label {
    display: flex;
    flex-direction: column;
    gap: 3px;
    flex: 1;
    min-width: min(130px, 100%);
  }
  .att-edit label span {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .att-edit input {
    background: var(--bg-input);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--text);
    font: inherit;
    font-size: var(--fs-compact);
    padding: 5px 7px;
    min-width: 0;
  }
  .att-done {
    padding: 6px 12px;
    border-radius: var(--radius-sm);
    background: var(--accent);
    color: var(--accent-fg);
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  /* The attachment editor is deliberately inline in the composer rather than a
     dialog, so Modal.svelte's 16px/44px touch floor never reached it — and the
     accessibility description is the last field that should be a 27px control
     that makes iOS zoom the page in and never back out. */
  @media (pointer: coarse) {
    .att-edit input {
      font-size: 16px;
      min-height: var(--tap-min);
      padding: 8px 10px;
    }
    .att-done {
      min-height: var(--tap-min);
      padding: 0 20px;
      font-size: var(--fs-ui);
    }
  }
  /* A staged file is a row, not a thumbnail: the card it will become once
     posted, with its controls in a trailing column of their own rather than
     laid over the name. */
  .att-wrap:has(.att-chip.file) {
    max-width: 320px;
    justify-content: flex-end;
  }
  .att-chip.file {
    min-width: 0;
    max-width: 100%;
    flex-direction: row;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-2) var(--sp-2) 10px;
  }
  .att-file {
    display: flex;
    align-items: center;
    gap: 10px;
    flex: 1;
    min-width: 0;
    color: var(--text);
  }
  .af-tile {
    flex: none;
    width: 36px;
    height: 36px;
    display: grid;
    place-items: center;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .af-ring {
    position: relative;
    border-radius: 50%;
    background: color-mix(in srgb, var(--aurora-2) 14%, var(--bg-3));
    color: color-mix(in srgb, var(--aurora-2) 75%, var(--text));
  }
  .af-ring.ready {
    background: color-mix(in srgb, var(--accent) 16%, var(--bg-3));
    color: var(--accent);
  }
  .af-ring svg {
    position: absolute;
    inset: 0;
    transform: rotate(-90deg);
  }
  .af-ring circle {
    fill: none;
    stroke-width: 2.5;
  }
  .af-ring .trk {
    stroke: color-mix(in srgb, var(--aurora-2) 20%, transparent);
  }
  .af-ring .arc {
    stroke: var(--aurora-2);
    stroke-linecap: round;
    stroke-dasharray: calc(var(--p) * 1px) 100px;
    opacity: min(1, var(--p));
    transition: stroke-dasharray 0.4s ease;
  }
  .af-ring.ready .arc {
    stroke: var(--accent);
  }
  /* A staged video shows the poster it will be sent with. */
  .af-tile.af-poster {
    background: var(--pic) center / cover no-repeat;
    color: #fff;
  }
  .af-tile.af-poster :global(svg) {
    filter: drop-shadow(0 1px 2px rgba(0, 0, 0, 0.6));
  }
  /* "Send original": a tiny HD badge, outlined when off and filled when on,
     so the state reads at a glance without a tooltip. */
  .orig-lbl {
    display: inline-grid;
    place-items: center;
    min-width: 22px;
    height: 16px;
    padding: 0 3px;
    border: 1.5px solid currentColor;
    border-radius: 4px;
    font-size: var(--fs-micro);
    font-weight: 800;
    letter-spacing: 0.04em;
    line-height: 1;
  }
  .att-tool.orig.on .orig-lbl,
  .att-act.on .orig-lbl {
    background: var(--accent);
    border-color: var(--accent);
    color: var(--accent-fg);
  }
  .att-act .orig-lbl {
    margin-right: 2px;
  }
  .att-tool.asis {
    width: auto;
    padding: 0 var(--sp-2);
    font-size: var(--fs-small);
    font-weight: 600;
  }
  .att-large .af-sub {
    font-variant-numeric: tabular-nums;
  }
  .af-meta {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }
  .att-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-ui);
    font-weight: 500;
  }
  .af-sub {
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .att-chip.blank {
    width: 132px;
    height: 132px;
    display: grid;
    place-items: center;
  }
  /* Over a picture still being read. */
  .att-shade {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    background: rgba(0, 0, 0, 0.35);
  }
  .att-chip.broken {
    border-color: color-mix(in srgb, var(--danger) 55%, var(--border));
  }
  .att-spin {
    width: 20px;
    height: 20px;
    border: 2px solid color-mix(in srgb, var(--border) 60%, transparent);
    border-top-color: var(--accent);
    border-radius: 50%;
    animation: att-spin 0.7s linear infinite;
  }
  @keyframes att-spin {
    to {
      transform: rotate(360deg);
    }
  }
  /* The trailing controls, as one flex run so the cluster can be one tab
     stop. Same gap and alignment the row had when they were loose children —
     this is a wrapper, not a layout change. */
  .icon-cluster {
    display: flex;
    align-items: flex-end;
    gap: 3px;
  }
  /* One unified rounded bar — the icons live inside it, not beside it. */
  .input-box {
    display: flex;
    align-items: flex-end;
    gap: 2px;
    min-height: 50px;
    background: transparent;
    border: none;
    border-radius: 0;
    /* The panel's 8px inner margin: a lit Send circle kept off the edge. */
    padding: var(--sp-2);
  }
  /* Aa, the formatting bar's switch: two letters at the icons' optical
     weight, lit in the accent's ink while the bar is showing. */
  .aabtn {
    width: auto;
    min-width: 34px;
    padding: 0 var(--sp-1);
    font-size: var(--fs-ui);
    font-weight: 700;
    letter-spacing: 0.01em;
  }
  .aabtn.on {
    color: var(--accent-hover);
  }
  /* The bar arrives as a row of the same surface, fading in where it stands:
     the box grows by the row's height once, and nothing slides. */
  .input-shell > :global(.fmt-bar) {
    animation: fmt-row-in var(--dur-move) var(--ease-out);
  }
  @keyframes fmt-row-in {
    from {
      opacity: 0;
    }
  }
  .sel-pop {
    position: absolute;
    bottom: calc(100% + 4px);
    left: 40px;
    z-index: 20;
  }
  .input-box.recording {
    align-items: center;
    padding: 8px 10px;
  }
  .rec-dot {
    width: 10px;
    height: 10px;
    border-radius: 50%;
    background: var(--danger);
    flex-shrink: 0;
    animation: rec-pulse 1.1s ease-in-out infinite;
  }
  .rec-label {
    flex: none;
    min-width: 0;
    font-size: var(--fs-ui);
    color: var(--text-muted);
    /* Long-pressing a text label raises Android's selection handles and the
       Copy/Share bar over the composer, mid-recording. */
    -webkit-user-select: none;
    user-select: none;
  }
  .rec-clock {
    color: var(--text);
    font-variant-numeric: tabular-nums;
  }
  .rec-cancel:hover :global(svg) {
    color: var(--danger-text);
  }
  /* Live level. The one thing in the recording row that proves the microphone
     is hearing you — the clock keeps perfect time over silence. */
  .rec-meter {
    flex: 1;
    min-width: 40px;
    height: 6px;
    border-radius: 3px;
    overflow: hidden;
    background: var(--bg-3);
  }
  .rec-fill {
    display: block;
    height: 100%;
    border-radius: 3px;
    /* Accent up to the point it would clip, then a warm tip — the same
       vocabulary as the device dialog's meter, so one reads like the other. */
    background: linear-gradient(90deg, var(--accent), var(--accent) 78%, var(--warn));
    /* A meter that follows a live level. It has to keep up with the input
       rather than ease into it, so it is deliberately faster than --dur-quick
       and linear rather than eased. */
    transition: width 60ms linear;
  }
  /* The preview: the recording, before it is anybody else's. */
  .prev-play {
    flex: none;
  }
  .prev-wave {
    display: flex;
    align-items: center;
    gap: 2px;
    flex: 1;
    min-width: 40px;
    height: 24px;
    cursor: pointer;
    /* The pointer handler owns this strip; without it the pane's pan-y
       swallows a horizontal drag before the scrub starts. */
    touch-action: none;
  }
  .prev-bar {
    flex: 1;
    min-width: 2px;
    border-radius: 2px;
    background: color-mix(in srgb, var(--text-faint) 70%, transparent);
  }
  .prev-bar.on {
    background: var(--accent);
  }
  :global(:root[data-motion="reduced"]) .rec-fill {
    transition: none;
  }
  @keyframes rec-pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.35;
    }
  }
  :global(:root[data-motion="reduced"]) .rec-dot {
    animation: none;
  }
  /* (Focus ring moved up to .input-shell — the whole well glows as one.) */
  /* The base-direction indicator. Deliberately small and quiet: it is a mode
     marker, not an action, and it only exists at all while a mode is on.
     `align-self: end` keeps it on the last line of a draft that has grown to
     several, next to where the next character will actually land. */
  .dir-pill {
    flex: none;
    align-self: end;
    margin-bottom: var(--sp-1);
    padding: 1px 5px;
    border: 1px solid var(--line);
    border-radius: var(--radius-sm);
    background: var(--bg-3, transparent);
    color: var(--text-dim);
    font-size: var(--fs-tiny);
    line-height: 1.5;
    font-weight: 600;
    letter-spacing: 0.04em;
    cursor: pointer;
  }
  .dir-pill:hover {
    color: var(--text);
    border-color: var(--text-dim);
  }

  .draft {
    flex: 1;
    min-width: 0;
    resize: none;
    /* hidden, not auto: autosize() switches this on only when the draft really
       exceeds max-height. See the note there. */
    overflow-y: hidden;
    /* Pre-mount default only — autosize() sets the real cap, which on a phone is
       a share of what the keyboard leaves. */
    max-height: 200px;
    height: auto;
    /* Once the draft scrolls, running out of textarea used to hand the flick to
       the message feed: you lose your place in the draft AND in the conversation.
       html/body's overscroll-behavior in app.css doesn't stop inner chaining. */
    overscroll-behavior: contain;
    /* Naked inside the shell: the global textarea "recessed well" styling
       would draw a SECOND border/inset inside the composer. */
    background: transparent !important;
    border: none !important;
    box-shadow: none !important;
    outline: none !important; /* the SHELL carries the focus ring */
    border-radius: 0;
    /* Vertical padding tuned so a single-line draft sits at the same height as
       the 34px icon buttons beside it — no more text baseline floating above the
       controls on an empty/one-line composer. */
    padding: 7px 6px;
    font-family: inherit;
    line-height: 1.4;
    box-sizing: border-box;
    width: auto;
  }
  /* An empty box is one line whatever the placeholder says: "Message
     #brainstorm" wrapped to two lines in the phone's pill and made the bar
     taller than the text it was waiting for. It ends in an ellipsis instead. */
  .draft:placeholder-shown {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .draft::placeholder {
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  /* Where the engine supports it, the box grows to fit its own value and JS is
     left holding only the cap — see AUTOFIT in autosize(). `auto` rather than
     the `hidden` above because the height is no longer a rounded number of ours
     that the content can sit a fraction of a pixel outside of. */
  .draft.autofit {
    field-sizing: content;
    overflow-y: auto;
  }
  .draft:focus {
    border: none;
  }
  /* Bare icon buttons: muted glyphs that brighten on hover, no box. Fixed square
     so every tray control occupies the same footprint regardless of its glyph's
     intrinsic size — the row reads as an even set, not a jumble of sizes. */
  /* The seal reads as OFF by default and unmistakably ON when armed: the icon
     takes the accent, the button gets a soft ring, and it breathes slowly so a
     glance at the composer tells you the next message will be marked. Motion is
     opacity/transform only, and prefers-reduced-motion drops it. */
  .sealbtn {
    position: relative; /* anchors the armed ring below */
  }
  .sealbtn.armed {
    color: var(--accent);
    background: var(--accent-soft);
  }
  .sealbtn.armed::after {
    content: "";
    position: absolute;
    inset: -2px;
    border-radius: inherit;
    border: 1px solid color-mix(in srgb, var(--accent) 55%, transparent);
    /* Armed is a state, so it holds still: the ring used to breathe beside
       the text you were typing. */
    opacity: 0.8;
    pointer-events: none;
  }

  /* The overflow trigger wears the composer's own icon-button clothes rather
     than Menu's default ghost chrome — inside the input well a bordered button
     reads as a separate control sitting on top of the field. */
  .input-box :global(.menu-root) {
    align-self: flex-end;
  }
  .input-box :global(.menu-root > .trigger) {
    width: 34px;
    height: 34px;
    padding: 0;
    background: transparent;
    border: none;
    box-shadow: none;
    color: var(--text-muted);
    border-radius: var(--radius-sm);
  }
  .input-box :global(.menu-root > .trigger:hover) {
    background: transparent;
    color: var(--text);
  }
  .iconbtn {
    display: grid;
    place-items: center;
    width: 34px;
    height: 34px;
    padding: 0;
    flex-shrink: 0;
    background: transparent;
    color: var(--text-muted);
    border-radius: var(--radius-sm);
    align-self: flex-end;
    transition:
      color var(--dur-quick) ease,
      transform var(--dur-quick) ease;
  }
  .iconbtn:hover:not(:disabled) {
    background: transparent;
    color: var(--text);
    transform: scale(1.1);
  }
  .iconbtn:active:not(:disabled) {
    transform: scale(0.92);
  }
  .iconbtn:disabled {
    opacity: 0.4;
  }
  /* app.css already zeroes transition durations under reduced motion; also
     drop the scale so hover doesn't snap the glyph around. */
  :global(:root[data-motion="reduced"]) .iconbtn:hover:not(:disabled),
  :global(:root[data-motion="reduced"]) .iconbtn:active:not(:disabled) {
    transform: none;
  }
  .mini {
    padding: 2px 6px;
    background: transparent;
    color: var(--text-muted);
    display: grid;
    place-items: center;
  }
  .mini:hover {
    background: var(--bg-3);
    color: var(--text);
  }

  /* ---- mobile composer ------------------------------------------------
     ONE row: "+", the text, emoji, and mic-or-send. The old layout put eight
     44px controls in a wrapping tray under the text — 352px of targets in the
     322px a 360px handset leaves, so the emoji button orphaned onto a third
     row, and typing one character dropped the mic and snapped the whole
     composer 44px shorter. Four targets is 132px whatever the width, and the
     fourth slot always holds something (mic OR send), so the height is fixed.
     Everything the row lost is in the "+" sheet, with labels. */
  .composer.mobile {
    /* The gesture-bar inset is only worth reserving when nothing is already
       covering it — subtract whatever the keyboard or the emoji panel occupies
       rather than stacking a dead strip on top of them. */
    /* NO safe-area inset here. The composer sits inside .mshell, which already
       pads its own bottom by the system inset (and by the keyboard), so adding
       it again applied the gesture bar's height TWICE — a dead strip under the
       composer that read as "the bottom is padded weirdly and wastes space".
       One owner per edge: the outermost positioned container. */
    padding: 0 var(--sp-3) var(--sp-2);
  }
  /* Reserve what the software keyboard covers (0 when the platform already
     resized the layout viewport for us) and, while the emoji panel is up, its
     height too — so the composer rides ON TOP of the panel like a keyboard
     accessory bar instead of behind it. Margin rather than transform: this is
     the last child of the chat column, so the feed above it shrinks by the same
     amount and the newest message stays visible. */
  .composer-wrap.mobile {
    margin-bottom: calc(var(--kb-inset, 0px) + var(--ep-h, 0px));
    transition: margin-bottom var(--dur-quick) ease;
  }
  .composer.mobile .input-box {
    flex-wrap: nowrap;
    column-gap: 0;
    /* Tighter than desktop's 3px 8px: every px here comes off the textarea. */
    padding: 2px 4px;
  }
  .composer.mobile .draft {
    flex: 1 1 auto;
    min-width: 0;
    font-size: var(--fs-body);
    padding: 10px 6px;
  }
  /* On touch the fmt bar can't hover-reveal — when toggled on from the sheet,
     show it at full strength and give the buttons real finger targets. */
  /* :global because the bar is FormatBar.svelte's markup now, and a scoped
     selector here cannot reach a child component's element. */
  .composer.mobile :global(.fmt-bar) {
    opacity: 1;
    gap: var(--sp-1);
    padding-bottom: var(--sp-1);
    /* ONE row that scrolls sideways, the way a keyboard's accessory row does.
       It used to wrap, and with ten buttons the "two rows of four" were three
       rows: 150px of bar, which with the keyboard up left about a hundred
       pixels of conversation above the text being formatted. */
    flex-wrap: nowrap;
    overflow-x: auto;
    overscroll-behavior-x: contain;
    scrollbar-width: none;
  }
  .composer.mobile :global(.fmt-bar)::-webkit-scrollbar {
    display: none;
  }
  /* Full finger targets, side by side: a wrong neighbour silently inserts the
     wrong markers into the message. */
  .composer.mobile :global(.fmtbtn) {
    flex: 1 0 var(--tap-min);
    width: auto;
    height: var(--tap-min);
  }
  /* The separators are a desktop grouping cue; at finger size they only push
     the last buttons further out of reach. */
  .composer.mobile :global(.fmt-sep) {
    display: none;
  }
  /* Finger-sized targets; glyphs stay grid-centered so only the tap area grows. */
  .composer.mobile .iconbtn {
    min-width: var(--tap-min);
    min-height: var(--tap-min);
  }
  /* The one control that opens something rather than doing something — tinted
     so the row reads as [more] [text] [emoji] [send] rather than four glyphs. */
  /* The phone bar (prototype phone-channel): a hairline above, a round +,
     the text in a pill, emoji beside it, and mic-or-send in a round button.
     The visible circles are 40px; the hit areas stay at --tap-min. */
  .composer.mobile .input-shell {
    background: transparent;
    border: none;
    border-radius: 0;
  }
  .composer.mobile .input-box {
    align-items: center;
    gap: var(--sp-1);
    min-height: 0;
  }
  .composer.mobile .draft {
    /* Beats the base rule's !important transparent ground: on the phone the
       text sits in its own pill. */
    background: var(--bg-3) !important;
    border-radius: 20px;
    min-height: 40px;
    padding: 9px 14px;
  }
  /* The emoji key: its glyph turns to a keyboard while Express is open, and
     the new glyph arrives with a small turn so the change is noticed. */
  .composer.mobile .xbtn.on {
    color: var(--accent-hover);
  }
  .xbtn-ic {
    display: grid;
    place-items: center;
    animation: xbtn-in 160ms var(--ease-out);
  }
  @keyframes xbtn-in {
    from {
      opacity: 0;
      transform: scale(0.72) rotate(-24deg);
    }
  }
  :global(:root[data-motion="reduced"]) .xbtn-ic {
    animation: xbtn-fade 80ms linear;
  }
  @keyframes xbtn-fade {
    from {
      opacity: 0;
    }
  }
  .morebtn-ic {
    display: grid;
    place-items: center;
    transition: transform var(--dur-move) var(--ease-out);
  }
  .morebtn.open .morebtn-ic {
    transform: rotate(45deg);
  }
  .composer.mobile .morebtn.open {
    color: var(--text);
  }
  .composer.mobile .morebtn,
  .composer.mobile .mic-round {
    color: var(--text-muted);
    /* A 40px disc inside the 44px target: the ground stops at the padding. */
    padding: 2px;
    background: var(--bg-3);
    background-clip: content-box;
    border-radius: 50%;
  }
  /* The same small glyph as emoji, in a full finger target: the ground is a
     36px disc inside the 44px+ hit area, not a button that size. */
  .composer.mobile .sendbtn {
    width: var(--tap-min);
    height: var(--tap-min);
    padding: calc((var(--tap-min) - 36px) / 2);
    background-clip: content-box;
  }
  /* The recording transport is a different child set, and the row rules above
     were written for the composing one: with align-items:flex-end the 44px send
     button and the 10px dot sat on different baselines. */
  .composer.mobile .input-box.recording {
    align-items: center;
    padding: 6px 8px;
  }
  /* The phone banner's cancel pill: keeps its 11px glyph, gains a real target. */
  @media (pointer: coarse) {
    .mini {
      min-width: var(--tap-min);
      min-height: var(--tap-min);
    }
  }
  /* Text where its neighbours are icons: sized down so "GIF" occupies the same
     optical weight as a 20px glyph instead of shouting. Not tokenised — this is
     an optical match to a specific glyph size, not a step on the type scale. */
  .gifbtn {
    font-size: var(--fs-micro);
    font-weight: 800;
    font-family: inherit;
    letter-spacing: 0.02em;
    line-height: 1;
  }
  /* A button whose label is a WORD is a word Android will happily offer to
     select: a long press (or a tap misread as one) raises the blue handles and
     the Copy/Share bar over the composer. */
  .gifbtn,
  .s-enter {
    -webkit-user-select: none;
    user-select: none;
    -webkit-touch-callout: none;
  }
  .slow-chip {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    align-self: center;
    padding: 3px 8px;
    border-radius: 999px;
    background: var(--bg-3);
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  /* The size of the controls beside it (emoji, Aa), and an icon: the accent
     arrives as ink on a soft ground only while there is something to send. */
  .sendbtn {
    display: grid;
    place-items: center;
    width: 34px;
    height: 34px;
    padding: 0; /* beat the global button padding — it un-centers the icon */
    flex-shrink: 0;
    align-self: flex-end;
    border-radius: 50%;
    background: transparent;
    color: var(--text-faint);
    transition:
      background var(--dur-quick) var(--ease-out),
      color var(--dur-quick) var(--ease-out),
      transform var(--dur-quick) var(--ease-lift);
  }
  .sendbtn.ready {
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .sendbtn.ready:hover {
    transform: scale(1.06);
  }
  .sendbtn:active:not(:disabled) {
    transform: scale(0.92);
  }
  /* Nothing to send yet: present, so the row never shifts, but plainly not
     a thing to press — fainter than the live controls beside it. */
  .sendbtn:disabled {
    opacity: 0.55;
  }
  /* On send the plane takes off up-right, then glides back in from the left —
     one quick whoosh, clipped to the round button. */
  .sendbtn {
    overflow: hidden;
  }
  .sendbtn.launch :global(svg) {
    animation: send-launch 0.45s cubic-bezier(0.4, 0, 0.6, 1);
  }
  @keyframes send-launch {
    45% {
      transform: translate(22px, -22px);
      opacity: 0;
    }
    46% {
      transform: translate(-18px, 18px);
      opacity: 0;
    }
    100% {
      transform: none;
      opacity: 1;
    }
  }

  /* ---- the media picker: Recent, the four big ones, then the rest ---- */
  .picker {
    width: 352px;
    max-width: calc(100 * var(--vw) - 32px);
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding: 2px;
  }
  .recent {
    padding: var(--sp-1) var(--sp-3) var(--sp-3);
  }
  .recent.in-menu {
    padding: var(--sp-1) 2px var(--sp-2);
    border-bottom: 1px solid var(--hairline);
    width: 0;
    min-width: 100%;
  }
  .recent-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-2);
    padding: 0 2px var(--sp-2);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text);
  }
  .recent-sub {
    font-weight: 400;
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* The phone's strip: big tiles in one row that scrolls sideways. */
  .recent-strip {
    display: flex;
    gap: var(--sp-2);
    overflow-x: auto;
    overscroll-behavior-x: contain;
    scrollbar-width: none;
    contain: content;
    margin: 0 calc(-1 * var(--sp-3));
    padding: 0 var(--sp-3);
    scroll-snap-type: x proximity;
    scroll-padding: 0 var(--sp-3);
  }
  .recent-strip::-webkit-scrollbar {
    display: none;
  }
  /* The desktop grid: five across, two rows at most, so the newest ten
     pictures read as a contact sheet above the actions. */
  .recent-strip.grid {
    display: grid;
    grid-template-columns: repeat(5, minmax(0, 1fr));
    gap: var(--sp-1);
    margin: 0;
    padding: 0;
    overflow: visible;
  }
  .recent .recent-tile {
    position: relative;
    flex: none;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--sp-1);
    width: 96px;
    height: 96px;
    min-height: 0;
    padding: 0;
    overflow: hidden;
    border: 1px solid var(--hairline);
    border-radius: var(--radius-xl);
    background: var(--bg-2);
    color: var(--text-muted);
    scroll-snap-align: start;
    -webkit-tap-highlight-color: transparent;
    transition: transform var(--dur-quick) var(--ease-out);
  }
  .recent .recent-tile.menu-item {
    width: auto;
    height: auto;
    aspect-ratio: 1;
    border-radius: var(--radius-md);
    padding: 0;
    gap: 2px;
  }
  .recent .recent-tile.pic {
    border-color: transparent;
  }
  .recent .recent-tile:active {
    transform: scale(0.96);
  }
  @media (pointer: fine) {
    .recent .recent-tile.menu-item:hover {
      background: var(--bg-3);
    }
    .recent .recent-tile.pic.menu-item:hover img {
      transform: scale(1.06);
    }
  }
  .recent .recent-tile.menu-item:focus-visible {
    box-shadow: inset 0 0 0 2px var(--accent-hover);
  }
  .recent-tile img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
    transition: transform var(--dur-move) var(--ease-out);
  }
  .recent-ic {
    display: grid;
    place-items: center;
    color: var(--accent-hover);
  }
  .recent-name {
    max-width: 100%;
    padding: 0 6px;
    font-size: var(--fs-micro);
    line-height: 1.15;
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .recent .recent-tile.added {
    box-shadow: inset 0 0 0 2px var(--accent);
  }
  .recent-tile.added img {
    opacity: 0.55;
  }
  .recent-check {
    position: absolute;
    top: 5px;
    right: 5px;
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    border-radius: 50%;
    background: var(--accent);
    color: var(--accent-fg);
  }

  /* The four big ones: a tinted well over a label, each in its own hue of the
     brand light, so the eye finds "picture" or "GIF" by colour as much as by
     word. The wells' ink is the aurora token of the theme in force, which
     clears 3:1 on its own tint in both. */
  .pick-prime {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: var(--sp-1);
    padding: var(--sp-1) 0;
  }
  .picker .pick-tile.menu-item {
    flex-direction: column;
    justify-content: center;
    gap: 6px;
    min-height: 0;
    padding: var(--sp-2) 2px;
    border-radius: var(--radius-lg);
    font-size: var(--fs-small);
    font-weight: 600;
    text-align: center;
  }
  .pick-well {
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    border-radius: var(--radius-lg);
    background: color-mix(in srgb, var(--well) 17%, var(--bg-elevated));
    color: color-mix(in srgb, var(--well) 74%, var(--text));
    transition: transform var(--dur-quick) var(--ease-out);
  }
  .picker .pick-tile.menu-item:active .pick-well {
    transform: scale(0.94);
  }
  .pick-glyph {
    font-size: var(--fs-compact);
    font-weight: 800;
  }
  .pick-lbl {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .hue-1 {
    --well: var(--aurora-1);
  }
  .hue-2 {
    --well: var(--aurora-2);
  }
  .hue-3 {
    --well: var(--aurora-3);
  }
  .hue-4 {
    --well: var(--aurora-spark);
  }
  /* The rest: a quiet two-column list. */
  .pick-rest {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 1px var(--sp-1);
    padding-top: var(--sp-1);
    border-top: 1px solid var(--hairline);
  }
  .picker .pick-row.menu-item {
    gap: var(--sp-2);
    min-height: 34px;
    padding: 0 var(--sp-2);
    min-width: 0;
  }
  .pick-row-lbl {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* A switch in the + menu (seal, formatting) says it is on with a tick at
     the row's end, the menu's own idiom for a toggled item. */
  .add-on {
    margin-left: auto;
    display: inline-flex;
    color: var(--accent-hover);
  }
</style>
