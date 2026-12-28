// What a message with attachments does between Send and the core's answer
// (outbox.svelte.js, the real one; the app's state is a stub and the core is
// played by this file).
//
//   - its row is there at once, though its pictures are still being read;
//   - one picture failing neither stops nor loses the others, or the words;
//   - Retry sends again only what did not go.
import assert from "node:assert/strict";
import { test, mock } from "node:test";
import { register } from "node:module";

globalThis.$state = (x) => x;
// The page's stores: what the outbox writes down, and the account opening.
globalThis.__store = new Map();
globalThis.__flushed = []; // what was written down at each write out of turn
const PAGE = `const m = globalThis.__store; export const acct = { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => m.set(k, v), removeItem: (k) => m.delete(k), keys: () => [...m.keys()] };
export const flushAccountStore = async () => void globalThis.__flushed.push([...m.keys()]);
export const onAccountOpen = (cb) => (globalThis.__openAccount = cb);`;
globalThis.__S = { outbox: [], messages: [], guilds: [], prefs: {}, identity: { fingerprint: "me" }, activeChannelId: "ch" };
globalThis.__toasts = [];
const STATE = `export const S = globalThis.__S; export const flash = (m) => globalThis.__toasts.push(String(m)); export const onOwnMessage = (fn) => (globalThis.__own = fn); export const scrollSoon = () => {};
export const humanError = (e) => String(e?.message ?? e); export const slowModeWait = () => 0;`;
register(
  "data:text/javascript," +
    encodeURIComponent(`export async function resolve(s, c, next) {
      if (/pagestore\\.js$/.test(s) && /outbox/.test(c.parentURL)) return { url: ${JSON.stringify("data:text/javascript," + encodeURIComponent(PAGE))}, shortCircuit: true };
      return /state\\.svelte\\.js$/.test(s) ? { url: ${JSON.stringify("data:text/javascript," + encodeURIComponent(STATE))}, shortCircuit: true } : next(s, c);
    }`),
);

// The core. answer(method, args) decides each call; the calls are kept.
let calls = [];
let claims = []; // [tab, claimed, released, all]
let table = {}; // who holds what, as bridge ClaimSends keeps it
let sentIds = new Set(); // the send ids whose message went out
let aloneIds = new Set(); // those of them that went out as words only
let gone = false; // no core to answer for the claims
function claimSends([tab, claim = [], release = [], all = false]) {
  const now = Date.now();
  for (const [id, c] of Object.entries(table)) if (now - c.at >= 45000 || ((all || release.includes(id)) && c.tab === tab)) delete table[id];
  for (const id of claim) if (!table[id] || table[id].tab === tab) table[id] = { tab, at: now };
  return Object.fromEntries(Object.entries(table).map(([id, c]) => [id, { ...c, left: c.at + 45000 - now }]));
}
let answer = () => null;
const rpc = async (body) => {
  const { method, args } = JSON.parse(body);
  if (method === "ClaimSends") {
    if (gone) throw new Error("down");
    claims.push(args);
    return { result: claimSends(args) };
  }
  calls.push({ method, args });
  if (method === "SentOnce") return { result: sentIds.has(args[1]) && !(args[2] && aloneIds.has(args[1])) };
  try {
    return { result: (await answer(method, args)) ?? null };
  } catch (e) {
    if (e.offline) throw e;
    return { error: e.message };
  }
};
globalThis.fetch = async (_url, { body }) => {
  const r = await rpc(body);
  return { ok: true, status: 200, json: async () => r };
};
// Uploads with progress go by XMLHttpRequest. steps is what each one reports,
// [loaded, total, ms before the next].
let steps = [[5, 10, 0], [10, 10, 0]];
let aborts = 0;
globalThis.XMLHttpRequest = class {
  upload = {};
  headers = {};
  open() {}
  setRequestHeader(k, v) {
    this.headers[k] = v;
  }
  abort() {
    if (this.status) return;
    this.aborted = true;
    aborts++;
    this.onabort();
  }
  async send(body) {
    for (const [loaded, total, ms] of steps) {
      if (this.aborted) return;
      this.upload.onprogress?.({ lengthComputable: true, loaded, total });
      await wait(ms);
    }
    if (this.aborted) return;
    this.upload.onload?.();
    try {
      this.responseText = JSON.stringify(await rpc(body));
      this.status = 200;
      if (!this.aborted) this.onload();
    } catch {
      if (!this.aborted) this.onerror();
    }
  }
};
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const until = async (ok, what) => {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await wait(5);
  }
  assert.fail(`never: ${what}`);
};

// The only interval the outbox has renews its claims; pass(ms) runs it.
let renew = null;
globalThis.setInterval = (fn) => (renew = fn);
globalThis.clearInterval = (t) => {
  if (t === renew) renew = null;
};

const S = globalThis.__S;
const box = await import("./outbox.svelte.js");
const { makeLoad } = await import("./stageload.js");
const { storedRows, rowKey } = await import("./outbox.js");

