// shortcuts.js — one global keymap, and the list of what is in it.
//
// The list used to be the comment block that stood here, and the cheat sheet
// (modals/ModalShortcuts.svelte) was a third, separately maintained copy. It
// had drifted: nine bindings the app really answers were missing from it,
// including `?`, so the sheet never taught how to reopen itself. SHORTCUTS
// below is what the sheet renders, it lives against the handler it describes,
// and shortcutlist.test.mjs fails the build when the handler grows a key the
// list has not heard of.
import { returnToInbox } from "./state.svelte.js";
import { S, activeGuild, selectChannel, closePost, postParentOf, selectGuild, jumpToChannel, markRead, markAllRead, toggleMemberPanel, toggleSidebar, isMuted, setAppearance, flash, flashSlot, toggleMicMute, toggleDeafen, focusFeed } from "./state.svelte.js";
import { popLayer, topKind } from "./navstack.svelte.js";
import { pressesBind, releasesBind, typesCharacter } from "./keybind.js";
import { appCovered } from "./layers.js";
import { cycleRegion } from "./regions.js";
import { own } from "./lookup.js";

// ---- the registry ----
//
// One entry per thing a person can press or type. `chords` is a list of
// ALTERNATIVES; the parts inside one chord are pressed together. Keeping those
// two apart is not pedantry — the old sheet joined everything with "+", so
// "/shrug + /me + /spoiler" and "Alt + ↑/↓" were printed the same way while
// meaning opposite things. `typed` marks the entries you write rather than
// press: markdown and slash commands, the only groups a phone can use, which
// is why they are the only ones it shows.
export const SHORTCUTS = [
  { group: "Navigation", chords: [["Ctrl/⌘", "K"]], label: "Command palette" },
  { group: "Navigation", chords: [["Ctrl/⌘", "F"]], label: "Search messages" },
  { group: "Navigation", chords: [["Ctrl/⌘", ","]], label: "User settings" },
  { group: "Navigation", chords: [["Ctrl/⌘", "Shift", ","]], label: "Network stats" },
  { group: "Navigation", chords: [["Alt", "Up"], ["Alt", "Down"]], label: "Previous / next channel" },
  { group: "Navigation", chords: [["Alt", "Shift", "Up"], ["Alt", "Shift", "Down"]], label: "Unread channel" },
  { group: "Navigation", chords: [["Ctrl", "Alt", "Up"], ["Ctrl", "Alt", "Down"]], label: "Previous / next guild" },
  { group: "Navigation", chords: [["Ctrl/⌘", "U"]], label: "Inspector (members, pins, files)" },
  { group: "Navigation", chords: [["Ctrl/⌘", "B"], ["Ctrl/⌘", "Shift", "B"]], label: "Show or hide the sidebar (add Shift in a text box)" },
  { group: "Navigation", chords: [["F6"], ["Shift", "F6"]], label: "Next / previous region" },
  { group: "Navigation", chords: [["Up"], ["Down"], ["Home"], ["End"]], label: "Move along the channel or member list (or type a name)" },
  { group: "Navigation", chords: [["Shift", "F10"], ["Menu"]], label: "Options for the focused channel or member" },
  { group: "Navigation", chords: [["Ctrl/⌘", "="], ["Ctrl/⌘", "-"], ["Ctrl/⌘", "0"]], label: "Zoom" },
  { group: "Navigation", chords: [["?"], ["Ctrl/⌘", "/"]], label: "This list" },

  { group: "Reading", chords: [["Esc"]], label: "Close, or mark channel read" },
  { group: "Reading", chords: [["Shift", "Esc"]], label: "Mark everything read" },
  { group: "Reading", chords: [["R"]], label: "Reply (message focused)" },
  { group: "Reading", chords: [["T"]], label: "Start a thread (message focused)" },
  { group: "Reading", chords: [["E"]], label: "Edit (your message focused)" },
  { group: "Reading", chords: [["P"]], label: "Pin (message focused)" },
  { group: "Reading", chords: [["S"]], label: "Save for later (message focused)" },
  { group: "Reading", chords: [["Delete"]], label: "Delete (message focused)" },
  { group: "Reading", chords: [["Shift", "F10"]], label: "All actions (message focused)" },

  { group: "Inbox", chords: [["J"], ["K"]], label: "Next / previous item" },
  { group: "Inbox", chords: [["Enter"]], label: "Open the item in its conversation" },
  { group: "Inbox", chords: [["E"]], label: "Clear the item" },
  { group: "Inbox", chords: [["R"]], label: "Reply without leaving the Inbox" },
  { group: "Inbox", chords: [["Alt", "Left"]], label: "Back to the Inbox, where you left it" },

  { group: "Voice", chords: [["Ctrl", "Shift", "M"]], label: "Mute" },
  { group: "Voice", chords: [["Ctrl", "Shift", "D"]], label: "Deafen" },
  { group: "Voice", chords: [["your own key"]], label: "Push to talk" },

  { group: "Composer", chords: [["Enter"]], label: "Send" },
  { group: "Composer", chords: [["Shift", "Enter"]], label: "New line" },
  { group: "Composer", chords: [["Up"]], label: "Edit last message" },
  { group: "Composer", chords: [["Ctrl/⌘", "Shift", "L"]], label: "Text direction" },
  { group: "Composer", chords: [["Ctrl/⌘", "Shift", "F"]], label: "Show or hide the formatting bar" },

  { group: "Format", chords: [["Ctrl/⌘", "B"]], label: "Bold" },
  { group: "Format", chords: [["Ctrl/⌘", "I"]], label: "Italic" },
  { group: "Format", chords: [["Ctrl/⌘", "E"]], label: "Inline code" },
  { group: "Format", chords: [["Ctrl/⌘", "Shift", "E"]], label: "Code block" },
  { group: "Format", chords: [["Ctrl/⌘", "Shift", "U"]], label: "Underline" },
  { group: "Format", chords: [["Ctrl/⌘", "Shift", "S"]], label: "Strikethrough" },
  { group: "Format", chords: [["Ctrl/⌘", "Shift", "K"]], label: "Link" },
  { group: "Format", chords: [["Ctrl/⌘", "Shift", "X"]], label: "Spoiler" },
  { group: "Format", chords: [["Ctrl/⌘", "Shift", "."]], label: "Quote" },
  { group: "Format", chords: [["Ctrl/⌘", "Shift", "8"]], label: "Bulleted list" },

  { group: "Slash commands", typed: true, chords: [["/shrug"], ["/me"], ["/spoiler"], ["…"]], label: "Commands" },

  { group: "Markdown", typed: true, chords: [["**text**"]], label: "Bold" },
  { group: "Markdown", typed: true, chords: [["*text*"]], label: "Italic" },
  { group: "Markdown", typed: true, chords: [["__text__"]], label: "Underline" },
  { group: "Markdown", typed: true, chords: [["~~text~~"]], label: "Strikethrough" },
  { group: "Markdown", typed: true, chords: [["||text||"]], label: "Spoiler" },
  { group: "Markdown", typed: true, chords: [["`code`"], ["```block```"]], label: "Code" },
  { group: "Markdown", typed: true, chords: [["> "], [">>> "]], label: "Quote (line / rest)" },
  { group: "Markdown", typed: true, chords: [["# "], ["## "], ["### "]], label: "Headers" },
  { group: "Markdown", typed: true, chords: [["- "], ["1. "]], label: "List (bulleted / numbered)" },
  { group: "Markdown", typed: true, chords: [["[text](url)"]], label: "Masked link" },
];

