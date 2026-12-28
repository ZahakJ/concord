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
const PAGE = `const m = globalThis.__store; export const acct = { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => m.set(k, v), removeItem: (k) => m.delete(k) };
export const onAccountOpen = (cb) => (globalThis.__openAccount = cb);`;
globalThis.__S = { outbox: [], messages: [], guilds: [], prefs: {}, identity: { fingerprint: "me" }, activeChannelId: "ch" };
const STATE = `export const S = globalThis.__S; export const flash = () => {}; export const scrollSoon = () => {};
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
let gone = false; // no core to answer for the claims
function claimSends([tab, claim = [], release = [], all = false]) {
  const now = Date.now();
  for (const [id, c] of Object.entries(table)) if (now - c.at >= 45000 || ((all || release.includes(id)) && c.tab === tab)) delete table[id];
  for (const id of claim) if (!table[id] || table[id].tab === tab) table[id] = { tab, at: now };
  return structuredClone(table);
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
globalThis.XMLHttpRequest = class {
  upload = {};
  headers = {};
  open() {}
  setRequestHeader(k, v) {
    this.headers[k] = v;
  }
  async send(body) {
    for (const [loaded, total, ms] of steps) {
      this.upload.onprogress?.({ lengthComputable: true, loaded, total });
      await wait(ms);
    }
    try {
      this.responseText = JSON.stringify(await rpc(body));
      this.status = 200;
      this.onload();
    } catch {
      this.onerror();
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

const pic = (id) => ({ id, isImage: true, dataUrl: `data:image/png;base64,${id}`, w: 4, h: 3, name: "", desc: "" });
const reset = () => {
  S.outbox = [];
  calls = [];
  claims = [];
  table = {};
  gone = false;
  globalThis.__store.clear();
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

const stored = () => JSON.parse(globalThis.__store.get("concord.outbox") || "[]");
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
  assert.deepEqual(claims[0][1], [row().sendId], "and claimed, so another page does not take them for lost");
  const { sendId } = row();
  answer = (m) => (m === "Messages" ? [] : null);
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

test("settleGone: words kept of a message that did arrive go away by themselves", async () => {
  reset();
  let read;
  box.sendAttachment("ch", { ...pic("a"), dataUrl: "", loading: true, load: makeLoad(() => new Promise((r) => (read = r))) }, "", "my words", "", "my words");
  const content = "![image](concord://attach/v1/ab/cd/png/4x3)\nmy words";
  answer = (m) => (m === "Messages" ? [{ sender: "me", content, sent: new Date().toISOString() }] : null);
  await reload();
  await until(() => !S.outbox.length, "the row to go");
  assert.equal(stored().length, 0);
  read({});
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
  globalThis.__store.set("concord.outbox", JSON.stringify([row]));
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
  assert.deepEqual(stored().map((e) => e.body), ["hello", "my words"], "still written down");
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

onClock("toStore: a claim that lapsed does not make another page's row this page's to erase", async () => {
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
  await pass(30000);
  assert.deepEqual(said(), []);
  await pass(17000);
  assert.deepEqual([said(), S.outbox.length, stored().length], [["look https://x.org"], 0, 0]);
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
