// iPhone (WebKit): flinging up through a long channel never has the app write
// the scroll position mid-fling, and the conversation never jumps.
//
// WebKit has no scroll anchoring. When an older page went in above the reader
// the feed held their place by writing scrollTop, and on an iPhone that write
// lands in the middle of the fling: the momentum stops dead or fights the
// write, and the feed shudders (reported on the app inside Pocket). Now, on
// an engine without anchoring, the older page is fetched a few screens early
// and goes in only when the scroller is at rest (MessageList pageBack,
// lib/scrollrest.js), with the loading row's room held so its appearance
// moves nothing.
//
// Run it under WebKit: BROWSER=webkit node scripts/e2e/run.mjs phone-webkit-older-rest.
// Under Chromium (which anchors, and keeps the old behaviour) it only checks
// that every message is seen.
//
// A fling here is scrollTop moved by a decaying step each frame, the way
// momentum moves it, then a rest; repeated to the first message. Older pages
// take 400ms to arrive. Rows include pictures and link cards, which lay out
// late. Every frame records where the rows on screen are; a row on screen in
// two frames must have moved by the fling's step and nothing else, and no
// scrollTop write may come from the app while a fling is moving.
// WEBKIT_REC_DIR=<dir> records the page.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const ROOT = path.resolve(path.dirname(new URL(import.meta.url).pathname), "../../..");
const N = 460;
const REC = process.env.WEBKIT_REC_DIR || "";

