// fxtoken.js — message send effects, iMessage-style, as a content token.
// Same delivery trick as polls and disappearing messages: the effect rides
// INSIDE the ordinary MLS message as `[fx](concord://fx/v1/confetti)`, so it
// syncs through history, needs zero backend changes, and is authenticated like
// the words it decorates. Message.svelte strips the token from the rendered
// body; the burst plays once, when the message arrives live (or you send it),
// over the whole screen and out of the emoji — seeded by the message id, so
// every peer watches the same sky.

import { confettiBurst, fireworksBurst, heartsBurst } from "./burst.js";
import { own } from "./lookup.js";
import { acct, onAccountOpen } from "./pagestore.js";

export const FX_RE = /\[fx\]\(concord:\/\/fx\/v1\/([a-z]+)\)/;

// name -> { play(seed, from), body } — body is the default content when the
// command is sent bare, so "/confetti" alone still renders a (jumbo) message
// row rather than an empty bubble. `from` is the emoji's centre on screen, in
// client pixels: the effect comes out of the thing that earned it.
export const FX_EFFECTS = {
  confetti: { body: "🎉", play: (seed, from) => confettiBurst({ seed, from }) },
  fireworks: { body: "🎆", play: (seed, from) => fireworksBurst(from, seed) },
  hearts: { body: "❤️", play: (seed, from) => heartsBurst(from, seed) },
};

export function encodeFx(name) {
  return `[fx](concord://fx/v1/${name})`;
}

// The effect named by a message's content, or "" if none/unknown (unknown
// names — a newer client's effect — degrade to plain text, same forward-compat
// stance as the poll token's versioned path).
export function fxEffect(content) {
  const m = content?.match(FX_RE);
  return m && own(FX_EFFECTS, m[1]) ? m[1] : "";
}

export function stripFx(content) {
  return content ? content.replace(FX_RE, "").trim() : content;
}

// An effect celebrates a MOMENT, so it fires once and only AT the moment:
//
//   1. ARMED BY ARRIVAL. The live message stream (lib/state.svelte.js) arms a
//      message when it first arrives in the open channel, live — somebody
//      else's, or your own send coming back stored. Nothing else arms one: a
//      history load, a reload, a scroll back to an old celebration, a fresh
//      device syncing history. This used to be "plays when the row first
//      scrolls into view", which replayed old parties on scroll-back.
//   2. TAKEN AT ONCE. The row consumes the arm as it mounts. An arm that is
//      not taken within a few seconds (the reader was scrolled up, the row
//      never drew) lapses, so scrolling down to it later plays nothing.
//   3. A PERSISTENT ledger, so a reload that sees the same message come round
//      the live stream again (a sync replay) still does not replay it.
//
// The ledger is capped and pruned: it only needs to remember long enough for
// a message to stop counting as live anyway.
const LEDGER_KEY = "concord.fxPlayed";
const LEDGER_CAP = 300;
const ARM_TTL_MS = 4000;

function loadLedger() {
  try {
    const raw = JSON.parse(acct.getItem(LEDGER_KEY) || "[]");
    return Array.isArray(raw) ? raw.slice(-LEDGER_CAP) : [];
  } catch {
    return [];
  }
}
let ledger = [];
const played = new Set();
const armed = new Map(); // message id -> when it was armed
onAccountOpen(() => {
  ledger = loadLedger();
  played.clear();
  armed.clear();
  for (const id of ledger) played.add(id);
});

// Called by the live stream for a message just arrived in the open channel.
export function armFx(messageId, content) {
  if (!messageId || !fxEffect(content) || played.has(messageId)) return;
  const now = Date.now();
  for (const [id, at] of armed) if (now - at > ARM_TTL_MS) armed.delete(id);
  armed.set(messageId, now);
}

// The row's question on mount: play now? True at most once per message, and
// only while the arm is fresh.
export function takeFx(messageId) {
  const at = armed.get(messageId);
  if (at === undefined) return false;
  armed.delete(messageId);
  if (Date.now() - at > ARM_TTL_MS || played.has(messageId)) return false;
  played.add(messageId);
  ledger = [...ledger, messageId].slice(-LEDGER_CAP);
  try {
    acct.setItem(LEDGER_KEY, JSON.stringify(ledger));
  } catch {
    /* private mode / quota: the in-memory set still holds for this session */
  }
  return true;
}

export function playFx(name, seed, from) {
  own(FX_EFFECTS, name)?.play(seed, from);
}
