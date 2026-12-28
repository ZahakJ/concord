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
      this.upload.onprogress({ lengthComputable: true, loaded: 1, total: 4 });
      this.upload.onprogress({ lengthComputable: false, loaded: 2, total: 0 });
      this.upload.onprogress({ lengthComputable: true, loaded: 4, total: 4 });
      reply(this);
    });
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
  assert.equal(await api.prepareAttachment({ kind: "image" }, (x) => seen.push(x)), "p1");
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
  await assert.rejects(api.sendAttachment("ch", "data:", 1, 1, "", false, "", "", "", "", "s", () => {}), (e) => e.message === "app: too large" && e.code === "big");
  assert.deepEqual(JSON.parse(sent.at(-1).body).args.at(-1), "s", "the progress hook is not an argument of the call");
  reply = answers(500, "oops");
  await assert.rejects(api.prepareAttachment({}, () => {}), /HTTP 500/);
});

test("uploadFetch: nobody answering is the core being gone, as with fetch", async () => {
  reply = (xhr) => xhr.onerror();
  await assert.rejects(api.prepareAttachment({}, () => {}), (e) => e.offline === true);
});

test("a call with nothing to watch still goes by fetch", async () => {
  const before = sent.length;
  const { api: fresh } = await import("./api.js?fresh");
  assert.equal(await fresh.prepareAttachment({}), "by fetch");
  assert.equal(sent.length, before);
});
