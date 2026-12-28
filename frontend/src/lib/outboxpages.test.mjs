// Two open pages of one account, and what is written down of their outboxes.
// Each page is the real outbox, page store and api of its own (?p=), with its
// own client id; the core they share is played by this file. outboxsend.test
// has what one page does.
import assert from "node:assert/strict";
import { test } from "node:test";
import { register } from "node:module";

globalThis.$state = (x) => x;
globalThis.__pages = {};
const STATE = (p) => `const P = globalThis.__pages[${JSON.stringify(p)}]; export const S = P.S;
export const flash = (m) => P.toasts.push(String(m)); export const scrollSoon = () => {};
export const onOwnMessage = (fn) => (P.own = fn);
export const humanError = (e) => String(e?.message ?? e); export const slowModeWait = () => 0;`;
// Everything a page imports is that page's own.
register(
  "data:text/javascript," +
    encodeURIComponent(`const STATE = ${STATE};
    export async function resolve(s, c, next) {
      const p = /[?&]p=(\\w+)/.exec(c.parentURL || "")?.[1];
      if (!p || !s.startsWith(".")) return next(s, c);
      if (/state\\.svelte\\.js$/.test(s)) return { url: "data:text/javascript," + encodeURIComponent(STATE(p)), shortCircuit: true };
      return next(s + "?p=" + p, c);
    }`),
);

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const until = async (ok, what) => {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await wait(5);
  }
  assert.fail(`never: ${what}`);
};

// ---- the core ----
const ALONE = "app: this message went out without its files";
let values, claims, out, refuse;
const fresh = () => {
  values = new Map();
  claims = {};
  out = new Map(); // send id -> { files, text }
  refuse = () => ""; // why the core will not take a send
};
const pagesOpen = () => Object.values(globalThis.__pages).filter((p) => p.open);
function send(sendId, files, text) {
  const why = refuse(sendId, files);
  if (why) throw new Error(why);
  // One message per id; files are not answered for by words alone.
  if (!out.has(sendId)) out.set(sendId, { files, text });
  else if (files && !out.get(sendId).files) throw new Error(ALONE);
  return "msg";
}
const core = {
  PageValues: () => Object.fromEntries(values),
  PageKey: () => "",
  WritePageValues(set, del, origin) {
    for (const [k, v] of Object.entries(set)) values.set(k, v);
    for (const k of del) values.delete(k);
    for (const p of pagesOpen()) p.store.applyRemoteValues({ origin, set, del }, p.api.clientID);
  },
  ClaimSends(tab, claim, release, all) {
    for (const [id, c] of Object.entries(claims)) if (c.tab === tab && (all || release.includes(id))) delete claims[id];
    for (const id of claim) claims[id] ??= { tab, at: Date.now() };
    return Object.fromEntries(Object.entries(claims).map(([id, c]) => [id, { ...c, left: 45000 }]));
  },
  SentOnce: (_ch, id, withFiles) => out.has(id) && (!withFiles || out.get(id).files > 0),
  SendMessage: (_ch, text, _r, _d, id) => send(id, 0, text),
  SendAttachment: (...a) => send(a[10], 1, a[8]),
  PrepareAttachment: () => "p1",
  SendAlbum: (_ch, parts, text, _r, _d, id) => send(id, parts.length, text),
};
globalThis.fetch = async (_url, { body }) => {
  const { method, args } = JSON.parse(body);
  let r;
  try {
    r = { result: (await core[method](...args)) ?? null };
  } catch (e) {
    r = { error: e.message };
  }
  return { ok: true, status: 200, json: async () => r };
};
globalThis.setInterval = () => 1; // no page renews its claims by itself here
// A page waiting for another's claim to lapse must not keep this file running.
const later = globalThis.setTimeout;
globalThis.setTimeout = (fn, ms, ...args) => {
  const t = later(fn, ms, ...args);
  if (ms > 5000) t.unref();
  return t;
};