test("phone (WebKit): older pages wait for rest; flings never jump", async ({ world, assert, step, log }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Kiln Club", members: [alice, bashir], channels: ["log", "scratch"] });
  const ch = g.channels.log;
  const a = await alice.open();
  const png = fs.readFileSync(path.join(ROOT, "docs/media/social-preview.png")).toString("base64");
  const pic = await a.page.evaluate(async (b64) => {
    const img = new Image();
    img.src = `data:image/png;base64,${b64}`;
    await img.decode();
    const c = document.createElement("canvas");
    c.width = 640;
    c.height = 360;
    c.getContext("2d").drawImage(img, 0, 0, 640, 360);
    return c.toDataURL("image/jpeg", 0.8);
  }, png);
  await a.close();
  const para = "The third firing ran hot near the top shelf, which explains the crawling on the bowls by the vent. ";
  const text = (i) => `log ${String(i).padStart(4, "0")} ${i % 3 ? "ok" : para.repeat(1 + (i % 4))}`;
  step(`seed ${N} messages with pictures and cards`);
  for (let i = 1; i <= N; i++) {
    await alice.sendRaw(ch, text(i));
    if (i % 23 === 0) await alice.rpc("SendAttachment", ch, pic, 640, 360, "", false, "", "");
    if (i % 31 === 0) {
      const blobId = await alice.rpc("SendAttachment", g.channels.scratch, pic, 640, 360, "", false, "", "");
      const msg = (await alice.messages(g.channels.scratch)).find((m) => (m.content || "").includes(blobId));
      const m = /concord:\/\/attach\/v1\/([0-9a-f]{64})\/([A-Za-z0-9_-]{75})\//.exec(msg.content);
      await alice.sendRaw(ch, `[Glaze notes ${i}](https://kiln.example.org/${i}) · example.org\n![image](concord://attach/v2/${m[1]}/${m[2]}/jpeg/640x360/2//${Buffer.from("Glaze").toString("base64url")})`);
    }
  }
  await bashir.waitForMessage(ch, text(N), { timeout: 180000 });

  const b = await bashir.open({ viewport: "phone", ...(REC ? { recordVideo: { dir: REC, size: { width: 390, height: 844 } } } : {}) });
  await b.openChannel("log", "Kiln Club");
  await b.waitForMessage(text(N).split("\n")[0].slice(0, 30));
  await b.settled();
  await sleep(800);
  const { page } = b;
  const engine = b.ctx.browser().browserType().name();
  await page.evaluate(() => {
    const inner = window.fetch;
    window.fetch = async (...x) => {
      const res = await inner(...x);
      if (String(x[1]?.body || "").includes('"MessagesBefore"')) await new Promise((r) => setTimeout(r, 400));
      return res;
    };
  });

  step(`fling up to the first message (${engine})`);
  const got = await page.evaluate(async () => {
    const f = document.querySelector(".feed");
    // Every scrollTop write the app makes, and whether a fling was moving.
    let moving = false;
    let mine = false;
    const appWrites = [];
    const proto = Object.getPrototypeOf(f);
    const desc = Object.getOwnPropertyDescriptor(Element.prototype, "scrollTop");
    Object.defineProperty(f, "scrollTop", {
      configurable: true,
      get() {
        return desc.get.call(this);
      },
      set(v) {
        if (!mine) appWrites.push({ moving, from: Math.round(desc.get.call(this)), to: Math.round(v) });
        desc.set.call(this, v);
      },
    });
    void proto;
    const set = (v) => {
      mine = true;
      f.scrollTop = v;
      mine = false;
    };
    const seen = new Set();
    const frames = [];
    const t0 = performance.now();
    const raf = () => new Promise((r) => requestAnimationFrame(r));
    const rowsNow = () => {
      const fr = f.getBoundingClientRect();
      const rows = new Map();
      for (const r of f.querySelectorAll(":scope > .msg[data-msg-id]")) {
        const bb = r.getBoundingClientRect();
        if (bb.bottom <= fr.top || bb.top >= fr.bottom) continue;
        rows.set(r.dataset.msgId, [bb.top, bb.bottom]);
        const n = /\blog (\d{4})\b/.exec(r.textContent);
        if (n) seen.add(+n[1]);
      }
      return rows;
    };
    let flings = 0;
    while (performance.now() - t0 < 150000) {
      if (f.querySelector(".feed-start") && f.scrollTop <= 0) break;
      flings++;
      moving = true;
      let v = 90;
      let prev = rowsNow();
      while (v > 1.5) {
        const before = f.scrollTop;
        set(Math.max(0, before - v));
        const input = before - f.scrollTop;
        const after = f.scrollTop;
        await raf();
        const rows = rowsNow();
        const ds = [];
        for (const [id, [top]] of rows) if (prev.has(id)) ds.push(top - prev.get(id)[0]);
        ds.sort((x, y) => x - y);
        frames.push({ d: ds.length ? ds[ds.length >> 1] : null, input, ext: Math.round(f.scrollTop - after), fling: flings });
        prev = rows;
        v *= 0.95;
      }
      moving = false;
      // At rest: the page may go in now.
      await new Promise((r) => setTimeout(r, 450));
      rowsNow();
    }
    return { seen: [...seen], frames, appWrites, flings, ms: Math.round(performance.now() - t0) };
  });

  const missed = [];
  const seen = new Set(got.seen);
  for (let i = 1; i <= N; i++) if (!seen.has(i)) missed.push(i);
  const off = got.frames.filter((x) => x.d != null && Math.abs(x.d - x.input) > 6);
  const midFling = got.appWrites.filter((w) => w.moving && Math.abs(w.to - w.from) > 2);
  const worst = off.reduce((w, x) => Math.max(w, Math.abs(x.d - x.input)), 0);
  log(`  ${engine}: ${got.flings} flings, ${got.frames.length} frames in ${got.ms}ms; ${seen.size} rows seen, ${missed.length} missed; ${off.length} jumps (worst ${Math.round(worst)}px); app scrollTop writes ${got.appWrites.length}, ${midFling.length} mid-fling`);
  if (REC) {
    const v = page.video();
    await b.close();
    if (v) log(`  recording: ${await v.path()}`);
  }
  assert.equal(missed.length, 0, `${missed.length} messages never crossed the screen: ${missed.slice(0, 20).join(", ")}`);
  if (engine === "webkit") {
    assert.equal(midFling.length, 0, `the app wrote scrollTop ${midFling.length} times mid-fling: ${JSON.stringify(midFling.slice(0, 6))}`);
    assert.equal(off.length, 0, `${off.length} frames where the conversation moved by other than the fling (worst ${Math.round(worst)}px): ${JSON.stringify(off.slice(0, 8))}`);
  }
});
