// A picked file has its place from the moment it is picked, and is read behind
// it (stageload.js): the tray and the outbox both wait on the same read.
import assert from "node:assert/strict";
import { test } from "node:test";
import { makeLoad, withLoaded, letGoItem, needsRestage, stageState } from "./stageload.js";
import { stagedImage } from "./attachopts.js";

const now = (fn) => fn();

test("makeLoad reads once, however many are waiting", async () => {
  let reads = 0;
  let released = 0;
  const load = makeLoad(async () => ({ n: ++reads }), () => released++, now);
  const [a, b] = await Promise.all([load.get(), load.get()]);
  assert.equal(a, b);
  assert.equal((await load.get()).n, 1);
  assert.equal(released, 1, "the preview goes once the picture is there");
});

test("makeLoad reads again after a read that failed, and keeps the preview for it", async () => {
  let reads = 0;
  let released = 0;
  const load = makeLoad(
    async () => {
      if (++reads === 1) throw new Error("gone");
      return { dataUrl: "data:x" };
    },
    () => released++,
    now,
  );
  await assert.rejects(load.get(), /gone/);
  assert.equal(released, 0);
  assert.equal((await load.get()).dataUrl, "data:x");
  assert.equal(released, 1);
});

test("makeLoad: a file dropped while it is read lets go of what the read staged", async () => {
  let aborted = 0;
  let finish;
  const load = makeLoad(() => new Promise((r) => (finish = r)), () => {}, now);
  const got = load.get();
  await Promise.resolve();
  load.drop();
  finish({ large: true, ls: { abort: () => aborted++ } });
  await got;
  await Promise.resolve();
  assert.ok(aborted >= 1, "the upload it started is stopped");
});

test("withLoaded keeps what the person set while the file was read", () => {
  const item = { ...stagedImage({ id: "a", dataUrl: "", w: 0, h: 0, fileName: "beach.jpg" }), loading: true, preview: "blob:1", spoiler: true, desc: "the beach" };
  const a = withLoaded(item, { dataUrl: "data:image/jpeg;base64,AA", w: 4, h: 3, bytes: 1 });
  assert.deepEqual([a.spoiler, a.desc, a.w, a.h, a.loading, a.preview], [true, "the beach", 4, 3, false, ""]);
  assert.equal(a.name, "", "a file name is still not sent on its own: it would cost older peers the picture");
  // It could not be drawn as a picture, and goes as a file under its name.
  const f = withLoaded(item, { isImage: false, name: "beach.jpg", dataUrl: "data:;base64,AA" });
  assert.deepEqual([f.isImage, f.name], [false, "beach.jpg"]);
  assert.equal(withLoaded({ ...item, name: "mine" }, { name: "beach.jpg" }).name, "mine");
});

test("letGoItem stops a large file's upload and a read, and takes anything else", () => {
  const did = [];
  letGoItem({ large: true, ls: { abort: () => did.push("abort") } });
  letGoItem({ loading: true, load: { drop: () => did.push("drop") } });
  letGoItem({ dataUrl: "data:x" });
  letGoItem(undefined);
  assert.deepEqual(did, ["abort", "drop"]);
});

test("needsRestage: only a large file whose upload is lost, with the file at hand", () => {
  const restage = () => {};
  assert.equal(needsRestage({ large: true, restage, ls: { err: "couldn't reach the core" } }), true);
  assert.equal(needsRestage({ large: true, restage, ls: { err: "" } }, "app: that file is no longer staged; add it again"), true);
  assert.equal(needsRestage({ large: true, restage, ls: { err: "" } }, "details can't be removed from this video"), false, "a held file is still staged");
  assert.equal(needsRestage({ large: true, ls: { err: "x" } }), false, "nothing to upload it from");
  assert.equal(needsRestage({ dataUrl: "data:x", restage }), false);
});

test("stageState", () => {
  assert.equal(stageState({ loading: true }), "loading");
  assert.equal(stageState({ loading: true, loadErr: "gone" }), "failed");
  assert.equal(stageState({ large: true, ls: { err: "no room" } }), "failed");
  assert.equal(stageState({ large: true, ls: { err: "", pct: 4 } }), "ready", "a large file says its own percent");
  assert.equal(stageState({ dataUrl: "data:x" }), "ready");
});
