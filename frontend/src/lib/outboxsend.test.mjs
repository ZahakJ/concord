// What a message with attachments does between Send and the core's answer
// (outbox.svelte.js, the real one; the app's state is a stub and the core is
// played by this file).
//
//   - its row is there at once, though its pictures are still being read;
//   - one picture failing neither stops nor loses the others, or the words;
//   - Retry sends again only what did not go.
import assert from "node:assert/strict";
import { test } from "node:test";
import { register } from "node:module";

globalThis.$state = (x) => x;
globalThis.__S = { outbox: [], messages: [], guilds: [], prefs: {}, identity: { fingerprint: "me" }, activeChannelId: "ch" };
const STATE = `export const S = globalThis.__S; export const flash = () => {}; export const scrollSoon = () => {};
export const humanError = (e) => String(e?.message ?? e); export const slowModeWait = () => 0;`;
register(
  "data:text/javascript," +
    encodeURIComponent(`export async function resolve(s, c, next) {
      return /state\\.svelte\\.js$/.test(s) ? { url: ${JSON.stringify("data:text/javascript," + encodeURIComponent(STATE))}, shortCircuit: true } : next(s, c);
    }`),
);

// The core. answer(method, args) decides each call; the calls are kept.
let calls = [];
let answer = () => null;
const rpc = async (body) => {
  const { method, args } = JSON.parse(body);
  if (method === "ClaimSends") return { result: {} };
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

const S = globalThis.__S;
const box = await import("./outbox.svelte.js");
const { makeLoad } = await import("./stageload.js");

const pic = (id) => ({ id, isImage: true, dataUrl: `data:image/png;base64,${id}`, w: 4, h: 3, name: "", desc: "" });
const reset = () => {
  S.outbox = [];
  calls = [];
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
});
