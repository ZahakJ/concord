// A picked file has its place from the moment it is picked, and is read behind
// it (stageload.js): the tray and the outbox both wait on the same read.
import assert from "node:assert/strict";
import { test } from "node:test";
import { makeLoad, withLoaded, followLoad, inTurns, lostLine, letGoItem, needsRestage, stillUploading, stageState } from "./stageload.js";
import { stagedImage } from "./attachopts.js";

const now = (fn) => fn();

test("makeLoad reads once, however many are waiting", async () => {
  let reads = 0;
  let released = 0;
  const load = makeLoad(async () => ({ n: ++reads }), () => released++, () => [], now);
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
    () => [],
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
  const load = makeLoad(() => new Promise((r) => (finish = r)), () => {}, () => [], now);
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
  const f = withLoaded({ ...item, spoiler: false, desc: "" }, { isImage: false, name: "beach.jpg", dataUrl: "data:;base64,AA" });
  assert.deepEqual([f.isImage, f.name], [false, "beach.jpg"]);
  assert.equal(lostLine(f), "", "nothing was set on it, so nothing is said");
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

test("stillUploading: a large file the core does not have all of yet", () => {
  assert.equal(stillUploading({ large: true, ls: { err: "", stagedId: "" } }), true);
  for (const it of [undefined, {}, { ls: {} }, { large: true }, { large: true, ls: { err: "x" } }, { large: true, ls: { stagedId: "st1" } }]) assert.equal(stillUploading(it), false);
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

// A picture with a spoiler on it that cannot be drawn (HEIC, say) goes as a
// file, which carries neither a spoiler nor a description. The card must not go
// on showing the veil, and the person is told.
test("withLoaded and lostLine: what a file cannot carry comes off the card, and is named", () => {
  const item = { ...stagedImage({ id: "a", dataUrl: "", w: 0, h: 0 }), loading: true, spoiler: true, desc: "a face" };
  const file = { isImage: false, name: "IMG_1.HEIC", dataUrl: "data:;base64,AA" };
  const f = withLoaded(item, file);
  assert.deepEqual([f.spoiler, f.desc, f.lost], [false, "", ["spoiler", "description"]]);
  assert.equal(lostLine(f), "IMG_1.HEIC can't be shown as a picture, so it goes as a file, without its spoiler or description.");
  assert.match(lostLine(withLoaded({ ...item, desc: "" }, { ...file, large: true })), /without its spoiler\.$/);
  assert.equal(lostLine(withLoaded(item, { dataUrl: "data:image/png;base64,AA", w: 1, h: 1 })), "", "a picture keeps both");
  assert.equal(lostLine(undefined), "");
});

test("inTurns runs so many at once, in order, and a job that fails gives up its place", async () => {
  const turn = inTurns(2);
  const started = [];
  const end = [];
  const jobs = [0, 1, 2, 3].map((n) =>
    turn(() => {
      started.push(n);
      return new Promise((res, rej) => (end[n] = n === 0 ? () => rej(new Error("no")) : () => res(n)));
    }).catch(() => "failed"),
  );
  const settle = () => new Promise((r) => setTimeout(r));
  await settle();
  assert.deepEqual(started, [0, 1]);
  end[0]();
  await settle();
  assert.deepEqual(started, [0, 1, 2]);
  end[2]();
  await settle();
  end[1]();
  end[3]();
  assert.deepEqual(await Promise.all(jobs), ["failed", 1, 2, 3]);
});

// The tray as the composer keeps it: one on screen, which can be put away.
function fakeTray(items) {
  const t = {
    items,
    said: [],
    find: (id) => t.items.find((p) => p.id === id),
    change: (id, fn) => (t.items = t.items.map((p) => (p.id === id ? fn(p) : p))),
    ready: (p) => t.said.push(`ready ${p.id}`),
    failed: (id, err) => {
      t.change(id, (p) => ({ ...p, loadErr: err.message }));
      t.said.push(`failed ${id}`);
    },
  };
  return t;
}
const settled = () => new Promise((r) => setTimeout(r, 5));

test("followLoad: a file that goes with its stored details says so, though its tray was put away before the core answered", async () => {
  for (const when of ["while it is read", "while the core is asked"]) {
    let read;
    let answer;
    let asked = 0;
    const load = makeLoad(() => new Promise((r) => (read = r)), () => {}, () => (asked++, [new Promise((r) => (answer = r))]));
    const item = { id: "pdf", isImage: false, asIs: false, loading: true, load };
    assert.deepEqual(load.facts(), [], "nothing to ask before it is read");
    const tray = fakeTray([item]);
    followLoad(item, tray);
    await settled();
    const got = { isImage: false, name: "a.pdf", dataUrl: "data:;base64,AA" };
    if (when === "while it is read") {
      tray.items = [];
      read(got);
      await settled();
      tray.items = [item];
    } else {
      read(got);
      await settled();
      const kept = tray.items;
      tray.items = [];
      answer({ asIs: true });
      await settled();
      tray.items = kept;
    }
    assert.equal(tray.items[0].asIs, false);
    tray.items.forEach((p) => followLoad(p, tray));
    await settled();
    answer({ asIs: true });
    await settled();
    assert.deepEqual([tray.items[0].loading, tray.items[0].asIs], [false, true], when);
    assert.equal(asked, 1, "asked once");
  }
});

test("followLoad: a file read only on Retry is asked about too", async () => {
  let reads = 0;
  const load = makeLoad(
    async () => {
      if (++reads === 1) throw new Error("moved");
      return { isImage: false, name: "a.pdf", dataUrl: "data:;base64,AA" };
    },
    () => {},
    () => [Promise.resolve({ asIs: true }), Promise.resolve(null), Promise.reject(new Error("no poster"))],
  );
  const tray = fakeTray([{ id: "pdf", isImage: false, asIs: false, loading: true, load }]);
  await followLoad(tray.items[0], tray);
  assert.equal(tray.items[0].loadErr, "moved");
  tray.change("pdf", (p) => ({ ...p, loadErr: "" }));
  followLoad(tray.items[0], tray);
  await settled();
  assert.deepEqual([tray.items[0].asIs, tray.items[0].loadErr, tray.said], [true, "", ["failed pdf", "ready pdf"]]);
});