const pic = (id) => ({ id, isImage: true, dataUrl: `data:image/png;base64,${id}`, w: 4, h: 3, name: "", desc: "" });
const reset = () => {
  S.outbox = [];
  calls = [];
  claims = [];
  table = {};
  gone = false;
  sentIds = new Set();
  aloneIds = new Set();
  aborts = 0;
  globalThis.__store.clear();
  globalThis.__flushed.length = globalThis.__toasts.length = 0;
  S.ready = false;
  steps = [[5, 10, 0], [10, 10, 0]];
  // Prepared ids say which picture they were made from.
  answer = (m, [a]) => (m === "PrepareAttachment" ? `p:${a.dataUrl.split(",")[1]}` : m === "SendAlbum" ? "msg" : null);
};
const sent = (method) => calls.filter((c) => c.method === method);
const row = () => S.outbox[0];

for (const n of [1, 2]) {
  test(`sent while ${n === 1 ? "its picture is" : "its pictures are"} still being read: the row is there at once, the message follows`, async () => {
    reset();
    const reads = [];
    const atts = Array.from({ length: n }, (_, i) => ({
      ...pic(`a${i}`),
      dataUrl: "",
      loading: true,
      preview: `blob:${i}`,
      load: makeLoad(() => new Promise((r) => (reads[i] = r))),
    }));
    if (n === 1) box.sendAttachment("ch", atts[0], "", "hello", "", "hello");
    else box.sendAlbum("ch", atts, "", "hello", "", "hello");
    assert.equal(S.outbox.length, 1, "in the chat in the same turn as Send");
    assert.equal(row().state, "sending");
    assert.equal((row().atts || [row().att])[0].preview, "blob:0", "with the picture to show");
    await wait(10);
    assert.equal(calls.length, 0, "nothing goes to the core before the picture is read");
    for (let i = n - 1; i >= 0; i--) reads[i]({ dataUrl: `data:image/png;base64,a${i}`, w: 4, h: 3 });
    await until(() => !S.outbox.length, "the row to settle");
    if (n === 1) {
      const [c] = sent("SendAttachment");
      assert.equal(c.args[1], "data:image/png;base64,a0");
      assert.equal(c.args[8], "hello", "the words in the same message");
    } else {
      const [c] = sent("SendAlbum");
      assert.deepEqual(c.args[1].map((p) => p.prepared), ["p:a0", "p:a1"], "in the order they were picked, not read");
      assert.equal(c.args[2], "hello");
    }
  });
}

