// outbox.js — the pure half of the outbox: given the rows this device is still
// waiting on and the messages the channel already holds, which rows the feed
// should still draw.
//
// Split out of outbox.svelte.js the way the importer is split from the job that
// runs it: this half has no state, no network and no runes, so it can be tested
// in plain node — and both of the rules in it were bugs before they were rules.

// unsettled: of `entries`, the ones the feed should still draw given the
// messages the channel already holds.
//
// This exists only for a race. A pending row is normally dropped the moment its
// own RPC resolves, but the core stores, emits its event and returns in that
// order over two different connections — so on one of the two arrival orders
// the real row and the pending row are both drawn for a frame. This is what
// suppresses that frame.
//
// It counts rather than tests membership, and each entry carries the count that
// was already there when it was queued. A set membership test — "is this body
// present?" — retires a row the instant it is created if you have ever said
// those words before, and people repeat themselves constantly: the first live
// drive of this showed no pending row at all, because an identical message from
// an earlier run was still in the channel. A timestamp window was tried and is
// worse: it turns "how recently did you last say this?" into a tuning problem,
// and two "ok"s a second apart is a real thing people do.
//
// `consumed` is what makes two identical sends in flight work: one arriving
// message settles exactly one pending row, oldest first.
export function unsettled(entries, messages, me) {
  if (!entries.length) return entries;
  const count = new Map();
  for (const m of messages) {
    if (m.sender !== me || m.deleted || !m.content) continue;
    count.set(m.content, (count.get(m.content) || 0) + 1);
  }
  const consumed = new Map();
  const out = [];
  for (const e of entries) {
    // A failed row is the user's to retry or discard; a coincidence must never
    // silently delete their text. An attachment has no body to match on until
    // the core answers, so it is only ever retired by its own RPC.
    if (e.state === "failed" || !e.match) {
      out.push(e);
      continue;
    }
    const used = consumed.get(e.match) || 0;
    if ((count.get(e.match) || 0) - (e.seen || 0) - used > 0) consumed.set(e.match, used + 1);
    else out.push(e);
  }
  return out;
}

// alreadySaid: how many messages with exactly this body the channel already
// holds from us. Recorded on an entry as it is queued — see above.
export function alreadySaid(messages, me, body) {
  let n = 0;
  for (const m of messages) if (m.sender === me && !m.deleted && m.content === body) n++;
  return n;
}

// toFlush: the failed rows to send again by themselves once the core is back.
// Only rows that failed because the core itself was unreachable (`offline`):
// the banner promised those would go when it returned, and they never did —
// the row sat at "Not sent · trying to reconnect" for good. A row the core
// REFUSED (a slow-mode wait not yet over, a permission, a blocked member)
// stays the user's to retry, because sending it again unasked would only be
// refused again, or worse, land somewhere they no longer meant it to.
export function toFlush(entries, now = Date.now()) {
  return entries.filter(
    (e) => e.state === "failed" && e.offline && e.kind === "text" && e.body && !(e.retryAt > now),
  );
}

// unheard: did this send fail because no unlocked core was there to hear it?
// Either nothing answered at all, or a core that had restarted answered while
// still locked — which is what a core coming back looks like for the moment
// before the user unlocks it, and exactly when the transport-up flush runs.
export function unheard(err) {
  return !!err?.offline || /identity is locked/i.test(String(err?.message ?? err ?? ""));
}

// ---- rows that must outlive the page -----------------------------------------
//
// A message waiting for its link card has never reached the core, so it is
// written down as "Not sent" and goes out by itself after a reload. It stays
// written down until its send has FINISHED (`handed`): on the web a reload or
// a closed tab ends the wait and starts the send in the same moment, and the
// browser may cancel that request as the page goes. The row is removed only
// when the core has answered (link-cards-2 review LC2-03).
//
// Keeping it that long means a reload can find a row whose send did reach the
// core. So the core is asked about a restored row by its `sendId` (settleSent
// in outbox.svelte.js), and a row another open tab of this browser is still
// sending is left to that tab (claimed while it waits and sends).

// How long a claim holds without its tab: a card's wait plus a text send's
// deadline, and some slack. A tab that closes drops its claims at once. The
// core counts it (bridge ClaimSends); this is how often a page must renew.
export const CLAIM_TTL_MS = 45000;

// toPersist: the outbox rows to write down, in the form they come back in.
//
// Of a message with files only its words can be written down, and they are from
// the moment Send is pressed: the box was emptied then, and a phone may end
// the app at any time. They come back as a row of words (`filesGone`) that
// never goes by itself, as it is not the message the person sent.
export function toPersist(entries) {
  return entries
    .filter((e) => (e.kind === "text" ? (e.state === "failed" || e.held || e.handed) && e.body : e.caption))
    .map((e) => {
      if (e.kind !== "text") return wordsOf(e);
      const unsent = !!(e.held || e.handed);
      return {
        id: e.id,
        kind: "text",
        channelId: e.channelId,
        body: e.body,
        replyTo: e.replyTo || "",
        dir: e.dir || "",
        match: e.match,
        seen: e.seen,
        state: "failed",
        // Waiting for its card, or being sent, when the page went: the core
        // may never have had it, so it is "not sent" and flushes by itself
        // (toFlush) once the core is back.
        error: unsent ? "Not sent" : e.error || "",
        // A wall-clock moment survives the reload the same way it survives
        // the next second: a slow-mode wait that expired while the app was
        // closed comes back already expired, which is the truth.
        retryAt: e.retryAt || 0,
        offline: !!e.offline || unsent,
        sendId: e.sendId || "",
        // Its send had started: ask the channel before sending it again.
        handed: !!e.handed,
        at: e.at,
        ...(e.filesGone ? { filesGone: e.filesGone, caption: e.caption || "" } : {}),
      };
    });
}