// Group order for the sheet, taken from the registry so a new group appears
// without anybody editing a second list.
export const SHORTCUT_GROUPS = [...new Set(SHORTCUTS.map((s) => s.group))];

function channelsOfActive() {
  return activeGuild()?.channels ?? [];
}

function stepChannel(dir) {
  const chs = channelsOfActive();
  if (!chs.length) return;
  const i = chs.findIndex((c) => c.id === S.activeChannelId);
  const next = chs[(i + dir + chs.length) % chs.length];
  selectChannel(next.id);
}

function stepGuild(dir) {
  const guilds = S.guilds.filter((g) => g.kind !== "dm");
  if (!guilds.length) return;
  const i = guilds.findIndex((g) => g.id === S.activeGuildId);
  const from = i < 0 ? (dir > 0 ? -1 : 0) : i;
  selectGuild(guilds[(from + dir + guilds.length) % guilds.length].id);
}

// Focus the desktop search box, returning false if it isn't on screen (mobile
// has its own search entry, and there's no box before a channel is open).
function focusSearch() {
  const sb = document.querySelector(".search-box");
  if (!sb) return false;
  sb.focus();
  sb.select?.();
  return true;
}

function stepUnread(dir) {
  const flat = [];
  for (const g of S.guilds) for (const c of g.channels) flat.push(c);
  if (!flat.length) return;
  const unreadIdx = flat
    .map((c, i) => ({ c, i }))
    .filter(({ c }) => own(S.unread, c.id) && !isMuted(c.id));
  if (!unreadIdx.length) return;
  const cur = flat.findIndex((c) => c.id === S.activeChannelId);
  const target =
    dir > 0
      ? unreadIdx.find(({ i }) => i > cur) || unreadIdx[0]
      : [...unreadIdx].reverse().find(({ i }) => i < cur) || unreadIdx[unreadIdx.length - 1];
  jumpToChannel(target.c.id);
}