// ---- a page ----
let loading = null;
const listen = (type, fn) => loading?.on.push([type, fn]);
globalThis.document = { addEventListener: listen, visibilityState: "visible", hidden: false };
globalThis.window = { addEventListener: listen };
let n = 0;
async function open() {
  const p = `t${++n}`;
  const page = (globalThis.__pages[p] = {
    S: { outbox: [], messages: [], guilds: [], prefs: {}, identity: { fingerprint: "me" }, activeChannelId: "ch", ready: false },
    toasts: [],
    on: [],
    open: true,
    fire: (type, e = {}) => page.on.filter(([t]) => t === type).forEach(([, fn]) => fn(e)),
  });
  loading = page;
  page.box = await import(`./outbox.svelte.js?p=${p}`);
  page.store = await import(`./pagestore.js?p=${p}`);
  page.api = await import(`./api.js?p=${p}`);
  loading = null;
  const { api } = page.api;
  await page.store.openAccountStore({ read: api.pageValues, write: api.writePageValues, writeNow: api.writePageValuesNow, key: api.pageKey });
  page.S.ready = true;
  await wait(20);
  page.rows = () => page.S.outbox.map((e) => `${e.state}:${e.caption || e.body}`);
  return page;
}
const written = () => [...values.keys()].filter((k) => k.startsWith("concord.outbox")).map((k) => JSON.parse(values.get(k)).body).sort();
const pic = { id: "a", isImage: true, dataUrl: "data:image/png;base64,a", w: 4, h: 3, name: "", desc: "" };
const close = () => pagesOpen().forEach((p) => (p.open = false));

test("two pages writing at the same moment neither lose the other's row nor bring back a sent one", async () => {
  fresh();
  const [a, b] = [await open(), await open()];
  refuse = () => "no";
  await Promise.all([a.box.sendText("ch", "A's words"), b.box.sendText("ch", "B's words")]);
  await Promise.all([a.store.flushAccountStore(), b.store.flushAccountStore()]);
  assert.deepEqual(written(), ["A's words", "B's words"]);
  // A page that opens now shows both. The first page then sends its own.
  const c = await open();
  assert.deepEqual(c.rows(), ["failed:A's words", "failed:B's words"]);
  const { id, sendId } = a.S.outbox[0];
  refuse = (x) => (x === sendId ? "" : "no");
  a.box.retry(id);
  c.box.sendText("ch", "C's words");
  b.box.sendText("ch", "B's more");
  await wait(20);
  await Promise.all([c, a, b].map((p) => p.store.flushAccountStore()));
  assert.deepEqual(written(), ["B's more", "B's words", "C's words"], "sent, and not written back by the page that still shows it");
  c.own({ channelId: "ch" });
  await until(() => !c.rows().includes("failed:A's words"), "that page to hear it was sent");
  close();
});

test("an older build's one list becomes rows of their own, in the core too", async () => {
  fresh();
  const row = (sendId, body, at) => ({ id: "o1", kind: "text", channelId: "ch", body, state: "failed", error: "x", sendId, at });
  values.set("concord.outbox", JSON.stringify([row("s1", "one", 1), row("", "two", 2)]));
  const a = await open();
  assert.deepEqual(a.rows(), ["failed:one", "failed:two"]);
  await a.store.flushAccountStore();
  assert.deepEqual([written(), values.has("concord.outbox")], [["one", "two"], false]);
  close();
});

