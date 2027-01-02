<script module>
  import { replyState, HIDDEN_QUOTE } from "./lib/hidden.js";
  import { draftDir, cursive } from "./lib/bidi.js";
  import { canRevealDeleted as revealOffered, notKept, NOT_KEPT } from "./lib/reveal.js";
  // Holding Shift over the feed swaps Edit, Pin and Delete into the hover
  // toolbar. One listener for the whole app, written to the root as an
  // attribute so every row's bar answers from CSS — hundreds of rows each
  // listening for a modifier key would be hundreds of listeners for one bit.
  if (typeof window !== "undefined" && !window.__msgShiftWired) {
    window.__msgShiftWired = true;
    const set = (e) => document.documentElement.toggleAttribute("data-shift-held", !!e.shiftKey);
    window.addEventListener("keydown", set, true);
    window.addEventListener("keyup", set, true);
    window.addEventListener("blur", () => document.documentElement.removeAttribute("data-shift-held"));
  }

  // Which mounted bodies are long enough to fold, decided for all of them at
  // once and before the frame paints (see foldLong). Every read first, then
  // every write, so a window of forty new rows is one layout, not forty.
  const foldChecks = new Set();
  let foldQueued = false;
  function runFoldChecks() {
    foldQueued = false;
    const checks = [...foldChecks];
    foldChecks.clear();
    const verdicts = checks.map((c) => c.read());
    checks.forEach((c, i) => c.write(verdicts[i]));
  }
  function queueFoldCheck(c) {
    foldChecks.add(c);
    if (!foldQueued) {
      foldQueued = true;
      queueMicrotask(runFoldChecks);
    }
  }
</script>

