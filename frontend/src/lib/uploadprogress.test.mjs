// A call that carries a file says how much of it has reached the core
// (api.js callUpload, uploadFetch), and is the same call in every other way:
// one address, the same headers and body, the same answers and refusals.
import assert from "node:assert/strict";
import { test } from "node:test";

let fetched = 0;
globalThis.fetch = async () => {
  fetched++;
  return { ok: true, status: 200, json: async () => ({ result: "by fetch" }) };
};
const sent = [];
let reply;
let whole = true; // all of the body goes out
globalThis.XMLHttpRequest = class {
  upload = {};
  headers = {};
  open(method, url) {
    Object.assign(this, { method, url });
  }
  setRequestHeader(k, v) {
    this.headers[k] = v;
  }
  send(body) {
    this.body = body;
    sent.push(this);
    queueMicrotask(() => {
      if (!whole) return this.upload.onprogress({ lengthComputable: true, loaded: 1, total: 4 });
      this.upload.onprogress({ lengthComputable: true, loaded: 1, total: 4 });
      this.upload.onprogress({ lengthComputable: false, loaded: 2, total: 0 });
      this.upload.onprogress({ lengthComputable: true, loaded: 4, total: 4 });
      this.upload.onload();
      reply(this);
    });
  }
  abort() {
    this.aborted = true;
    this.onabort();
  }
};
const answers = (status, body) => (xhr) => {
  xhr.status = status;
  xhr.responseText = body;
  xhr.onload();
};
const { api, configureTransport } = await import("./api.js");
configureTransport?.({ baseURL: "", authToken: "" });

test("callUpload reports what has gone out, and answers as call does", async () => {
  reply = answers(200, JSON.stringify({ result: "p1" }));
  const seen = [];
  assert.equal(await api.prepareAttachment({ kind: "image" }, { onUpload: (x) => seen.push(x) }), "p1");
  assert.deepEqual(seen, [0.25, 1], "a length nobody knows is not a number");
  const [x] = sent;
  assert.equal(x.method, "POST");
  assert.match(x.url, /\/rpc$/);
  assert.equal(x.headers["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(x.body), { method: "PrepareAttachment", args: [{ kind: "image" }] });
  assert.equal(fetched, 0);
});

test("callUpload passes on the core's refusal in the core's words", async () => {
  reply = answers(200, JSON.stringify({ error: "app: too large", code: "big" }));
  await assert.rejects(api.sendAttachment("ch", "data:", 1, 1, "", false, "", "", "", "", "s", { onUpload() {} }), (e) => e.message === "app: too large" && e.code === "big");
  assert.deepEqual(JSON.parse(sent.at(-1).body).args.at(-1), "s", "the progress hook is not an argument of the call");
  reply = answers(500, "oops");
  await assert.rejects(api.prepareAttachment({}, { onUpload() {} }), /HTTP 500/);
});

test("uploadFetch: nobody answering is the core being gone, as with fetch", async () => {
  reply = (xhr) => xhr.onerror();
  await assert.rejects(api.prepareAttachment({}, { onUpload() {} }), (e) => e.offline === true);
});

test("a call with nothing to watch still goes by fetch", async () => {
  const before = sent.length;
  const { api: fresh } = await import("./api.js?fresh");
  assert.equal(await fresh.prepareAttachment({}), "by fetch");
  assert.equal(sent.length, before);
});

test("uploadFetch: an upload ended from here is not the core being gone, and one that has all gone is left to be answered", async () => {
  const { onTransportHealth } = await import("./api.js");
  const health = [];
  onTransportHealth((up) => health.push(up));
  reply = answers(200, JSON.stringify({ result: "p" }));
  await api.prepareAttachment({}, { onUpload() {} });
  health.length = 0;
  whole = false;
  const half = new AbortController();
  const p = api.prepareAttachment({}, { onUpload: () => half.abort(), signal: half.signal });
  await assert.rejects(p, (e) => e.message === "cancelled" && !e.offline);
  assert.deepEqual([sent.at(-1).aborted, health], [true, []]);
  const before = sent.length;
  await assert.rejects(api.prepareAttachment({}, { onUpload() {}, signal: half.signal }), /cancelled/);
  assert.equal(sent.length, before, "one ended before it began sends nothing");
  whole = true;
  const late = new AbortController();
  reply = (xhr) => {
    late.abort();
    answers(200, JSON.stringify({ result: "p2" }))(xhr);
  };
  assert.equal(await api.prepareAttachment({}, { onUpload() {}, signal: late.signal }), "p2");
  assert.equal(sent.at(-1).aborted, undefined);
});

// The page's bearer key goes with an upload exactly as with fetch: in the
// header, and not at all until the core has shown it holds the key too.
test("uploadFetch: carries the key, and waits while it is held", async () => {
  const { api, configureTransport } = await import("./api.js?key");
  configureTransport({ baseURL: "", authToken: "test-token" });
  reply = answers(200, JSON.stringify({ result: "p" }));
  await api.prepareAttachment({}, { onUpload() {} });
  assert.equal(sent.at(-1).headers.Authorization, "Bearer test-token");
  // A browser tab, and nothing answered: from here the port has to prove itself, and does not.
  globalThis.window = globalThis;
  globalThis.fetch = () => new Promise(() => {});
  reply = (xhr) => xhr.onerror();
  await assert.rejects(api.prepareAttachment({}, { onUpload() {} }));
  const before = sent.length;
  api.prepareAttachment({}, { onUpload() {} }).catch(() => {});
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(sent.length, before, "nothing leaves while whatever answers has proved nothing");
  delete globalThis.window;
});