// ---- push-to-talk ----
//
// Its own pair of listeners, because it's the only binding that cares about the
// key coming back UP. Two things it has to get right or the mic sticks open:
//
//   • Alt-tab away mid-push and the keyup lands in the other window, never
//     here. So blur and a hidden tab both count as a release.
//   • Holding a key autorepeats keydown; we only act on the transition.
//
// Scope: this is in-window only. A hotkey that works while Concord is behind
// another window needs the OS, and Concord doesn't reach outside its own
// process for anything — so the settings copy says so rather than pretending.

// The binding that STARTED the current hold, kept so the release is matched
// against it — rebinding or leaving the call mid-push must still let go.
let heldBind = null;

function pttBind() {
  if (!S.voice || !S.prefs.pushToTalk) return null;
  return S.prefs.pttBind?.code ? S.prefs.pttBind : null;
}

// Is this keydown the push-to-talk key, with a call up to talk into? Other
// key handlers ask before they act on a printable key, so a letter bound as
// push-to-talk is not ALSO treated as the start of a message.
export function isPttKey(e) {
  const bind = pttBind();
  return !!bind && pressesBind(e, bind);
}

function release() {
  if (!heldBind) return;
  heldBind = null;
  S.talking = false;
  S.voice?.mesh?.setTalking(false);
}

function pttDown(e) {
  const bind = pttBind();
  if (!bind || e.repeat || heldBind || !pressesBind(e, bind)) return;
  // A binding with no modifier also types: while the composer has focus that
  // key belongs to the message, not to the mic.
  if (typesCharacter(bind) && inputFocused()) return;
  e.preventDefault();
  heldBind = bind;
  S.talking = true;
  S.voice.mesh?.setTalking(true);
}

function pttUp(e) {
  // Matched on the key alone — releasing a modifier first must not strand it.
  if (heldBind && releasesBind(e, heldBind)) release();
}