<script>
  // One message row. `compact` renders the grouped continuation form (no
  // avatar/header, hover timestamp). The action bar is keyboard-reachable
  // (focus-within) with labelled icon buttons.
  import BotBadge from "./BotBadge.svelte";
  import ArchiveCard from "./ArchiveCard.svelte";
  import { archiveFace as archiveFaceOf } from "./lib/state.svelte.js";
  import { rowSentence, sentenceText, timeLabel, whenText } from "./lib/provenance.js";
  import {
    isMirrored,
    isUnattributed,
    offersReactions,
    personaCard,
    originalTime,
    UNATTRIBUTED_LABEL,
    UNATTRIBUTED_TIP,
  } from "./lib/mirror.js";
  import Icon from "./Icon.svelte";
  import EditHistory from "./EditHistory.svelte";
  import { showUnsignedMark, UNSIGNED_TIP, UNSIGNED_LABEL } from "./lib/unsigned.js";
  const UNPROTECTED_TIP =
    "Sent in the clear in a channel bots are kept out of, so every bot in this guild could read it. The sender's app is older, or had not yet heard the owner's bot rule.";
  import { applyFormat as formatField, chordFor } from "./lib/mdformat.js";
  import { uneditableReason } from "./lib/tokenbody.js";
  import EmojiPicker from "./EmojiPicker.svelte";
  import Avatar from "./Avatar.svelte";
  import QuoteLine from "./QuoteLine.svelte";
  import ForwardCard from "./ForwardCard.svelte";
  import { parseForward } from "./lib/forward.js";
  import Attachment from "./Attachment.svelte";
  import FileAttachment from "./FileAttachment.svelte";
  import VoiceMessage from "./VoiceMessage.svelte";
  import VideoAttachment from "./VideoAttachment.svelte";
  import AudioAttachment from "./AudioAttachment.svelte";
  import { isVoiceClip } from "./lib/voicemsg.js";
  import PollView from "./PollView.svelte";
  import AnnouncementView from "./AnnouncementView.svelte";
  import { parsePoll } from "./lib/polls.js";
  import { parseAnnounce } from "./lib/announce.js";
  import { parseEventToken } from "./lib/eventtoken.js";
  import EmbedView from "./EmbedView.svelte";
  import DoodleView from "./DoodleView.svelte";
  import { parseDoodle, stripDoodle } from "./lib/doodle.js";
  import SoundChip from "./SoundChip.svelte";
  import { parseSound, soundPayload, stripSound } from "./lib/sfxrecipe.js";
  import GameCard from "./GameCard.svelte";
  import EventPost from "./EventPost.svelte";
  import { gameAt, stripGame } from "./lib/games.js";
  import { parseEmbed, stripEmbedToken } from "./lib/richembed.js";
  import { ephemeralExpiry, stripEphemeral } from "./lib/ephemeral.svelte.js";
  import { fxEffect, stripFx, takeFx, playFx } from "./lib/fxtoken.js";
  import { plainSnippet } from "./lib/snippet.js";
  import { radialBurst } from "./lib/burst.js";
  import { playTick } from "./lib/sounds.js";
  import { saved, isSaved, toggleSaved, refreshSaved } from "./lib/saved.svelte.js";
  import ReceiptTick from "./ReceiptTick.svelte";
  import { sealedAt, stripTimestamp, sealShort, sealFull, sealAgo, shortWhen } from "./lib/timestamp.js";
  import YouTubeEmbed from "./YouTubeEmbed.svelte";
  import InstagramEmbed from "./InstagramEmbed.svelte";
  import LinkPreview from "./LinkPreview.svelte";
  import { untrack, tick, flushSync } from "svelte";
  import { renderMarkdown, emojiOnly, animatedEmojiSrc, twemojiCode, emojiBudget } from "./lib/markdown.js";
  import PanelCard from "./PanelCard.svelte";
  import { isPanelAnchor, PANEL_MARKER } from "./lib/panels.js";
  import { markInHtml } from "./lib/alertwords.js";
  import { animateInView, animateOnHover } from "./lib/anemoji.js";
  import { highlightCode } from "./lib/highlight.js";
  import {
    parseAttachTokens,
    parseFileTokens,
    stripAttachTokens,
    previewText,
    copyImageToClipboard,
    saveImageSrc,
  } from "./lib/attachments.js";
  import { stripFallback } from "./lib/largefile.js";
  import LargeFileCard from "./LargeFileCard.svelte";
  import { knownRecipe } from "./lib/memerecipe.js";
  import { extractLinks, youtubeID, instagramPost } from "./lib/embeds.js";
  import { stripLinkEmbed } from "./lib/linkembed.js";
  import { cardFor, restForDisplay, cardEditSeed, cardEditSave, leadEmbed } from "./lib/linkcard.js";
  import { linkDomain } from "./lib/regdomain.js";
  import {
    S,
    memberByFpr,
    nameColorFor,
    nameFor,
    faceFor,
    customEmojiMap,
    mentionNames as sharedMentionNames,
    react,
    deleteMsg,
    hideMsg,
    saveEdit,
    jumpToMessage,
    flash,
    openProfilePopover,
    scheduleCloseProfilePopover,
    openContextMenu,
    markUnread,
    activeGuild,
    activeChannel,
    fmtClock,
    jumpToChannel,
    refreshGuilds,
    mentionRefs,
    clockOpts,
    isMentionOfSelf,
    alertWordIn,
    keySurface,
    focusComposer,
    tintFor,
    appLocale,
  } from "./lib/state.svelte.js";
  import NameMark from "./NameMark.svelte";
  import { clampToBytes, TITLE_MAX_BYTES } from "./lib/postdraft.js";
  import { humanError } from "./lib/errors.js";
  import { focusOnMount } from "./lib/focus.js";
  import { api } from "./lib/api.js";
  import { tooltip } from "./lib/tooltip.js";
  import { rectOf, viewport } from "./lib/place.js";
  import { addReminder } from "./lib/scheduled.svelte.js";
  import { longpress, haptic } from "./lib/touch.js";
  import { holdKeyboard, keepInView } from "./lib/kbfocus.js";
  import { PERM, has } from "./lib/perms.js";
  import {
    recentEmoji,
    pushRecentEmoji,
    replaceShortcodes,
    activeShortcode,
    searchEmoji,
  } from "./lib/emoji.js";
  import { reducedMotion } from "./lib/motion.js";
  import { reactionImage } from "./lib/customemoji.js";
  import { reactionName, labelAddsToCode, reactorNames, reactorOrder, summarise, othersText, reactionAria, sentenceCase, withTally } from "./lib/reactors.js";
  import { emojiTable } from "./lib/emojifull.svelte.js";

  // `entering` is set by MessageList for the newest appended message only, so
  // it fades/slides in once — history rows never animate.
  //
  // `tabbable` is the feed's single roving tab stop: exactly one row in the list
  // carries it, so Tab enters the thread once instead of walking through every
  // link, avatar and reaction pill of every row. ↑/↓ move it — the handler lives
  // in MessageList, which is the only thing that knows the row order.
  let {
    m,
    compact = false,
    emote = false,
    replyRef = null,
    entering = false,
    tabbable = false,
    // Threads started from this message ([{id, name}]), found by MessageList.
    threads = null,
  } = $props();

  // Moderators (Manage Messages) can delete anyone's message. A DM has no
  // moderators: each side deletes only its own messages there.
  const canDeleteOthers = $derived(
    activeGuild()?.kind !== "dm" && has(activeGuild()?.myPerms || 0, PERM.MANAGE_MESSAGES),
  );
  // ...and the same bit pins, because the pinned strip is one shared list every
  // member of the guild reads. A DM or a meeting has no roles in it, so both
  // sides of one may pin there; the backend draws the line the same way.
  // Delivery / read ticks go under our own messages in a DM or group DM only;
  // the backend sends receipts nowhere else (internal/app/receipts.go).
  const ownInDM = $derived(
    activeGuild()?.kind === "dm" && !!m.sender && m.sender === S.identity.fingerprint && !m.kind,
  );
  const canPin = $derived(!!activeGuild()?.kind || canDeleteOthers);

  // Touch device? Drives which gesture owns the context menu (see the .msg div).
  const coarse = window.matchMedia?.("(pointer: coarse)")?.matches ?? false;
  // animateOnHover binds pointerover/pointerout, which under a finger means an
  // animated reaction plays for exactly the length of the tap — and that same
  // tap re-renders the pill, so it is never actually seen. On touch, drive the
  // pills off the viewport instead: they animate once when scrolled to.
  const reactionAnim = coarse ? animateInView : animateOnHover;
  const reduceMotion = reducedMotion();
  // The reactions this row was drawn with. Only a pill that arrives while the
  // row is on screen pops in, and only a count that changes ticks: the feed is
  // virtualised, so a row scrolled back into view is drawn afresh, and every
  // pill on it used to pop as you read past.
  const drawnWith = untrack(() => new Map(withTally(m.reactions, m.mirror?.tally).map(([e, f, n]) => [e, f.length + n])));
  // Members' reactions, and on a mirrored row the counts on Discord beside
  // them under one pill per emoji.
  const rx = $derived(withTally(m.reactions, m.mirror?.tally));

  // Who reacted, in full: long-press a pill on a phone, right-click (or the
  // context-menu key) on one at a desk, or the hover card's "N others". The
  // sheet leads with the emoji itself, large, and its name — the question a
  // reaction raises is as often "what IS that" as "who" — then one row per
  // person, with their face.
  function whoReacted(emoji, fprs) {
    return (e) => {
      const nm = nameOfReaction(emoji);
      const self = S.identity.fingerprint;
      const order = reactorOrder(fprs, self, (f) => nameFor(f));
      openContextMenu(
        e,
        order.map((f) => ({
          label: f === self ? `${nameFor(f)} (you)` : nameFor(f),
          avatar: faceFor(f),
          onClick: () => {},
        })),
        {
          title: "Reactions",
          hero: {
            char: emoji.startsWith(":") ? "" : emoji,
            img: reactionImage(cemoji, emoji),
            code: nm.code,
            label: nm.custom ? "Custom emoji" : labelAddsToCode(nm) ? sentenceCase(nm.label) : "",
            count: fprs.length,
          },
        },
      );
    };
  }
  // A reaction's name improves when the full Unicode table lands ("thumbsup"
  // becomes "thumbs up"); reading emojiTable() re-renders the pill then.
  function nameOfReaction(emoji) {
    emojiTable();
    return reactionName(emoji);
  }
  // A keyboard click has no pointer position; anchor the menu to the control.
  function atControl(ev) {
    const r = ev.currentTarget.getBoundingClientRect();
    return { clientX: r.left, clientY: r.bottom + 4, currentTarget: ev.currentTarget, preventDefault() {}, stopPropagation() {} };
  }

  // Svelte delegates touchstart at the root, so an ontouchstart attribute
  // would run AFTER the .msg longpress action's native listener — too late to
  // stop it. A native listener on the pill stops the bubble before .msg arms,
  // so a pill long-press opens only the who-reacted sheet, never both.
  function stopTouch(node) {
    const h = (ev) => ev.stopPropagation();
    node.addEventListener("touchstart", h, { passive: true });
    return { destroy: () => node.removeEventListener("touchstart", h) };
  }

  // Quick-reaction bar: the viewer's recently-used emoji padded with a
  // default set, capped at 5. Computed once per row (fresh rows pick up new
  // recents; recents only ever hold unicode chars).
  // Keep the hover bar minimal: three quick reactions (your
  // recents first) — the smile button opens the full picker for everything else.
  const DEFAULT_QUICK = ["👍", "❤️", "😂"];
  const quickEmojis = [...new Set([...recentEmoji(), ...DEFAULT_QUICK])].slice(0, 3);
  // The phone sheet has a full-width row to spend, so it offers twice the
  // choice: recents first, then enough well-worn defaults to fill six slots —
  // plus the "+" that ContextMenu renders for the whole picker.
  const SHEET_QUICK = ["👍", "❤️", "😂", "😮", "😢", "🔥"];
  const sheetEmojis = [...new Set([...recentEmoji(), ...SHEET_QUICK])].slice(0, 6);

  // The emoji the user just tapped bounces briefly (quick bar + pills share
  // this, keyed by emoji char).
  let bounced = $state(null);
  let bounceTimer;
  // A brought-over row offers no reaction of its own (mirror.js).
  const reactable = $derived(offersReactions(m));

  function reactWithBounce(emoji, e) {
    if (!reactable) return;
    // Reacting is a broadcast: everyone in the channel sees it. Mid-scroll on a
    // phone the 450ms bounce is easy to miss, and a reader who misses it taps
    // again and silently un-reacts. A tick of vibration confirms it landed.
    haptic("light");
    clearTimeout(bounceTimer);
    bounced = null; // restart the CSS animation on rapid re-clicks
    requestAnimationFrame(() => {
      bounced = emoji;
      bounceTimer = setTimeout(() => (bounced = null), 500);
    });
    // ADDING a reaction earns a little burst of the emoji itself out of the
    // control you tapped; un-reacting is a retraction and stays quiet. Custom
    // emoji (":name:") have no glyph to throw — the bounce carries those.
    const adding = !(m.reactions?.[emoji] || []).includes(S.identity.fingerprint);
    // A reaction is the smallest thing anybody sends and it had no sound at
    // all. Thirty milliseconds of edge — the sound a switch makes — on both
    // directions, because taking one back is a decision too.
    playTick();
    const at = e?.currentTarget?.getBoundingClientRect?.();
    if (adding && at && !emoji.startsWith(":")) {
      radialBurst(at.left + at.width / 2, at.top + at.height / 2, {
        glyphs: [emoji],
        n: 6,
        size: [11, 16],
        seed: m.id + emoji,
      });
    }
    if (!emoji.startsWith(":")) pushRecentEmoji(emoji); // unicode only (custom emoji are guild-scoped)
    react(m, emoji);
  }

  const mem = $derived(memberByFpr(m.sender));
  // Someone who has left the guild (MIGRATION-DISCORD 2.18, spike S5): their
  // rows stay, under their name in quiet ink. Only in a guild whose roster
  // is loaded, so a roster still on its way does not dim everybody.
  const gone = $derived(
    !mem && m.kind === "" && !!m.sender && !!activeGuild() && activeGuild().kind !== "dm" && S.members.length > 0 && !isMirrored(m) && !isUnattributed(m),
  );
  const cemoji = $derived(customEmojiMap());
  // Names are ink. A role's colour is an Appearance choice ("Colour names by
  // role", off by default), and nameColorFor already mixes it toward the ink
  // until it clears 4.5:1 on the canvas of whichever theme is on.
  const inkFor = (f) => (S.prefs.roleNameColors ? nameColorFor(f) : "");
  // One avatar size per density rung (compact draws none: its CSS hides the
  // column), and the phone's own size, so the gutter of a grouped row lines up
  // with the face above it at every rung.
  // A very long message folds to twenty lines behind "Show more": past thirty
  // lines one message is a wall the reader scrolls through to reach the next
  // one. Measured after layout, so it is the RENDERED length (wrapping, code)
  // that counts, not the number of newlines.
  let longBody = $state(false);
  let expanded = $state(false);
  //
  // Decided before the row's first paint, not on the frame after it. The row
  // used to be drawn once at full length and folded a frame later, so every
  // long message the feed mounted (and the window mounts them all the time
  // while you scroll up) stood hundreds of pixels taller for one frame. The
  // window measured that height, the browser's scroll anchoring moved the
  // conversation to make room for it, and the next frame took it all back:
  // scrolling up through a channel jumped by a long message's height at a
  // time and skipped the rows in between.
  function foldLong(node) {
    const check = {
      // A row unmounted before the check ran has nothing to decide.
      read: () => (node.isConnected ? node.scrollHeight > (parseFloat(getComputedStyle(node).lineHeight) || 24) * 30 : null),
      write: (v) => {
        if (v !== null) longBody = v;
      },
    };
    queueFoldCheck(check);
    return { update: () => queueFoldCheck(check) };
  }
  const avSize = $derived(S.isMobile ? 34 : S.prefs.density === "comfortable" ? 40 : 36);

  const jumbo = $derived(!!bodyText && emojiOnly(bodyText));
  // "" when there's no animation for this emoji, which is the signal to fall
  // back to the plain character the pill has always shown. The manifest is
  // loaded once at boot (main.js), so this is a plain lookup — deliberately NOT
  // reactive: anything that flips after mount re-renders the body and re-fetches
  // every image in it.
  const animFor = (e) => animatedEmojiSrc(e);
  // Highlight every member's @name; the viewer's own name gets the self style.
  // Shared and identity-stable (see mentionNames in state): built here per row,
  // it was a new array on every presence flap and re-rendered every body.
  const mentionNames = $derived(sharedMentionNames());
  // @role and #channel, resolved against the guild on screen.
  const refs = $derived(mentionRefs());
  // A message addressed to you gets the whole row, not just the pill inside it.
  // Scrolling past your own name in a busy channel is the failure this fixes,
  // and a highlighted pill three words into a paragraph is easy to miss when
  // the eye is moving. Deliberately the same predicate the notification uses,
  // so what pinged you and what is tinted can never disagree.
  const mentionsMe = $derived(!m.deleted && isMentionOfSelf(m));
  // An alert word gets the same treatment through a different door, and wears a
  // different colour for it. A mention is somebody aiming a message at you; an
  // alert word is you having asked to be told. Both are worth a tinted row and
  // they are not the same event, so the row must not claim they are.
  const alertHit = $derived(m.deleted ? "" : alertWordIn(m));

  // The row is tinted for an alert word; the word itself was drawn like every
  // other word on it, so the reason you are looking at the row was the one thing
  // the row did not point at. Search already marks its terms, and this is the
  // same <mark>, keyed on the hit the row has already computed. Applied to the
  // RENDERED html rather than the source, because the source is markdown and an
  // alert word can be split across emphasis markers.
  // Above a card, the words as the feed shows them: the card's own URL is
  // dropped where it ends them and printed short, as its domain, elsewhere
  // (lib/linkcard.js restForDisplay). Copy and edit keep the words as sent.
  // An Instagram player stands for its link the same way: a message that was
  // only the link is only the player, and a link ending the words goes.
  const shownText = $derived(
    card
      ? restForDisplay(bodyText, card.url)
      : embed?.kind === "ig" && !embed.above
        ? bodyText.trim() === embed.url
          ? ""
          : restForDisplay(bodyText, embed.url)
        : bodyText,
  );
  const bodyDrawn = $derived.by(() => {
    // One budget of custom emoji pictures for the whole row (lib/markdown.js
    // emojiBudget): the body draws on it first, and the card under it
    // (EmbedView) has what is left.
    const budget = emojiBudget();
    // The author's own direction for the whole message (m.dir) wins over the
    // per-line one (lib/bidi.js).
    const html = renderMarkdown(shownText, mentionNames, cemoji, refs, { cardUrl: card?.url || "", lineDir: !m.dir, emojiBudget: budget });
    return { html: alertHit ? markInHtml(html, alertHit) : html, emojiLeft: budget.left };
  });
  const bodyHtml = $derived(bodyDrawn.html);

  // @mentions open a floating profile card — on hover (with intent delay) and
  // immediately on click.
  function mentionMember(target) {
    const el = target.closest?.(".mention");
    if (!el) return null;
    const m = S.members.find((mm) => mm.name === el.dataset.mention);
    return m ? { el, fpr: m.fingerprint } : null;
  }
  // Reveal a focused spoiler with Enter/Space (it's role=button tabindex=0).
  function onBodyKeydown(e) {
    if (e.key !== "Enter" && e.key !== " ") return;
    const link = e.target.closest?.(".msg-link");
    if (link) {
      e.preventDefault();
      jumpToMessage(link.dataset.jumpChannel, link.dataset.jumpMsg);
      return;
    }
    const spoiler = e.target.closest?.(".spoiler");
    if (spoiler && !spoiler.classList.contains("revealed")) {
      e.preventDefault();
      spoiler.classList.add("revealed");
    }
  }

  function onBodyClick(e) {
    // Reveal a spoiler on click (first click only).
    const spoiler = e.target.closest?.(".spoiler");
    if (spoiler && !spoiler.classList.contains("revealed")) {
      e.preventDefault();
      spoiler.classList.add("revealed");
      return;
    }
    // A message link goes to the message, wherever and however far back.
    const link = e.target.closest?.(".msg-link");
    if (link) {
      e.preventDefault();
      jumpToMessage(link.dataset.jumpChannel, link.dataset.jumpMsg);
      return;
    }
    // A #channel goes where it points. It carries the id, not the name, so a
    // renamed channel still resolves; one that's since been deleted just does
    // nothing rather than throwing you somewhere arbitrary.
    const ch = e.target.closest?.(".mention-channel")?.dataset.channel;
    if (ch) {
      e.preventDefault();
      jumpToChannel(ch);
      return;
    }
    const hit = mentionMember(e.target);
    if (hit) {
      e.preventDefault();
      openProfilePopover(hit.fpr, hit.el);
    }
  }
  function onBodyOver(e) {
    const hit = mentionMember(e.target);
    if (hit) openProfilePopover(hit.fpr, hit.el, { delay: 320 });
  }
  function onBodyOut(e) {
    if (mentionMember(e.target)) scheduleCloseProfilePopover();
  }
  // A forward (lib/forward.js): its token is drawn as the card around the
  // content, and everything below reads the content without it.
  // A panel anchor draws as its card (docs/CHANNEL-PANELS.md §14). If the
  // core says the row is not a panel (a bot's, an unverified one, an owner
  // no longer in the guild), it falls back to the text it is.
  const panelAnchor = $derived(isPanelAnchor(m));
  let panelGone = $state(false);
  const panelTitle = $derived(
    panelAnchor ? (m.content.slice(0, -PANEL_MARKER.length).trim().replace(/^Panel:\s*/, "").split(/\.\s/)[0] || "Panel") : "",
  );
  const fwd = $derived(m.deleted ? null : parseForward(m.content));
  const mc = $derived(fwd ? fwd.rest : m.content);
  const mv = $derived(fwd ? { ...m, content: fwd.rest } : m);
  const poll = $derived(m.deleted ? null : parsePoll(mc));
  const announce = $derived(m.deleted ? null : parseAnnounce(mc));
  const eventTok = $derived(m.deleted ? null : parseEventToken(mc));
  // The announcement speaks for the guild it was published in, which is the one
  // this channel belongs to — not a remote guild, so the local guild is it.
  const announceGuild = $derived(announce ? activeGuild() : null);
  const richEmbed = $derived(m.deleted ? null : parseEmbed(mc));
  // A link card the sender's device built and sent inside the message
  // (lib/linkcard.js), drawn only on a row whose signature was checked.
  // Everything below reads the body WITHOUT the card's lines: its picture is
  // the card's, not one of the message's attachments, and its masked link is
  // the card's face, not a line of text. A message that was only the link is
  // only the card.
  const card = $derived(cardFor(mv));
  // A video link the sender put above the words without a card: its line is
  // the player's, drawn over the words (lib/linkcard.js placeLinkFirst).
  const lead = $derived(card || m.deleted || (m.kind || "") !== "" ? null : leadEmbed(mc));
  const content = $derived(card ? card.rest : lead ? lead.rest : mc);
  const atts = $derived(m.deleted ? [] : parseAttachTokens(content));
  const files = $derived(m.deleted ? [] : parseFileTokens(content));
  // Two or more attachments in one message: an album, drawn with its
  // caption under it.
  const album = $derived(atts.length + files.length > 1);
  // A doodle: strokes, not an image (lib/doodle.js). null means either "there
  // is no doodle here" or "there is one and this client refuses to draw it" —
  // over a bound, from a version we do not know, or simply corrupt. The two
  // cases render the same, which is the whole point of failing closed.
  const doodle = $derived(m.deleted ? null : parseDoodle(mc));
  // A sound somebody built: the recipe itself, not a reference to one. null
  // again means "no sound here" and "a sound this client refuses to play" —
  // out of range, from a version we do not know, or corrupt.
  const sound = $derived(m.deleted ? null : parseSound(mc));
  // A game move. What this ROW draws depends on the fold over the whole
  // channel, not on the token alone: the newest message that actually moved the
  // game carries the live board, everything else is a one-line aside — which is
  // how a rejected proposal renders as "invalid move" without dragging the
  // board down the feed behind it.
  const gameRow = $derived(m.deleted ? null : gameAt(S.messages, m));
  // A proposal the fold REFUSED, or a move whose opening message is not loaded.
  // Everything the fold accepted is folded into the card and MessageList drops
  // the row entirely — a game costs one card, not one row per turn. What is
  // left here is the honest exception: a move that changed nothing still has to
  // say so somewhere, so it borrows the grouped-continuation presentation — no
  // portrait, no header, a hover timestamp in the gutter and the sender's name
  // inside the line.
  const gameAside = $derived(gameRow?.kind === "note" || gameRow?.kind === "orphan");
  const bodyText = $derived.by(() => {
    // A large file's old-peer line (lib/largefile.js) goes with its token.
    let c = atts.length || files.length ? stripAttachTokens(stripFallback(content)) : content;
    if (richEmbed) c = stripEmbedToken(c);
    // Stripped unconditionally, NOT gated on `doodle` being non-null. A doodle
    // this client refused must leave nothing behind: gating the strip on a
    // successful parse is how a rejected token ends up printing several
    // hundred characters of base64 into the message body.
    return stripGame(stripSound(stripDoodle(stripFx(stripTimestamp(stripEphemeral(stripLinkEmbed(c)))))));
  });

  // Send effects ([fx](concord://fx/v1/…)): the burst plays once, as the row
  // of a message that just arrived live mounts (lib/fxtoken.js arms it), over
  // the whole screen and out of the emoji. Deleted rows keep their words
  // private AND their fireworks.
  // What leaves the app when somebody copies this row, quotes it into a thread,
  // or files it as a reminder. `bodyText` strips the tokens that draw their own
  // card BELOW the text, but a poll, an announcement or an event IS the token —
  // so for those `bodyText` is the wire form, and "Copy text" handed over four
  // hundred characters of base64. The readable form is the one the inbox, the
  // reply strip and search already print.
  const copyText = $derived.by(() => {
    // A message that is only a card copies as what it says and where it goes.
    if (card && !bodyText.trim()) return `${card.title}\n${card.url}`;
    const t = bodyText.trim();
    return !t || t.includes("concord://") ? plainSnippet(mc) : t;
  });

  const fxName = $derived(m.deleted ? "" : fxEffect(mc));
  function fxOnView(node) {
    if (!fxName || !takeFx(m.id)) return;
    // One frame for the row to lay out, then ONE measurement: the emoji (or
    // the body's first line, for "/hearts happy birthday"). The effect is
    // drawn in its own overlay from there on and never reads layout again.
    // Not the row's own box: a .msg row measures as a degenerate sliver (its
    // children overflow-paint the real content); the body's box is true.
    const raf = requestAnimationFrame(() => {
      const anchor = node.querySelector(".body img.emoji, .body img.cemoji") || node.querySelector(".body");
      const r = anchor?.getBoundingClientRect();
      // A row that drew off screen (the reader is up in history) celebrates
      // nothing: the moment has passed by the time they get there.
      if (!r || r.height <= 0 || r.bottom < 0 || r.top > window.innerHeight) return;
      const big = anchor.tagName === "IMG";
      playFx(fxName, m.id, { x: big ? r.left + r.width / 2 : r.left + 12, y: big ? r.top + r.height / 2 : r.top + 10 });
    });
    return {
      destroy() {
        cancelAnimationFrame(raf);
      },
    };
  }
  // Swipe-to-reply: a short leftward drag on the row slides it out (capped) and
  // arms a reply that commits on release — the messenger-standard shortcut past
  // long-press → sheet → Reply. Touch only. MobileShell's drawer gesture claims
  // mostly-horizontal touches over the whole chat pane; rows advertise
  // data-swipe-reply so its claim step stands down for LEFTWARD drags that
  // start here (see its onTouchMove). If our own threshold is never met the row
  // just snaps back — the shell never gets the drag handed back mid-stream;
  // losing that one drag is far cheaper than a handoff protocol.
  const SWIPE_CAP = 64; // px the row travels, tops
  const SWIPE_COMMIT = 40; // px past which release replies
  function swipeReply(node) {
    if (!coarse) return;
    node.dataset.swipeReply = ""; // the flag MobileShell's claim defers to
    let sx = 0;
    let sy = 0;
    let tracking = false;
    let claimed = false;
    let buzzed = false;
    let dx = 0;

    // Transform-only (no layout work mid-drag), and skipped entirely under
    // reduced motion — the gesture still commits, there is just no slide (and
    // the hint stays clipped off-screen, so the haptic is the feedback there).
    function visual(x) {
      if (reduceMotion) return;
      node.style.transform = x ? `translateX(${x}px)` : "";
      node.style.setProperty("--swipe-p", String(Math.min(1, -x / SWIPE_COMMIT)));
    }
    function settle() {
      if (!reduceMotion && claimed) {
        // Snap back through a brief transition, then drop the class so the
        // NEXT drag tracks the finger raw instead of easing behind it.
        node.classList.add("swipe-settle");
        setTimeout(() => node.classList.remove("swipe-settle"), 200);
      }
      node.classList.remove("swipe-commit");
      visual(0);
      tracking = claimed = buzzed = false;
      dx = 0;
    }
    function onStart(e) {
      // A drag whose touchend never came (the WebView lost it) would leave the
      // row pulled aside: any new touch puts it back first.
      if (claimed || dx) settle();
      if (e.touches.length !== 1) return;
      // Same stand-downs as the shell's drawer: text fields keep their touches
      // (an edit-in-place textarea lives inside the row), and a live selection
      // means the finger is about to adjust handles, not swipe.
      if (e.target.closest?.("textarea, input")) return;
      if (selecting) return; // the finger is selecting words, not swiping
      const sel = window.getSelection?.();
      if (sel && !sel.isCollapsed) return;
      sx = e.touches[0].clientX;
      sy = e.touches[0].clientY;
      dx = 0;
      tracking = true;
      claimed = buzzed = false;
    }
    function onMove(e) {
      if (!tracking) return;
      const t = e.touches[0];
      if (!t || e.touches.length !== 1) {
        settle(); // a second finger: this is not a swipe any more
        return;
      }
      dx = t.clientX - sx;
      const dy = t.clientY - sy;
      if (!claimed) {
        // Same claim geometry as the shell so the two gestures carve up the
        // plane identically: mostly-vertical is a scroll, rightward belongs to
        // the drawer, only a clear leftward slant is ours. (By ±10px of any
        // movement the longpress has already cancelled itself — lib/touch.js
        // onMove — so a drag never races the 400ms menu.)
        if (Math.abs(dy) > 14 && Math.abs(dy) > Math.abs(dx)) {
          tracking = false;
          return;
        }
        if (dx > 0) {
          tracking = false;
          return;
        }
        if (Math.abs(dx) < 12 || Math.abs(dx) < Math.abs(dy) * 1.4) return;
        claimed = true;
      }
      visual(Math.max(dx, -SWIPE_CAP));
      const past = dx <= -SWIPE_COMMIT;
      node.classList.toggle("swipe-commit", past);
      if (past && !buzzed) {
        buzzed = true; // exactly once per drag, even if the finger wanders back
        haptic("light");
      }
    }
    function onEnd(e) {
      if (claimed) {
        // A claimed drag ending over a link would still synthesize a click on
        // it — same ghost-click the shell and longpress both eat.
        if (e.cancelable) e.preventDefault();
        if (dx <= -SWIPE_COMMIT) replyHere();
      }
      settle();
    }
    function onCancel() {
      settle(); // browser took the touch (scroll/system gesture): no reply
    }
    node.addEventListener("touchstart", onStart, { passive: true });
    node.addEventListener("touchmove", onMove, { passive: true });
    node.addEventListener("touchend", onEnd);
    node.addEventListener("touchcancel", onCancel);
    // Leaving the app mid-drag loses the touch's end too.
    const onHide = () => {
      if (document.hidden && (claimed || dx)) settle();
    };
    document.addEventListener("visibilitychange", onHide);
    return {
      destroy() {
        document.removeEventListener("visibilitychange", onHide);
        node.removeEventListener("touchstart", onStart);
        node.removeEventListener("touchmove", onMove);
        node.removeEventListener("touchend", onEnd);
        node.removeEventListener("touchcancel", onCancel);
      },
    };
  }
  // clampSealCard keeps the reveal card on screen. The card is anchored to the
  // chip, and a chip can sit anywhere — including the left edge of a narrow
  // phone column, where a right-anchored card walked straight off the screen
  // ("the timestamp box shows out of screen partially LOL" — accurate). CSS
  // alone cannot know where the chip is, so measure once on mount and shift by
  // exactly the overflow; if the card would poke above the top bar, flip it
  // below the chip instead.
  function clampSealCard(node) {
    const pad = 8;
    // Layout pixels: the rect is measured in visual pixels but the transform
    // below is written in layout ones, and the UI-scale zoom separates them.
    const r = rectOf(node);
    const vp = viewport();
    let dx = 0;
    if (r.x < pad) dx = pad - r.x;
    else if (r.x + r.w > vp.w - pad) dx = vp.w - pad - (r.x + r.w);
    if (dx) node.style.transform = `translateX(${dx}px)`;
    // The top bar is ~52px plus the status bar; anything above ~90px is at risk
    // of sliding under chrome. Flip below the chip — there is always room there,
    // the feed scrolls.
    if (r.y < 90) {
      node.style.bottom = "auto";
      node.style.top = "calc(100% + 6px)";
    }
  }

  // A sealed timestamp: the author explicitly marked when this was sent, so it
  // is shown rather than hidden behind a hover the way the ordinary gutter time
  // is. 0 when unsealed.
  const sealMs = $derived(m.deleted ? 0 : sealedAt(mc));
  let sealOpen = $state(false);
  // "3m ago" has to keep moving or it lies. One ticker per open card only.
  let sealNow = $state(Date.now());
  $effect(() => {
    if (!sealOpen) return;
    const id = setInterval(() => (sealNow = Date.now()), 1000);
    return () => clearInterval(id);
  });

  // Disappearing: expiry epoch (ms) if this message carries one, else 0.
  const ephExp = $derived(m.deleted ? 0 : ephemeralExpiry(mc));
  // Link cards are built by the SENDER and ride inside the message
  // (lib/linkcard.js); this device renders them and never fetches anything on
  // their account. With no card, a YouTube link gets a placeholder that
  // contacts Google only if you click it, and an Instagram post or reel one
  // that contacts Meta only if you click it.
  // Reaction emoji whose picture failed to load (main.js sends emojifail):
  // the pill draws the character instead.
  let failedRemoji = $state(new Set());
  const embedFor = (url) => {
    const yt = youtubeID(url);
    if (yt) return { kind: "yt", id: yt, url };
    const post = instagramPost(url);
    if (post) return { kind: "ig", post, url };
    return null;
  };
  const embed = $derived.by(() => {
    if (m.deleted || m.kind !== "" || card) return null;
    if (lead) {
      const e = embedFor(lead.url);
      if (e) return { ...e, above: true };
    }
    for (const url of extractLinks(mc)) {
      const e = embedFor(url);
      if (e) return e;
    }
    return null;
  });
  let editDraft = $state("");
  let editSeed = null;
  // The direction this edit will store. Starts as the message's own, and the ⇄
  // in the edit bar cycles it — which is what makes a direction set by a
  // mis-click correctable at all: before this, EditMessage carried only content
  // and the stored Dir could never be touched again.
  let editDir = $state("");
  function cycleEditDir() {
    editDir = editDir === "" ? "rtl" : editDir === "rtl" ? "ltr" : "";
    editEl?.focus();
  }
  // What the edit tells the core about direction: nothing when it did not
  // change, the value when it was set, and "auto" — the one token the wire has
  // for it — when it was taken back off.
  const editDirToken = $derived(
    editDir === (m.dir || "") ? "" : editDir === "" ? "auto" : editDir,
  );
  let wasEditing = false;
  let editEl = $state(null);
  let editPicker = $state(false);
  let editPickerBelow = $state(false);
  function toggleEditPicker() {
    if (!editPicker) {
      // Open toward the roomier side: a message near the top of the feed gets
      // the picker BELOW the edit box (above would clip off-screen).
      editPickerBelow = (editEl?.getBoundingClientRect().top ?? 999) < 460;
    }
    editPicker = !editPicker;
  }

  // Seed the edit draft ONCE, when this message becomes the edit target (via the
  // menu or ArrowUp in an empty composer). untrack keeps a later reaction/edit
  // event that swaps `m` from wiping what the user is typing.
  // $effect.pre: before the DOM update, so the edit box mounts already holding
  // the text. Seeded after it, the box existed empty for a moment, and anything
  // typed or selected in that moment was joined onto the old text when the
  // seed and the caret placement below landed: a fast "select all, type the
  // correction" saved "first draft of a thoughtsecond draft".
  $effect.pre(() => {
    const editing = S.editing?.id === m.id;
    if (editing && !wasEditing) {
      // Without a link card's lines (lib/linkcard.js cardEditSeed): they go
      // back on at save while the words still hold that link.
      editSeed = untrack(() => cardEditSeed(m.content));
      editDraft = editSeed.text;
      // The edit box inherits the direction the message was WRITTEN in. It used
      // to inherit none: pressing ↑ on an Arabic message threw the text ~1,100px
      // across the pane, into a box laid out left-to-right, and there was no
      // control to say so.
      editDir = untrack(() => m.dir || "");
    }
    wasEditing = editing;
  });

  // Put the caret in the box the moment it opens, at the end of the text.
  //
  // The textarea carried `autofocus`, which does nothing here: the HTML
  // attribute is honoured once per Document, at parse time, and this element is
  // inserted years later in page-lifetime terms. So the headline "press ↑ to
  // edit your last message" opened an editor and left focus in the composer —
  // you typed your correction into a NEW draft and Enter posted it as a second
  // message, with the mistake still standing above it. End-of-text is where the
  // caret goes because the next keystroke is nearly always a continuation.
  $effect(() => {
    if (!editEl || S.editing?.id !== m.id) return;
    const el = editEl;
    // After the tick AND a frame, and the LENGTH is read at the end of that
    // wait rather than the start. The seeding effect above assigns editDraft,
    // and the binding writes that string into the element some time after this
    // effect runs — writing a textarea's value resets its selection to 0, so a
    // caret placed before the write is a caret that gets thrown away. That is
    // the difference between "the caret is at the end" and "the caret is where
    // it looks like nothing happened".
    tick().then(() =>
      requestAnimationFrame(() => {
        if (S.editing?.id !== m.id) return;
        // Already in the box (clicked, or typing has begun): the caret and any
        // selection are the person's, not ours to move.
        if (document.activeElement === el) return;
        el.focus({ preventScroll: true });
        const end = el.value.length;
        el.setSelectionRange(end, end);
        autosizeEdit();
      }),
    );
  });

  // The edit box grows with its text, capped, exactly as the composer does.
  // Fixed at two rows it clipped anything longer mid-line with no scrollbar in
  // sight, which is a poor place to be correcting a paragraph.
  const EDIT_MAX_H = 220;
  const EDIT_AUTOFIT = typeof CSS !== "undefined" && !!CSS.supports?.("field-sizing", "content");
  function autosizeEdit() {
    const el = editEl;
    if (!el || EDIT_AUTOFIT) return;
    el.style.height = "auto";
    const full = el.scrollHeight;
    el.style.height = Math.min(full, EDIT_MAX_H) + "px";
    el.style.overflowY = full > EDIT_MAX_H ? "auto" : "hidden";
  }

  function startEdit() {
    // A message with a rich embed can't be edited inline (the raw
    // [embed](concord://…) token would show and could be mangled) — reopen it in
    // the advanced composer, which decodes the embed back into its builder.
    if (richEmbed) {
      S.modal = { kind: "compose", initial: m.content, editId: m.id, editChannelId: m.channelId };
      return;
    }
    // The other encoded bodies have no builder to reopen. Say so instead of
    // showing their base64 in a box one keystroke away from corrupting them.
    const why = uneditableReason(m.content);
    if (why) {
      flash(why, "info");
      return;
    }
    S.editing = m;
    if (S.isMobile) {
      // A phone edits in the composer (Composer.svelte). It takes the words
      // now, inside the tap, so the keyboard comes up with the caret at their
      // end, as Reply's does.
      flushSync();
      const box = document.querySelector("textarea.draft");
      if (box) {
        holdKeyboard(box);
        const end = box.value.length;
        box.setSelectionRange(end, end);
      }
      keepInView(rowEl());
      return;
    }
    if (!coarse) return;
    // On a phone the keyboard comes up only for a focus made inside the tap,
    // so the box is mounted now and focused now, not by the effect above a
    // frame later (lib/kbfocus.js).
    flushSync();
    if (editEl) {
      holdKeyboard(editEl);
      const end = editEl.value.length;
      editEl.setSelectionRange(end, end);
    }
    keepInView(rowEl());
  }

  // Reply: on a phone, the composer takes focus inside the tap so the keyboard
  // comes up with it, and the message being answered is kept in view while the
  // feed shrinks above the keyboard.
  function replyHere() {
    S.replyingTo = m;
    if (!S.isMobile) return;
    holdKeyboard(document.querySelector("textarea.draft"));
    keepInView(rowEl());
  }
  // Select text (phone): the row lets the system select its words until a tap
  // lands somewhere else. The long-press menu and the row's user-select:none
  // both stand down for it (lib/touch.js, the styles below).
  let selecting = $state(false);
  // On touch the row's menu is the long-press, so the browser's own context
  // menu is suppressed here, except where it is the system's text handling: in
  // the edit box (where cancelling it took select and paste with it) and in a
  // row opened with Select text.
  function quietContextMenu(e) {
    if (selecting || e.target.closest?.("textarea, input")) return;
    e.preventDefault();
  }
  function startSelecting() {
    selecting = true;
    flash("Press and hold the words to select them", "info");
  }
  $effect(() => {
    if (!selecting) return;
    const row = rowEl();
    const off = (e) => {
      if (!row?.contains(e.target)) selecting = false;
    };
    window.addEventListener("pointerdown", off, true);
    return () => window.removeEventListener("pointerdown", off, true);
  });
  function rowEl() {
    return document.querySelector(`.msg[data-msg-id="${CSS.escape(m.id)}"]`);
  }

  // The formatting bar and chords, applied to the edit box. Editing is where
  // you go to FIX formatting, and it was the one surface with none of the
  // controls — a bare textarea under a composer carrying eight of them.
  function applyEditFormat(kind) {
    if (!editEl) return;
    editSuggest = null;
    formatField(editEl, kind, (next, selStart, selEnd) => {
      editDraft = next;
      requestAnimationFrame(() => editEl?.setSelectionRange(selStart, selEnd));
    });
    editDraft = editEl.value;
    autosizeEdit();
  }
  function cancelEdit() {
    S.editing = null;
    // The edit box is about to be unmounted from under the caret, and every
    // other Escape rung in the app says where focus goes next. <body> is not an
    // answer; the composer is where you were heading.
    focusComposer();
  }
  function commitEdit() {
    // Same shortcode treatment as the composer: :fire: saves as 🔥.
    saveEdit(m, cardEditSave(replaceShortcodes(editDraft).trim(), editSeed), editDirToken);
  }

  // The ":colon command" while editing — same autocomplete as the composer:
  // typing :fir pops suggestions; ↑/↓ pick, Enter/Tab insert, Esc dismisses
  // (without cancelling the edit). A fully-typed :name: also converts inline.
  let editSuggest = $state(null); // { items: [[name, emoji]…], sel, start }

  function updateEditSuggest() {
    const el = editEl;
    if (!el) {
      editSuggest = null;
      return;
    }
    const sc = activeShortcode(editDraft, el.selectionStart);
    if (!sc) {
      editSuggest = null;
      return;
    }
    const items = searchEmoji(sc.query, 8);
    editSuggest = items.length ? { items, sel: 0, start: sc.start } : null;
  }

  function acceptEditSuggest(i) {
    const el = editEl;
    const [, emoji] = editSuggest.items[i];
    const end = el.selectionStart;
    editDraft = editDraft.slice(0, editSuggest.start) + emoji + " " + editDraft.slice(end);
    const caret = editSuggest.start + emoji.length + 1;
    editSuggest = null;
    requestAnimationFrame(() => {
      el.focus();
      el.setSelectionRange(caret, caret);
    });
  }

  function onEditInput(e) {
    const el = e.target;
    // Typing the closing colon of a known :name: converts it immediately.
    if (editDraft[el.selectionStart - 1] === ":") {
      const converted = replaceShortcodes(editDraft);
      if (converted !== editDraft) {
        const shift = editDraft.length - converted.length;
        const caret = el.selectionStart - shift;
        editDraft = converted;
        editSuggest = null;
        requestAnimationFrame(() => el.setSelectionRange(caret, caret));
        return;
      }
    }
    updateEditSuggest();
  }

  // Suggest-aware keys, layered over the save/cancel keys the textarea has.
  function onEditKeydown(e) {
    // Formatting chords first — they all carry Ctrl/Cmd, so they cannot
    // collide with the suggestion navigation or the save/cancel keys below.
    const kind = chordFor(e);
    if (kind) {
      e.preventDefault();
      applyEditFormat(kind);
      return;
    }
    // The composer's direction chord, here too: the edit box has no toolbar,
    // and this is how a direction set by mistake gets corrected.
    if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === "l") {
      e.preventDefault();
      cycleEditDir();
      return;
    }
    if (editSuggest) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        const n = editSuggest.items.length;
        const d = e.key === "ArrowDown" ? 1 : -1;
        editSuggest = { ...editSuggest, sel: (editSuggest.sel + d + n) % n };
        return;
      }
      if (e.key === "Enter" || e.key === "Tab") {
        e.preventDefault();
        acceptEditSuggest(editSuggest.sel);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        editSuggest = null; // dismiss the popup, keep editing
        return;
      }
    }
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      commitEdit();
    } else if (e.key === "Escape") {
      e.preventDefault();
      cancelEdit();
    }
  }

  const fmtTime = fmtClock; // honors the 12/24h clock pref

  function jumpToReply() {
    if (m.replyTo) jumpToMessage(m.channelId, m.replyTo);
  }

  // Reply preview: the original message reduced to one line of prose, by
  // QuoteLine through lib/snippet.js (the search panel uses the same rule).
  const replyHidden = $derived(replyState(m.replyTo, replyRef, S.hiddenIds) === "hidden");

  function copy(text, ok) {
    navigator.clipboard?.writeText(text);
    flash(ok, "success");
  }

  const isOwn = $derived(m.sender === S.identity.fingerprint && m.kind !== "guest");
  // A row the guild's bridge mirrored from Discord (lib/mirror.js): drawn
  // under the Discord author's name and portrait, at the time it was written
  // there, always with the Discord mark. The core decided it; a member's
  // forged origin never gets here as one.
  const mirror = $derived(isMirrored(m));
  const unattributed = $derived(isUnattributed(m));
  const persona = $derived(mirror ? personaCard(m) : null);
  let personaOpen = $state(false);
  // A mirrored persona the owner's table matched to an archive author
  // (DISCORD-BRIDGE 15.3): drawn as that author's archived rows are, by
  // name, portrait and card; once a member's link holds (the core decided),
  // as that member, exactly as the author's archived rows.
  const mirrorAuthor = $derived(mirror && Number.isInteger(m.mirror.author) && m.mirror.author >= 0 ? m.mirror.author : -1);
  const mirrorLink = $derived(mirrorAuthor >= 0 ? m.mirror.link || null : null);
  const mirrorFace = $derived(
    mirrorAuthor >= 0 && mirrorLink?.look
      ? archiveFaceOf(mirrorAuthor, m.mirror.name, m.mirror.avatar)
      : { name: m.mirror?.name || "", image: persona?.avatar || "", color: tintFor(m.mirror?.name || "?"), importedAs: "" },
  );
  // Drawn as a member only where the core draws the link (look); the
  // member's ink then, as on their live rows; quiet ink otherwise.
  const mirrorAs = $derived(mirrorLink?.look ? mirrorLink.member : "");
  // The dotted time and its sentence (MIGRATION-DISCORD 2.18). Composed only
  // when it is read: hovered, tapped, or a menu opened.
  const mirrorSentence = $derived.by(() => {
    if (!mirror) return [];
    const g = activeGuild();
    return rowSentence({
      kind: "mirror",
      oldName: m.mirror.name,
      when: whenText(originalTime(m), { locale: appLocale(), clock: (d) => fmtTime(d.toISOString()) }),
      member: mirrorAs ? mirrorFace.name : "",
      owner: g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "",
    });
  });
  const mirrorSaid = $derived(sentenceText(mirrorSentence));
  let mirrorWhy = $state(false);
  function togglePersona(e) {
    // A persona drawn as its member opens the member's own profile card
    // (MIGRATION-DISCORD 2.6); the archive card is for an unlinked one.
    if (mirrorLink?.look && e?.currentTarget) return openProfilePopover(mirrorLink.member, e.currentTarget);
    personaOpen = !personaOpen;
  }
  const unsignedMark = $derived(showUnsignedMark(m, S.identity.fingerprint));

  // Moderator reveal of a deleted GUILD message (lib/reveal.js): never in a
  // direct message, never for an expired one, and gated on Manage Messages
  // (re-checked on the backend). `revealed` holds the fetched original once
  // shown, or the fixed "not kept" line when this device erased it.
  const canRevealDeleted = $derived(revealOffered(m, activeGuild()?.kind, canDeleteOthers));
  let revealed = $state(null);
  let revealing = $state(false);
  async function revealOriginal() {
    if (revealing || revealed !== null) return;
    revealing = true;
    try {
      revealed = (await api.revealDeleted(m.channelId, m.id)) || "(the original was empty)";
    } catch (err) {
      // Asking again would get the same answer: say it once, in place.
      if (notKept(err)) revealed = NOT_KEPT;
      else flash(err);
    } finally {
      revealing = false;
    }
  }
  // Hover-to-reveal: fetch the original and show it in place of the deleted
  // marker, as plain text. Click still works (touch / keyboard).
  function hoverReveal() {
    if (canRevealDeleted && revealed === null) revealOriginal();
  }

  // A browser guest has no key: their message is relayed under the host's
  // signature. It is NOT the host talking, so it gets its own author row and
  // never inherits the host's name, color, avatar or fingerprint.
  // `kind:"guest"` is only honoured where guests can actually exist: a meeting
  // guild, relayed by that meeting's owner (the host). Anywhere else it's a
  // forgery — a member setting kind/Name themselves to post as an
  // unaccountable "guest" — so we fall back to normal member rendering, which
  // always shows the MLS-authenticated sender's fingerprint. This keeps the
  // guest feature while making the true author impossible to hide.
  const guest = $derived(
    m.kind === "guest" &&
      activeGuild()?.kind === "meeting" &&
      m.sender === activeGuild()?.ownerFingerprint,
  );
  const guestName = $derived(m.senderName || "Guest");

  // What the sheet calls this message. On a phone it is also the only way to
  // read the send time of a GROUPED message: the compact row's gutter clock is
  // hover-revealed, and hover does not exist here.
  // "Mira · 07:15", the way the rest of the app writes a moment: the
  // locale's full date-and-seconds stamp ("10/11/2026, 07:15:04") read as a
  // log line in the sheet's peek.
  function saveAndClose() {
    commitEdit();
    S.editing = null;
    focusComposer();
  }

  const menuTitle = $derived(
    mirror
      ? mirrorSaid
      : `${guest ? guestName : announce ? announceGuild?.name || "Guild" : nameFor(m.sender, m.senderName)} · ${shortWhen(Date.parse(m.sent), clockOpts())}`,
  );

  // Start a thread from this message: a forum post IS a thread channel under
  // its parent, and the same machinery works with a text channel as the parent.
  // Offered only where it can succeed — a guild text channel. Not in DMs, not
  // in announcement/voice chat, and not inside a thread (no threads under
  // threads; the backend refuses them anyway).
  const canThread = $derived(
    activeGuild()?.kind !== "dm" && (activeChannel()?.type || "text") === "text",
  );
  // The edit-history card, opened by the "(edited)" mark on desktop and by the
  // long-press menu's "Edit history" on a phone.
  let historyOpen = $state(false);
  let threadPrompt = $state(false);
  let threadTitle = $state("");
  let threadBusy = $state(false);

  // Same byte-honest clamp as ModalNewPost: the backend caps a title at 64
  // UTF-8 BYTES with a raw slice, and maxlength counts characters.
  function onThreadTitle(e) {
    const v = clampToBytes(e.currentTarget.value, TITLE_MAX_BYTES);
    if (v !== e.currentTarget.value) e.currentTarget.value = v;
    threadTitle = v;
  }

  async function createThreadFromMessage() {
    const title = threadTitle.trim();
    if (!title || threadBusy) return;
    threadBusy = true;
    try {
      // The opening message quotes the origin (capped — a wall of text makes a
      // bad excerpt) and carries a concord://msg link back to it, in exactly
      // the shape "Copy Message Link" produces.
      // It names who said it: the post is authored by whoever started the
      // thread, so a bare quote read as their words.
      let src = copyText;
      if (src.length > 280) src = src.slice(0, 280) + "…";
      const quoted = src
        .split("\n")
        .map((l) => `> ${l}`)
        .join("\n");
      const who = (guest ? guestName : nameFor(m.sender, m.senderName)).replace(/[*_~|`\\]/g, "\\$&");
      const opener = `**${who}** wrote:\n${quoted}\n\nconcord://msg/${m.channelId}/${m.id}`;
      const ch = await api.createThread(S.activeGuildId, m.channelId, title, opener, []);
      threadPrompt = false;
      threadTitle = "";
      // CreateThread returns the new channel; refresh first so jumpToChannel
      // can find it in the guild snapshot.
      await refreshGuilds();
      await jumpToChannel(ch.id);
      flash("Thread created", "success");
    } catch (err) {
      flash(err);
    } finally {
      threadBusy = false;
    }
  }

  function messageMenu(e) {
    // Bookmark state loads lazily: the first menu of a session may label a
    // saved row "Save Message" for a beat, which merely re-saves it (no-op).
    if (!saved.loaded) refreshSaved();
    if (m.deleted) {
      // A tombstone used to open nothing at all, which left a moderator's only
      // route to the original a 15px hover-labelled button.
      if (canRevealDeleted && revealed === null) {
        openContextMenu(e, [{ label: "Show original", icon: "lock", onClick: revealOriginal }], {
          title: menuTitle,
        });
      }
      return;
    }
    // A long-press on a LINK offers the link, above everything else: the row is
    // user-select:none so the WebView's own "copy link address" never appears,
    // and "Copy Text" copies the whole message — neither gets you one URL out of
    // a paragraph. Same branch improves the desktop right-click.
    //
    // A card, and a YouTube box, are links too even where they are not an <a>:
    // they carry their destination in data-link-href. And a message with a card
    // offers the card's link wherever it is held, since the URL itself is not
    // printed: holding the words, or the row, still gets you the address.
    const linkEl = e.target?.closest?.("a[href], [data-link-href]");
    const href = linkEl ? linkEl.getAttribute("data-link-href") || linkEl.href : card?.url || "";
    const link = /^https?:\/\//i.test(href || "") ? { href } : null;
    // Where the link really goes, computed from the URL: a masked link's words
    // and a card's title can say anything, and this is where a reader checks.
    const linkSub = link ? linkDomain(link.href) : "";
    // Code fences scroll horizontally on desktop; on a phone the chat pane is
    // touch-action:pan-y so they cannot be panned at all (they wrap instead, see
    // the styles) — either way "copy the block" is what a reader actually wants.
    const pre = e.target?.closest?.("pre");
    // Right-clicking an INLINE image (markdown data-URI) gets the image menu —
    // "Copy Text" on a picture just copies the word "image", which helps nobody.
    // (Encrypted attachments render via Attachment.svelte, which has its own.)
    const img = e.target?.closest?.("img.attachment");
    if (img) {
      openContextMenu(e, [
        {
          label: "Copy image",
          icon: "copy",
          onClick: async () => {
            try {
              await copyImageToClipboard(img.src);
              flash("Image copied", "success");
            } catch (err) {
              flash(`Couldn't copy image: ${humanError(err)}`, "error");
            }
          },
        },
        {
          label: "Save image",
          icon: "download",
          onClick: async () => {
            // Only the gallery route is worth a toast: a browser download
            // announces itself, and a dismissed picker is not an event.
            const how = await saveImageSrc(img.src);
            if (how === "gallery") flash("Saved to your gallery", "success");
            else if (!how) flash("Couldn't save that image");
          },
        },
        { sep: true },
        // Straight from "that picture is funny" to the editor with it already
        // loaded — the shortest path there is, and the reason the editor takes
        // a src rather than only offering its own templates.
        {
          label: "Make a meme",
          icon: "spark",
          onClick: () => (S.modal = { kind: "meme", src: img.src }),
        },
      ]);
      return;
    }
    // Reopen a meme you made, in the editor that made it, and save back over
    // the same message. Only your own, only an image, and only while the
    // recipe that describes how it was built is still on THIS device — the
    // recipe is never sent, so on any other machine the entry is simply absent
    // and "Make a Meme" (a new meme from the flattened picture) is what's left.
    // Checked at click time: the recipe index is plain module state.
    const memeTok = isOwn ? atts.find((t) => knownRecipe(t.blobId)) : null;
    openContextMenu(e, [
      // Your own message: Edit comes first, so a quick fix is one tap at the
      // top of the long-press sheet instead of a reach to the bottom (owner,
      // 20 Nov). startEdit already refuses what cannot be edited; the menu
      // hides Edit for those so it never offers a toast that says no.
      isOwn && !uneditableReason(m.content) && { label: "Edit", icon: "edit", kbd: "E", onClick: startEdit },
      link && {
        label: "Open link",
        sub: linkSub,
        icon: "forward",
        onClick: () => window.open(link.href, "_blank", "noopener,noreferrer"),
      },
      link && { label: "Copy link", sub: linkSub, icon: "copy", onClick: () => copy(link.href, "Copied link") },
      pre && {
        label: "Copy code",
        icon: "copy",
        onClick: () => copy(pre.textContent || "", "Copied code"),
      },
      (link || pre) && { sep: true },
      // Then, in the order a reader reaches for them: answer it, pass it
      // on, keep it, and the two that need care last.
      { label: "Reply", icon: "reply", kbd: "R", onClick: replyHere },
      canThread && {
        label: "Start a thread",
        icon: "forum",
        kbd: "T",
        onClick: () => {
          threadTitle = "";
          threadPrompt = true;
        },
      },
      // A phone sheet has the picker as the "+" at the end of its reaction
      // row; a row saying the same thing below it is the second way in.
      reactable && !S.isMobile && { label: "Add reaction", icon: "smile", onClick: () => (S.pickerTarget = m) },
      { sep: true },
      { label: "Copy text", icon: "copy", onClick: () => copy(copyText, "Copied text") },
      // Copy text takes all of it. On a phone a held finger opens this menu,
      // so the system's own word selection never got a turn: this hands the
      // next press on the words back to it, handles and Copy included.
      coarse && copyText && { label: "Select text", icon: "textcursor", onClick: startSelecting },
      {
        label: "Copy message link",
        icon: "link",
        onClick: () => copy(`concord://msg/${m.channelId}/${m.id}`, "Copied message link"),
      },
      { label: "Forward…", icon: "forward", onClick: () => (S.modal = { kind: "forward", message: m }) },
      activeChannel()?.type === "announcement" && (isOwn || canDeleteOthers) && {
        label: "Publish",
        icon: "megaphone",
        onClick: () => (S.modal = { kind: "publish", message: m, channel: activeChannel() }),
      },
      { sep: true },
      canPin && {
        label: m.pinned ? "Unpin" : "Pin",
        icon: m.pinned ? "pinFilled" : "pin",
        kbd: "P",
        onClick: () => {
          haptic("medium"); // pinning changes the channel for everyone; confirm it landed
          api.pinMessage(m.channelId, m.id);
        },
      },
      {
        label: isSaved(m.id) ? "Remove from saved" : "Save for later",
        icon: "bookmark",
        kbd: "S",
        onClick: () => toggleSaved(m),
      },
      {
        label: "Remind me…",
        icon: "clock",
        onClick: () =>
          (S.modal = {
            kind: "when",
            title: "Remind me about this",
            cta: "Remind me",
            onPick: (at) => {
              addReminder(m.channelId, m.id, copyText, at);
              flash("Reminder set", "success");
            },
          }),
      },
      { label: "Mark unread", icon: "bell", onClick: () => markUnread(m.channelId, m) },
      // On a phone the "(edited)" mark is only a mark (EditHistory's plain);
      // its versions open from here.
      // A folded long message clips everything inside its body, the card
      // included, so the menu unfolds it first.
      m.edited &&
        S.isMobile && {
          label: "Edit history",
          icon: "docpen",
          onClick: () => {
            expanded = true;
            historyOpen = true;
          },
        },
      memeTok ? { sep: true } : null,
      memeTok && {
        label: "Edit meme",
        icon: "spark",
        onClick: () =>
          (S.modal = {
            kind: "meme",
            edit: { channelId: m.channelId, messageId: m.id, blobId: memeTok.blobId },
          }),
      },
      // Somebody else's message only: reporting your own is nothing but a
      // slower route to Delete, which is right there. This one entry serves
      // both the phone (long-press sheet) and the desktop (⋯), because they
      // render the same list.
      !isOwn && { sep: true },
      !isOwn && {
        label: "Report message…",
        icon: "alert",
        onClick: () => (S.modal = { kind: "report", message: m }),
      },
      { sep: true },
      !m.deleted && { label: "Delete for me", icon: "eyeOff", onClick: () => hideMsg(m) },
      (isOwn || canDeleteOthers) && {
        label: "Delete for everyone",
        icon: "trash",
        danger: true,
        onClick: () => deleteMsg(m),
      },
    ], {
      // Mobile action sheet only: tap-to-react row on top, recents first, and a
      // title that doubles as the message's timestamp (desktop's anchored
      // popover ignores these extras).
      title: menuTitle,
      quick: reactable ? { emojis: sheetEmojis, onPick: reactWithBounce, onMore: () => (S.pickerTarget = m) } : null,
    });
  }

  // Single letters act on the message row that has focus (and only there:
  // anywhere else a letter is typing). R reply, T thread, E edit, P pin,
  // S save, Delete asks to delete, Shift+Delete deletes with an Undo.
  function onRowKey(e) {
    if (e.target !== e.currentTarget || e.altKey || e.ctrlKey || e.metaKey || m.deleted) return;
    const k = e.key.length === 1 ? e.key.toLowerCase() : e.key;
    if (k === "r") S.replyingTo = m;
    else if (k === "t" && canThread) {
      threadTitle = "";
      threadPrompt = true;
    } else if (k === "e" && isOwn && !uneditableReason(m.content)) startEdit();
    else if (k === "p" && canPin) api.pinMessage(m.channelId, m.id);
    else if (k === "s") toggleSaved(m);
    else if (k === "Delete" && (isOwn || canDeleteOthers)) deleteMsg(m, { now: e.shiftKey });
    else return;
    e.preventDefault();
  }

  // The hover toolbar carries the common verbs; Remind Me, Mark Unread, Copy
  // Text and friends lived only behind right-click, which plenty of users
  // never do. ⋯ opens the SAME menu (no duplicated item list), anchored under
  // the button via a synthetic point — same shape as EventCard's anchorEvt.
  // No target on the point, so messageMenu's link/pre/img sniffing all miss.
  function moreMenu(e) {
    const r = e.currentTarget.getBoundingClientRect();
    messageMenu({
      clientX: r.left,
      clientY: r.bottom + 4,
      // The button itself, so the row's targeted mark lands on the row the ⋯
      // belongs to — the menu is about that message either way it was opened.
      currentTarget: e.currentTarget,
      preventDefault() {},
      stopPropagation() {},
    });
  }
</script>

<!-- Touch: only the longpress action opens the menu (Android's WebView also
     synthesizes contextmenu on long-press — letting both run opens the sheet
     twice: double haptic + re-keyed rows). Mouse right-click keeps contextmenu.

     role=article + a nonnegative tabindex on exactly one row is the ARIA feed
     pattern, not an accident: the rows ARE the navigable units, and the roving
     tab stop is what lets a keyboard reach a message's actions without walking
     every link and reaction pill above it. The rule this suppresses is the
     general "don't make static content focusable", which is the opposite of
     what a feed wants. -->
<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
<div
  class="msg"
  role="article"
  class:compact
  class:emote-row={emote}
  class:enter={entering}
  class:mentions-me={mentionsMe}
  class:alerts-me={!mentionsMe && !!alertHit}
  class:being-edited={S.isMobile && S.editing?.id === m.id}
  style:--av="{avSize}px"
  data-msg-id={m.id}
  data-selecting={selecting || undefined}
  data-menu-row
  tabindex={tabbable ? 0 : -1}
  onkeydown={onRowKey}
  oncontextmenu={coarse ? (e) => quietContextMenu(e) : messageMenu}
  use:longpress={{ handler: messageMenu }}
  use:fxOnView
  use:swipeReply
>
  {#if compact || gameAside || emote}
    <span
      class="gutter-time muted"
      use:tooltip={{ text: new Date(m.sent).toLocaleString(appLocale()) }}>{fmtTime(m.sent)}</span
    >
  {:else}
    {#if guest}
      <span class="av-btn guest-av" role="img" use:tooltip={"A guest in this meeting"} aria-label="A guest in this meeting">
        <Avatar name={guestName} color="#5b6270" size={avSize} />
      </span>
    {:else if announce}
      <!-- A published announcement is the guild talking, so it wears the
           guild's face rather than the face of whoever pressed Publish. -->
      <span
        class="av-btn"
        role="img"
        use:tooltip={{ text: announceGuild?.name || "Announcement" }}
        aria-label={announceGuild?.name || "Announcement"}
      >
        <Avatar
          name={announceGuild?.name || "Guild"}
          image={announceGuild?.icon || ""}
          size={avSize}
        />
      </span>
    {:else if mirror}
      <!-- The old name's face, from the persona record the bridge published,
           or the member's when the link draws; the colour comes from the
           name, so two people without a picture are still two people. -->
      <button
        class="av-btn"
        use:tooltip={mirrorFace.name}
        aria-label={mirrorAs ? `${mirrorFace.name}'s profile` : `${mirrorFace.name}, in the old guild`}
        aria-expanded={personaOpen}
        onclick={togglePersona}
      >
        <Avatar name={mirrorFace.name} image={mirrorFace.image} color={mirrorFace.color} size={avSize} />
      </button>
    {:else}
      <button
        class="av-btn"
        use:tooltip={"View profile"}
        aria-label="View profile"
        onclick={(e) => openProfilePopover(m.sender, e.currentTarget)}
      >
        <Avatar
          name={nameFor(m.sender, m.senderName)}
          emoji={mem?.emoji}
          color={mem?.color}
          image={mem?.avatar}
          size={avSize}
        />
      </button>
    {/if}
  {/if}

  <div class="msg-main">
    {#if !compact && !gameAside && !emote}
      <div class="msg-head">
        {#if guest}
          <span class="sender guest-name">{guestName}</span>
          <span
            class="guest-badge"
            use:tooltip={"Joined from a meeting link — no account, unverified"}
            >Guest</span
          >
        {:else if announce}
          <span class="sender guild-name">{announceGuild?.name || "Guild"}</span>
          <span
            class="ann-badge"
            use:tooltip={{ text: announce.from ? `Published from #${announce.from}` : "Announcement" }}
          >
            <Icon name="megaphone" size={10} /> Announcement
          </span>
        {:else if mirror}
          <!-- Quiet ink for a name that is not a member, the member's ink for
               one drawn as a member; nothing else beside it (2.18). -->
          <button
            class="sender mirror-sender"
            class:quiet={!mirrorAs}
            style={mirrorAs && inkFor(mirrorAs) ? `color:${inkFor(mirrorAs)}` : ""}
            aria-expanded={personaOpen}
            onclick={togglePersona}>{mirrorFace.name}</button
          >
          {#if m.mirror.bot}<BotBadge title="A bot in the old guild" />{/if}
          {#if mirrorAs && memberByFpr(mirrorAs)?.guard}<NameMark guard={memberByFpr(mirrorAs).guard} />{/if}
        {:else}
          <button
            class="sender"
            class:quiet={gone}
            style={!gone && inkFor(m.sender) ? `color:${inkFor(m.sender)}` : ""}
            onclick={(e) => openProfilePopover(m.sender, e.currentTarget)}
            >{nameFor(m.sender, m.senderName)}</button
          >
          {#if mem?.bot}<BotBadge owner={mem.botOwner} ownerName={mem.botOwnerName} />{/if}
          {#if mem?.guard}<NameMark guard={mem.guard} />{/if}
          {#if unattributed}
            <!-- The bridge said this came from Discord and the claim did not
                 check out: the bridge's own row, saying so (3.1 rule 2). -->
            <span class="unattributed-mark" role="img" use:tooltip={UNATTRIBUTED_TIP} aria-label={UNATTRIBUTED_LABEL}
              ><Icon name="info" size={11} /> {UNATTRIBUTED_LABEL}</span
            >
          {/if}
          <!-- The raw fingerprint used to sit on EVERY row (clutter, and
               meaningless on your own messages). Verification lives in the
               profile card now; here we show only a small check for a verified
               sender. -->
          {#if !isOwn && memberByFpr(m.sender)?.verified}
            <span class="verify-check" role="img" use:tooltip={"Identity verified"} aria-label="Identity verified"
              ><Icon name="check" size={11} /></span
            >
          {/if}
        {/if}
        {#if mirror}
          <!-- The mark: the time, underlined in dots (2.18). -->
          <button
            type="button"
            class="muted time prov-time"
            data-testid="prov-time"
            aria-expanded={mirrorWhy}
            aria-label={timeLabel({ kind: "mirror", oldName: m.mirror.name, time: fmtTime(originalTime(m).toISOString()), member: mirrorAs ? mirrorFace.name : "" })}
            use:tooltip={{ text: () => mirrorSaid }}
            onclick={() => (mirrorWhy = !mirrorWhy)}>{fmtTime(originalTime(m).toISOString())}</button
          >
        {:else}
          <span
            class="muted time"
            use:tooltip={{ text: new Date(m.sent).toLocaleString(appLocale()) }}>{fmtTime(m.sent)}</span
          >
        {/if}
        {#if m.pinned}<span class="pin-mark" role="img" use:tooltip={"Pinned"} aria-label="Pinned"
            ><Icon name="pin" size={11} /></span
          >{/if}
        <!-- The name on this row is a claim somebody else made. It reached this
             device through history sync — relayed by whichever member answered
             the catch-up — carrying no signature from the person it names, so
             nothing here proves authorship. Every message written by a current
             build signs itself and never lands here; what does is history from
             before signatures existed, or a peer running an older one. Said
             quietly, beside the timestamp, because it is a caveat on the byline
             rather than an accusation about the words. -->
        {#if unsignedMark}
          <span
            class="unsigned-mark"
            role="img"
            use:tooltip={UNSIGNED_TIP}
            aria-label={UNSIGNED_LABEL}><Icon name="info" size={11} /></span
          >
        {/if}
        <!-- Sent in the clear where the guild's bot rule seals the channel
             (docs/BOT-ACCESS.md §3.6): the sender's app is older, or had not
             yet heard the owner mark a bot, and every bot here could read it. -->
        {#if m.unprotected}
          <span class="unprotected-mark" use:tooltip={UNPROTECTED_TIP}>Sent unprotected</span>
        {/if}
      </div>
    {:else if m.pinned}
      <span class="pin-mark inline" role="img" use:tooltip={"Pinned"} aria-label="Pinned"
        ><Icon name="pin" size={11} /></span
      >
    {/if}

    {#if mirror && mirrorWhy && !compact}
      <p class="prov-line" data-testid="prov-line">
        {#each mirrorSentence as p, i (i)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}
      </p>
    {/if}
    {#if mirror && personaOpen && mirrorAuthor >= 0}
      <ArchiveCard authorIx={mirrorAuthor} name={m.mirror.name} avatar={m.mirror.avatar || ""} bot={!!m.mirror.bot} mirrored
        onClose={() => (personaOpen = false)} />
    {:else if mirror && personaOpen && persona}
      <ArchiveCard name={persona.name} avatar={persona.avatar} bot={persona.bot} mirrored gone={!!m.mirror.gone}
        onClose={() => (personaOpen = false)} />
    {/if}

    {#if m.replyTo && !compact}
      <!-- Under the author line, not above it: above, the quote read as the
           tail of the message before. -->
      <button
        class="reply-ref"
        use:tooltip={"Jump to original message"}
        aria-label="Jump to original message"
        onclick={jumpToReply}
        style={replyRef && memberByFpr(replyRef.sender)?.color
          ? `--spine:${memberByFpr(replyRef.sender).color}`
          : ""}
      >
        <QuoteLine
          ref={replyRef}
          kind={replyHidden ? "hidden" : !replyRef ? "missing" : replyRef.deleted ? "deleted" : "ok"}
          note={replyHidden
            ? HIDDEN_QUOTE
            : !replyRef
              ? "Original message not loaded"
              : "Original message was deleted"}
        />
        <span class="reply-go" aria-hidden="true"><Icon name="arrowup" size={12} /></span>
      </button>
    {/if}

    {#if m.deleted}
      <!-- svelte-ignore a11y_no_static_element_interactions, a11y_mouse_events_have_key_events -->
      <div
        class="body deleted"
        class:revealable={canRevealDeleted && revealed === null}
        onmouseenter={hoverReveal}
      >
        {#if revealed === NOT_KEPT}
          <em>deleted</em> · <span class="revealed-text">{NOT_KEPT}</span>
        {:else if revealed !== null}
          <span
            class="revealed-tag"
            use:tooltip={"Deleted — shown to you as a moderator"}
          >
            <Icon name="lock" size={10} /> deleted · original
          </span>
          <span class="revealed-text">{revealed}</span>
        {:else if m.expired}
          <em class="disappeared"><Icon name="clock" size={11} /> message disappeared</em>
        {:else}
          <em>deleted</em>
          {#if canRevealDeleted}
            <!-- The label has to match the device: "hover" is an instruction a
                 touchscreen cannot follow. -->
            <button class="reveal-btn" onclick={revealOriginal} disabled={revealing}>
              {revealing ? "…" : coarse ? "tap to reveal" : "hover or click to reveal"}
            </button>
          {/if}
        {/if}
      </div>
    {:else if S.editing?.id === m.id && !S.isMobile}
      <div class="edit-wrap" class:pick-below={editPickerBelow}>
        <!-- A plain box: no toolbar over an inline edit. The format chords work
             here exactly as in the composer (applyEditFormat), and so does the
             direction chord. -->
        <div class="edit-field">
          <textarea
            class="edit-input"
            class:autofit={EDIT_AUTOFIT}
            dir={(editDir || draftDir(editDraft)) || null}
            style={editDir || draftDir(editDraft) ? "unicode-bidi:isolate" : null}
            rows="1"
            bind:value={editDraft}
            bind:this={editEl}
            oninput={onEditInput}
            onkeydown={onEditKeydown}
          ></textarea>
          <button
            type="button"
            class="edit-emoji"
            use:tooltip
            aria-label="Insert emoji"
            onclick={toggleEditPicker}
          >
            <Icon name="smile" size={17} />
          </button>
        </div>
        {#if editSuggest}
          <div class="edit-suggest" role="listbox" aria-label="Emoji suggestions">
            {#each editSuggest.items as item, i (item[0])}
              <button
                type="button"
                class="es-item"
                class:sel={i === editSuggest.sel}
                role="option"
                aria-selected={i === editSuggest.sel}
                onclick={() => acceptEditSuggest(i)}
              >
                <span class="es-emoji">{item[1]}</span> :{item[0]}:
                {#if i === editSuggest.sel}<kbd class="es-enter" aria-hidden="true">Enter</kbd>{/if}
              </button>
            {/each}
          </div>
        {/if}
        {#if editPicker}
          <EmojiPicker
            onPick={(e) => {
              editDraft += e;
              editPicker = false;
              editEl?.focus();
            }}
            onClose={() => {
              editPicker = false;
              editEl?.focus();
            }}
          />
        {/if}
      </div>
      <!-- Buttons as well as the shortcuts. The keyboard path is faster once you
           know it, but a hint line only TELLS you it exists; something you can
           click is what makes it discoverable — and on a touchscreen there is no
           Escape key at all. onmousedown/preventDefault keeps the caret in the
           box while they are pressed. -->
      <!-- Leaving the box does nothing: the edit stays open until Enter/Save
           or Escape/Cancel. It used to save on blur, so clicking anywhere else
           published a half-finished edit to everyone — the opposite of what a
           box that says "escape to cancel" promises. The window pins the row
           being edited, so scrolling away cannot unmount it either. -->
      <!-- One quiet line: the two words in it are the buttons, so the pointer
           path stays and the box is not trailed by a Cancel / Save pair heavier
           than the message. A phone never gets here: it edits in the composer,
           whose Editing bar and check are its way out and in. -->
      <div class="edit-actions">
        <span class="edit-hint"
          >Esc to <button type="button" class="link edit-link" onmousedown={(e) => e.preventDefault()} onclick={cancelEdit}>cancel</button>
          · Enter to <button type="button" class="link edit-link" onmousedown={(e) => e.preventDefault()} onclick={saveAndClose}>save</button></span
        >
      </div>
    {:else if eventTok}
      <EventPost token={eventTok} />
    {:else if announce}
      <AnnouncementView {announce} />
    {:else if poll}
      <PollView {m} {poll} />
    {:else if fwd}
      <ForwardCard meta={fwd.meta}>{@render msgContent()}</ForwardCard>
    {:else}
      {@render msgContent()}
    {/if}

    {#snippet attachmentBlock()}
      <!-- One image sizes itself, as it always has. Two or more become a grid:
           stacked at their own sizes they were a ragged column — a portrait
           photo, then a 60px-tall panorama, then a screenshot — and reading
           four of those meant scrolling past three. -->
      {#if atts.length > 1}
        <div class="att-grid" data-n={Math.min(atts.length, 5)}>
          {#each atts as tok (tok.blobId)}
            <Attachment channelId={m.channelId} {tok} messageId={m.id} own={isOwn} sender={m.sender} sent={m.sent} text={bodyText} tile />
          {/each}
        </div>
      {:else}
        {#each atts as tok (tok.blobId)}
          <Attachment channelId={m.channelId} {tok} messageId={m.id} own={isOwn} sender={m.sender} sent={m.sent} text={bodyText} />
        {/each}
      {/if}
      {#each files as tok (tok.blobId)}
        {#if tok.v === 2}
          <LargeFileCard channelId={m.channelId} {tok} sender={m.sender} own={isOwn} />
        {:else if isVoiceClip(tok)}
          <VoiceMessage channelId={m.channelId} {tok} />
        {:else if tok.mime?.startsWith("audio/")}
          <AudioAttachment channelId={m.channelId} {tok} />
        {:else if tok.mime?.startsWith("video/")}
          <VideoAttachment channelId={m.channelId} {tok} sender={m.sender} />
        {:else}
          <FileAttachment channelId={m.channelId} {tok} sender={m.sender} />
        {/if}
      {/each}
    {/snippet}
    {#snippet msgContent()}
      {#if album}
        <!-- An album: the attachments first, the caption under them, as one
             message (app/album.go). Builds before it draw the same message
             with the caption above. -->
        <div class="album">{@render attachmentBlock()}</div>
      {/if}
      {#if card?.above}
        <!-- Above the words: the sender's choice, carried by the order of the
             message's lines. -->
        <LinkPreview {card} channelId={m.channelId} />
      {:else if embed?.above}
        {#if embed.kind === "ig"}
          <InstagramEmbed post={embed.post} url={embed.url} />
        {:else}
          <YouTubeEmbed videoId={embed.id} url={embed.url} autoload={false} />
        {/if}
      {/if}
      {#if panelAnchor && !panelGone}
        {#if m.pinned}
          <div class="panel-ref"><Icon name="list" size={13} /> {panelTitle} <span>· pinned at the top of the channel</span></div>
        {:else}
          <PanelCard inline channelId={m.channelId} panelId={m.id} onMissing={() => (panelGone = true)} />
        {/if}
      {:else if bodyText}
        <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
        <!-- dir comes from the AUTHOR when they overrode the per-line rule
             (domain.Message.Dir). Absent — which is every message written
             before the composer could set it, and most written since — the
             `.body` rule in app.css resolves each line on its own exactly as
             before. Where it IS present the inline style has to put
             unicode-bidi back to `isolate`, because `plaintext` ignores the
             element's own direction by definition and dir alone would be
             silently inert. Bounded to two values on the way in
             (domain.ValidDir), so this is never a string a stranger chose. -->
        <div class="body" data-cursive={cursive(bodyText)} class:jumbo={jumbo} class:folded={longBody && !expanded} class:ul-links={S.prefs.underlineLinks} use:foldLong={bodyHtml} dir={m.dir || null} style={m.dir ? "unicode-bidi:isolate" : null} use:animateInView={jumbo} use:highlightCode={bodyText} onclick={onBodyClick} onkeydown={onBodyKeydown} onmouseover={onBodyOver} onmouseout={onBodyOut} onfocusin={onBodyOver}>
          {#if sealMs}
            <!-- Tap AND hover, deliberately — but the hover pair must be gated
                 on a device that HAS hover: a tap synthesizes mouseenter first
                 and click second, so on touch the enter opened the card and the
                 click toggled it straight back shut. The card flashed for one
                 frame and the user reasonably reported it "broken". -->
            <button
              type="button"
              class="seal"
              class:open={sealOpen}
              use:tooltip={{ text: sealFull(sealMs, clockOpts()) }}
              aria-label="Sealed at {sealFull(sealMs, clockOpts())}"
              aria-expanded={sealOpen}
              onclick={(e) => { e.stopPropagation(); sealOpen = !sealOpen; if (sealOpen) { sealNow = Date.now(); haptic("light"); } }}
              onmouseenter={() => { if (matchMedia("(hover: hover)").matches) sealOpen = true; }}
              onmouseleave={() => { if (matchMedia("(hover: hover)").matches) sealOpen = false; }}
            >
              <Icon name="diamond" size={11} />
              <span class="seal-t">{sealShort(sealMs, clockOpts())}</span>
              {#if sealOpen}
                <span class="seal-card" role="tooltip" use:clampSealCard>
                  <span class="seal-card-h">Sealed by the sender</span>
                  <span class="seal-card-f">{sealFull(sealMs, clockOpts())}</span>
                  <span class="seal-card-a">{sealAgo(sealMs, sealNow)}</span>
                </span>
              {/if}
            </button>
          {/if}{@html bodyHtml}{#if m.edited}<EditHistory channelId={m.channelId} messageId={m.id} plain={S.isMobile} bind:open={historyOpen} />{/if}{#if ownInDM}<ReceiptTick id={m.id} />{/if}{#if unsignedMark && (compact || gameAside)}<span
              class="unsigned-mark trailing"
              role="img"
              use:tooltip={UNSIGNED_TIP}
              aria-label={UNSIGNED_LABEL}><Icon name="info" size={11} /></span
            >{/if}
        </div>
        {#if longBody}
          <button type="button" class="fold-btn" aria-expanded={expanded} onclick={() => (expanded = !expanded)}>
            {expanded ? "Show less" : "Show more"}
          </button>
        {/if}
      {/if}
      {#if doodle}
        <DoodleView strokes={doodle} />
      {/if}
      {#if sound}
        <SoundChip recipe={sound} payload={soundPayload(mc)} />
      {/if}
      {#if gameRow?.kind === "card"}
        <GameCard game={gameRow.game} />
      {:else if gameAside}
        <span class="gamenote" class:bad={gameRow.note?.kind === "bad" || gameRow.note?.kind === "dup"}>
          <Icon name="die" size={11} />
          <span class="gn-who">{nameFor(m.sender, m.senderName)}</span>
          {#if gameRow.kind === "orphan"}
            made a move in a game that started earlier
          {:else if gameRow.note?.kind === "bad" || gameRow.note?.kind === "dup"}
            — invalid move, {gameRow.note.text}
          {:else if gameRow.note?.kind === "new"}
            started a game
          {:else if gameRow.note?.kind === "join"}
            took the seat
          {:else if gameRow.note?.kind === "resign"}
            resigned
          {:else}
            played {gameRow.note?.text || "a move"}
          {/if}
        </span>
      {/if}
      {#if !album}{@render attachmentBlock()}{/if}
      {#if m.edited && !bodyText && (atts.length || files.length)}
        <!-- The "(edited)" tag normally rides at the end of the body text, so a
             message whose whole content is an attachment token had nowhere to
             show it — and editing a meme in place changes the PICTURE, which is
             exactly the case where a reader deserves to be told. -->
        <EditHistory channelId={m.channelId} messageId={m.id} block plain={S.isMobile} bind:open={historyOpen} />
      {/if}
      {#if ownInDM && !bodyText && (atts.length || files.length)}<ReceiptTick id={m.id} />{/if}
      {#if richEmbed}
        <EmbedView embed={richEmbed} {mentionNames} customEmoji={cemoji} {refs} emojiLeft={bodyDrawn.emojiLeft} />
      {/if}
      {#if card && !card.above}
        <LinkPreview {card} channelId={m.channelId} />
        {#if m.edited && !shownText.trim()}<EditHistory channelId={m.channelId} messageId={m.id} plain={S.isMobile} bind:open={historyOpen} />{/if}
      {:else if embed?.kind === "yt" && !embed.above}
        <YouTubeEmbed videoId={embed.id} url={embed.url} autoload={false} />
      {:else if embed?.kind === "ig" && !embed.above}
        <InstagramEmbed post={embed.post} url={embed.url} />
      {/if}
      {#if ephExp}
        <span
          class="eph-hint"
          use:tooltip={{ text: `Disappears ${new Date(ephExp).toLocaleString(appLocale())}` }}
        >
          <Icon name="clock" size={10} /> disappearing
        </span>
      {/if}
    {/snippet}

    {#if !poll && rx.length}
      <div class="reactions" use:reactionAnim>
        {#each rx as [emoji, fprs, remote] (emoji)}
          {@const cimg = reactionImage(cemoji, emoji)}
          {@const nm = nameOfReaction(emoji)}
          {@const names = reactorNames(fprs, S.identity.fingerprint, (f) => nameFor(f))}
          {@const who = summarise(names)}
          <span class="react-wrap">
            <button
              class="reaction"
              class:still={!reactable}
              aria-disabled={!reactable || null}
              class:fresh={!drawnWith.has(emoji)}
              class:mine={fprs.includes(S.identity.fingerprint)}
              aria-label={reactionAria(nm.label, names, remote)}
              aria-pressed={fprs.includes(S.identity.fingerprint)}
              onclick={(ev) => reactWithBounce(emoji, ev)}
              oncontextmenu={(ev) => whoReacted(emoji, fprs)(ev)}
              use:stopTouch
              use:longpress={{ handler: whoReacted(emoji, fprs) }}
            >
              <span class="remoji" class:bounce={bounced === emoji} onemojifail={() => (failedRemoji = new Set(failedRemoji).add(emoji))}>
                {#if cimg}<img class="cemoji" src={cimg} alt={emoji} draggable="false" />
                {:else if animFor(emoji) && !failedRemoji.has(emoji)}<img
                    class="remoji-img"
                    draggable="false"
                    src="/twemoji/{twemojiCode(emoji)}.svg"
                    data-anim={animFor(emoji)}
                    alt={emoji}
                  />
                {:else}{emoji}{/if}
              </span>
              <!-- keyed so the count re-mounts (and animates) when it changes -->
              {#key fprs.length + remote}<span class="rcount" class:ticked={drawnWith.get(emoji) !== fprs.length + remote}
                  >{fprs.length + remote}</span
                >{/key}
            </button>
            <!-- What this is and who put it there, on hover or keyboard focus.
                 The pill's own aria-label already says all of it, so the card
                 is hidden from assistive tech except its one control. -->
            <span class="react-who">
              <span class="rw-head" aria-hidden="true">
                <span class="rw-big">
                  {#if cimg}<img src={cimg} alt="" />{:else}{emoji}{/if}
                </span>
                <span class="rw-names">
                  <span class="rw-code">{nm.code ? `:${nm.code}:` : nm.label}</span>
                  {#if nm.custom}<span class="rw-label">Custom emoji</span>
                  {:else if nm.code && labelAddsToCode(nm)}<span class="rw-label">{sentenceCase(nm.label)}</span>{/if}
                </span>
              </span>
              <span class="rw-by">
                {#if remote}<span class="rw-remote" aria-hidden="true">{remote} on Discord{names.length ? " · " : ""}</span>{/if}
                <span aria-hidden="true">{who.rest ? `${who.shown.join(", ")} and ` : who.text}</span
                >{#if who.rest}<button
                    type="button"
                    class="rw-others"
                    aria-label="Everyone who reacted with {nm.label}"
                    onclick={(ev) => whoReacted(emoji, fprs)(atControl(ev))}
                  >{othersText(who.rest)}</button
                  >{/if}{#if remote && names.length}<span aria-hidden="true">{" here"}</span>{/if}
              </span>
            </span>
          </span>
        {/each}
      </div>
    {/if}

    {#if threads?.length}
      <!-- The message's threads, one chip each: the way into a side
           conversation from the message it is about. -->
      <div class="thread-chips">
        {#each threads as t (t.id)}
          <button type="button" class="thread-chip" onclick={() => jumpToChannel(t.id)}>
            <Icon name="forum" size={13} />
            <span class="tc-name"><bdi>{t.name}</bdi></span>
            <Icon name="chevron" size={11} />
          </button>
        {/each}
      </div>
    {/if}

    {#if threadPrompt}
      <!-- The whole ceremony a thread needs is one line: a title. A modal would
           also hide the message the thread is about — which is exactly what the
           title is written from. -->
      <div class="thread-prompt" use:keySurface>
        <span class="tp-icon"><Icon name="forum" size={14} /></span>
        <!-- The caret goes here, and it took a real focus action to make that
             true. `autofocus` is dead on an element inserted after parse, and
             the context menu's focus RESTORE lands on the message row a beat
             after this prompt mounts — so the title you typed went into the
             message draft and Enter posted it to the channel. Publicly. -->
        <input
          class="tp-input"
          placeholder="Thread title"
          aria-label="Thread title"
          value={threadTitle}
          oninput={onThreadTitle}
          use:focusOnMount={{ skip: S.isMobile }}
          onkeydown={(e) => {
            if (e.key === "Enter") createThreadFromMessage();
            else if (e.key === "Escape") threadPrompt = false;
          }}
        />
        <button type="button" class="tp-btn" onclick={() => (threadPrompt = false)}>Cancel</button>
        <button
          type="button"
          class="tp-btn go"
          onclick={createThreadFromMessage}
          disabled={threadBusy || !threadTitle.trim()}
        >
          {threadBusy ? "Creating…" : "Create"}
        </button>
      </div>
    {/if}
  </div>

  {#if coarse}
    <!-- Swipe-to-reply affordance. In-flow zero-width flex child, NOT absolute
         against .msg: the row's own box is a degenerate sliver (see fxOnView),
         so only child boxes anchor anything trustworthy. The dot paints just
         past the row's right edge — the feed's overflow-x:hidden clips it until
         the leftward slide carries it on screen. -->
    <span class="swipe-hint" aria-hidden="true">
      <span class="swipe-hint-dot"><Icon name="reply" size={14} /></span>
    </span>
  {/if}

  <!-- Hover toolbar. Built only where hovering is a thing.
       This is ~33 nodes per row and it used to be built on every row of every
       feed and then hidden with display:none on phones — on a 200-row channel
       that is the majority of the DOM, paid for in parse, layout and memory by
       the device least able to afford it. The mobile entry point is the
       long-press sheet (messageMenu), which carries every action this bar has
       and several it never had, so nothing is lost by not drawing it. -->
  {#if !S.isMobile && !m.deleted && S.editing?.id !== m.id}
    <!-- Seven controls: three reactions, Add reaction, Reply, Start thread, ⋯.
         Holding Shift swaps Edit, Pin and Delete in after Reply (the root's
         data-shift-held, see the module script); every one of them is also in
         the ⋯ menu, which is where a keyboard or a menu-first reader finds
         them. Forward lives in the menu. -->
    <div class="msg-actions" role="toolbar" aria-label="Message actions">
      {#if reactable}
        {#each quickEmojis as e (e)}
          <button class="emoji-btn" class:bounce={bounced === e} use:tooltip aria-label="React {e}" onclick={(ev) => reactWithBounce(e, ev)}>{e}</button>
        {/each}
        <span class="sep"></span>
        <button use:tooltip aria-label="Add reaction" onclick={() => (S.pickerTarget = m)}>
          <Icon name="smile" size={16} />
        </button>
      {/if}
      <button use:tooltip aria-label="Reply" onclick={() => (S.replyingTo = m)}>
        <Icon name="reply" size={16} />
      </button>
      {#if isOwn && !uneditableReason(m.content)}
        <button class="shift-only" use:tooltip aria-label="Edit" onclick={startEdit}><Icon name="edit" size={16} /></button>
      {/if}
      {#if canPin}
        <button
          class="shift-only"
          class:on={m.pinned}
          use:tooltip
          aria-label={m.pinned ? "Unpin" : "Pin"}
          onclick={() => api.pinMessage(m.channelId, m.id)}
        >
          <Icon name={m.pinned ? "pinFilled" : "pin"} size={16} />
        </button>
      {/if}
      {#if isOwn || canDeleteOthers}
        <button
          class="shift-only danger"
          use:tooltip={isOwn ? "Delete" : "Delete (moderator)"}
          aria-label="Delete"
          onclick={(e) => deleteMsg(m, { now: e.shiftKey })}
        >
          <Icon name="trash" size={16} />
        </button>
      {/if}
      {#if canThread}
        <button
          use:tooltip
          aria-label="Start a thread"
          onclick={() => {
            threadTitle = "";
            threadPrompt = true;
          }}
        >
          <Icon name="forum" size={16} />
        </button>
      {/if}
      <!-- The only survivor in a narrow feed, where it stands in for the whole
           bar — so it opens the full message menu there rather than the ⋯
           shortlist, which assumes the bar is beside it. -->
      <button
        class="more-btn"
        use:tooltip
        aria-label="More"
        onclick={(ev) =>
          ev.currentTarget.closest(".feed")?.classList.contains("bar-narrow")
            ? messageMenu(ev)
            : moreMenu(ev)}
      >
        <Icon name="dots" size={16} />
      </button>
    </div>
  {/if}
</div>

<style>
  /* Row rhythm comes from the density vars in app.css (Appearance setting).
     Groups are made here, in the markup: a row that starts a group (it wears
     its author's name) carries the group gap above it, and a continuation row
     carries none. The feed itself has no gap between rows, so nothing has to
     pull a row back up against one. */
  .msg {
    display: flex;
    gap: var(--sp-3);
    position: relative;
    padding: var(--msg-pad-y, 2px) 0;
    border-radius: var(--radius-sm);
    --av: 36px;
  }
  .msg:not(.compact) {
    margin-top: var(--msg-gap, 16px);
  }
  /* Row highlight is a pointer affordance, and Chromium latches :hover onto the
     last element a finger touched — unguarded, the message you last tapped
     stayed lit forever and read as a selection the app doesn't have. */
  @media (pointer: fine) {
    .msg:hover {
      background: var(--msg-surface-hover);
    }
  }
  /* ---- @you, and the words you asked about ----
     One look for "this is aimed at you": the accent wash and a 2px accent bar
     on the row's start edge (the wash alone is ~1.1:1 against the canvas, so
     it never ships without the bar). The margin and padding cancel, so the
     wash reaches into the feed's gutter without moving the row's content. The
     :root[data-theme] prefix outranks app.css's pack hover fill, which would
     otherwise wipe the wash off the row under the pointer. */
  :global(:root[data-theme]) .msg.mentions-me,
  :global(:root[data-theme]) .msg.alerts-me {
    background: var(--mention-wash);
    margin-left: calc(-1 * var(--sp-2));
    padding-left: var(--sp-2);
    margin-right: calc(-1 * var(--sp-2));
    padding-right: var(--sp-2);
    border-radius: 0;
  }
  @media (pointer: fine) {
    :global(:root[data-theme]) .msg.mentions-me:hover,
    :global(:root[data-theme]) .msg.alerts-me:hover {
      background: color-mix(in srgb, var(--accent) 12%, transparent);
    }
  }
  /* The message a phone is editing in the composer: lit, so the words in the
     box below can be matched to the row they will replace. */
  .msg.being-edited {
    background: color-mix(in srgb, var(--accent) 6%, transparent);
    box-shadow: inset 3px 0 0 var(--accent);
    transition: background var(--dur-standard) ease-out;
    margin-left: calc(-1 * var(--sp-2));
    padding-left: var(--sp-2);
    margin-right: calc(-1 * var(--sp-2));
    padding-right: var(--sp-2);
  }
  .msg.mentions-me::before,
  .msg.alerts-me::before {
    content: "";
    position: absolute;
    left: 0;
    top: 0;
    bottom: 0;
    width: 2px;
    background: var(--accent-hover);
  }
  /* ---- the row a menu is about ----
     A menu opens at the cursor and says nothing about what it belongs to, and
     these rows are one line of text tall: "Delete" over a feed of near-
     identical messages is a fair question of which one. The mark is the hover
     ground raised a step plus a hairline the hover state never draws, so it
     reads as "this one, and it is held" rather than as a stronger hover — and
     it is drawn for the ⋯ menu too, which is the same menu about the same row.
     `data-menu-target` is stamped by openContextMenu (lib/state.svelte.js) for
     as long as the menu is up; :global keeps the compiler from pruning a
     selector that never appears in this file's markup. Listed after the hover
     rules, and again for @you, so it wins on both grounds. */
  :global(:root[data-theme]) .msg:global([data-menu-target]) {
    background: color-mix(in srgb, var(--bg-3) 78%, transparent);
    box-shadow: inset 0 0 0 1px var(--border);
  }
  /* The row is the feed's roving tab stop (see the `tabbable` prop). The ring
     is drawn INSIDE it: the row runs the full width of the feed, and the app's
     2px outward offset would land in the column's overflow-x:hidden and be
     sliced off on both sides. */
  .msg:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -2px;
  }
  /* Someone else's newest message, arriving while you watch (see
     MessageList): the same 3px rise and fade your own pending row makes. Never
     on a channel's first page, never on your own message (its pending row
     already arrived). Reduced motion zeroes it. */
  .msg.enter {
    animation: msg-in var(--dur-standard) var(--ease-out) backwards;
  }
  @keyframes msg-in {
    from {
      opacity: 0;
      translate: 0 3px;
    }
  }
  /* Also the spacer that keeps a grouped row's text aligned under the author's,
     which is why it survives on touch even with nothing rendered in it — the
     send time moves to the long-press sheet's title there. */
  .gutter-time {
    /* 38px is the avatar's width, not a guess — it is what keeps a grouped
       row's text under the text of the row that names its author, so it cannot
       simply grow. The 12-hour clock used to wrap its meridiem onto a second
       line inside it and make the row taller on hover; dropping the leading
       zero (see fmtClock) is what makes "7:28 PM" fit. "12:49 PM" still does
       not, and right-aligned text that overflows spills to the RIGHT — into
       the message's first word. A flex box packed to its end overflows at its
       start instead, so the overhang goes left into the feed's own gutter. */
    display: flex;
    justify-content: flex-end;
    width: var(--av);
    font-size: var(--fs-tiny);
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
    letter-spacing: -0.02em;
    text-align: right;
    white-space: nowrap;
    opacity: 0;
    flex-shrink: 0;
    padding-top: 3px;
  }
  .msg.compact:focus-visible .gutter-time,
  .msg.emote-row:focus-visible .gutter-time {
    opacity: 1;
  }
  @media (pointer: fine) {
    .msg.compact:hover .gutter-time,
    .msg.emote-row:hover .gutter-time {
      opacity: 1;
    }
  }
  /* Compact density draws no faces: the name line leads every group, and a
     continuation row starts at the same edge as the text above it. */
  :global(:root[data-density="compact"]) .msg .av-btn,
  :global(:root[data-density="compact"]) .msg .gutter-time {
    display: none;
  }
  /* With no face at its start a compact row's text began at the row's edge,
     where the inset focus ring drew straight through the first letter. */
  :global(:root[data-density="compact"]) .msg {
    padding-inline: var(--sp-2);
  }
  .msg-main {
    min-width: 0;
    flex: 1;
  }
  /* The other two things the hover bar can land on: the quoted line above a
     reply, and the author/time header. Both are short in practice and both are
     at the row's top, which is exactly where the bar is, so both stop where the
     action gutter starts. The measure does not apply to them — a name is not
     prose. */
  .msg-head {
    max-width: calc(100% - var(--act-gutter, 0px));
  }
  /* The quote: a quiet card under the byline, tied to the message by a spine
     on its leading edge, with room on both sides so it reads as a thing the
     message points at rather than the tail of the line above or the head of
     the body below. It hugs its content, up to the action gutter. Logical
     edges throughout, so an RTL layout mirrors it. */
  .reply-ref {
    position: relative;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: fit-content;
    max-width: min(100%, calc(100% - var(--act-gutter, 0px)), 640px);
    min-width: 0;
    margin: 4px 0 6px;
    padding: 4px 10px 4px 12px;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    text-align: start;
    background: color-mix(in srgb, var(--text) 4.5%, transparent);
    border: none;
    border-radius: var(--radius-sm);
    border-start-start-radius: 3px;
    border-end-start-radius: 3px;
    cursor: pointer;
    transition:
      background var(--dur-quick) ease,
      color var(--dur-quick) ease;
  }
  /* The spine: a rounded 3px bar inset from the card's own edge. */
  .reply-ref::before {
    content: "";
    position: absolute;
    inset-block: 4px;
    inset-inline-start: 0;
    width: 3px;
    border-radius: 3px;
    /* In the quoted person's own colour, faded: whose words these are, at a
       glance down a busy channel, without a second name-coloured shout. */
    background: color-mix(in srgb, var(--spine, var(--text-faint)) 70%, transparent);
    transition: background var(--dur-quick) ease;
  }
  .reply-ref > :global(.ql) {
    flex: 0 1 auto;
  }
  /* Where the click goes, said on hover: an arrow up to the original. */
  .reply-go {
    display: inline-flex;
    flex-shrink: 0;
    color: var(--accent-hover);
    opacity: 0;
    translate: 0 2px;
    transition:
      opacity var(--dur-quick) ease,
      translate var(--dur-quick) ease;
  }
  @media (pointer: fine) {
    .reply-ref:hover {
      background: color-mix(in srgb, var(--text) 8%, transparent);
    }
    .reply-ref:hover::before {
      background: var(--accent);
    }
    .reply-ref:hover :global(.ql-snip:not(.ql-note)) {
      color: var(--text);
    }
    .reply-ref:hover .reply-go {
      opacity: 1;
      translate: 0 0;
    }
  }
  .reply-ref:focus-visible .reply-go {
    opacity: 1;
    translate: 0 0;
  }
  /* Touch's only feedback that the jump registered. */
  .reply-ref:active {
    background: color-mix(in srgb, var(--accent) 16%, transparent);
    color: var(--text);
  }
  .reply-ref:active::before {
    background: var(--accent);
  }
  :global(:root[data-motion="reduced"]) .reply-go {
    transition: none;
  }
  .msg-head {
    display: flex;
    gap: var(--sp-2);
    align-items: baseline;
    min-width: 0;
  }
  .av-btn {
    background: transparent;
    border: none;
    padding: 0;
    border-radius: 50%;
    cursor: pointer;
    flex-shrink: 0;
    align-self: flex-start;
  }
  .av-btn:hover {
    background: transparent;
  }
  .av-btn {
    margin-top: 2px;
  }
  .sender {
    background: transparent;
    border: none;
    padding: 0;
    font: inherit;
    font-size: var(--fs-body);
    font-weight: 600;
    color: var(--text);
    cursor: pointer;
    text-align: start;
    /* A name is never cut in the feed: a long one wraps with the line, so the
       person is always who the row says. */
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .msg-head .time,
  .msg-head .guest-badge,
  .msg-head .ann-badge,
  .msg-head .verify-check,
  .msg-head .unsigned-mark,
  .msg-head .pin-mark {
    flex-shrink: 0;
  }
  /* The transparent background is not decoration — it cancels the global button
     hover fill, which Chromium would otherwise latch onto a tapped name. Only
     the underline is pointer-only. */
  .sender:hover {
    background: transparent;
  }
  @media (pointer: fine) {
    .sender:hover {
      text-decoration: underline;
    }
  }
  /* Marks the row as the guild speaking rather than a person — quiet, since
     the guild's name and icon already carry the point. */
  .guild-name {
    font-weight: 700;
    color: var(--text);
    cursor: default;
  }
  .ann-badge {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 0 6px;
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
    color: var(--text-muted);
    font-size: var(--fs-micro);
    font-weight: 600;
  }
  .verify-check {
    display: inline-flex;
    align-items: center;
    color: var(--ok-text);
  }
  /* The counterpart to .verify-check, and deliberately the same weight: a bare
     tinted glyph, not a filled pill. This is the moderation log's verdict
     treatment (icon + semantic colour token, --warn-text for "the signature is
     not the problem, the absence of one is") rather than a banner. A backfilled
     channel can be hundreds of rows deep, and a shouting badge on every one of
     them would be read as chrome and stop being read at all. */
  /* The bridge's own row whose Discord origin did not check out: a quiet
     warning-tinted note beside the name, worded, since a bare glyph on a row
     that otherwise looks like the bridge talking would explain nothing. */
  .unattributed-mark {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
    font-size: var(--fs-micro);
    color: var(--warn-text, var(--text-faint));
  }
  /* Quiet ink (MIGRATION-DISCORD 2.18): a name that is not a member here,
     an old name on a mirrored row or a member who has left, is drawn in the
     secondary text colour. Full ink is someone you can open. */
  .sender.quiet {
    color: var(--text-muted);
  }
  .unprotected-mark {
    font-size: var(--fs-tiny);
    color: var(--warn-text);
  }
  .unsigned-mark {
    display: inline-flex;
    align-items: center;
    color: var(--text-faint);
  }
  .time {
    font-size: var(--fs-tiny);
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .pin-mark {
    color: var(--text-faint);
  }
  /* A guest is visibly not a member: muted name, an explicit badge, no
     fingerprint (they have no key to show). */
  .guest-name {
    color: var(--text);
    cursor: default;
    background: none;
    border: none;
    padding: 0;
    font: inherit;
    font-weight: 600;
  }
  .guest-badge {
    padding: 0 6px;
    font-size: var(--fs-micro);
    font-weight: 600;
    line-height: 16px;
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
    color: var(--text-muted);
  }
  .guest-av {
    display: inline-flex;
    cursor: default;
  }
  .pin-mark.inline {
    float: right;
  }
  /* A grouped continuation row has no header to hang the mark off, so its mark
     trails the text instead — the position "(edited)" already occupies. Floating
     it to the far edge, the way a pin does, put a column of warning glyphs an
     inch from the words they were about: fine for a pin, which is rare, and
     wrong for this, which can be every row of a backfilled channel. */
  .unsigned-mark.trailing {
    margin-left: 5px;
    vertical-align: -1px;
  }
  .body {
    margin-top: 2px;
    white-space: pre-wrap;
    word-break: break-word;
    /* The reading size, and the one thing the density setting is FOR. The
       comfortable rung's own comment says "nothing but the feed's own rhythm
       and its content size moves" — but the message body never named the token,
       so it inherited a flat 16px on all three rungs and the only thing the
       control resized was the chrome around the conversation (menus, sheet
       titles, the channel list, all of which do name --fs-body). Measured on
       the phone: 14.5 / 16 / 16.5 declared, 16px painted on every rung. Cozy is
       16px, so the default is unchanged by naming it. */
    font-size: var(--fs-body);
    /* Comfortable reading measure for multi-line messages — roomier than the
       default without stretching single-line rows noticeably.
       Arabic and Persian sit taller than Latin at the same size: the diacritics
       climb above the letterform and the descenders drop well below it, so 1.45
       clipped them against the row above. */
    line-height: 1.5;
    /* The reading measure (app.css defines the token and the reasoning) and the
       action gutter (see `.msg-actions`), whichever bites first. On the row's
       TEXT, so attachments, cards and the reaction pills keep the width they
       had; an RTL body still starts at the author's edge because the BOX is
       capped, not the text inside it, and `text-align: start` aligns within a
       box that begins where the avatar leaves off. */
    max-width: min(var(--measure, 92ch), calc(100% - var(--act-gutter, 0px)));
    /* A one-line right-to-left message sits beside the face that wrote it
       instead of at the far edge of the measure. */
    width: fit-content;
    /* Direction is resolved per line — see the bidi section of app.css, which
       covers every rendered-prose container rather than just this one. */
  }
  /* The alert word inside the row the alert tinted. Same element and the same
     idea as a search hit, in the alert's own colour rather than the accent —
     the row's tint already said "you asked to be told", and this points at the
     word that told it. :global because the mark is inserted into rendered html,
     which Svelte's scoper never sees. */
  .body :global(mark) {
    background: var(--accent-soft);
    color: var(--text);
    font-weight: 600;
    border-radius: 3px;
    padding: 0 1px;
  }
  .reveal-btn {
    margin-left: var(--sp-2);
    padding: 1px 8px;
    font-size: var(--fs-small);
    border: 1px solid var(--border);
    border-radius: 999px;
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    vertical-align: middle;
  }
  .reveal-btn:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  .revealed-tag {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    margin-right: 7px;
    padding: 0 6px;
    font-size: var(--fs-micro);
    font-style: normal;
    border-radius: var(--radius-sm);
    background: var(--accent-soft);
    color: var(--text-muted);
  }
  .revealed-text {
    color: var(--text);
    font-style: normal;
    white-space: pre-wrap;
  }
  .body.deleted {
    color: var(--text-muted);
  }
  /* A deleted message a moderator can reveal: hint it's interactive. */
  .body.deleted.revealable {
    cursor: pointer;
  }
  .body.deleted.revealable em {
    border-bottom: 1px dashed color-mix(in srgb, var(--accent) 45%, transparent);
    transition: color var(--dur-standard) ease;
  }
  .body.deleted.revealable:hover em {
    color: var(--accent-hover);
  }
  /* Expired = gone by a timer, on purpose. A faint accent tint sets it apart
     from a plain "deleted" tombstone. */
  .disappeared {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    font-style: italic;
    color: color-mix(in srgb, var(--accent) 55%, var(--text-faint));
  }
  .disappeared :global(svg) {
    opacity: 0.8;
  }
  .body.folded {
    max-height: calc(var(--fs-body) * 1.5 * 20);
    overflow: hidden;
  }
  .fold-btn {
    display: block;
    margin-top: 2px;
    padding: 0;
    border: none;
    background: transparent;
    color: var(--accent-hover);
    font-size: var(--fs-compact);
    font-weight: 500;
    cursor: pointer;
  }
  .fold-btn:hover {
    text-decoration: underline;
  }
  .eph-hint {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    margin-top: 2px;
    font-size: var(--fs-micro);
    color: var(--text-faint);
    user-select: none;
  }
  .eph-hint :global(svg) {
    opacity: 0.8;
  }
  /* A move whose board is drawn further down the feed, and a proposal that was
     refused. Both are asides, deliberately quiet: a game people are playing
     should not fill the channel with a row per turn. */
  .gamenote {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    margin-top: 2px;
    font-size: var(--fs-micro);
    color: var(--text-faint);
    user-select: none;
  }
  .gamenote.bad {
    color: var(--warn-text);
  }
  .gn-who {
    color: var(--text-muted);
    font-weight: 600;
  }
  .gamenote :global(svg) {
    opacity: 0.8;
  }
  .thread-chips {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
    margin-top: var(--sp-1);
  }
  .thread-chip {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    max-width: 320px;
    height: 28px;
    padding: 0 var(--sp-2);
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
    background: var(--bg-2);
    color: var(--text-muted);
    font-size: var(--fs-small);
  }
  .tc-name {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text);
    font-weight: 500;
  }
  @media (pointer: fine) {
    .thread-chip:hover {
      border-color: var(--border-strong);
      color: var(--text);
    }
  }
  .edit-wrap {
    position: relative; /* anchors the picker and the suggestion list */
  }
  /* The emoji button hangs off the TEXTAREA, not off the wrap: the formatting
     bar sits above it now, and a button measured from the wrap's top edge
     landed on the bar's buttons instead of in the box's corner. */
  .edit-field {
    position: relative;
  }
  .edit-input.autofit {
    field-sizing: content;
    max-height: 220px;
  }
  /* The shared picker defaults to composer placement (bottom:54px); in the
     edit context anchor it just above the box — or just below when the
     message sits too close to the top of the window to fit it above.
     Mouse-only: the picker is position:absolute inside the feed, which is a
     clipping scroll container, and the 460px flip threshold below is a desktop
     window height. On a phone EmojiPicker has its own fixed bottom-panel
     presentation — these rules matched it at equal specificity and whichever
     came last in the bundle won, which is not a decision CSS order should be
     making. Scoped out, the panel takes over. */
  @media (pointer: fine) {
    .edit-wrap :global(.picker) {
      bottom: calc(100% + 6px);
      top: auto;
      right: 0;
    }
    .edit-wrap.pick-below :global(.picker) {
      top: calc(100% + 6px);
      bottom: auto;
    }
  }
  .edit-input {
    margin-top: 2px;
    width: 100%;
    box-sizing: border-box;
    resize: vertical;
    min-height: 38px;
    font-family: inherit;
    line-height: 1.4;
    padding-right: 34px; /* keep text clear of the emoji button */
  }
  .edit-emoji {
    position: absolute;
    top: 8px;
    right: 6px;
    display: grid;
    place-items: center;
    width: 26px;
    height: 26px;
    padding: 0;
    line-height: 0;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--text-faint);
    cursor: pointer;
    transition:
      color var(--dur-quick) ease,
      background var(--dur-quick) ease;
  }
  .edit-emoji:hover {
    color: var(--text);
    background: var(--bg-3);
  }
  .edit-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-top: 5px;
  }
  .edit-hint {
    font-size: var(--fs-small);
    color: var(--text-faint);
    margin-top: 0;
  }
  .edit-link {
    padding: 0;
    font-size: inherit;
  }
  /* A narrow window that is not a phone still edits in the row (a phone
     edits in the composer): a finger-sized emoji button and room for it. */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .edit-emoji {
      top: 5px;
      width: 40px;
      height: 40px;
    }
    .edit-input {
      padding-right: 48px;
    }
  }
  /* Start-Thread's one-line prompt: same quiet chrome as the edit box, sized
     to sit under the message it threads off rather than over it. */
  .thread-prompt {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-top: 6px;
    padding: 5px 8px;
    background: var(--bg-1);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    max-width: 440px;
    transition:
      border-color var(--dur-standard) ease,
      box-shadow var(--dur-standard) ease;
  }
  .thread-prompt:focus-within {
    border-color: var(--accent);
    box-shadow: 0 0 0 3px var(--accent-soft);
  }
  .tp-icon {
    display: inline-flex;
    color: var(--text-faint);
    flex-shrink: 0;
  }
  .thread-prompt .tp-input {
    flex: 1;
    min-width: 0;
    padding: 3px 4px;
    font-family: inherit;
    font-size: var(--fs-ui);
    color: var(--text);
    background: transparent;
    border: none;
    box-shadow: none;
    outline: none;
  }
  .tp-btn {
    padding: 3px 10px;
    font-size: var(--fs-small);
    font-weight: 600;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    color: var(--text-muted);
    flex-shrink: 0;
  }
  .tp-btn:hover {
    background: color-mix(in srgb, var(--text) 14%, var(--bg-3));
    color: var(--text);
  }
  .tp-btn.go {
    background: var(--accent);
    color: var(--accent-fg);
  }
  .tp-btn.go:hover:not(:disabled) {
    background: var(--accent-hover);
  }
  .tp-btn:disabled {
    opacity: 0.6;
  }
  @media (pointer: coarse), (max-width: 768px) {
    .thread-prompt {
      max-width: none;
      flex-wrap: wrap;
    }
    .tp-btn {
      min-height: var(--tap-min);
      padding: 10px 16px;
      font-size: var(--fs-ui);
    }
  }

  /* :shortcode autocomplete inside the edit box (composer parity). */
  .edit-suggest {
    position: absolute;
    left: 0;
    bottom: calc(100% + 4px);
    min-width: 220px;
    max-width: 320px;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-pop);
    padding: var(--sp-1);
    display: flex;
    flex-direction: column;
    z-index: 30;
  }
  .es-item {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    padding: 5px 8px;
    background: transparent;
    border: none;
    border-radius: var(--radius-sm);
    color: var(--text);
    font-size: var(--fs-ui);
    text-align: left;
    cursor: pointer;
  }
  .es-item:hover,
  .es-item.sel {
    background: var(--accent-soft);
  }
  .es-emoji {
    font-size: 16px;
    width: 20px;
    text-align: center;
  }
  .es-enter {
    margin-left: auto;
    font-size: var(--fs-tiny);
    color: var(--text-faint);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: 0 4px;
  }
  .reactions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
    margin-top: var(--sp-1);
  }
  .reaction {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    height: 26px;
    background: transparent;
    border: 1px solid var(--border);
    color: var(--text-muted);
    padding: 0 9px 0 7px;
    font-size: var(--fs-small);
    border-radius: 999px;
    transition:
      border-color var(--dur-quick) ease,
      background var(--dur-quick) ease;
  }
  /* A reaction arriving lands: 0.9 to 1 on the lift curve. */
  .reaction.fresh {
    animation: pill-in var(--dur-standard) var(--ease-lift);
  }
  @media (pointer: fine) {
    .reaction:hover {
      border-color: var(--text-faint);
      background: var(--bg-3);
    }
  }
  /* A brought-over row's counts: read, not pressed. */
  .reaction.still {
    cursor: default;
  }
  .reaction:active {
    filter: brightness(1.12);
  }
  /* Yours, in YOUR accent: the one place a reaction says "you". */
  .reaction.mine {
    border-color: color-mix(in srgb, var(--accent-hover) 55%, transparent);
    background: var(--accent-soft);
  }
  @media (pointer: fine) {
    .reaction.mine:hover {
      border-color: var(--accent-hover);
      background: var(--accent-soft);
    }
  }
  .reaction.mine .rcount {
    color: var(--accent-hover);
  }
  /* The emoji is noticeably larger than the count — the glyph is the thing you
     read at a glance. Overrides the pill's 13px font. */
  .remoji {
    display: inline-flex;
    line-height: 1;
    font-size: 15px;
    /* On a daylight ground a pale glyph gets an edge (app.css). */
    filter: var(--emoji-edge, none);
  }
  /* Sized to match the character it replaces, so a pill doesn't change shape
     depending on whether that emoji happens to have an animation. */
  .remoji-img {
    width: 15px;
    height: 15px;
    object-fit: contain;
    display: block;
  }
  .rcount {
    display: inline-block;
    min-width: 1ch;
    text-align: center;
    font-size: var(--fs-small);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }
  /* A count that changed ticks into place (it re-mounts on {#key}). */
  .rcount.ticked {
    animation: count-in var(--dur-move) var(--ease-out);
  }
  /* Click-bounce for the emoji you just tapped (pill glyph + quick bar). */
  .remoji.bounce,
  .msg-actions .emoji-btn.bounce {
    animation: emoji-tap var(--dur-move) var(--ease-out);
  }
  @keyframes pill-in {
    from {
      scale: 0.9;
      opacity: 0;
    }
  }
  @keyframes count-in {
    from {
      translate: 0 -4px;
      opacity: 0;
    }
  }
  /* The emoji you tapped answers once: a small swell and back. It used to
     spin and bounce for almost half a second, in the middle of the feed. */
  @keyframes emoji-tap {
    40% {
      scale: 1.15;
    }
  }
  .react-wrap {
    position: relative;
    display: inline-flex;
  }
  /* What-and-who card, on hover or keyboard focus: the emoji large, its name,
     then who. Reachable by the pointer (the ::after bridges the gap under it)
     because "and 2 others" opens the full list. */
  .react-who {
    position: absolute;
    bottom: calc(100% + 6px);
    left: 0;
    z-index: 30;
    width: max-content;
    min-width: 150px;
    max-width: 260px;
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-pop);
    font-size: var(--fs-small);
    color: var(--text);
    text-align: start;
    /* Hover-intent: opacity/visibility (not display) so it can fade IN after a
       short delay and fade OUT smoothly. The delay stops the card strobing as
       the pointer sweeps across a row of reaction pills. */
    opacity: 0;
    visibility: hidden;
    transform: translateY(4px);
    transition:
      opacity var(--dur-standard) ease,
      transform var(--dur-standard) ease,
      visibility 0s linear var(--dur-standard);
  }
  .react-who::after {
    content: "";
    position: absolute;
    inset-inline: 0;
    top: 100%;
    height: 8px;
  }
  @media (pointer: fine) {
    .react-wrap:hover .react-who {
      opacity: 1;
      visibility: visible;
      transform: translateY(0);
      transition:
        opacity var(--dur-standard) ease var(--dur-calm),
        transform var(--dur-standard) ease var(--dur-calm),
        visibility 0s;
    }
  }
  /* Keyboard focus shows it at once — no sweep to debounce. Not :focus-within:
     a mouse click focuses the pill too, and the card is the hover's job then. */
  .react-wrap:has(:focus-visible) .react-who {
    opacity: 1;
    visibility: visible;
    transform: translateY(0);
    transition: none;
  }
  .rw-head {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 0;
  }
  .rw-big {
    flex: none;
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    font-size: 30px;
    line-height: 1;
    filter: var(--emoji-edge, none);
  }
  .rw-big img {
    width: 32px;
    height: 32px;
    object-fit: contain;
  }
  .rw-names {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
  }
  .rw-code {
    font-weight: 600;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .rw-label {
    color: var(--text-muted);
    overflow-wrap: anywhere;
  }
  .rw-by {
    color: var(--text-muted);
    line-height: 1.4;
    overflow-wrap: anywhere;
  }
  .rw-remote {
    color: var(--text);
    font-weight: 600;
  }
  .rw-others {
    display: inline;
    padding: 0;
    border: 0;
    background: none;
    font: inherit;
    font-weight: 600;
    color: var(--text);
    cursor: pointer;
    text-decoration: underline;
    text-decoration-color: var(--text-faint);
    text-underline-offset: 2px;
  }
  .rw-others:hover {
    text-decoration-color: currentColor;
  }
  /* The bar lives INSIDE the row it acts on. It used to hang 16px above, which
     put an opaque plate on whatever was there: the last line of the previous
     message (14px of it in #arabic-corner, where the text is right-aligned and
     therefore always underneath), the "created this channel" system row, and
     the unread divider's own MARK AS READ button. A popper-style flip is the
     usual answer and is not one here: flipping down covers the NEXT row
     instead, and there is no third direction. Nor is there room to overlap
     into — a grouped row pulls itself up with -10px against a 12px gap, so the
     gap between two continuation rows is two pixels, and one pixel in the
     Compact density.
     Inside the row it stopped covering neighbours and started covering its own.
     Measured: a 317x35 plate against a 22px author line and a 23px first body
     line means 13px of every hovered message's own text at 100%, the author's
     name and the whole first line at 150%, and both in any pane narrow enough
     that the text reaches the right edge — the forum post panel, a narrow DM.
     There is no anchor that fixes this, because an opaque 35px plate does not
     fit in a 15px gap or a 22px line. So the row stops putting text where the
     bar goes: `--act-gutter` is reserved at the row's right edge and the text —
     the quoted reply line, the header, the body — ends before it. The bar is
     then over nothing, at every width, every density, every UI scale, and on a
     grouped continuation row that has no header to hide behind.
     A 250px reservation is affordable in a wide pane (the measure caps the text
     first in a 1920 DM, and 1440 with the inspector docked reads at ~62) and absurd in a
     483px forum panel, so a narrow feed gets `.bar-narrow` instead: the bar
     collapses to its ⋯, which opens the full message menu — the same menu the
     right-click and the phone's long-press open, carrying reply, reactions,
     edit and the rest. 34px of gutter buys that, and nothing is lost but the
     one-click emoji. */
  .msg-actions {
    position: absolute;
    /* Half over the gap above the row: the author line under it is capped
       short of the gutter, so the bar sits over nothing it would hide. */
    top: -14px;
    right: 4px;
    display: flex;
    align-items: center;
    gap: 2px;
    opacity: 0;
    visibility: hidden;
    /* Sits ON the message it acts on, so it must not let it through. */
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: 3px;
    box-shadow: var(--shadow-pop);
    z-index: 5;
    /* Instant in, a short fade out: a hover reveal never delays a click. */
    transition:
      opacity var(--dur-quick) ease,
      visibility 0s linear var(--dur-quick);
  }
  .msg:hover .msg-actions,
  .msg:focus-within .msg-actions,
  .msg:global([data-menu-target]) .msg-actions {
    opacity: 1;
    visibility: visible;
    transition: none;
  }
  /* …but only one of them: the pointer's row or the focused row, whichever
     moved last (MessageList's data-bar-src). An open menu keeps its row's bar. */
  :global(.feed[data-bar-src="hover"]) .msg:focus-within:not(:hover):not(:global([data-menu-target])) .msg-actions,
  :global(.feed[data-bar-src="focus"]) .msg:hover:not(:focus-within):not(:global([data-menu-target])) .msg-actions {
    opacity: 0;
    visibility: hidden;
  }
  .msg-actions .shift-only {
    display: none;
  }
  :global(:root[data-shift-held]) .msg-actions .shift-only {
    display: grid;
  }
  /* Narrow feed: one button, and it opens everything. */
  :global(.feed.bar-narrow) .msg-actions > :not(.more-btn) {
    display: none;
  }
  /* ---- phone ------------------------------------------------------------
     Touch devices have no hover — a tap would emulate it and pop the action bar
     up right under the finger, causing accidental reacts/replies. Long-press
     (action sheet) is the mobile entry point instead, and it now carries
     everything the bar does plus the link/code/timestamp cases hover never had.
     The bar is no longer rendered at all here (see the !S.isMobile gate on the
     markup), so there is nothing left for this block to hide. */
  @media (pointer: coarse), (max-width: 768px) {
    .msg {
      /* The row's gap is 12px of a 360px screen next to a 38px avatar; trimming
         it buys back characters per line where they are scarcest. */
      gap: 10px;
    }
    /* A mis-tap here is a broadcast, not a navigation slip: it reacts for
       everyone and you have to notice and undo it. 36px of pill plus an 8px gap
       gives the 44px of slop that stops that, without inflating the pill's
       visual weight the way a 44px box would. */
    .reactions {
      gap: var(--sp-2);
      margin-top: 6px;
    }
    .reaction {
      min-height: 36px;
      padding: 6px 11px;
    }
    /* The only affordance for walking a reply chain, and it was ~17px tall
       directly above the sender name — a miss opened a profile card. */
    .reply-ref {
      min-height: 34px;
      padding-block: 6px;
    }
    .reveal-btn {
      min-height: 34px;
      padding: 6px 12px;
    }
    /* A code fence cannot be scrolled here at all: the chat pane is
       touch-action:pan-y (MobileShell), so no descendant gets a horizontal
       finger pan, and the feed clips the overflow. Wrapping is the only way the
       text is readable; "Copy Code" in the long-press sheet covers the rest. */
    .body :global(pre) {
      overflow-x: hidden;
    }
    .body :global(pre code) {
      white-space: pre-wrap;
      overflow-wrap: anywhere;
    }
  }

  /* These two compensate for a touch INPUT MODEL, not a narrow screen, so they
     stay on the bare coarse query rather than the shared phone breakpoint: a
     desktop window under 768px renders the mobile shell but still has a mouse,
     and applying them there would take away text selection and the who-reacted
     card while offering nothing back (there is no long-press without touch). */
  @media (pointer: coarse) {
    /* Long-press opens the action sheet — don't let the WebView start a text
       selection under it, which would fight the gesture and leave selection
       handles over the sheet. Copy text / Copy link / Copy code cover copying,
       and Select text hands one row back to the system for a part of it. */
    .msg {
      -webkit-user-select: none;
      user-select: none;
    }
    /* ...except where text is the point: the edit box, and a row opened with
       Select text. */
    .msg :global(:is(textarea, input)),
    .msg[data-selecting] .body {
      -webkit-user-select: text;
      user-select: text;
    }
    /* Duplicate of the who-reacted sheet that long-press already opens, and a
       harmful one: Chromium latches :hover after a tap, so toggling a reaction
       also left this card hanging over the feed — clipped by the feed's
       overflow-x:hidden for any pill in the right half of the row. */
    .react-who {
      display: none;
    }
  }

  /* ---- swipe-to-reply (touch; see swipeReply in the script) --------------
     The drag itself writes an inline translateX; this class rides only for the
     ~200ms snap-back so tracking stays raw under the finger. Reduced motion
     never gets the transform in the first place (guarded in JS). */
  .msg.swipe-settle {
    transition: transform var(--dur-standard) ease;
  }
  .swipe-hint {
    flex: 0 0 0;
    align-self: center;
    position: relative;
  }
  /* Opacity/scale keyed to --swipe-p (0 → commit threshold = 1), set by the
     drag on the row, so the dot fades and grows as the row travels. */
  .swipe-hint-dot {
    position: absolute;
    top: 50%;
    left: 16px;
    width: 30px;
    height: 30px;
    border-radius: 50%;
    background: var(--bg-3);
    color: var(--text-muted);
    display: grid;
    place-items: center;
    opacity: var(--swipe-p, 0);
    transform: translateY(-50%) scale(calc(0.55 + 0.45 * var(--swipe-p, 0)));
  }
  /* Past the commit threshold (the moment the haptic fires): released = reply. */
  .msg.swipe-commit .swipe-hint-dot {
    background: var(--accent);
    color: var(--bg-0);
  }
  .sep {
    width: 1px;
    align-self: stretch;
    margin: 4px 2px;
    background: var(--border);
  }
  .msg-actions button {
    background: transparent;
    border: none;
    color: var(--text-muted);
    padding: 0;
    width: 30px;
    height: 30px;
    font-size: 16px;
    display: grid;
    place-items: center;
    border-radius: var(--radius-sm);
  }
  .msg-actions button:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  .msg-actions button.on {
    color: var(--text);
  }
  .msg-actions button.danger:hover {
    background: var(--danger-soft);
    color: var(--danger-text);
  }
  .body :global(code) {
    background: var(--bg-3);
    padding: 1px 4px;
    border-radius: 4px;
    /* An Arabic string literal or comment inside code has no glyph in a
       monospace face and drops to whatever the system offers. Naming the
       companion keeps it the same Arabic the rest of the app is set in. */
    font-family: var(--mono-font), "Noto Sans Arabic", monospace;
    font-size: 0.88em;
  }
  /* A set of pictures is one composition, not a stack: two side by side,
     three as one tall and two small, four as a square, more in pairs with a
     wide last one when the count is odd. The set shares one outer radius and
     a hairline gap inside, the way a contact sheet is cut. minmax(0,…) is
     load-bearing: a grid track's automatic minimum is its content, so without
     it a wide image widens its own column and the two stop matching — which
     is the ragged stack again, in a grid. */
  /* An album: the files first, the caption under them. One column as wide
     as a large file's card, every file card stretched to it, so the files
     read as one set rather than a ragged stack; pictures keep their own
     size. */
  .album {
    display: grid;
    justify-items: start;
    width: min(440px, 100%);
    row-gap: var(--sp-1);
    margin-top: var(--sp-1);
  }
  .album > :global(*) {
    margin-top: 0;
  }
  .album > :global(.file-card),
  .album > :global(.lf),
  .album > :global(.att-grid) {
    justify-self: stretch;
    width: 100%;
    max-width: 100%;
  }
  .album + :global(.body) {
    margin-top: var(--sp-2);
  }
  .att-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 3px;
    margin-top: var(--sp-1);
    max-width: 432px;
    border-radius: var(--radius-lg);
    overflow: hidden;
  }
  .att-grid > :global(*) {
    aspect-ratio: 4 / 3;
    min-width: 0;
    min-height: 0;
    overflow: hidden;
  }
  .att-grid[data-n="2"] > :global(*) {
    aspect-ratio: 4 / 5;
  }
  .att-grid[data-n="3"] {
    grid-template-rows: repeat(2, minmax(0, 1fr));
    aspect-ratio: 4 / 3;
  }
  .att-grid[data-n="3"] > :global(*) {
    aspect-ratio: auto;
  }
  .att-grid[data-n="3"] > :global(*:first-child) {
    grid-row: 1 / span 2;
  }
  .att-grid[data-n="4"] > :global(*) {
    aspect-ratio: 1;
  }
  /* An odd count would leave a half-width orphan on the last row; let it take
     the full width instead, which is also the more useful shape for it. */
  .att-grid[data-n="5"] > :global(*:last-child:nth-child(odd)) {
    grid-column: 1 / -1;
    aspect-ratio: 16 / 9;
  }
  .body :global(pre) {
    background: var(--bg-0);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-md);
    padding: 10px 14px;
    overflow-x: auto;
    margin: 4px 0;
    max-width: min(var(--measure), 600px);
  }
  :global(:root[data-theme="light"]:where([data-ground="light"])) .body :global(pre) {
    background: var(--bg-1);
  }
  .body :global(pre code) {
    background: transparent;
    padding: 0;
    font-size: var(--fs-ui);
    line-height: 1.6;
  }
  .body :global(blockquote) {
    margin: 2px 0;
    padding: 0 0 0 10px;
    border-left: 2px solid var(--border);
    color: var(--text-muted);
  }
  .body :global(ul),
  .body :global(ol) {
    margin: 2px 0;
    padding-left: 22px;
  }
  .body :global(a) {
    color: var(--accent-hover);
    text-decoration: none;
  }
  .body.ul-links :global(a),
  .body :global(a:hover) {
    text-decoration: underline;
    text-underline-offset: 3px;
    text-decoration-color: color-mix(in srgb, var(--accent) 65%, transparent);
  }
  .body :global(.mention) {
    background: var(--bg-3);
    color: var(--text);
    border-radius: 4px;
    padding: 0 3px;
    font-weight: 500;
    cursor: pointer;
  }
  .body :global(.mention:hover) {
    background: var(--border);
  }
  .body :global(.mention-self) {
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .body :global(.mention-self:hover) {
    background: color-mix(in srgb, var(--accent) 26%, transparent);
  }
  /* A role mention wears its role's colour. The tint is mixed from currentColor,
     which the renderer's inline style has already set to the role's hex — so
     one rule covers coloured and uncoloured roles alike, and no colour value
     needs to reach the stylesheet. Placed after .mention-self so the tint wins
     the background; the ring below is what says it pings you. */
  .body :global(.mention-role) {
    background: color-mix(in srgb, currentColor 16%, transparent);
  }
  .body :global(.mention-role:hover) {
    background: color-mix(in srgb, currentColor 28%, transparent);
  }
  .body :global(.mention-role.mention-self) {
    box-shadow: 0 0 0 1px color-mix(in srgb, currentColor 55%, transparent);
  }
  /* #channel is a destination, so it reads like the links next to it. */
  .body :global(.mention-channel) {
    color: var(--accent-hover);
  }
  .body :global(.msg-link) {
    display: inline-block;
    padding: 0 6px;
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    color: var(--accent-hover);
    cursor: pointer;
  }
  /* The app's forward icon (Icon.svelte `forward`) in the chip's own ink. */
  .body :global(.msg-link)::before {
    content: "";
    display: inline-block;
    width: 12px;
    height: 12px;
    margin-inline-end: 3px;
    vertical-align: -1px;
    background: currentColor;
    mask: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 16 16' fill='none' stroke='black' stroke-width='1.4' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M9.5 3.5 13 7l-3.5 3.5 M13 7H7a4 4 0 0 0-4 4v1.5'/%3E%3C/svg%3E") no-repeat center / contain;
  }
  .body :global(.msg-link:hover),
  .body :global(.msg-link:focus-visible) {
    background: color-mix(in srgb, var(--accent) 26%, transparent);
  }
  /* Spoiler: blacked-out until clicked. */
  /* Blurred rather than blacked out: you can see there are words, roughly how
     many, and that they're waiting for you — which is the fun of a spoiler. A
     solid bar just reads as redaction. The radius is in em so it scales with
     the text and stays unreadable at any size; at 0.35em not even the letter
     shapes survive. */
  .body :global(.spoiler) {
    filter: blur(0.35em);
    background: color-mix(in srgb, var(--text-muted) 16%, transparent);
    border-radius: var(--radius-sm);
    padding: 0 3px;
    cursor: pointer;
    user-select: none;
    transition:
      filter var(--dur-calm) ease,
      background var(--dur-calm) ease;
  }
  .body :global(.spoiler:hover) {
    background: color-mix(in srgb, var(--text-muted) 26%, transparent);
  }
  .body :global(.spoiler.revealed) {
    filter: none;
    background: color-mix(in srgb, var(--text-muted) 22%, transparent);
    color: inherit;
    cursor: text;
    user-select: text;
  }
  /* Reduced motion still gets the reveal, just without the dissolve. */
  :global(:root[data-motion="reduced"]) .body :global(.spoiler) {
    transition: none;
  }
  /* Inline headers (chat-sized). */
  .body :global(.md-h) {
    margin: 4px 0 2px;
    font-weight: 700;
    line-height: 1.25;
  }
  .body :global(h3.md-h) {
    font-size: 1.25em;
  }
  .body :global(h4.md-h) {
    font-size: 1.1em;
  }
  .body :global(h5.md-h) {
    font-size: 1em;
  }
  .body :global(u) {
    text-decoration: underline;
  }
  .body :global(s) {
    text-decoration: line-through;
    opacity: 0.85;
  }
  /* Code-fence language label. */
  .body :global(pre[data-lang]) {
    position: relative;
    padding-top: 20px;
  }
  /* The language, as written ("c", "go"), in the corner with room around it:
     a lone capital "C" flush to the edge read as a stray glyph. */
  .body :global(pre[data-lang])::before {
    content: attr(data-lang);
    position: absolute;
    top: 6px;
    right: 10px;
    font-size: var(--fs-micro);
    font-family: var(--ui-font);
    text-transform: lowercase;
    color: var(--text-faint);
  }
  /* Inline (data-URI) images have no lightbox, so anything the column clips is
     unreachable by any means — 380px inside a ~300px phone column lost a third
     of the picture. min() keeps the desktop ceiling and adds the floor. */
  .body :global(img.attachment) {
    max-width: min(380px, 100%);
    max-height: 280px;
    height: auto;
    border-radius: var(--radius-sm);
    display: block;
    margin-top: var(--sp-1);
    animation: att-in 0.25s ease;
  }
  @keyframes att-in {
    from {
      opacity: 0;
      transform: translateY(4px);
    }
  }
  /* Inline unicode emoji: bundled Twemoji images —
     uniform 1.375em squares hanging slightly below the baseline, identical on
     every platform (native font glyphs wobble in size and baseline per OS). */
  .body :global(img.emoji) {
    width: 1.375em;
    height: 1.375em;
    vertical-align: -0.3em;
    margin: 0 0.5px;
    object-fit: contain;
  }
  .body :global(img.cemoji) {
    height: 1.375em;
    width: auto;
    vertical-align: -0.2em;
    margin: 0 1px;
    object-fit: contain;
  }
  /* Emoji-only messages render jumbo. */
  .body.jumbo :global(img.emoji) {
    width: 3em;
    height: 3em;
    vertical-align: bottom;
    margin: 0 1.5px;
  }
  .body.jumbo :global(img.cemoji) {
    height: 2.6em;
  }
  .reaction :global(img.cemoji),
  .reaction .cemoji {
    height: 20px;
    width: auto;
    vertical-align: -3px;
  }
  /* A held finger on a pill asks who reacted. The picture inside must not
     answer instead: iOS raises its own image preview on a long-pressed <img>
     and Android its Save / Copy callout, either one in place of the sheet. So
     the pill owns the press, and an emoji picture anywhere in a row offers no
     system callout or drag. On a pointer the picture keeps its events: the
     animated ones play on hover (anemoji.js). */
  .reaction img {
    user-select: none;
    -webkit-user-select: none;
  }
  @media (pointer: coarse) {
    .reaction img {
      pointer-events: none;
    }
  }
  .reaction img,
  .body :global(img.emoji),
  .body :global(img.cemoji) {
    -webkit-touch-callout: none;
    -webkit-user-drag: none;
  }
  /* ---- sealed timestamp ------------------------------------------------
     A seal is the author saying "the time matters here", so it sits INLINE at
     the head of the message rather than in the gutter with the ordinary clock:
     it should read as part of the sentence, not as chrome. Small, accent-tinted,
     and it states the time outright — the hover card adds the full date, the
     seconds and a live "x ago", but nothing essential hides behind a pointer. */
  .seal {
    position: relative;
    display: inline-flex;
    align-items: center;
    gap: 3px;
    margin-right: 6px;
    padding: 1px 6px 1px 4px;
    border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
    border-radius: 999px;
    background: var(--accent-soft);
    color: var(--accent);
    font-size: var(--fs-tiny);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    vertical-align: baseline;
    line-height: 1.5;
    cursor: default;
    transition:
      background var(--dur-standard) ease,
      border-color var(--dur-standard) ease;
  }
  .seal:hover,
  .seal.open {
    background: color-mix(in srgb, var(--accent) 22%, transparent);
    border-color: color-mix(in srgb, var(--accent) 55%, transparent);
  }
  .seal-t {
    letter-spacing: 0.01em;
  }
  .seal-card {
    position: absolute;
    bottom: calc(100% + 6px);
    left: 0;
    z-index: 30;
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 168px;
    padding: 8px 10px;
    border-radius: var(--radius-md);
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--border);
    box-shadow: var(--shadow-pop);
    color: var(--text);
    text-align: left;
    white-space: nowrap;
    animation: seal-in var(--dur-quick) ease-out;
  }
  @keyframes seal-in {
    from { opacity: 0; transform: translateY(3px); }
  }
  :global(:root[data-motion="reduced"]) .seal-card { animation: none; }
  .seal-card-h {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .seal-card-f {
    font-size: var(--fs-compact);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }
  .seal-card-a {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
  }
  /* On a phone the card would hang off the left edge of a narrow column, and
     there is no pointer to dismiss it — it closes on the next tap instead. */
  @media (pointer: coarse), (max-width: 768px) {
    .seal {
      padding: 2px 8px 2px 6px;
    }
    .seal-card {
      left: auto;
      right: 0;
    }
  }

  .panel-ref {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: var(--fs-ui);
    color: var(--text);
  }
  .panel-ref span {
    color: var(--text-muted);
  }
</style>