test("a picture that cannot be read keeps its row, its words and a Retry that reads it again", async () => {
  reset();
  let reads = 0;
  const load = makeLoad(async () => {
    if (++reads === 1) throw new Error("Couldn't read that file.");
    return { dataUrl: "data:image/png;base64,ok", w: 4, h: 3 };
  });
  assert.equal(await box.sendAttachment("ch", { ...pic("a"), dataUrl: "", loading: true, load }, "", "words", "", "words"), false);
  assert.equal(row().state, "failed");
  assert.equal(row().caption, "words");
  assert.match(row().error, /Couldn't read/);
  box.retry(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  assert.equal(sent("SendAttachment").length, 1);
});

test("sendAlbum: one picture failing does not stop the others, and Retry sends only that one again", async () => {
  reset();
  const ok = answer;
  answer = (m, args) => {
    if (m === "PrepareAttachment" && args[0].dataUrl.endsWith(",c")) throw new Error("the picture is damaged");
    return ok(m, args);
  };
  assert.equal(await box.sendAlbum("ch", ["a", "b", "c", "d", "e"].map(pic), "", "five", "", "five"), false);
  assert.equal(sent("PrepareAttachment").length, 5, "the ones after it were readied too");
  assert.equal(sent("SendAlbum").length, 0, "and nothing went out short of a picture");
  assert.deepEqual([row().state, row().failedParts, row().caption], ["failed", [2], "five"]);
  assert.match(row().error, /damaged/);
  calls = [];
  answer = ok;
  box.retry(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  assert.equal(sent("PrepareAttachment").length, 1, "only the one that failed");
  assert.deepEqual(sent("SendAlbum")[0].args[1].map((p) => p.prepared), ["p:a", "p:b", "p:c", "p:d", "p:e"]);
});

test("sendWithout leaves out every picture that failed", async () => {
  reset();
  const ok = answer;
  answer = (m, args) => {
    if (m === "PrepareAttachment" && /,[bd]$/.test(args[0].dataUrl)) throw new Error("no");
    return ok(m, args);
  };
  await box.sendAlbum("ch", ["a", "b", "c", "d"].map(pic), "", "", "", "");
  assert.deepEqual(row().failedParts, [1, 3]);
  box.sendWithout(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  assert.deepEqual(sent("SendAlbum")[0].args[1].map((p) => p.prepared), ["p:a", "p:c"]);
});

test("a held file is the one the row asks about, even behind one that failed", async () => {
  reset();
  answer = (m, [a]) => {
    if (m !== "PrepareAttachment") return null;
    if (a.dataUrl.endsWith(",a")) throw new Error("no");
    if (a.dataUrl.endsWith(",b")) throw new Error("app: the details can't be removed from this video");
    return "p";
  };
  await box.sendAlbum("ch", ["a", "b", "c"].map(pic), "", "", "", "");
  assert.deepEqual([row().asIs, row().heldPart, row().failedParts], ["video", 1, [0, 1]]);
});

test("a large file on its own is a row too, and failing keeps the words and uploads it again", async () => {
  reset();
  const lsOf = (done, err = "") => ({ pct: 0, err, done, abort() {} });
  const bad = Promise.reject(new Error("couldn't reach the core"));
  bad.catch(() => {});
  const att = { id: "big", large: true, name: "trip.zip", ls: lsOf(bad), restage: () => lsOf(Promise.resolve({ id: "st1" })) };
  const p = box.sendAttachment("ch", att, "", "the trip", "", "the trip");
  assert.equal(S.outbox.length, 1, "in the chat at once");
  att.ls.err = "couldn't reach the core";
  await p;
  assert.deepEqual([row().state, row().caption], ["failed", "the trip"]);
  const { sendId } = row();
  box.retry(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  const [c] = sent("SendStagedFile");
  assert.deepEqual([c.args[1], c.args[2], c.args[3], c.args[6]], ["st1", "clean", "the trip", sendId]);
});

test("progress says which picture is going and how much of it has gone", async () => {
  reset();
  steps = [[25, 100, 20], [100, 100, 0]];
  const seen = [];
  const done = box.sendAlbum("ch", ["a", "b"].map(pic), "", "", "", "");
  const { id } = row();
  while (S.outbox.length) {
    const p = box.progress[id];
    if (p) seen.push(`${p.at}:${p.pct}`);
    await wait(2);
  }
  await done;
  assert.ok(seen.includes("0:25") && seen.includes("1:25"), seen.join(" "));
  assert.equal(box.progress[id], undefined, "nothing is kept of a row that is gone");
});

test("a slow line is not a dead one: bytes moving hold the deadline off", async () => {
  reset();
  const was = box.SEND_TIMEOUT_MS.att;
  box.SEND_TIMEOUT_MS.att = 60;
  try {
    steps = Array.from({ length: 8 }, (_, i) => [i + 1, 8, 25]);
    assert.equal(await box.sendAttachment("ch", pic("a"), "", "", "", ""), true, "200 ms of upload past a 60 ms deadline");
    steps = [[1, 8, 200]];
    assert.equal(await box.sendAttachment("ch", pic("b"), "", "", "", ""), false, "bytes that stopped do time out");
    assert.equal(row().timedOut, true);
  } finally {
    box.SEND_TIMEOUT_MS.att = was;
  }
});

test("a message discarded after it timed out is not sent behind the person's back", async () => {
  reset();
  const was = box.SEND_TIMEOUT_MS.album;
  box.SEND_TIMEOUT_MS.album = 30;
  try {
    let go;
    answer = (m) => (m === "PrepareAttachment" ? new Promise((r) => (go = () => r("p"))) : "msg");
    assert.equal(await box.sendAlbum("ch", ["a", "b"].map(pic), "", "", "", ""), false);
    assert.deepEqual(row().failedParts, [0], "the one it was stuck on");
    box.discard(row().id);
    go();
    await wait(30);
    assert.equal(sent("SendAlbum").length, 0);
    assert.equal(sent("PrepareAttachment").length, 1, "nor are its other pictures readied");
  } finally {
    box.SEND_TIMEOUT_MS.album = was;
  }
});

test("a core that is gone stops the album at once, with everything still in the row", async () => {
  reset();
  answer = () => {
    throw Object.assign(new Error("down"), { offline: true });
  };
  await box.sendAlbum("ch", ["a", "b", "c"].map(pic), "", "words", "", "words");
  assert.equal(sent("PrepareAttachment").length, 1, "the rest would only fail behind it");
  assert.deepEqual([row().state, row().offline, row().atts.length, row().caption], ["failed", true, 3, "words"]);
  assert.deepEqual(row().failedParts, [], "and no picture is blamed for it");
});

test("a picture given up on that arrives after all is no longer one that failed", async () => {
  reset();
  const was = box.SEND_TIMEOUT_MS.album;
  box.SEND_TIMEOUT_MS.album = 30;
  try {
    const go = {};
    const ok = answer;
    answer = (m, args) => {
      const x = m === "PrepareAttachment" ? args[0].dataUrl.at(-1) : "";
      return x === "a" || x === "c" ? new Promise((r) => (go[x] = () => r(`p:${x}`))) : ok(m, args);
    };
    await box.sendAlbum("ch", ["a", "b", "c"].map(pic), "", "", "", "");
    assert.deepEqual(row().failedParts, [0], "the one it was stuck on");
    go.a();
    await until(() => go.c, "the last one's turn");
    assert.deepEqual([row().state, row().failedParts], ["failed", []], "it came: nothing to leave out");
    box.sendWithout(row().id);
    assert.equal(row().atts.length, 3, "so no picture that arrived is dropped");
    answer = ok;
    box.retry(row().id);
    await until(() => !S.outbox.length, "the row to settle");
    assert.deepEqual(sent("SendAlbum")[0].args[1].map((p) => p.prepared), ["p:a", "p:b", "p:c"]);
    go.c();
    await until(() => sent("DiscardPreparedAttachment").length === 1, "the copy nobody needs to be let go of");
  } finally {
    box.SEND_TIMEOUT_MS.album = was;
  }
});

test("letGoPart: what the core prepared of a picture that does not go is let go of", async () => {
  reset();
  const ok = answer;
  answer = (m, args) => {
    if (m === "SendAlbum" && args[1].length === 3) throw new Error("app: too big (album part 2)");
    return ok(m, args);
  };
  await box.sendAlbum("ch", ["a", "b", "c"].map(pic), "", "", "", "");
  assert.deepEqual(row().failedParts, [1]);
  assert.deepEqual(sent("DiscardPreparedAttachment").map((c) => c.args[0]), ["p:b"], "the one the core refused");
  // A row whose left-out picture was prepared all the same.
  S.outbox = [{ ...row(), parts: ["a", "b", "c"].map((x) => ({ prepared: `p:${x}` })), failedParts: [2] }];
  calls = [];
  box.sendWithout(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  assert.deepEqual(sent("DiscardPreparedAttachment").map((c) => c.args[0]), ["p:c"]);
});

test("a picture sent with a spoiler before it was read stops when it can only go as a file, and Retry sends it", async () => {
  for (const n of [1, 2]) {
    reset();
    const load = makeLoad(async () => ({ isImage: false, name: "x.heic", dataUrl: "data:;base64,x" }));
    const att = { ...pic("x"), dataUrl: "", spoiler: true, loading: true, load };
    const done = n === 1 ? box.sendAttachment("ch", att, "", "w", "", "w") : box.sendAlbum("ch", [pic("a"), att], "", "w", "", "w");
    assert.equal(await done, false);
    assert.match(row().error, /goes as a file, without its spoiler/);
    assert.equal(sent("SendFile").length + sent("SendAlbum").length, 0, "nothing went out without it");
    box.retry(row().id);
    await until(() => !S.outbox.length, "the row to settle");
    assert.equal(sent(n === 1 ? "SendFile" : "SendAlbum").length, 1);
  }
});

const stored = () => storedRows({ keys: () => [...globalThis.__store.keys()], getItem: (k) => globalThis.__store.get(k) });
const reload = async () => {
  S.outbox = [];
  S.ready = true;
  globalThis.__openAccount();
  await wait(20);
};

test("the words of a picture message outlive the page, from Send on, and wait for the person", async () => {
  reset();
  let read;
  const load = makeLoad(() => new Promise((r) => (read = r)));
  box.sendAttachment("ch", { ...pic("a"), dataUrl: "", loading: true, load }, "", "[t]my words", "", "my words");
  assert.equal(stored()[0]?.caption, "my words", "written down in the same turn as Send");
  assert.deepEqual(globalThis.__flushed, [[rowKey(row().sendId)]], "and sent to the core at once: a kill gives no notice");
  assert.deepEqual(claims[0][1], [row().sendId], "and claimed, so another page does not take them for lost");
  const { sendId } = row();
  answer = () => null;
  await reload();
  assert.deepEqual([row().state, row().body, row().filesGone], ["failed", "[t]my words", 1]);
  assert.match(row().error, /picture with it is gone/);
  assert.equal(sent("SendMessageOnce").length + sent("SendMessage").length, 0, "nothing goes by itself");
  box.retry(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  const c = calls.find((x) => /^SendMessage/.test(x.method));
  assert.deepEqual([c.args[1], c.args.at(-1)], ["[t]my words", sendId], "the words alone, under the same id");
  assert.equal(stored().length, 0);
  read({ dataUrl: "data:image/png;base64,a", w: 4, h: 3 });
  await wait(10);
  // Only this message's: an upload an earlier test gave up on may end here.
  assert.equal(sent("SendAttachment").filter((x) => x.args.at(-1) === sendId).length, 0, "the page that is gone sends nothing more");
});

// The page's request may have reached the core before the page went, and the
// core finishes it after: later than the one look a new page takes at first.
test("settleSent: a message that lands after the reload takes its 'Not sent' row with it", async () => {
  for (const when of ["before the reload", "after it"]) {
    reset();
    let read;
    box.sendAttachment("ch", { ...pic("a"), dataUrl: "", loading: true, load: makeLoad(() => new Promise((r) => (read = r))) }, "", "my words", "", "my words");
    const { sendId } = row();
    if (when === "before the reload") sentIds.add(sendId);
    await reload();
    if (when === "after it") {
      assert.equal(row().filesGone, 1);
      globalThis.__own({ channelId: "ch", sender: "me", content: "something else" });
      await wait(10);
      assert.equal(S.outbox.length, 1, "another message is no sign of it");
      sentIds.add(sendId);
      const asked = sent("SentOnce").length;
      globalThis.__own({ channelId: "elsewhere" });
      await wait(10);
      assert.equal(sent("SentOnce").length, asked, "nor is one in another channel worth asking about");
      globalThis.__own({ channelId: "ch" });
    }
    await until(() => !S.outbox.length, `the row to go, ${when}`);
    assert.equal(stored().length, 0);
    read({});
  }
});

test("settleSent: a core that is away changes nothing, and one row it cannot answer for does not hold up the rest", async () => {
  reset();
  const failedRow = (n) => ({ id: `o9${n}`, kind: "text", channelId: "ch", body: "w", state: "failed", sendId: `s${n}` });
  S.outbox = [1, 2].map(failedRow);
  sentIds = new Set(["s2"]);
  const has = sentIds.has.bind(sentIds);
  sentIds.has = (id) => {
    if (id === "s1") throw new Error("down");
    return has(id);
  };
  globalThis.__own({ channelId: "ch" });
  await wait(10);
  assert.equal(S.outbox.length, 2);
  const real = globalThis.fetch;
  globalThis.fetch = async (u, o) => (/SentOnce/.test(o.body) && /"s1"/.test(o.body) ? { ok: true, status: 200, json: async () => ({ error: "app: bad send id" }) } : real(u, o));
  try {
    globalThis.__own({ channelId: "ch" });
    await until(() => S.outbox.length === 1, "the other row to go");
    assert.equal(row().sendId, "s1");
  } finally {
    globalThis.fetch = real;
  }
});

for (const n of [1, 2]) {
  test(`settleSent: ${n === 1 ? "a picture" : "an album"} that landed though its answer was lost takes its row with it, and words alone do not`, async () => {
    reset();
    const ok = answer;
    answer = (m, args) => {
      if (/^Send(Attachment|Album)$/.test(m)) throw Object.assign(new Error("cut off"), { offline: true });
      return ok(m, args);
    };
    // One attachment goes by XMLHttpRequest, whose failure is a lost answer too.
    if (n === 1) await box.sendAttachment("ch", pic("a"), "", "w", "", "w");
    else await box.sendAlbum("ch", ["a", "b"].map(pic), "", "w", "", "w");
    const { sendId } = row();
    assert.equal(row().state, "failed");
    sentIds.add(sendId);
    aloneIds.add(sendId);
    globalThis.__own({ channelId: "ch" });
    await until(() => sent("SentOnce").length, "the core to be asked");
    await wait(10);
    assert.deepEqual([S.outbox.length, sent("SentOnce")[0].args], [1, ["ch", sendId, true]], "only its words went: the pictures stay");
    aloneIds.clear();
    globalThis.__own({ channelId: "ch" });
    await until(() => !S.outbox.length, "the row to go");
    assert.equal(stored().length, 0);
  });
}

test("settleSent: a picture that landed while its row said it was sending does not end up as not sent", async () => {
  const was = box.SEND_TIMEOUT_MS.att;
  box.SEND_TIMEOUT_MS.att = 30;
  try {
    reset();
    answer = () => new Promise(() => {}); // the answer never comes
    const done = box.sendAttachment("ch", pic("a"), "", "w", "", "w");
    sentIds.add(row().sendId);
    globalThis.__own({ channelId: "ch" });
    await wait(5);
    assert.deepEqual([row().state, sent("SentOnce").length], ["sending", 0]);
    await done;
    await until(() => !S.outbox.length, "the row to go");
  } finally {
    box.SEND_TIMEOUT_MS.att = was;
  }
});

test("settleSent, settlePass: many messages arriving at once ask about each row once, and once more for what came meanwhile", async () => {
  reset();
  S.outbox = [1, 2, 3, 4, 5].map((n) => ({ id: `o8${n}`, kind: "text", channelId: n < 5 ? "ch" : "other", body: "w", state: "failed", sendId: `s${n}` }));
  const real = globalThis.fetch;
  const held = [];
  globalThis.fetch = async (u, o) => {
    if (/SentOnce/.test(o.body)) await new Promise((r) => held.push(r));
    return real(u, o);
  };
  try {
    for (let i = 0; i < 100; i++) globalThis.__own({ channelId: "ch" });
    await until(() => held.length === 1, "the first question");
    // More arrive while the core is being asked, one of them elsewhere.
    for (let i = 0; i < 100; i++) globalThis.__own({ channelId: i ? "ch" : "other" });
    for (let i = 0; i < 9; i++) {
      await until(() => held.length > i, `question ${i + 1}`);
      if (i === 4) sentIds.add("s5");
      held[i]();
    }
    await until(() => S.outbox.length === 4, "the row in the other channel to go");
    await wait(20);
    assert.deepEqual(
      sent("SentOnce").map((c) => c.args[1]),
      ["s1", "s2", "s3", "s4", "s1", "s2", "s3", "s4", "s5"],
    );
  } finally {
    globalThis.fetch = real;
  }
});

// Another page sent the words of this message alone, under its id. The core
// says so rather than answer for the pictures (app.sendFilesOnce).
const ALONE = "app: this message went out without its files";
for (const n of [1, 2]) {
  test(`notSent: ${n === 1 ? "a picture" : "an album"} whose words went alone is kept, and Retry sends it under a new id without them`, async () => {
    reset();
    const ok = answer;
    answer = (m, args) => {
      if (/^Send(Attachment|Album)$/.test(m)) throw new Error(ALONE);
      return ok(m, args);
    };
    const done = n === 1 ? box.sendAttachment("ch", pic("a"), "", "[t]w", "", "w") : box.sendAlbum("ch", ["a", "b"].map(pic), "", "[t]w", "", "w");
    const { sendId } = row();
    assert.equal(await done, false);
    assert.equal(row().state, "failed");
    assert.match(row().error, n === 1 ? /went out on their own.*sends the picture\.$/ : /sends the pictures\.$/);
    assert.notEqual(row().sendId, sendId);
    assert.deepEqual([row().caption, stored().length], ["", 0], "the words went: nothing to keep of them");
    await until(() => !table[sendId], "the old id's claim to go");
    answer = ok;
    calls = [];
    const fresh = row().sendId;
    box.retry(row().id);
    await until(() => !S.outbox.length, "the row to settle");
    const [c] = sent(n === 1 ? "SendAttachment" : "SendAlbum");
    assert.deepEqual([c.args[n === 1 ? 8 : 2], c.args.at(-1)], ["[t]", fresh], "the stamp stays with the pictures");
  });
}

const wordsRow = (sendId) => ({ id: "o77", kind: "text", channelId: "ch", body: "my words", caption: "my words", filesGone: 1, state: "failed", sendId, at: 1 });
test("sendWords: not while another page holds the message, nor while nobody can say", async () => {
  reset();
  S.outbox = [wordsRow("s-held")];
  gone = true;
  box.retry("o77");
  await until(() => globalThis.__toasts.length, "a word about it");
  assert.deepEqual([row().state, row().filesGone, sent("SendMessage").length], ["failed", 1, 0], "nobody answered: as it was");
  gone = false;
  table["s-held"] = { tab: "other", at: Date.now() };
  globalThis.__store.set(rowKey("s-held"), JSON.stringify(wordsRow("s-held")));
  box.retry("o77");
  await until(() => !S.outbox.length, "the row to be left to its page");
  assert.match(globalThis.__toasts.at(-1), /Another open page/);
  assert.deepEqual([sent("SendMessage").length, stored().length], [0, 1], "nothing sent, and still written down");
});

test("sendWords: pressed twice, the words go once", async () => {
  reset();
  S.outbox = [wordsRow("s-twice")];
  box.retry("o77");
  box.retry("o77");
  await until(() => !S.outbox.length, "the row to settle");
  await wait(10);
  assert.equal(sent("SendMessage").length, 1);
});

test("a refusal that comes after the deadline is told as it is", async () => {
  const was = { ...box.SEND_TIMEOUT_MS };
  box.SEND_TIMEOUT_MS.album = box.SEND_TIMEOUT_MS.att = 30;
  try {
    for (const n of [1, 2]) {
      reset();
      let refuse;
      answer = () => new Promise((_, no) => (refuse ??= () => no(new Error("app: the details can't be removed from this video"))));
      if (n === 1) await box.sendAttachment("ch", pic("a"), "", "", "", "");
      else await box.sendAlbum("ch", ["a"].map(pic), "", "", "", "");
      assert.deepEqual([row().timedOut, row().asIs], [true, undefined]);
      refuse();
      await until(() => row().asIs === "video", "the choice it was held for");
      assert.equal(row().timedOut, false);
      assert.equal(box.progress[row().id], undefined);
      if (n === 2) {
        // chooseForPart: only the held file is readied again, with the choice.
        answer = (m) => (m === "PrepareAttachment" ? "p" : "msg");
        calls = [];
        box.sendAsIs(row().id);
        await until(() => !S.outbox.length, "the row to settle");
        assert.equal(sent("PrepareAttachment").length, 1);
        assert.equal(sent("SendAlbum").length, 1);
      }
    }
  } finally {
    Object.assign(box.SEND_TIMEOUT_MS, was);
  }
});

test("readied: a file read or uploaded once is not read or uploaded again by a Retry", async () => {
  reset();
  let reads = 0;
  let restaged = 0;
  const load = makeLoad(async () => (reads++, { dataUrl: "data:image/png;base64,a", w: 4, h: 3 }));
  const big = { id: "big", large: true, name: "b.zip", ls: { err: "", done: Promise.resolve({ id: "st1" }) }, restage: () => (restaged++, { err: "", done: Promise.resolve({ id: "st2" }) }) };
  let refusal = "app: no (album part 1)";
  answer = (m) => {
    if (m === "SendAlbum" && refusal) throw new Error(refusal);
    return m === "PrepareAttachment" ? "p" : "msg";
  };
  await box.sendAlbum("ch", [{ ...pic("a"), dataUrl: "", loading: true, load }, big], "", "", "", "");
  // The core restarted: what it had staged is gone, and only that is redone.
  refusal = "app: that file is no longer staged; add it again (album part 2)";
  box.retry(row().id);
  await until(() => row().state === "failed", "the second refusal");
  refusal = "";
  box.retry(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  assert.deepEqual([reads, restaged], [1, 1]);
  assert.deepEqual(sent("SendAlbum").at(-1).args[1].map((p) => p.staged || p.prepared), ["p", "st2"]);
});

test("chooseForPart: the choice is about the held file and no other", async () => {
  reset();
  const file = (id) => ({ id, name: `${id}.mov`, dataUrl: `data:video/mp4;base64,${id}` });
  answer = (m, [a]) => {
    if (m === "PrepareAttachment" && a.dataUrl.endsWith(",b") && a.mode === "clean") throw new Error("app: the video has subtitles or other text tracks");
    return m === "PrepareAttachment" ? `p:${a.mode}` : "msg";
  };
  await box.sendAlbum("ch", ["a", "b"].map(file), "", "", "", "");
  assert.equal(row().heldPart, 1);
  box.sendRemovingText(row().id);
  await until(() => !S.outbox.length, "the row to settle");
  assert.deepEqual(sent("SendAlbum")[0].args[1].map((p) => p.prepared), ["p:clean", "p:droptext"]);
});

test("stop: a Retry, a discard and the row's end each end the upload that was under way", async () => {
  const was = box.SEND_TIMEOUT_MS.att;
  box.SEND_TIMEOUT_MS.att = 30;
  try {
    for (const then of ["retry", "discard"]) {
      reset();
      steps = [[1, 8, 150]];
      await box.sendAttachment("ch", pic("a"), "", "", "", "");
      assert.deepEqual([row().timedOut, aborts], [true, 0], "it may still arrive");
      const real = S.outbox;
      steps = [[8, 8, 0]];
      box[then](row().id);
      assert.equal(aborts, 1, then);
      await until(() => !S.outbox.length, "the row to settle");
      await wait(160);
      assert.equal(sent("SendAttachment").length, then === "retry" ? 1 : 0, "the first one never got there");
      assert.ok(real.length);
    }
  } finally {
    box.SEND_TIMEOUT_MS.att = was;
  }
});

test("cancel: a large file that never finishes uploading can be given up, and the words come back", async () => {
  reset();
  let copied = "";
  Object.defineProperty(navigator, "clipboard", { value: { writeText: (t) => (copied = t) }, configurable: true });
  let end;
  const ls = { pct: 3, err: "", stagedId: "", done: new Promise((_, no) => (end = no)), abort: () => end(new Error("cancelled")) };
  const done = box.sendAttachment("ch", { id: "big", large: true, name: "trip.zip", ls }, "", "the trip", "", "the trip");
  await wait(10);
  assert.equal(box.canCancel(row()), true);
  const { sendId, id } = row();
  box.cancel(id);
  assert.equal(await done, false);
  await wait(10);
  assert.deepEqual([S.outbox.length, copied, stored().length, table[sendId]], [0, "the trip", 0, undefined]);
  assert.equal(sent("SendStagedFile").length, 0);
  // Once the core has the file there is nothing to cancel: it is being sent.
  S.outbox = [{ id: "o8", kind: "att", state: "sending", att: { large: true, ls: { stagedId: "st" } } }];
  assert.equal(box.canCancel(row()), false);
  box.cancel("o8");
  assert.equal(S.outbox.length, 1);
});

test("discard hands back the bare words of a message whose files are gone", async () => {
  reset();
  let copied = "";
  Object.defineProperty(navigator, "clipboard", { value: { writeText: (t) => (copied = t) }, configurable: true });
  S.outbox = [{ id: "o9", kind: "text", channelId: "ch", body: "[t]my words", caption: "my words", filesGone: 1, state: "failed" }];
  box.discard("o9");
  assert.deepEqual([copied, S.outbox.length], ["my words", 0]);
});

// These run on a clock of their own. pass(ms) moves it, and lets what that set
// off finish.
const onClock = (name, fn) =>
  test(name, async () => {
    reset();
    mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1e12 });
    try {
      await fn();
    } finally {
      S.outbox = [];
      mock.timers.reset();
    }
  });
async function pass(ms = 0) {
  mock.timers.tick(ms);
  if (ms >= 15000) renew?.();
  for (let i = 0; i < 30; i++) {
    await new Promise((r) => setImmediate(r));
    mock.timers.tick(1);
  }
}
// What a page that died while sending leaves behind: its row, and its claim.
let dead = 0;
const leftBehind = (more = {}) => {
  const row = { id: "o1", kind: "text", channelId: "ch", body: "my words", caption: "my words", state: "failed", error: "gone", sendId: `s-dead${++dead}`, filesGone: 1, at: Date.now(), ...more };
  globalThis.__store.set(rowKey(row.sendId), JSON.stringify(row));
  return (table[row.sendId] = { tab: "dead", at: Date.now() });
};
const said = () => calls.filter((c) => /^SendMessage/.test(c.method)).map((c) => c.args[1]);

onClock("takeOn: words of a page that died come back when its claim lapses, whatever was sent meanwhile", async () => {
  S.ready = true;
  leftBehind();
  await pass(5000);
  globalThis.__openAccount();
  await pass();
  assert.equal(S.outbox.length, 0, "that page may still be sending it");
  // A send that fails, so this page has a row of its own, numbered like the other.
  answer = (m) => {
    if (m === "Messages") return [];
    throw new Error("no");
  };
  box.sendText("ch", "hello");
  await pass();
  assert.deepEqual(stored().map((e) => e.body), ["my words", "hello"], "still written down");
  await pass(42000);
  assert.deepEqual(S.outbox.map((e) => [e.body, e.state]), [["my words", "failed"], ["hello", "failed"]]);
  assert.notEqual(S.outbox[0].id, S.outbox[1].id);
  answer = (m) => (m === "Messages" ? [] : null);
  box.sendText("ch", "hello again");
  await pass();
  assert.deepEqual(stored().map((e) => e.body), ["my words", "hello"]);
  assert.deepEqual(said(), ["hello", "hello again"], "the words wait for the person");
  box.discard(S.outbox[0].id);
  assert.deepEqual(stored().map((e) => e.body), ["hello"], "and a discard is for good");
});

onClock("storeRows: a claim that lapsed does not make another page's row this page's to erase", async () => {
  globalThis.__openAccount();
  await pass();
  leftBehind();
  await pass(60000);
  box.sendText("ch", "hello again");
  await pass();
  assert.deepEqual(stored().map((e) => e.body), ["my words"]);
});

onClock("lookAgain: a page still sending keeps its row, and a core that is away is asked again", async () => {
  const theirs = leftBehind();
  globalThis.__openAccount();
  await pass();
  await pass(30000);
  theirs.at = Date.now(); // renewed
  await pass(17000);
  assert.equal(S.outbox.length, 0, "it is alive");
  gone = true;
  await pass(60000);
  assert.equal(S.outbox.length, 0, "nobody to say whose it is");
  gone = false;
  await pass(16000);
  assert.equal(S.outbox.length, 1);
});

onClock("lookAgain: a link message a dead page was sending goes out by itself once its claim lapses", async () => {
  S.ready = true;
  leftBehind({ body: "look https://x.org", caption: undefined, filesGone: undefined, offline: true, handed: true });
  answer = (m) => (m === "Messages" ? [] : null);
  globalThis.__openAccount();
  await pass();
  await pass(30000);
  assert.deepEqual(said(), []);
  await pass(17000);
  assert.deepEqual([said(), S.outbox.length, stored().length], [["look https://x.org"], 0, 0]);
});

onClock("lookAgain: no row is taken on before the core has said whose it is", async () => {
  leftBehind();
  gone = true;
  globalThis.__openAccount();
  await pass();
  await pass(4000);
  await pass(6000);
  assert.equal(S.outbox.length, 0, "it may be a living page's, pictures and all");
  gone = false;
  await pass(6000);
  assert.equal(S.outbox.length, 0, "and it is");
  await pass(45000);
  assert.equal(S.outbox.length, 1);
});

// This device's clock may be anything: the core says what still holds.
onClock("takeOn: a claim the core gave out holds, however old it looks here, and a row is taken once", async () => {
  const theirs = leftBehind();
  const real = claimSends;
  const seen = Date.now();
  mock.timers.setTime(seen + 3600_000);
  table = {};
  claimSends = () => ({ [stored()[0].sendId]: { ...theirs, left: 20000 } });
  try {
    globalThis.__openAccount();
    await pass();
    assert.equal(S.outbox.length, 0, "an hour ahead of the core");
    claimSends = () => ({});
    await pass(21000);
    assert.deepEqual([S.outbox.length, stored().length], [1, 1]);
    box.discard(row().id);
    assert.equal(stored().length, 0, "no second copy is left behind");
  } finally {
    claimSends = real;
  }
});

for (const how of ["sent", "discarded"]) {
  onClock(`keepClaims: a failed picture message stays this page's until it is ${how}`, async () => {
    for (const n of [1, 2]) {
      const ok = answer;
      answer = () => {
        throw new Error("no");
      };
      if (n === 1) box.sendAttachment("ch", pic("a"), "", "w", "", "w");
      else box.sendAlbum("ch", ["a", "b"].map(pic), "", "w", "", "w");
      await pass();
      assert.equal(row().state, "failed");
      const { id, sendId } = row();
      assert.ok(table[sendId], "not let go of by failing");
      for (let i = 0; i < 6; i++) {
        await pass(15000);
        assert.ok(Date.now() - table[sendId].at < 45000, "nor by waiting");
      }
      // Another page, asking for it to send its words alone, is refused.
      assert.notEqual(claimSends(["other", [sendId]])[sendId].tab, "other");
      answer = ok;
      if (how === "sent") box.retry(id);
      else box.discard(id);
      await pass();
      assert.deepEqual([S.outbox.length, table[sendId]], [0, undefined], "let go of with its row");
      const asked = claims.length;
      await pass(15000);
      await pass(15000);
      assert.equal(claims.length, asked, "and nothing goes on renewing");
    }
  });
}

onClock("inTime: a question the core never answers does not hold up the next ones", async () => {
  S.outbox = [{ id: "o81", kind: "text", channelId: "ch", body: "w", state: "failed", sendId: "s1" }];
  sentIds.add("s1");
  const real = globalThis.fetch;
  let lost = 0;
  globalThis.fetch = (u, o) => (/SentOnce/.test(o.body) && !lost++ ? new Promise(() => {}) : real(u, o));
  try {
    globalThis.__own({ channelId: "ch" });
    await pass();
    globalThis.__own({ channelId: "ch" });
    await pass(9000);
    assert.deepEqual([lost, S.outbox.length], [1, 1]);
    await pass(1000);
    assert.equal(S.outbox.length, 0);
  } finally {
    globalThis.fetch = real;
  }
});
