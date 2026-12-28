// The one piece of the outbox worth testing without a browser: when a pending
// row stops being drawn.
//
// Every rule here was a bug first. The first live drive of the optimistic rows
// showed no pending row at all for a message that had been sent once before —
// because a plain "is this body present?" test retires a row the instant it is
// created if you have ever said those words. The second attempt used a
// timestamp window and failed the same way for two sends a second apart.
import {
  unsettled,
  alreadySaid,
  toFlush,
  unheard,
  toPersist,
  goneLine,
  restorable,
  claimedElsewhere,
  lapseIn,
  rowKey,
  storedRows,
  storeRows,
  splitStored,
  wordsAlone,
  withoutWords,
  CLAIM_TTL_MS,
} from "./outbox.js";

let failures = 0;
const fail = (msg) => {
  console.error("  FAIL: " + msg);
  failures++;
};
const eq = (got, want, what) => {
  if (got !== want) fail(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
};

const ME = "me-fpr";
const msg = (content, sender = ME, extra = {}) => ({ content, sender, ...extra });
// An entry as sendText builds it: the body to match, and the count that was
// already in the channel when it was queued.
const entry = (id, match, seen = 0, state = "sending") => ({ id, match, seen, state });

const ids = (list) => list.map((e) => e.id).join(",");

// Nothing sent, nothing drawn.
eq(unsettled([], [msg("hello")], ME).length, 0, "an empty outbox stays empty");

// The ordinary promotion.
eq(unsettled([entry("a", "hello")], [msg("hello")], ME).length, 0, "the echo retires the row");
eq(unsettled([entry("a", "hello")], [], ME).length, 1, "no echo, the row stands");

// Saying the same thing again. The channel already holds one "ok", the entry
// knows that, and it must still be drawn until a SECOND one arrives.
eq(unsettled([entry("a", "ok", 1)], [msg("ok")], ME).length, 1, "an older identical message is not this echo");
eq(unsettled([entry("a", "ok", 1)], [msg("ok"), msg("ok")], ME).length, 0, "the second arrival is");

// Three deep, because the off-by-one here is the whole mechanism.
eq(unsettled([entry("a", "ok", 2)], [msg("ok"), msg("ok")], ME).length, 1, "two seen, two present: still pending");
eq(unsettled([entry("a", "ok", 2)], [msg("ok"), msg("ok"), msg("ok")], ME).length, 0, "…until the third");

// Two identical sends in flight: one arrival settles exactly one row, and it is
// the older one, because that is the order they were sent in.
{
  const two = [entry("a", "+1", 0), entry("b", "+1", 0)];
  eq(ids(unsettled(two, [msg("+1")], ME)), "b", "one echo retires the older of two identical sends");
  eq(unsettled(two, [msg("+1"), msg("+1")], ME).length, 0, "two echoes retire both");
  eq(unsettled(two, [], ME).length, 2, "no echoes, both stand");
}

// Somebody else saying the same thing is not our echo.
eq(unsettled([entry("a", "ok")], [msg("ok", "someone-else")], ME).length, 1, "another member's copy is not our echo");
// Neither is a deleted one.
eq(unsettled([entry("a", "ok")], [msg("ok", ME, { deleted: true })], ME).length, 1, "a deleted message is not an echo");

// A failed row is the user's to retry or discard; a coincidence must never
// silently delete their text.
eq(unsettled([entry("a", "ok", 0, "failed")], [msg("ok")], ME).length, 1, "a failed row survives an echo");

// An attachment has no body to match on until the core answers, so it is only
// ever retired by its own RPC resolving.
eq(unsettled([{ id: "a", match: "", state: "sending" }], [msg("x")], ME).length, 1,
   "an attachment row is not matched by content");

// alreadySaid is the other half of the pair and counts the same way.
eq(alreadySaid([msg("ok"), msg("ok"), msg("no")], ME, "ok"), 2, "alreadySaid counts our copies");
eq(alreadySaid([msg("ok", "someone-else")], ME, "ok"), 0, "…and only ours");
eq(alreadySaid([msg("ok", ME, { deleted: true })], ME, "ok"), 0, "…and not deleted ones");

// What goes out again by itself when the core comes back.
{
  const now = 1000;
  const rows = [
    { id: "a", kind: "text", body: "while down", state: "failed", offline: true },
    { id: "b", kind: "text", body: "refused", state: "failed", offline: false },
    { id: "c", kind: "text", body: "slow", state: "failed", offline: true, retryAt: now + 5000 },
    { id: "d", kind: "att", state: "failed", offline: true },
    { id: "e", kind: "text", body: "in flight", state: "sending", offline: true },
    { id: "f", kind: "text", body: "second while down", state: "failed", offline: true },
  ];
  eq(
    toFlush(rows, now).map((e) => e.id).join(","),
    "a,f",
    "only text the core never heard, in the order written; refusals, waits and attachments stay the user's",
  );
}

{
  const off = new Error("Concord isn't responding — trying to reconnect");
  off.offline = true;
  eq(unheard(off), true, "nothing answered: unheard");
  eq(unheard(new Error("identity is locked; log in first")), true, "a restarted core still locked: unheard");
  eq(unheard(new Error("slow mode: wait 20s")), false, "a refusal was heard");
}

// LC2-03: a link message's row stays written down, as not sent, from the
// moment it starts waiting for its card until its send has finished. A reload
// or a closed tab ends the wait and starts the send at once, and the browser
// may cut that send off; the row being written down is then the only copy.
{
  const base = { kind: "text", channelId: "ch", body: "look https://x.org", at: 5 };
  const rows = [
    { ...base, id: "waiting", state: "sending", held: true, sendId: "s1" },
    { ...base, id: "sending", state: "sending", held: false, handed: true, sendId: "s2" },
    { ...base, id: "plain", state: "sending" },
    { ...base, id: "failed", state: "failed", error: "Couldn't send" },
  ];
  const kept = toPersist(rows);
  eq(kept.map((e) => e.id).join(","), "waiting,sending,failed", "a row being sent after its wait is still written down");
  const sending = kept.find((e) => e.id === "sending");
  eq(sending?.error, "Not sent", "as not sent");
  eq(sending?.offline, true, "and flushed by itself when the core is back");
  eq(sending?.handed, true, "marked to be checked against the channel first");
  eq(toFlush(kept).map((e) => e.id).join(","), "waiting,sending", "both go out by themselves after a reload");
  eq(kept.find((e) => e.id === "failed")?.handed, false, "an ordinary failure is not");
}

// A message with files cannot be written down, but its words can, and are from
// Send on: the box was emptied then, and a phone may end the app at any time.
// They come back as words that wait for the person (wordsOf).
{
  const pic = { isImage: true, dataUrl: "data:image/png;base64,AAAA" };
  const base = { channelId: "ch", caption: "my words", text: "[stamp]my words", sendId: "s", replyTo: "r", dir: "rtl", at: 5 };
  const rows = [
    { ...base, id: "o1", kind: "att", att: pic, state: "failed", error: "no", offline: true },
    { ...base, id: "o2", kind: "album", atts: [pic, pic, { name: "a.pdf" }], state: "failed" },
    { ...base, id: "o3", kind: "att", att: pic, state: "sending" },
    { ...base, id: "o4", kind: "att", att: pic, state: "failed", caption: "", text: "" },
  ];
  const kept = toPersist(rows);
  eq(kept.map((e) => e.id).join(","), "o1,o2,o3", "failed or on its way; one without words has nothing to keep");
  eq(kept.map((e) => `${e.kind} ${e.state} ${e.body} ${e.filesGone}`).join(","), "text failed [stamp]my words 1,text failed [stamp]my words 3,text failed [stamp]my words 1", "as words not sent");
  eq([kept[0].sendId, kept[0].replyTo, kept[0].dir].join(), "s,r,rtl", "the same message, should it have arrived");
  eq(JSON.stringify(kept).includes("base64"), false, "no picture is written down");
  eq(toFlush(kept).length, 0, "never sent by themselves");
  eq(kept.filter(restorable).length, 3, "a page loading takes them on");
  eq(JSON.stringify(toPersist(kept)), JSON.stringify(kept), "and writes them down again the same");
  eq(goneLine([pic]), "The picture with it is gone. Your words are still here.", "one");
  eq(goneLine([pic, {}]), "The 2 files with it are gone. Your words are still here.", "several");
}

// The core keeps one message per id, so files whose words went out alone need a
// new one, and are a message without words from then on.
{
  eq(wordsAlone(new Error("app: this message went out without its files")), true, "the core's own words");
  eq(wordsAlone(new Error("app: too large")) || wordsAlone(null), false, "nothing else");
  const pic = { isImage: true };
  const e = { kind: "att", att: pic, text: "[eph](concord://eph/v1/1766900000)look", caption: "look", sendId: "s1" };
  const f = withoutWords(e, "s2");
  eq([f.sendId, f.caption, f.text].join(), "s2,,[eph](concord://eph/v1/1766900000)", "the pictures keep the timer they were sent under");
  eq(f.error.endsWith("Retry sends the picture."), true, "and the row says so");
  eq(withoutWords({ kind: "album", atts: [pic, {}], text: "", caption: "" }, "s").error.endsWith("Retry sends the files."), true, "several");
}

// A second page of the account reads the same rows. One the first page
// is still waiting on or sending is that page's.
{
  const claims = { a: { tab: "other", at: 1, left: 30000 }, b: { tab: "other", at: 1e15, left: 5000 }, c: { tab: "me", at: 1, left: 9 } };
  eq(claimedElsewhere(claims, "a", "me") && claimedElsewhere(claims, "b", "me"), true, "whatever this device's clock says of when");
  eq(claimedElsewhere(claims, "c", "me") || claimedElsewhere(claims, "d", "me") || claimedElsewhere(claims, "", "me"), false, "its own, and nobody's");
  eq(lapseIn([{ sendId: "a" }, { sendId: "b" }], claims), 6000, "looked at again just after the first claim lapses");
  eq(lapseIn([{ sendId: "x" }], claims), CLAIM_TTL_MS + 1000, "or after as long as one lasts");
  eq(lapseIn([{ sendId: "x" }], { x: { tab: "o", left: 180000 } }), CLAIM_TTL_MS + 1000, "its page may have died a moment ago");
}

// How the rows are written down: each on its own.
{
  const store = () => {
    const m = new Map();
    const writes = [];
    return {
      writes,
      keys: () => [...m.keys()],
      getItem: (k) => m.get(k) ?? null,
      setItem: (k, v) => (writes.push(k), m.set(k, v)),
      removeItem: (k) => m.delete(k),
    };
  };
  const row = (sendId, at = 1) => ({ kind: "text", channelId: "ch", body: `b ${sendId}`, state: "failed", sendId, at });
  const ids = (s) => storedRows(s).map((e) => e.sendId).join();

  const s = store();
  s.setItem(rowKey("theirs"), JSON.stringify(row("theirs", 5)));
  const kept = new Map();
  storeRows(s, [row("a", 9), row("b", 2)], kept);
  eq(ids(s), "b,theirs,a", "oldest first, another page's among them");
  storeRows(s, [row("a", 9)], kept);
  eq(ids(s), "theirs,a", "one that is gone goes; another page's stays");
  s.writes.length = 0;
  storeRows(s, [row("a", 9)], kept);
  eq(s.writes.length, 0, "nothing changed, nothing written");
  s.removeItem(rowKey("a"));
  storeRows(s, [row("a", 9)], kept);
  eq(ids(s), "theirs", "one another page has settled is not brought back");
  storeRows(s, [{ ...row("a", 9), error: "again" }], kept);
  eq(ids(s), "theirs,a", "until something new happens to it here");

  s.setItem("concord.outbox.claims", "{}");
  s.setItem(rowKey("bad"), "{");
  s.setItem(rowKey("x"), JSON.stringify(row("y")));
  s.setItem("concord.outboxes", JSON.stringify(row("z")));
  eq(ids(s), "theirs,a", "only what is a row, under its own name");

  const old = store();
  splitStored(old);
  eq(old.writes.length, 0, "nothing of an older build's");
  old.setItem(rowKey("n"), JSON.stringify({ ...row("n", 3), body: "newer" }));
  old.setItem("concord.outbox", JSON.stringify([row("m", 1), row("n", 2), { ...row("", 7), id: "o4" }, null, { sendId: "junk" }]));
  splitStored(old);
  eq(ids(old), "m,n,old-7-o4", "each becomes a value of its own, with an id if it had none");
  eq(storedRows(old)[1].body, "newer", "one already there wins");
  eq(old.getItem("concord.outbox"), null, "and the old value goes");
  old.setItem("concord.outbox", "not json");
  splitStored(old);
  eq(old.getItem("concord.outbox"), null, "a broken one too");
}

if (failures) {
  console.error(`outbox: ${failures} failure(s)`);
  process.exit(1);
}
console.log("outbox: all tests passed");
