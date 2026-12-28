// outbox.svelte.js — what a message looks like between pressing Enter and the
// core saying it exists.
//
// send() used to clear the draft and the attachment tray FIRST and then await
// the round trip. On a fast loopback that reads as instant; on a real P2P link
// with a 5 MB image it is several seconds in which your words have visibly
// vanished from the box and nothing has appeared in the feed. The only signal
// was the failure case, which handed the draft back with a toast — good
// recovery, and no during-state at all.
//
// So a send now becomes a row immediately: dimmed, with a clock, at the bottom
// of the feed where the real one will be. It is promoted the moment the message
// comes back from the core, and on failure it stays put and grows a Retry.
//
// WHY NOT IN S.messages. That array is the core's answer to "what is in this
// channel", and half the app is entitled to treat it that way — dedupe by id,
// the backfill prepend, the MAX_LOADED_ROWS trim, reply and pin lookups, the
// unread arithmetic. A row with no id and no `sent` from the store would have
// to be excluded from each of those by hand, one forgotten exclusion at a time.
// The outbox is its own list and the feed merges it at the very end, where the
// merge is one concat of rows that are always newest.
//
// SURVIVING A RELOAD. A failed row is the only copy of what you wrote — the
// draft is deliberately cleared when the pending row is created, and Discard is
// the only path that puts the text on the clipboard. It used to die on F5 in
// silence, with no beforeunload prompt and nothing on disk. So failed rows are
// written beside the drafts, in the same storage, keyed the same way, and read
// back on load; and while anything is still unsettled the page asks before it
// goes away.
//
// Words only, and the asymmetry is deliberate. An attachment's data URL is
// megabytes and localStorage is a handful, so persisting one would break the
// storage the drafts live in — and the picture still exists on the user's disk,
// which is exactly what the typed words do not. So of a message with files the
// words are written down, from Send on, and come back as a row that says its
// files are gone and waits for the person (outbox.js wordsOf).
//
// Of text rows only FAILED ones are persisted. A row still in flight at unload
// may well have landed — the core stores before it answers — so writing it down
// as something to retry is how you send the same message twice. A row that
// waited for its link card is the exception: the core has never seen it while
// it waits (`held`), and once the wait ends it stays written down until its
// send has finished (`handed`), and the core is asked about it before it is
// sent again (outbox.js, "rows that must outlive the page").
//
// LINK CARDS. A message with a link waits up to CARD_WAIT_MS for the card this
// device fetches for it, and goes out the moment the card comes. The wait is
// never a queue (lib/cardgate.js): any other send into the channel, and the
// app going to the background, end it, and the message goes out first,
// without its card.
import { sendsOriginal } from "./attachopts.js";
import { S, flash, scrollSoon, humanError, slowModeWait, onOwnMessage } from "./state.svelte.js";
import { api, onTransportHealth, onStreamFirstOpen, onStreamReopen, onBeforeSend, clientID } from "./api.js";
import {
  unsettled,
  alreadySaid,
  toFlush,
  unheard,
  toPersist,
  claimedElsewhere,
  lapseIn,
  storedRows,
  storeRows,
  splitStored,
  wordsAlone,
  withoutWords,
  CLAIM_TTL_MS,
} from "./outbox.js";
import { makeCardGate } from "./cardgate.js";
import { CARD_WAIT_MS, cardLink, bodyLink, wantsThumb, withCard, sendingCards, cardChoice, placeLinkFirst } from "./linkcard.js";
import { youtubeID, instagramID } from "./embeds.js";
import { heldRow, fileSendOp } from "./mediastrip.js";
import { acct, onAccountOpen, flushAccountStore } from "./pagestore.js";
import { albumPart, withoutParts, attsOf } from "./album.js";
import { withLoaded, letGoItem, needsRestage, lostLine, stillUploading } from "./stageload.js";

let seq = 0;

const gate = makeCardGate({ waitMs: CARD_WAIT_MS });
onBeforeSend((channelId) => gate.release(channelId));
if (typeof document !== "undefined") {
  // Hidden is the last moment a phone app reliably runs: swiped away, it is
  // killed without another event. The waiting message is handed over now.
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "hidden") gate.releaseAll();
  });
  // On the web this is also a reload or a closed tab: the waiting message's
  // send starts here and may be cut off, so its row stays written down until
  // the send finishes (outbox.js toPersist), and the next page sends it if it
  // never arrived. The claims go, so that page does not take this tab for
  // one still sending it.
  window.addEventListener("pagehide", () => {
    gate.releaseAll();
    dropClaims();
  });
  // Back from the browser's own cache, rows and all: they are this page's
  // again, before another one offers them.
  window.addEventListener("pageshow", (e) => {
    if (e.persisted) keepClaims();
  });
}

const CLAIMS_KEY = "concord.outbox.claims"; // where older builds kept them