test("dropClaims: a page going away gives its rows to the next, and back from the browser's cache takes them again", async () => {
  fresh();
  const a = await open();
  let go;
  core.SendAttachment = () => new Promise((r) => (go = r));
  try {
    a.box.sendAttachment("ch", pic, "", "my words", "", "my words");
    await wait(20);
    assert.deepEqual([written(), Object.keys(claims).length], [["my words"], 1]);
    a.fire("pagehide");
    await wait(10);
    assert.equal(Object.keys(claims).length, 0);
    const b = await open();
    assert.deepEqual(b.rows(), ["failed:my words"], "the next page has the words at once");
    assert.equal(b.S.outbox[0].filesGone, 1);
    a.fire("pageshow", { persisted: false });
    await wait(10);
    assert.equal(Object.keys(claims).length, 0, "an ordinary load has nothing to take back");
    a.fire("pageshow", { persisted: true });
    await wait(10);
    b.box.retry(b.S.outbox[0].id);
    await until(() => b.toasts.length, "the second page to be told");
    assert.deepEqual([b.rows(), out.size, written()], [[], 0, ["my words"]], "the first page has the picture, so the words are not sent alone");
  } finally {
    core.SendAttachment = (...x) => send(x[10], 1, x[8]);
    go?.("msg");
    close();
  }
});

for (const many of [false, true]) {
  test(`${many ? "an album" : "a picture"} still goes after another page sent its words alone`, async () => {
    fresh();
    const a = await open();
    refuse = () => "no";
    if (many) await a.box.sendAlbum("ch", [pic, { ...pic, id: "b" }], "", "look", "", "look");
    else await a.box.sendAttachment("ch", pic, "", "look", "", "look");
    // The core lost sight of the first page: a line that went down, a restart.
    claims = {};
    const b = await open();
    assert.deepEqual(b.rows(), ["failed:look"]);
    refuse = () => "";
    b.box.retry(b.S.outbox[0].id);
    await until(() => !b.S.outbox.length, "the words to go");
    a.box.retry(a.S.outbox[0].id);
    await until(() => /on their own/.test(a.S.outbox[0]?.error), "the first page to say so");
    a.box.retry(a.S.outbox[0].id);
    await until(() => !a.S.outbox.length, "the pictures to go");
    assert.deepEqual([...out.values()], [{ files: 0, text: "look" }, { files: many ? 2 : 1, text: "" }]);
    close();
  });
}

test("unclaimWritten: a discarded message is not shown by a page that opens at once", async () => {
  // How long the core takes to write is the gap the second page falls into.
  const write = core.WritePageValues;
  for (const kind of ["a picture", "a text"]) {
    fresh();
    const a = await open();
    refuse = () => "no";
    if (kind === "a picture") await a.box.sendAttachment("ch", pic, "", "secret", "", "secret");
    else await a.box.sendText("ch", "secret");
    await a.store.flushAccountStore();
    await wait(10);
    assert.deepEqual([written(), Object.keys(claims).length], [["secret"], kind === "a text" ? 0 : 1]);
    let took;
    core.WritePageValues = async (...x) => {
      if (x[2] === a.api.clientID) await new Promise((r) => (took = r));
      return write(...x);
    };
    try {
      a.box.discard(a.S.outbox[0].id);
      await wait(10);
      assert.ok(took, `${kind}: the core is told at once, not with the next batch`);
      if (kind === "a picture") {
        assert.equal(Object.keys(claims).length, 1, "claimed until the row is gone from the core");
        const b = await open();
        assert.deepEqual(b.rows(), [], "still the first page's, so not shown");
        took();
        await until(() => !Object.keys(claims).length, "the claim to go");
      } else took();
      await until(() => !written().length, "the row to go from the core");
      const c = await open();
      assert.deepEqual(c.rows(), [], kind);
    } finally {
      core.WritePageValues = write;
      close();
    }
  }
});

test("unclaimWritten: a core that does not take the discard keeps the claim", async () => {
  fresh();
  const a = await open();
  refuse = () => "no";
  await a.box.sendAttachment("ch", pic, "", "secret", "", "secret");
  await a.store.flushAccountStore();
  const write = core.WritePageValues;
  core.WritePageValues = () => {
    throw new Error("disk full");
  };
  try {
    a.box.discard(a.S.outbox[0].id);
    await wait(20);
    assert.equal(Object.keys(claims).length, 1);
    const b = await open();
    assert.deepEqual(b.rows(), []);
  } finally {
    core.WritePageValues = write;
    close();
  }
});