// The chords that keep working while a text field has focus: the ones a caret,
// a selection or a character has no claim on. Everything else in the keymap
// belongs to the field for as long as it holds focus.
//
// This list started as the two or three bindings that are obviously needed
// mid-sentence, and that was too short by half. The composer takes focus on
// load and on every channel switch, and `typeToFocus` pulls it back on any
// printable key — so "a text field has focus" is the app's RESTING state, and
// everything left off this list was documented in the cheat sheet and dead in
// practice. Eight of the eleven rows under NAVIGATION were in that position:
// search, the palette, the member panel and all six channel/guild steppers
// needed a mouse click somewhere else first, which a keyboard-only user has
// no way to perform at all.
//
// The test for being here is the same as it always was — does a caret, a
// selection or a character have a claim on this chord? A modifier chord with
// an arrow or a letter no editing engine binds does not.
function globalWhileTyping(e, mod) {
  // Escape's own branch already decides what it means with focus in a field.
  if (e.key === "Escape") return true;
  const k = e.key.toLowerCase();
  // Ctrl+Shift+M / D — mic and deafen, mid-call, mid-sentence: exactly when
  // you need them.
  if (mod && e.shiftKey && (k === "m" || k === "d")) return true;
  // Ctrl+, and Ctrl+Shift+, — settings and stats.
  if (mod && (e.key === "," || e.key === "<")) return true;
  // Ctrl+= / - / 0 — UI zoom.
  if (mod && !e.altKey && (e.key === "=" || e.key === "+" || e.key === "-" || e.key === "0")) return true;
  // Ctrl+/ — the cheat sheet. (Bare "?" is a character and stays in the field.)
  if (mod && e.key === "/") return true;
  // Ctrl+K — the quick switcher, from anywhere, the way every other piece of
  // software a person also uses answers this key. The composer's own Ctrl+K
  // (insert a markdown link) moved to Ctrl+Shift+K to make room, because
  // between a link button that is already in the toolbar and the one chord the
  // whole industry agrees about, the chord is worth more.
  if (mod && !e.shiftKey && !e.altKey && k === "k") return true;
  // Ctrl+F — message search. Ctrl+U — the member panel. Neither is a text
  // editing key in a browser textarea (Ctrl+U is readline's "kill line", which
  // no browser field implements).
  if (mod && !e.shiftKey && !e.altKey && (k === "f" || k === "u")) return true;
  // Ctrl+Shift+B — the sidebar, from inside a field. Plain Ctrl+B there is
  // Bold (mdformat's chordFor), so the field keeps it; Shift+B is bound to
  // nothing in any field.
  if (mod && e.shiftKey && !e.altKey && k === "b") return true;
  // Alt+↑/↓ (channel), Alt+Shift+↑/↓ (unread channel), Ctrl+Alt+↑/↓ (guild).
  // The bare-Alt arrows are a paragraph jump in some native text engines, but
  // not in a browser textarea on any platform Concord ships on — the caret
  // does not move — so the chord is free.
  if (e.altKey && (e.key === "ArrowUp" || e.key === "ArrowDown")) return true;
  // Alt+← — back to the Inbox. Offered to the handler from a field too (the
  // composer holds focus after a jump); it takes the key only while a return
  // is live, and leaves it to the field otherwise.
  if (e.altKey && e.key === "ArrowLeft") return true;
  // F6 / Shift+F6 — the next region. A function key types nothing, and the
  // composer is where focus rests, so the jump has to start from there.
  if (e.key === "F6") return true;
  return false;
}