// Claims: which open page is sending which waiting row, so a second page of
// the same account does not send it too (LC2-05). They are kept in the core
// (bridge ClaimSends), the one place every open page asks, so taking one is
// atomic; `claims` is the last table the core gave this page.
let claims = {};
const adoptClaims = (t) => {
  if (t && typeof t === "object") claims = t;
  return claims;
};
// claim: rows this page made, which no other page took on.
function claim(...sendIds) {
  const at = Date.now();
  claims = { ...claims, ...Object.fromEntries(sendIds.map((s) => [s, { tab: clientID, at }])) };
  api
    .claimSends(sendIds)
    .then(adoptClaims)
    .catch(() => {});
}
// claimNow: a row another page may also be about to send. True only if the
// core gave it to this page; null if nobody answered.
async function claimNow(sendId) {
  if (!sendId) return true;
  try {
    adoptClaims(await api.claimSends([sendId]));
  } catch {
    return null;
  }
  return claims[sendId]?.tab === clientID;
}
function unclaim(sendId) {
  if (!sendId) return;
  const { [sendId]: _gone, ...rest } = claims;
  claims = rest;
  api
    .claimSends([], [sendId])
    .then(adoptClaims)
    .catch(() => {});
}
// unclaimWritten lets a claim go once the core has what this page last wrote:
// a page that opens in between would find the row still written down, with
// nobody's claim on it, and show it. If the core could not be told, the claim
// runs out by itself.
function unclaimWritten(sendId) {
  flushAccountStore().then(
    () => unclaim(sendId),
    () => {},
  );
}
function dropClaims() {
  claims = {};
  api.claimSendsNow([], true).catch(() => {});
}
// A message with files keeps its claim for as long as this page has its row, a
// failed one too: only this page has the files. Another page would say they are
// gone and offer to send the words alone, under the same id, and the core would
// then answer a Retry here with "sent" for a picture that never went.
const wordsKept = (e) => !!e && e.kind !== "text" && !!e.caption;
let beat = null;
function keepClaims() {
  const ids = S.outbox.filter(wordsKept).map((e) => e.sendId);
  if (ids.length) {
    claim(...ids);
    beat ||= setInterval(keepClaims, CLAIM_TTL_MS / 3);
  } else {
    clearInterval(beat);
    beat = null;
  }
}
// newSendId names one message across every attempt at it. Outside a secure
// context randomUUID is missing, and getRandomValues is not: never Math.random,
// whose ids can repeat.
export function newSendId() {
  if (crypto.randomUUID) return crypto.randomUUID();
  const b = crypto.getRandomValues(new Uint8Array(16));
  return "s" + Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

// kept: every row this page has had, by sendId, and what it last wrote of it
// (outbox.js storeRows).
const kept = new Map();

function persist() {
  try {
    storeRows(acct, toPersist(S.outbox), kept);
  } catch {
    /* private mode / quota: the row is still on screen, it just won't survive */
  }
}

// takeOn adds the rows no other open page is sending to this page's, and looks
// again at the rest when their claims lapse: a page that died never gives its
// claims back, and its rows are then this page's to show.
let look = null;
function takeOn(rows) {
  const theirs = [];
  const mine = [];
  for (const e of rows) {
    if (claimedElsewhere(claims, e.sendId, clientID)) theirs.push(e);
    // A fresh id each: two pages number their rows alike, and retry or discard
    // must find the right one.
    else mine.push({ ...e, id: `o${++seq}` });
  }
  for (const e of toPersist(mine)) kept.set(e.sendId, JSON.stringify(e));
  // In front, as they were written before this page's.
  if (mine.length) S.outbox = [...mine, ...S.outbox];
  clearTimeout(look);
  if (theirs.length) look = setTimeout(lookAgain, lapseIn(theirs, claims));
}
// How soon a core that did not answer is asked again.
const AGAIN_MS = 5000;
// The claims first: a row another open page is sending stays that page's. With
// no core to say whose a row is, none is taken on.
async function lookAgain() {
  const rows = () => storedRows(acct).filter((e) => !kept.has(e.sendId));
  try {
    adoptClaims(await api.claimSends());
  } catch {
    clearTimeout(look);
    if (rows().length) look = setTimeout(lookAgain, AGAIN_MS);
    return;
  }
  takeOn(rows());
  // The unlock's own flush may have come and gone before there were rows.
  if (S.ready) flushOutbox();
  else settleSent();
}
// The account's values have arrived: a reload that followed a failed send
// shows the row and its Retry rather than a feed with a hole where the message
// was.
onAccountOpen(() => {
  acct.removeItem(CLAIMS_KEY);
  splitStored(acct);
  S.outbox = [];
  kept.clear();
  lookAgain();
});

// The unload guard. Not "are there failed rows" but "is anything unsettled":
// a send still in flight is also something a reload would throw away, and it is
// the case where the user cannot even see that they are about to lose it.
export function outboxUnsettled() {
  return S.outbox.some((e) => e.state === "failed" || e.state === "sending");
}

if (typeof window !== "undefined") {
  window.addEventListener("beforeunload", (e) => {
    if (!outboxUnsettled()) return;
    e.preventDefault();
    // Chrome ignores the string and shows its own wording; Firefox and WebKit
    // want returnValue set at all. Both need the assignment to raise anything.
    e.returnValue = "";
  });
}

// failedIn / failedCount — what the sidebar and the rail read. A channel with an
// unsent DRAFT was marked and a channel with a FAILED SEND was not, which is
// exactly backwards: one is a thought you chose not to finish, the other is a
// message you believe you sent.
export function failedIn(channelId) {
  if (!channelId || !S.outbox.length) return 0;
  return S.outbox.filter((e) => e.channelId === channelId && e.state === "failed").length;
}
// The text of the oldest failed row in a conversation — what the DM list shows
// in place of the last message, the way it already does for a draft.
export function failedBodyIn(channelId) {
  if (!channelId || !S.outbox.length) return "";
  return S.outbox.find((e) => e.channelId === channelId && e.state === "failed")?.body || "";
}
export function failedInGuild(guild) {
  if (!guild?.channels?.length || !S.outbox.length) return 0;
  const ids = new Set(guild.channels.map((c) => c.id));
  return S.outbox.filter((e) => e.state === "failed" && ids.has(e.channelId)).length;
}

// entriesFor: what the feed should draw under `channelId`, in send order. One
// scan of an array that is empty every moment nobody is sending.
export function entriesFor(channelId) {
  if (!S.outbox.length) return [];
  const mine = S.outbox.filter((e) => e.channelId === channelId);
  if (!mine.length) return [];
  return unsettled(mine, S.messages, S.identity.fingerprint);
}

function add(entry) {
  S.outbox = [...S.outbox, entry];
  kept.set(entry.sendId, "");
  scrollSoon();
  return entry;
}

function drop(id) {
  const gone = rowOf(id);
  stop(id);
  S.outbox = S.outbox.filter((e) => e.id !== id);
  delete progress[id];
  const written = !!kept.get(gone?.sendId);
  persist();
  if (wordsKept(gone)) unclaimWritten(gone.sendId);
  // No claim to hold on to, so the core is told at once instead.
  else if (written) flushAccountStore().catch(() => {});
}

function patch(id, fields) {
  S.outbox = S.outbox.map((e) => (e.id === id ? { ...e, ...fields } : e));
  persist();
}

// progress: which attachment of a row is on its way, and how much of it has
// gone: {at, pct} by row id. Apart from S.outbox, because it changes many
// times a second and a change there redraws the feed and writes the
// rows down.
export const progress = $state({});

const rowOf = (id) => S.outbox.find((e) => e.id === id);

// putAtt changes one attachment of a row, found by its own id: "Send without
// it" may have moved it since. Not written down: attachments never are.
function putAtt(id, attId, change) {
  S.outbox = S.outbox.map((e) => {
    if (e.id !== id) return e;
    if (e.kind === "album") return { ...e, atts: e.atts.map((a) => (a.id === attId ? change(a) : a)) };
    return e.att?.id === attId ? { ...e, att: change(e.att) } : e;
  });
}

// followLoads: the pictures still being read when Send was pressed show
// themselves as each is read, in whatever order that is. A read that failed is
// said by the send, when its turn comes.
function followLoads(entry) {
  for (const a of attsOf(entry)) {
    if (!a.loading) continue;
    a.load.get().then(
      (got) => putAtt(entry.id, a.id, (now) => (now.loading ? withLoaded(now, got) : now)),
      () => {},
    );
  }
}

// readied: attachment i of a row, read, and with an upload to wait for if it
// is a large file whose last one failed.
async function readied(id, i) {
  let a = attsOf(rowOf(id))[i];
  if (a?.loading) {
    const got = await a.load.get();
    putAtt(id, a.id, (now) => (now.loading ? withLoaded(now, got) : now));
    a = attsOf(rowOf(id)).find((x) => x.id === a.id) || withLoaded(a, got);
  }
  // It goes as a file, without the spoiler or description set on it while it
  // was read. Not behind the person's back: the row says so, and Retry sends it.
  const lost = lostLine(a);
  if (lost) {
    putAtt(id, a.id, (now) => ({ ...now, lost: null }));
    throw new Error(lost);
  }
  if (needsRestage(a, a?.lastErr)) {
    a = { ...a, ls: a.restage(), lastErr: "" };
    putAtt(id, a.id, () => a);
  }
  return a;
}

// sendText: the ordinary case. `body` is the FINAL string — slash commands,
// shortcodes, the ephemeral and seal stamps have all been applied by the
// caller, because that is the string the core will store and therefore the
// string the echo check has to compare against.
//
// above puts the link's card, or a video's player when it gets no card, over
// the words instead of under them (the composer's link chip). It is carried by
// the order of the lines (lib/linkcard.js withCard, placeLinkFirst).
export function sendText(channelId, body, replyTo, dir, above = false) {
  // Whatever waits for a card here goes first (also done by api.js for every
  // send; done here as well so the order does not hang on that hook).
  gate.release(channelId);
  const cardUrl = sendingCards(cardChoice(S.prefs)) ? cardLink(body) : "";
  // No card coming: a video link is moved to the first line, where the feed
  // draws its player. Done now, so every attempt sends the same words.
  if (above && !cardUrl) {
    const link = bodyLink(body);
    if (link && (youtubeID(link) || instagramID(link))) body = placeLinkFirst(body, link);
  }
  const entry = add({
    id: `o${++seq}`,
    kind: "text",
    channelId,
    body,
    replyTo: replyTo || "",
    dir: dir || "",
    match: body,
    // How many times this exact body is already in the channel from us, so the
    // echo check can tell a NEW arrival from an old one you happened to repeat.
    seen: alreadySaid(S.messages, S.identity.fingerprint, body),
    state: "sending",
    // The link whose card this row is waiting for (PendingMessage draws the
    // card's place), and whether it is still waiting.
    cardUrl,
    held: !!cardUrl,
    // One id for this message for good: every attempt (Retry, the flush when
    // the core is back, a reload's) passes it, and the core sends a message
    // once per id (app.SendMessageOnce). It also names the row's claim
    // across tabs while it waits for a card.
    sendId: newSendId(),
    at: Date.now(),
  });
  if (!cardUrl) return run(entry);
  claim(entry.sendId);
  persist();
  return new Promise((resolve) => {
    gate.hold(
      channelId,
      () => api.linkCard(cardUrl, wantsThumb(body)).then((c) => c?.block || ""),
      (block) => {
        let final = block ? withCard(body, cardUrl, block, above) : body;
        // The card did not come: a video still goes above, as its player.
        if (!block && above && youtubeID(cardUrl)) final = placeLinkFirst(body, cardUrl);
        // The words that come back from the core are these, so this is what
        // the echo check has to look for.
        patch(entry.id, {
          body: final,
          match: final,
          seen: alreadySaid(S.messages, S.identity.fingerprint, final),
          held: false,
          // Still written down, as not sent, until the core answers: this
          // send may be cut off by the page going away (LC2-03).
          handed: true,
        });
        const now = S.outbox.find((e) => e.id === entry.id);
        resolve(now ? run(now) : false);
      },
    );
  });
}

// sendAttachment: the staged chip, with its thumbnail carried into the pending
// row so the picture is on screen while it is being sealed and sent, which on a
// 5 MB image is the whole of the wait.
// text is what rides in the same message (attachText: caption plus stamps);
// caption is the bare words, for the pending row and the clipboard.
export function sendAttachment(channelId, att, replyTo, text = "", dir = "", caption = "") {
  gate.release(channelId);
  const entry = add({
    id: `o${++seq}`,
    kind: "att",
    channelId,
    att,
    sendId: newSendId(),
    text,
    dir,
    caption,
    replyTo: replyTo || "",
    match: "", // an attach token's blob id is not known until the core answers
    state: "sending",
    at: Date.now(),
  });
  followLoads(entry);
  return run(entry);
}

// sendAlbum: several staged attachments and the caption as ONE message
// (internal/app/album.go). The row is one pending message holding every
// attachment, and nothing goes out until each of them is ready: the small ones
// prepared by the core one by one (cleaned and sealed, not sent), the large
// ones staged by their uploads, which may still be running when Enter is
// pressed. Then the album is sent once, so it lands whole, the caption under
// the files. A file that fails, or that the core holds back, stops the message
// but not the other files: they are readied all the same, and the row says
// which did not go, with the choices a single file's row offers.
export function sendAlbum(channelId, atts, replyTo, text = "", dir = "", caption = "") {
  gate.release(channelId);
  const entry = add({
    id: `o${++seq}`,
    kind: "album",
    channelId,
    atts,
    // What the core gave for each attachment once it was ready, by index:
    // {prepared: id} or {staged: id, mode}. Kept across a Retry, so what was
    // already prepared is not prepared again.
    parts: [],
    // Which of them did not go, by index.
    failedParts: [],
    sendId: newSendId(),
    text,
    dir,
    caption,
    replyTo: replyTo || "",
    match: "",
    state: "sending",
    at: Date.now(),
  });
  followLoads(entry);
  return run(entry);
}

// What the core is asked to prepare for one staged attachment: the fields of
// the call that sends it alone (deliver, below).
function albumItem(a) {
  if (a.isImage)
    return {
      kind: "image",
      dataUrl: a.dataUrl,
      w: a.w || 0,
      h: a.h || 0,
      spoiler: !!a.spoiler,
      name: a.name || "",
      desc: a.desc || "",
      original: !!sendsOriginal(a),
    };
  const item = { kind: "file", dataUrl: a.dataUrl, filename: a.name || "", mode: fileMode(a) };
  if (a.isVideo && a.poster) Object.assign(item, { poster: a.poster, w: a.vw || 0, h: a.vh || 0, durMs: a.durMs || 0 });
  return item;
}

// The send mode of a file after the person's choice on its row. A large file
// can also have been cleared on its chip before the send ("Send as it is").
function fileMode(a) {
  if (a.asIsChosen || (a.large && a.asIs)) return "asis";
  if (a.dropTextChosen) return "droptext";
  return "clean";
}

// uploads: what ends the upload of a row's latest attempt. An attempt that
// timed out goes on, as it may still arrive, until another takes its place or
// the row goes: the same megabytes twice would only slow a slow line further.
const uploads = new Map();
function stop(id) {
  uploads.get(id)?.abort();
  uploads.delete(id);
}

// upload tells the row how much of attachment `at` has gone. Bytes moving are
// an answer of sorts, so each step starts the row's deadline again: a slow line
// is not a dead one.
function upload(id, at, arm, mine) {
  progress[id] = { at, pct: 0 };
  return {
    signal: uploads.get(id)?.signal,
    onUpload(part) {
      const pct = Math.floor(part * 100);
      if (!mine() || progress[id]?.at !== at || progress[id].pct === pct) return;
      progress[id].pct = pct;
      arm(true);
    },
  };
}

// letGoPart: the core need not keep what it prepared of a file that will not go.
function letGoPart(part) {
  if (part?.prepared) api.discardPreparedAttachment(part.prepared).catch(() => {});
}

const STOOD_DOWN = "another attempt has this row";

// deliverAlbum readies every file, then sends the message. mine() is false once
// the row is another attempt's or gone (Retry, "Send without it" or Discard
// after this one timed out): it stops there, and sends nothing.
async function deliverAlbum(entry, arm, mine) {
  const { id } = entry;
  const parts = [...(entry.parts || [])];
  const failed = []; // [{ i, err }]
  for (let i = 0; i < entry.atts.length; i++) {
    if (parts[i]) continue;
    if (!mine()) throw STOOD_DOWN;
    let part;
    try {
      arm(true);
      const said = upload(id, i, arm, mine);
      const a = await readied(id, i);
      if (!mine()) throw STOOD_DOWN;
      if (a.large) {
        // Its upload runs at its own pace: no deadline while it does.
        arm(false);
        const st = await a.ls.done;
        part = { staged: st.id, mode: fileMode(a) };
      } else part = { prepared: await api.prepareAttachment(albumItem(a), said) };
    } catch (err) {
      if (!mine()) throw STOOD_DOWN;
      // Nobody is answering: the rest would only fail the same way, and
      // nothing is wrong with this one, so the row blames no file.
      if (unheard(err)) {
        delete progress[id];
        patch(id, { failedParts: [] });
        throw err;
      }
      failed.push({ i, err });
      patch(id, { failedParts: failed.map((f) => f.i) });
      continue;
    }
    if (!mine()) {
      letGoPart(part);
      throw STOOD_DOWN;
    }
    parts[i] = part;
    // It may have been given up on (the deadline passed) and come after all.
    patch(id, { parts: [...parts], failedParts: (rowOf(id)?.failedParts || []).filter((x) => x !== i) });
  }
  delete progress[id];
  if (failed.length) {
    // The one the row can offer a choice about, if there is one.
    const { i, err } = failed.find((f) => heldRow(f.err)) || failed[0];
    throw Object.assign(err instanceof Error ? err : new Error(String(err)), { albumPart: i });
  }
  arm(true);
  try {
    return await api.sendAlbum(entry.channelId, parts, entry.text || "", entry.replyTo, entry.dir || "", entry.sendId || "");
  } catch (err) {
    if (!mine()) throw STOOD_DOWN;
    const i = albumPart(err);
    if (/no longer prepared/.test(String(err?.message ?? err))) {
      // The core let go of what it had prepared (it restarted, or six hours
      // passed): a Retry prepares the small files again.
      patch(id, { parts: parts.map((p) => (p?.staged ? p : null)) });
    } else if (i >= 0) {
      const next = [...parts];
      letGoPart(next[i]);
      next[i] = null;
      patch(id, { parts: next, failedParts: [i] });
      const at = entry.atts[i];
      if (at?.large) putAtt(id, at.id, (now) => ({ ...now, lastErr: String(err?.message ?? err) }));
    }
    if (i >= 0 && err instanceof Error) err.albumPart = i;
    throw err;
  }
}

// deliverOne sends a row's single attachment, once it is read.
async function deliverOne(entry, arm, mine) {
  arm(true);
  const said = upload(entry.id, 0, arm, mine);
  const a = await readied(entry.id, 0);
  if (!mine()) throw STOOD_DOWN;
  if (!a.large) return deliver({ ...entry, att: a }, said);
  // A large file: its upload runs at its own pace, then the core sends it.
  arm(false);
  const st = await a.ls.done;
  if (!mine()) throw STOOD_DOWN;
  arm(true);
  try {
    return await api.sendStagedFile(entry.channelId, st.id, fileMode(a), entry.text || "", entry.replyTo, entry.dir || "", entry.sendId || "");
  } catch (err) {
    putAtt(entry.id, a.id, (now) => ({ ...now, lastErr: String(err?.message ?? err) }));
    throw err;
  }
}

// How long a send may go unanswered before its row stops saying "Sending…".
// A wedged core (or a request lost on the way) used to leave the row clocked
// forever, with no Retry and no Discard — the draft gone from the box and no
// way to get it back short of a reload.
export const SEND_TIMEOUT_MS = { text: 30000, att: 120000, album: 120000 };
const TIMED_OUT = "No answer from Concord's core yet — it may still go out. Retry, or discard it.";

function deliver(entry, said = null) {
  if (entry.kind === "att") {
    const a = entry.att;
    if (a.isImage)
      return api[sendsOriginal(a) ? "sendOriginalAttachment" : "sendAttachment"](
        entry.channelId,
        a.dataUrl,
        a.w,
        a.h,
        entry.replyTo,
        !!a.spoiler,
        a.name || "",
        a.desc || "",
        entry.text || "",
        entry.dir || "",
        entry.sendId || "",
        said,
      );
    // A video with the poster the composer drew for it (lib/poster.js).
    if (a.isVideo && a.poster) {
      const mode = { sendFileAsIs: "asis", sendFileWithoutText: "droptext" }[fileSendOp(a)] || "clean";
      return api.sendVideo(entry.channelId, a.dataUrl, a.name, entry.replyTo, entry.text || "", entry.dir || "", mode, a.poster, a.vw || 0, a.vh || 0, a.durMs || 0, entry.sendId || "", said);
    }
    // The person's choice on a held row (sendAsIs, sendRemovingText), if any.
    return api[fileSendOp(a)](
      entry.channelId,
      a.dataUrl,
      a.name,
      entry.replyTo,
      entry.text || "",
      entry.dir || "",
      entry.sendId || "",
      said,
    );
  }
  return api.sendMessage(entry.channelId, entry.body, entry.replyTo, entry.dir, entry.sendId || "");
}

async function run(entry) {
  const attempt = `${entry.id}:${Date.now()}`;
  patch(entry.id, { attempt });
  // Attachments are readied again from here, so what failed before is not
  // failed yet.
  if (entry.kind === "album") patch(entry.id, { failedParts: [] });
  const mine = () => rowOf(entry.id)?.attempt === attempt;
  // The deadline. A send with attachments arms it for each step, again as their
  // bytes move, and not while a large file is still uploading; a text arms it
  // once, now. Once the attempt is over nothing arms it.
  let over = false;
  let timer;
  let fail;
  const deadline = new Promise((_, reject) => (fail = reject));
  const arm = (on) => {
    clearTimeout(timer);
    if (on && !over) timer = setTimeout(() => fail(TIMED_OUT), SEND_TIMEOUT_MS[entry.kind] || SEND_TIMEOUT_MS.text);
  };
  stop(entry.id);
  uploads.set(entry.id, new AbortController());
  // Its words are written down while it goes: another page of this account
  // must not take them for a message that was lost. And written down now, not
  // with the next batch: the page may be killed at any moment, and this is the
  // only copy.
  if (wordsKept(entry)) {
    keepClaims();
    flushAccountStore().catch(() => {});
  }
  let call;
  if (entry.kind === "album") call = deliverAlbum(entry, arm, mine);
  else if (entry.kind === "att") call = deliverOne(entry, arm, mine);
  else {
    arm(true);
    call = deliver(entry);
  }
  // An answer that comes after the row gave up still counts: the message did
  // go out, so the row goes and the real one takes its place. A Retry pressed
  // in between does not send it twice: a row's sendId is the same on every
  // attempt, and the core keeps one message per id. A refusal that comes late
  // counts as well: the row then says what is wrong, not that it may still go.
  const late = () => mine() && rowOf(entry.id).timedOut;
  call.then(
    () => late() && drop(entry.id),
    (err) => {
      if (!late()) return;
      delete progress[entry.id];
      notSent(entry, err);
    },
  );
  try {
    await Promise.race([call, deadline]);
    drop(entry.id);
    return true;
  } catch (err) {
    // The answer was lost or late, but the message itself is already in the
    // channel (its own event got here): it was sent, so the row goes rather
    // than saying "not sent" over a message everyone has.
    if (landed(entry.id)) {
      drop(entry.id);
      return true;
    }
    if (err === TIMED_OUT) {
      const at = progress[entry.id]?.at;
      if (entry.kind === "album" && at >= 0) patch(entry.id, { failedParts: [...new Set([...(rowOf(entry.id)?.failedParts || []), at])] });
      patch(entry.id, { state: "failed", error: TIMED_OUT, retryAt: 0, timedOut: true, handed: false });
      // It may have arrived while the row still said "Sending…", when nobody
      // asks.
      settleSent(entry.channelId);
      return false;
    }
    // Cancelled: there is no row left to say anything on.
    if (mine()) notSent(entry, err);
    return false;
  } finally {
    over = true;
    clearTimeout(timer);
    delete progress[entry.id];
    // Not from under a newer attempt at the same row. One with files keeps its
    // claim until its row goes (drop).
    if (entry.kind === "text" && (mine() || !rowOf(entry.id))) unclaim(entry.sendId);
  }
}

// notSent: the attempt at this row is over and the message did not go.
function notSent(entry, err) {
  // Another page sent the words by themselves. These files never went, and
  // under the same id they never would.
  if (wordsAlone(err)) {
    const { sendId } = entry;
    patch(entry.id, { ...withoutWords(entry, newSendId()), state: "failed", retryAt: 0, offline: false, timedOut: false });
    unclaimWritten(sendId);
    return;
  }
  // The row stays where it is and says so. It is NOT re-thrown: the caller
  // used to be the only thing that knew a send had failed, which is why the
  // recovery was "your draft is back, work out what happened".
  // humanError, the same pass the toasts get: a row that says "rpc
  // SendMessage: HTTP 500" is telling the reader about our transport, not
  // about their message.
  // A slow-mode refusal is a WAIT, not a failure, and the core told us how
  // long. Keeping the moment rather than the number is what lets the row tick
  // instead of freezing at "wait 28s" for the next half minute.
  // A file the core held back is waiting, not failed: the row says why
  // (it would go as it is, location and all; or it has text tracks) and
  // offers the choices. Nothing has left the device.
  const held = heldRow(err);
  if (held) {
    // In an album, the file it is about.
    patch(entry.id, { ...held, ...(entry.kind === "album" ? { heldPart: err?.albumPart ?? -1 } : {}) });
    return;
  }
  const wait = slowModeWait(err);
  // The guild's kind only picks a noun ("guild" or "conversation") for the
  // one refusal that names it: a copy that cannot be repaired from here.
  const kind = S.guilds.find((g) => g.channels?.some((c) => c.id === entry.channelId))?.kind;
  patch(entry.id, {
    state: "failed",
    error: humanError(err, kind) || "Couldn't send",
    retryAt: wait ? Date.now() + wait * 1000 : 0,
    // The core never heard it — see toFlush.
    offline: unheard(err),
    timedOut: false,
    // A request that died on the way (the page going away cuts it off) may
    // still have reached the core: a row that was being sent after its
    // card's wait stays written down while it is sent again.
    handed: unheard(err) && !!S.outbox.find((e) => e.id === entry.id)?.handed,
  });
}

// landed: has this text row's message arrived in the channel? The same count
// the feed uses to retire a row (outbox.js unsettled): more copies of its body
// from us than when it was queued.
function landed(id) {
  const e = S.outbox.find((x) => x.id === id);
  if (!e || e.kind !== "text" || !e.match || e.channelId !== S.activeChannelId) return false;
  return alreadySaid(S.messages, S.identity.fingerprint, e.match) > (e.seen || 0);
}

// settleSent: a row that says "Not sent" over a message that did go out is
// wrong, so the core is asked, by the id its message has. The page that was
// sending it may be gone and the send have ended after it, another page may
// have sent it, or the answer may have been lost on the way. Asked when the
// rows come back, when the connection does, when a send gets no answer in
// time, and whenever a message of the person's own arrives in the channel,
// which is when a late one shows.
//
// One pass at a time, and one more for everything asked for meanwhile: a sync
// brings the person's own messages by the hundred. Resolves when a pass that
// began after the call is over.
const toSettle = new Set(); // channel ids, "" for every channel
let settling = Promise.resolve();
let nextPass = null;
function settleSent(channelId = "") {
  toSettle.add(channelId);
  if (nextPass) return nextPass;
  nextPass = settling.then(() => {
    nextPass = null;
    const channels = new Set(toSettle);
    toSettle.clear();
    return settlePass(channels).catch((err) => console.error("outbox: settle", err));
  });
  settling = nextPass;
  return nextPass;
}
// How long the core has to answer for one row. Every later pass waits for this
// one, so a call that is never answered must not hold it open.
const SETTLE_ASK_MS = 10000;
function inTime(ask) {
  let timer;
  const late = new Promise((_, no) => {
    timer = setTimeout(() => no(Object.assign(new Error("no answer"), { offline: true })), SETTLE_ASK_MS);
  });
  return Promise.race([ask, late]).finally(() => clearTimeout(timer));
}
async function settlePass(channels) {
  const rows = S.outbox.filter((e) => e.state === "failed" && e.sendId && (channels.has("") || channels.has(e.channelId)));
  for (const { id, sendId } of rows) {
    // Sent or discarded by the person, before we asked or while we did: theirs.
    const still = () => {
      const e = rowOf(id);
      return e?.state === "failed" && e.sendId === sendId ? e : null;
    };
    const e = still();
    if (!e) continue;
    let out;
    try {
      // A row that has files is settled only by a message that has them too.
      out = await inTime(api.sentOnce(e.channelId, sendId, e.kind !== "text"));
    } catch (err) {
      if (unheard(err)) return;
      continue;
    }
    if (out && still()) drop(id);
  }
}
onOwnMessage((m) => settleSent(m.channelId));
// What arrived while no event stream was up was announced to nobody.
onStreamFirstOpen(() => settleSent());
onStreamReopen(() => settleSent());

// flushOutbox sends again, in the order they were written, every row that failed
// only because the core was gone. Called when the transport comes back and when
// a session unlocks (a restarted core comes back locked, and a send into a
// locked core fails the same way). Sequential, so a conversation's messages
// keep their order; the first one that fails again stops the run — the core is
// still not taking them, and the rest would only fail behind it.
let flushing = false;
export async function flushOutbox() {
  if (flushing) return;
  flushing = true;
  try {
    await settleSent();
    for (const e of toFlush(S.outbox)) {
      if (rowOf(e.id)?.state !== "failed") continue;
      // Another open page may be flushing the same row: the core decides.
      if (!(await claimNow(e.sendId))) continue;
      // A Retry pressed while we asked has taken the row: it is that
      // attempt's now, and this one stands down.
      if (rowOf(e.id)?.state !== "failed") continue;
      patch(e.id, { state: "sending", error: "" });
      if (!(await run({ ...e, state: "sending" }))) break;
    }
  } finally {
    flushing = false;
  }
}

export function retry(id) {
  const entry = rowOf(id);
  if (!entry || entry.state !== "failed") return;
  if (entry.filesGone) return void sendWords(entry);
  const fields = { state: "sending", error: "", timedOut: false };
  patch(id, fields);
  run({ ...entry, ...fields });
}

// sendWords: the words of a message whose files are gone, sent alone because
// the person chose to: from here on a text like any other. Not while another
// page holds the message: that page has the files, and the row is its own.
async function sendWords({ id, sendId }) {
  const got = await claimNow(sendId);
  const entry = rowOf(id);
  if (!entry) return got ? unclaim(sendId) : undefined;
  if (entry.state !== "failed" || !entry.filesGone) return;
  if (got === null) return flash("Concord isn't responding. Your words are still here.");
  if (!got) {
    S.outbox = S.outbox.filter((e) => e.id !== id);
    kept.delete(sendId);
    clearTimeout(look);
    look = setTimeout(lookAgain, lapseIn([entry], claims));
    return flash("Another open page still has this message with its files. Send it from there.", "info");
  }
  const fields = { state: "sending", error: "", timedOut: false, filesGone: 0, seen: alreadySaid(S.messages, S.identity.fingerprint, entry.body) };
  patch(id, fields);
  run({ ...entry, ...fields });
}

// sendAsIs: the person read that this file's details could not be removed and
// chose to send it as it is. Only a row the core held for that reason.
export function sendAsIs(id) {
  const entry = S.outbox.find((e) => e.id === id);
  if (entry?.kind === "album") return chooseForPart(entry, "asIs", { asIsChosen: true });
  if (!entry || entry.state !== "failed" || !entry.asIs || entry.kind !== "att") return;
  const att = { ...entry.att, asIsChosen: true };
  patch(id, { state: "sending", error: "", asIs: "", textTracks: false, att });
  run({ ...entry, att, asIs: "", textTracks: false, state: "sending" });
}

// sendRemovingText: the person chose to have a video's subtitle and text
// tracks removed with its other details. Only a row held for that.
export function sendRemovingText(id) {
  const entry = S.outbox.find((e) => e.id === id);
  if (entry?.kind === "album") return chooseForPart(entry, "textTracks", { dropTextChosen: true });
  if (!entry || entry.state !== "failed" || !entry.textTracks || entry.kind !== "att") return;
  const att = { ...entry.att, dropTextChosen: true };
  patch(id, { state: "sending", error: "", asIs: "", textTracks: false, att });
  run({ ...entry, att, asIs: "", textTracks: false, state: "sending" });
}

// chooseForPart: the person's choice on the album's held file, which is then
// readied again with it, and the album goes on.
function chooseForPart(entry, flag, choice) {
  const i = entry.heldPart;
  if (entry.state !== "failed" || !entry[flag] || !(i >= 0) || !entry.atts[i]) return;
  const atts = entry.atts.map((a, j) => (j === i ? { ...a, ...choice } : a));
  const parts = [...(entry.parts || [])];
  parts[i] = null;
  const fields = { state: "sending", error: "", asIs: "", textTracks: false, heldPart: -1, failedParts: [], atts, parts };
  patch(entry.id, fields);
  run({ ...entry, ...fields });
}

// sendWithout: the album goes without the files that failed or were held, the
// rest as they are. What the core holds of a file left out is let go of.
export function sendWithout(id) {
  const entry = rowOf(id);
  if (!entry || entry.kind !== "album" || entry.state !== "failed") return;
  const r = withoutParts(entry.atts, entry.parts, entry.failedParts);
  if (!r) return;
  r.dropped.forEach(letGoItem);
  r.droppedParts.forEach(letGoPart);
  const fields = { state: "sending", error: "", asIs: "", textTracks: false, heldPart: -1, failedParts: [], atts: r.atts, parts: r.parts };
  patch(id, fields);
  run({ ...entry, ...fields });
}

// canCancel: a row on its way whose large file is still uploading. That takes
// as long as it takes, with no deadline, so the person can end it.
export const canCancel = (entry) => entry.state === "sending" && attsOf(entry).some(stillUploading);
export function cancel(id) {
  const entry = rowOf(id);
  if (entry && canCancel(entry)) discard(id);
}

// discard: give up on a failed send. The body goes back to the clipboard rather
// than into the void, because it is the only copy left — the draft was cleared
// when the row was created.
export function discard(id) {
  const entry = S.outbox.find((e) => e.id === id);
  // The caption, where there is one: the body has the stamps in front of it.
  const words = entry?.caption || entry?.body;
  if (words) {
    navigator.clipboard?.writeText(words);
    flash("Copied to the clipboard", "success");
  }
  // Attachments let go of what the core holds for them.
  (entry?.parts || []).forEach(letGoPart);
  attsOf(entry).forEach(letGoItem);
  drop(id);
}

// The core answering again is the moment the banner's promise comes due. A
// core that restarted comes back locked, so this finds nothing to say yet and
// the unlock (App.svelte, on S.ready) flushes instead.
//
// Asked first, not assumed: a send into a locked core would fail, and the
// page reloads to the lock screen on that answer — possibly while the row is
// marked "sending", which is the one state never written down (see persist),
// so the message would be lost in the reload. The identity call gets the same
// answer without risking a row.
onTransportHealth((up) => {
  if (!up || !S.ready) return;
  api
    .identity()
    .then(() => flushOutbox())
    .catch(() => {});
});