// wordsOf: the row a message with files comes back as. It keeps its sendId, so
// words sent for a message that did arrive whole send nothing more: the core
// keeps one message per id.
function wordsOf(e) {
  const files = e.kind === "album" ? e.atts || [] : [e.att];
  return {
    id: e.id,
    kind: "text",
    channelId: e.channelId,
    body: e.text || e.caption,
    replyTo: e.replyTo || "",
    dir: e.dir || "",
    match: e.text || e.caption,
    seen: 0,
    state: "failed",
    error: goneLine(files),
    retryAt: 0,
    offline: false,
    sendId: e.sendId || "",
    handed: false,
    at: e.at,
    filesGone: files.length,
    caption: e.caption,
  };
}

// goneLine: why a row holds only words.
export function goneLine(files) {
  const pictures = files.every((a) => a?.isImage);
  if (files.length === 1) return `The ${pictures ? "picture" : "file"} with it is gone. Your words are still here.`;
  return `The ${files.length} ${pictures ? "pictures" : "files"} with it are gone. Your words are still here.`;
}

// ---- the words of a message going out without its files ----

// wordsAlone: did the core refuse these files because their message already
// went out as words only? Another page sent them so, believing the files gone
// (WordsAloneMarker in internal/app/guild.go).
export const wordsAlone = (err) => /went out without its files/.test(String(err?.message ?? err ?? ""));

// withoutWords: what changes on a row whose words went out alone. The files
// are a message of their own now, so they need an id of their own. What stood
// in front of the words (a disappearing timer, a sealed time) was set on the
// files as well, and stays.
export function withoutWords(e, sendId) {
  const files = e.kind === "album" ? e.atts : [e.att];
  const noun = files.every((a) => a?.isImage) ? "picture" : "file";
  return {
    sendId,
    caption: "",
    text: e.caption && e.text?.endsWith(e.caption) ? e.text.slice(0, -e.caption.length) : "",
    error: `Your words went out on their own from another page. Retry sends the ${noun}${files.length > 1 ? "s" : ""}.`,
  };
}

// ---- which page a row is with ----

// claimedElsewhere: is this row being sent by another open tab right now? The
// core gives out only claims that still hold, so one that is there does: this
// device's clock has no say in it.
export function claimedElsewhere(claims, sendId, tab) {
  const c = sendId && claims ? claims[sendId] : null;
  return !!c && c.tab !== tab;
}

// restorable: a row written down that a page can take on.
export const restorable = (e) => !!e && e.kind === "text" && !!e.channelId && !!e.body && !!e.sendId;

// lapseIn: how long until the first of these rows, all claimed by other pages,
// may be nobody's. A little over, so the core has let the claim go by then. A
// page whose stream is up may hold it for longer than CLAIM_TTL_MS, but if it
// has just died the core may not know yet.
export function lapseIn(rows, claims) {
  const first = Math.min(...rows.map((e) => claims[e.sendId]?.left ?? CLAIM_TTL_MS));
  return Math.min(CLAIM_TTL_MS, Math.max(0, first)) + 1000;
}

// ---- how the rows are written down ----

// Each row is a value of its own. In one value for all of them, two pages
// writing in the same moment undid each other: a row that was sent came back,
// or a new one was not there after a crash.
const ROW_KEY = "concord.outbox.";
export const rowKey = (sendId) => ROW_KEY + sendId;

// storedRows: the rows written down, by whichever page, oldest first. store is
// the account's values (pagestore.js acct).
export function storedRows(store) {
  const rows = [];
  for (const k of store.keys()) {
    if (!k.startsWith(ROW_KEY)) continue;
    let e;
    try {
      e = JSON.parse(store.getItem(k));
    } catch {
      continue;
    }
    if (restorable(e) && rowKey(e.sendId) === k) rows.push(e);
  }
  return rows.sort((a, b) => (a.at || 0) - (b.at || 0));
}

// storeRows writes down what changed of this page's rows. kept is what it last
// wrote of each row it has had, by sendId, "" for one no longer written down.
// Only changes are written: a row another page has settled since must not come
// back because this page still shows it. Another page's row is never touched.
export function storeRows(store, mine, kept) {
  const now = new Map(mine.filter((e) => e.sendId).map((e) => [e.sendId, JSON.stringify(e)]));
  for (const [id, row] of now) {
    if (kept.get(id) === row) continue;
    store.setItem(rowKey(id), row);
    kept.set(id, row);
  }
  for (const [id, row] of kept) {
    if (!row || now.has(id)) continue;
    store.removeItem(rowKey(id));
    kept.set(id, "");
  }
}

// splitStored: an older build kept every row in one value, some without a
// sendId. They get one made from the row, so that two pages splitting the same
// value agree on it.
export function splitStored(store) {
  const old = store.getItem("concord.outbox");
  if (old === null) return;
  let rows;
  try {
    rows = JSON.parse(old);
  } catch {
    rows = [];
  }
  for (const e of Array.isArray(rows) ? rows : []) {
    if (!e) continue;
    const row = { ...e, sendId: e.sendId || `old-${e.at || 0}-${e.id || ""}` };
    if (restorable(row) && store.getItem(rowKey(row.sendId)) === null) store.setItem(rowKey(row.sendId), JSON.stringify(row));
  }
  store.removeItem("concord.outbox");
}