export function installShortcuts() {
  const handler = (e) => {
    const mod = e.ctrlKey || e.metaKey;
    // A focused text field owns its keys first.
    //
    // Every binding here listens on `window`, which sees a keystroke whether or
    // not a field has focus — and nothing below used to check. So Ctrl+K in the
    // composer inserted a markdown link AND opened the quick switcher on one
    // press; Ctrl+U, which a Unix text field reads as "delete to the start of
    // the line", also toggled the member panel; and Alt+↑/↓, the caret's
    // paragraph jump, switched channels out from under a half-written message
    // and took the draft's focus with it.
    if (inputFocused() && !globalWhileTyping(e, mod)) return;
    // Ctrl/Cmd+K — the quick switcher. Refused while a dialog is up: the
    // switcher and the modal overlay were peers in the stacking order, so it
    // opened UNDER the dialog — an invisible thing holding the keyboard, and an
    // Escape that closed whichever of the two the browser reached first.
    if (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "k") {
      if (S.modal) return;
      e.preventDefault();
      S.quickSwitcher = !S.quickSwitcher;
      return;
    }
    // Ctrl/Cmd+F — jump into message search (overrides the browser find bar,
    // but only when our search box is actually present, so we don't swallow it).
    const covered = appCovered(S.modal, topKind());
    if (mod && !e.shiftKey && e.key.toLowerCase() === "f") {
      // The search panel is itself a layer; Ctrl+F from its results goes back
      // to its box rather than being refused.
      if (covered && topKind() !== "panel") return;
      if (focusSearch()) e.preventDefault();
      return;
    }
    // Ctrl/Cmd+, — user settings. !e.shiftKey because a layout that keeps
    // reporting "," with Shift held (anything but a US keyboard, in practice)
    // sent Ctrl+Shift+, here first and opened Settings instead of the stats
    // panel it is bound to.
    if (mod && !e.shiftKey && e.key === ",") {
      e.preventDefault();
      S.modal = S.modal?.kind === "settings" ? null : { kind: "settings" };
      return;
    }
    // Ctrl+Shift+, — network stats. Same base key as settings with Shift, so
    // the two live next to each other in muscle memory: settings is the door,
    // stats is the diagnostics behind it.
    if (mod && e.shiftKey && (e.key === "," || e.key === "<")) {
      e.preventDefault();
      S.modal = S.modal?.kind === "stats" ? null : { kind: "stats" };
      return;
    }
    // Ctrl+Shift+M / Ctrl+Shift+D — mute and deafen (only meaningful in a
    // call). These call the SAME functions the buttons call. They used to carry
    // their own copy, which had quietly lost publishVoiceState (so the room
    // never learned you had gone deaf) and the mute-restore (so two presses of
    // a toggle left you muted). See lib/state.svelte.js.
    if (mod && e.shiftKey && e.key.toLowerCase() === "m") {
      if (S.voice) {
        e.preventDefault();
        toggleMicMute();
      }
      return;
    }
    if (mod && e.shiftKey && e.key.toLowerCase() === "d") {
      if (S.voice) {
        e.preventDefault();
        toggleDeafen();
      }
      return;
    }
    // Ctrl/Cmd+U — toggle the member panel.
    if (mod && !e.shiftKey && e.key.toLowerCase() === "u") {
      if (covered) return;
      e.preventDefault();
      toggleMemberPanel();
      return;
    }
    // Ctrl/Cmd+B — show or hide the sidebar (Ctrl+Shift+B as well, which is
    // the one that reaches here from a text field; see globalWhileTyping).
    if (mod && !e.altKey && e.key.toLowerCase() === "b") {
      if (covered || S.isMobile) return;
      e.preventDefault();
      toggleSidebar();
      return;
    }
    // Ctrl+Alt+↑/↓ — previous / next guild (distinct from plain Alt = channel).
    if (mod && e.altKey && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
      if (covered) return;
      e.preventDefault();
      stepGuild(e.key === "ArrowDown" ? 1 : -1);
      return;
    }
    // Alt+← — back to the Inbox from the conversation it opened, where it was
    // left. Only while that return is live; otherwise the key is not ours.
    if (e.altKey && !mod && !e.shiftKey && e.key === "ArrowLeft") {
      if (returnToInbox()) e.preventDefault();
      return;
    }
    if (e.altKey && !mod && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
      if (covered) return;
      e.preventDefault();
      const dir = e.key === "ArrowDown" ? 1 : -1;
      if (e.shiftKey) stepUnread(dir);
      else stepChannel(dir);
      return;
    }
    // Ctrl+= / Ctrl+- / Ctrl+0 — UI zoom. The desktop webview has no browser
    // chrome, so the app must supply the zoom keys everyone's hands know.
    if (mod && !e.altKey && (e.key === "=" || e.key === "+" || e.key === "-" || e.key === "0")) {
      e.preventDefault();
      const cur = Number(S.prefs.uiScale) || 1;
      const next =
        e.key === "0"
          ? 1
          : Math.min(1.5, Math.max(0.8, Math.round((cur + (e.key === "-" ? -0.1 : 0.1)) * 10) / 10));
      if (next !== cur) {
        setAppearance("uiScale", next);
        // One slot, not one toast per press. Zoom is a control you hold down;
        // three presses used to leave three stacked toasts reading 110%, 120%,
        // 130%, of which only the last was still true.
        flashSlot("zoom", `Zoom ${Math.round(next * 100)}%`, "info");
      }
      return;
    }
    // F6 / Shift+F6: the next or previous region (lib/regions.js). Not under
    // a dialog — a dialog is its own region and keeps the keyboard.
    if (e.key === "F6" && !mod && !e.altKey && !S.isMobile && !appCovered(S.modal, topKind())) {
      e.preventDefault();
      cycleRegion(e.shiftKey ? -1 : 1, { focusFeed });
      return;
    }
    // Cheat sheet: ? (Shift+/) or Ctrl+/.
    if ((mod && e.key === "/") || (e.key === "?" && !inputFocused())) {
      e.preventDefault();
      S.modal = S.modal?.kind === "shortcuts" ? null : { kind: "shortcuts" };
      return;
    }
    // Escape: take away the top layer, whatever it is.
    //
    // This used to be a second ladder, listing the same panels the Android back
    // handler listed, in the same fixed order — and Modal.svelte kept a third
    // listener of its own on top of that. Three places had to agree about what
    // was open and about which of two things opened at once should go first,
    // and they drifted: a modal short-circuited the whole ladder, so a picker
    // raised from inside one could not be closed without closing the dialog
    // under it. One stack, popped from the top, cannot drift.
    if (e.key === "Escape") {
      // A dismissal has to work with the caret in a text field — that is where
      // it is needed most (a sheet is up, the keyboard is up, the search box
      // has focus). Only the fallbacks below defer to the field.
      if (popLayer()) {
        e.preventDefault();
        return;
      }
      // The way OUT of the composer. It holds focus by default and reclaims it
      // on any printable key, so with nothing open there was no keystroke that
      // moved focus off it — three Escapes in a row left the caret exactly
      // where it started, and the message feed's own roving tab stop was
      // reachable only backwards.
      //
      // Only with an EMPTY draft. Escape has not thrown work away since it
      // stopped clearing the box, and a key that blurs mid-sentence — taking
      // the caret out of a half-written paragraph with no undo — would be
      // throwing away something else instead. With a draft this still does
      // nothing, exactly as before; Tab is the way out from there.
      //
      // It used to stop there, so the documented "Esc — mark channel read" and
      // "Shift+Esc — mark everything read" took two presses from the place
      // focus always is. Leaving the box now falls through to them, and it
      // leaves to the message feed's own tab stop rather than to <body>, which
      // put the next Tab back at the top of the document.
      //
      // But not on the press that marks the channel read: that one is about
      // the channel, and moving focus into the feed with it parked a ring and
      // a second action bar on the last row. With unread messages the first
      // Escape marks them read and leaves the caret where it was; the next one
      // (nothing left to mark) steps out.
      const el = document.activeElement;
      if (el?.classList?.contains("draft") && !el.value) {
        e.preventDefault();
        if (!e.shiftKey && S.activeChannelId && own(S.unread, S.activeChannelId)) {
          markRead(S.activeChannelId);
          return;
        }
        if (!focusFeed()) el.blur();
      } else if (inputFocused()) return;
      // A forum post is a PLACE, not a layer — navstack is explicit that a
      // conversation or a board is somewhere you are rather than something
      // covering what you were looking at, and registering one would also
      // double-count it in the depth Android is told about. But an open post is
      // drawn as a panel over its board, and a panel over something is exactly
      // what Escape is for. So it gets its own rung here, below the layer
      // stack, in the same order the phone's back button walks: layers first,
      // then out of where you are. Same dismissal the card and the breadcrumb
      // perform, so all three fold rather than jump.
      if (postParentOf(S.activeChannelId)) {
        e.preventDefault();
        closePost();
        return;
      }
      if (e.shiftKey) markAllRead();
      // Nothing to dismiss → mark the current channel read.
      else if (S.activeChannelId) markRead(S.activeChannelId);
    }
  };
  window.addEventListener("keydown", handler);
  // Push-to-talk rides its own listeners: keydown first (so the mic opens on
  // the same event the keymap sees) plus the two ways a hold can end without a
  // keyup ever arriving.
  window.addEventListener("keydown", pttDown);
  window.addEventListener("keyup", pttUp);
  window.addEventListener("blur", release);
  document.addEventListener("visibilitychange", release);
  return () => {
    window.removeEventListener("keydown", handler);
    window.removeEventListener("keydown", pttDown);
    window.removeEventListener("keyup", pttUp);
    window.removeEventListener("blur", release);
    document.removeEventListener("visibilitychange", release);
    release();
  };
}

function inputFocused() {
  const el = document.activeElement;
  return el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.isContentEditable);
}
