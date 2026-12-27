// The GPU release check: scrolling draws no bands, no flicker and no tearing,
// on the real GPU, and the composited layers stay inside their budget.
//
// On 2026-12-26 the owner's desktop (RTX 4070 SUPER, 12 GB, the app in a
// Chromium-family browser) drew a full-width strip of the window wrong while
// another job held most of the video memory: the backdrop brighter and out of
// register inside it, and jitter while scrolling. A compositor tile of a
// large layer had failed. Nothing in the suite could have seen it, because
// the suite's headless shell rasterises in software.
//
// This spec only means something under E2E_GPU=1 (hardware compositing via
// ANGLE on Vulkan, new headless mode, no window anywhere); scripts/gpu-check.mjs
// runs it that way, checks the card first, and can repeat it under artificial
// video-memory pressure. Without E2E_GPU it still runs, as a software check
// of the same frames.
//
// For each scene (the live Aurora pack with its sweep, Aurora under the snow
// effect, an opaque pack), at the owner's window size:
//
//   1. layers: every composited layer (CDP LayerTree) with its size and why
//      it was promoted. The sum of their areas must stay under LAYER_BUDGET
//      viewports, and no layer may be larger than LAYER_MAX viewports.
//   2. frames: animations frozen in place (their layers kept), the reader
//      scrolls three channels (text, pictures, link cards) with the wheel,
//      as a person does, while the page is screencast. Every frame's still
//      regions (guild rail, channel list, header, composer) are compared
//      with a reference taken at rest; any difference is flicker, and a
//      strip of rows that differs while its neighbours match is a band
//      (frames.mjs). At each stop the feed itself is taken twice, a beat
//      apart; a strip that changes between the two is a tile that was drawn
//      stale and repaired, which is a band too.
//   3. the detector is proved live: a strip brightened by a real
//      backdrop-filter is planted over the window, and the check must find
//      it at its rows.
//
// GPU_FRAMES_OUT=<dir> writes report.json (layers, GPU memory, every finding)
// and a shot of each scene there.
import fs from "node:fs";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { test, sleep } from "../harness.mjs";
import { areaDiff, decodePNG, findBands, rowDiff } from "../frames.mjs";

const ROOT = path.resolve(path.dirname(new URL(import.meta.url).pathname), "../../..");
const OUT = process.env.GPU_FRAMES_OUT || "";
const VP = { width: 1536, height: 855 }; // the owner's window height, from his screenshot
const LAYER_BUDGET = Number(process.env.GPU_LAYER_BUDGET || 16); // viewports of composited area, all layers (measured 2026-12-27: Aurora 19.2 before the fix)
const LAYER_MAX = Number(process.env.GPU_LAYER_MAX || 2.6); // viewports, any one layer (a snow sheet is 2.46; the old 220% backdrop sheets were 4.84)
const SCENES = [
  { name: "aurora", prefs: { themePack: "aurora", themeShine: true, themeFx: "" } },
  { name: "aurora-calm", prefs: { themePack: "aurora", themeShine: false, themeFx: "" } },
  { name: "aurora-snow", prefs: { themePack: "aurora", themeShine: true, themeFx: "snow" } },
  { name: "midnight", prefs: { themePack: "midnight", themeFx: "" } },
].filter((s) => !process.env.GPU_SCENES || process.env.GPU_SCENES.split(",").includes(s.name));
// Levels of difference that count. Frames of a frozen scene are drawn the
// same to the level, so any difference is real; a band brightened by a third
// on a dark ground moves its pixels by 7 to 15 levels.
const TOL = Number(process.env.GPU_TOL || 4);
const PARA = "The second take is cleaner but the room tone drops out under the last line, so keep the first and patch the breath. ";

// GPU memory nvidia-smi reports for headless Chromium GPU processes (MiB),
// or null without nvidia-smi.
function gpuProcessMiB() {
  try {
    const all = execFileSync("nvidia-smi", [], { encoding: "utf8" });
    let sum = 0;
    for (const m of all.matchAll(/^\|\s+\d+\s+\S+\s+\S+\s+(\d+)\s+\S+\s+.+?\s+(\d+)MiB\s+\|$/gm)) {
      let cmd = "";
      try {
        cmd = fs.readFileSync(`/proc/${m[1]}/cmdline`, "utf8");
      } catch {
        continue;
      }
      if (cmd.includes("--type=gpu-process") && cmd.includes("--headless")) sum += +m[2];
    }
    return sum;
  } catch {
    return null;
  }
}

async function seed(world) {
  const [alice, bashir] = await world.peers(2, { names: ["Maya", "Tomás"] });
  const g = await world.guild({ name: "Northwind", members: [alice, bashir], channels: ["pictures", "links", "scratch"] });
  const general = g.allChannels.find((c) => !["pictures", "links", "scratch"].includes(c.name));
  const pics = g.channels.pictures;
  const links = g.channels.links;
  const scratch = g.channels.scratch;
  const a = await alice.open();
  // Pictures sealed through the ordinary attachment path, at their own sizes.
  const seal = async (ch, file, w, h) => {
    const png = fs.readFileSync(path.join(ROOT, file)).toString("base64");
    const url = await a.page.evaluate(
      async ({ b64, w, h }) => {
        const img = new Image();
        img.src = `data:image/png;base64,${b64}`;
        await img.decode();
        const c = document.createElement("canvas");
        c.width = w;
        c.height = h;
        const s = Math.max(w / img.width, h / img.height);
        c.getContext("2d").drawImage(img, (w - img.width * s) / 2, (h - img.height * s) / 2, img.width * s, img.height * s);
        return c.toDataURL("image/jpeg", 0.85);
      },
      { b64: png, w, h },
    );
    return alice.rpc("SendAttachment", ch, url, w, h, "", false, "", "");
  };
  const imgs = ["docs/media/feature-graphic.png", "docs/media/social-preview.png", "docs/media/banner.png", "docs/media/banner-light.png"];
  for (let i = 0; i < 60; i++) await alice.sendRaw(general.id, `${String(i).padStart(3, "0")} ${PARA.repeat(1 + (i % 4))}`);
  for (let i = 0; i < 14; i++) {
    await alice.sendRaw(pics, `take ${i}: ${PARA}`);
    const [w, h] = i % 3 === 0 ? [600, 900] : i % 3 === 1 ? [1280, 640] : [900, 900];
    await seal(pics, imgs[i % imgs.length], w, h);
  }
  const b64url = (s) => Buffer.from(s, "utf8").toString("base64url");
  for (let i = 0; i < 12; i++) {
    const blobId = await seal(scratch, imgs[i % imgs.length], 480, 270);
    const msg = (await alice.messages(scratch)).find((m) => (m.content || "").includes(blobId));
    const m = /concord:\/\/attach\/v1\/([0-9a-f]{64})\/([A-Za-z0-9_-]{75})\//.exec(msg.content);
    await alice.sendRaw(links, `link ${i}: ${PARA}`);
    await alice.sendRaw(links, `[Session notes, part ${i}](https://notes.example.org/${i}) · example.org\n![image](concord://attach/v2/${m[1]}/${m[2]}/jpeg/480x270/2//${b64url(`Session ${i}`)})`);
  }
  await a.close();
  await bashir.waitForMessage(links, `link 11: ${PARA}`.trim(), { timeout: 120000 }).catch(() => {});
  return { bashir, channels: [general.name, "pictures", "links"] };
}

// Every composited layer that draws, with its size, its element and the
// reasons it got a layer.
async function layers(cdp, page) {
  let latest = null;
  const on = (e) => {
    if (e.layers) latest = e.layers;
  };
  cdp.on("LayerTree.layerTreeDidChange", on);
  await cdp.send("LayerTree.enable");
  // The tree is only sent when it changes: make a frame change it.
  for (let i = 0; i < 20 && !latest; i++) {
    await page.evaluate((i) => (document.documentElement.style.outlineColor = i % 2 ? "transparent" : "rgba(0,0,0,0)"), i);
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
    await sleep(200);
  }
  await sleep(300);
  cdp.off("LayerTree.layerTreeDidChange", on);
  const list = latest || [];
  const out = [];
  for (const l of list) {
    if (!l.drawsContent) continue;
    let reasons = [];
    try {
      reasons = (await cdp.send("LayerTree.compositingReasons", { layerId: l.layerId })).compositingReasons || [];
    } catch {}
    let name = "";
    if (l.backendNodeId) {
      try {
        const { node } = await cdp.send("DOM.describeNode", { backendNodeId: l.backendNodeId });
        const a = node.attributes || [];
        const cls = a[a.indexOf("class") + 1] && a.indexOf("class") >= 0 ? a[a.indexOf("class") + 1] : "";
        name = `${node.localName || node.nodeName}${cls ? "." + cls.trim().split(/\s+/).slice(0, 3).join(".") : ""}`;
      } catch {}
    }
    out.push({ w: Math.round(l.width), h: Math.round(l.height), name, reasons });
  }
  await cdp.send("LayerTree.disable");
  out.sort((a, b) => b.w * b.h - a.w * a.h);
  return out;
}

async function freeze(app, cdp) {
  await cdp.send("Animation.enable");
  await cdp.send("Animation.setPlaybackRate", { playbackRate: 0 });
  // The canvas near field and the effect sheets pause when the window is not
  // focused (lib/ambient.js, FxOverlay); say so, and take the caret away.
  await app.page.evaluate(() => {
    Document.prototype.hasFocus = () => false;
    window.dispatchEvent(new Event("blur"));
    document.activeElement?.blur?.();
  });
  await sleep(400);
}

async function stillRects(page) {
  return page.evaluate(() => {
    const r = (sel) => {
      const e = document.querySelector(sel);
      if (!e) return null;
      const b = e.getBoundingClientRect();
      const x = Math.max(0, Math.round(b.left) + 2);
      const y = Math.max(0, Math.round(b.top) + 2);
      const w = Math.min(innerWidth, Math.round(b.right) - 2) - x;
      const h = Math.min(innerHeight, Math.round(b.bottom) - 2) - y;
      return w > 8 && h > 8 ? { sel, x, y, w, h } : null;
    };
    return ["nav.rail", "nav.cols", "header.chat-head", "form.composer", "aside.panel"].map(r).filter(Boolean);
  });
}

async function capture(cdp) {
  const { data } = await cdp.send("Page.captureScreenshot", { format: "png" });
  return Buffer.from(data, "base64");
}

// Scrolls `channel` up from the newest message through `stops` wheel turns
// while the page is screencast, and returns every finding.
async function scrollCheck(app, cdp, channel, guild, { stops = 10 } = {}) {
  const { page } = app;
  await app.openChannel(channel, guild);
  await sleep(600);
  const fb = await page.locator(".feed").first().boundingBox();
  // One pass to load every picture and card, so the measured pass draws rows
  // that have all arrived.
  await page.mouse.move(fb.x + fb.width / 2, fb.y + fb.height / 2);
  for (let i = 0; i < stops; i++) {
    await page.mouse.wheel(0, -500);
    await sleep(250);
  }
  await page.evaluate(() => {
    const f = document.querySelector(".feed");
    f.scrollTop = f.scrollHeight;
  });
  await sleep(1200);
  await freeze(app, cdp);
  const still = await stillRects(page);
  const ref = decodePNG(await capture(cdp));
  const findings = [];
  const frames = [];
  const onFrame = (e) => {
    frames.push(e.data);
    cdp.send("Page.screencastFrameAck", { sessionId: e.sessionId }).catch(() => {});
  };
  cdp.on("Page.screencastFrame", onFrame);
  await cdp.send("Page.startScreencast", { format: "png", everyNthFrame: 1, maxWidth: VP.width, maxHeight: VP.height });
  const feedRect = { x: Math.round(fb.x) + 2, y: Math.round(fb.y) + 2, w: Math.round(fb.width) - 18, h: Math.round(fb.height) - 4 };
  for (let i = 0; i < stops; i++) {
    await page.mouse.wheel(0, -420);
    await sleep(320);
    const a = decodePNG(await capture(cdp));
    await sleep(180);
    const b = decodePNG(await capture(cdp));
    for (const band of findBands(rowDiff(b, a, feedRect, TOL))) findings.push({ kind: "band-at-rest", channel, stop: i, y0: band.y0 + feedRect.y, y1: band.y1 + feedRect.y });
    const moved = areaDiff(b, a, feedRect, TOL);
    if (moved > 0.01) findings.push({ kind: "feed-changed-at-rest", channel, stop: i, share: +moved.toFixed(4) });
  }
  await cdp.send("Page.stopScreencast");
  cdp.off("Page.screencastFrame", onFrame);
  let n = 0;
  for (const f of frames) {
    let img;
    try {
      img = decodePNG(Buffer.from(f, "base64"));
    } catch {
      continue;
    }
    if (img.w !== ref.w || img.h !== ref.h) continue;
    n++;
    for (const r of still) {
      const share = areaDiff(img, ref, r, TOL);
      if (share > 0.002) findings.push({ kind: "flicker", channel, frame: n, region: r.sel, share: +share.toFixed(4) });
      for (const band of findBands(rowDiff(img, ref, r, TOL))) findings.push({ kind: "band", channel, frame: n, region: r.sel, y0: band.y0 + r.y, y1: band.y1 + r.y });
    }
  }
  await cdp.send("Animation.setPlaybackRate", { playbackRate: 1 });
  return { findings, frames: n, still: still.map((r) => r.sel) };
}

test(
  "GPU: scrolling draws no bands or flicker, and layers stay in budget",
  async ({ world, assert, step, log }) => {
    const { bashir, channels } = await seed(world);
    const report = { gpu: process.env.E2E_GPU === "1", viewport: VP, scenes: [] };
    // Under E2E_GPU the page must really be on the card: a Vulkan start that
    // failed falls back to a software renderer and would pass on nothing.
    {
      const probe = await bashir.open({ viewport: VP });
      report.renderer = await probe.page.evaluate(() => {
        const gl = document.createElement("canvas").getContext("webgl");
        const ext = gl && gl.getExtension("WEBGL_debug_renderer_info");
        return gl ? String(gl.getParameter(ext ? ext.UNMASKED_RENDERER_WEBGL : gl.RENDERER)) : "none";
      });
      await probe.close();
      log(`  renderer: ${report.renderer}`);
      if (report.gpu) assert.ok(!/swiftshader|llvmpipe|software|none/i.test(report.renderer), `E2E_GPU=1 but the page renders in software: ${report.renderer}`);
    }
    if (OUT) fs.mkdirSync(OUT, { recursive: true });
    let synthetic = null;
    for (const scene of SCENES) {
      step(`scene ${scene.name}`);
      const app = await bashir.open({ viewport: VP, prefs: scene.prefs });
      await app.openChannel(channels[1], "Northwind");
      await sleep(1500);
      const cdp = await app.ctx.newCDPSession(app.page);
      await cdp.send("DOM.enable");
      await cdp.send("DOM.getDocument", { depth: 0 });
      const ls = await layers(cdp, app.page);
      const vpArea = VP.width * VP.height;
      const total = ls.reduce((s, l) => s + l.w * l.h, 0);
      const mib = gpuProcessMiB();
      const rec = {
        name: scene.name,
        layers: ls.length,
        layerViewports: +(total / vpArea).toFixed(2),
        layerMiB: +((total * 4) / 1048576).toFixed(1),
        biggestViewports: ls[0] ? +((ls[0].w * ls[0].h) / vpArea).toFixed(2) : 0,
        gpuProcessMiB: mib,
        top: ls.slice(0, 8).map((l) => ({ name: l.name, w: l.w, h: l.h, mib: +((l.w * l.h * 4) / 1048576).toFixed(1), reasons: l.reasons.slice(0, 3) })),
      };
      log(`  ${scene.name}: ${rec.layers} layers, ${rec.layerViewports} viewports (${rec.layerMiB} MiB at 4 B/px), biggest ${rec.biggestViewports}; GPU process ${mib ?? "?"} MiB`);
      for (const t of rec.top) log(`    ${String(t.mib).padStart(6)} MiB ${t.w}x${t.h} ${t.name} [${t.reasons.join(", ")}]`);
      if (OUT) await app.page.screenshot({ path: path.join(OUT, `${scene.name}.png`) });
      // GPU_LOOK_AT=ms[,ms]: every animation stopped at those instants and
      // shot, so two builds can be compared picture for picture.
      for (const t of (process.env.GPU_LOOK_AT || "").split(",").filter(Boolean)) {
        await app.page.evaluate((t) => {
          Document.prototype.hasFocus = () => false;
          window.dispatchEvent(new Event("blur"));
          document.activeElement?.blur?.();
          for (const a of document.getAnimations()) {
            a.pause();
            a.currentTime = t;
          }
        }, Number(t));
        await sleep(300);
        if (OUT) await app.page.screenshot({ path: path.join(OUT, `${scene.name}-at-${t}.png`) });
      }
      if (process.env.GPU_LAYERS_ONLY !== "1") {
        const results = [];
        for (const ch of channels) results.push(await scrollCheck(app, cdp, ch, "Northwind"));
        rec.frames = results.reduce((s, r) => s + r.frames, 0);
        rec.findings = results.flatMap((r) => r.findings);
        log(`  ${scene.name}: ${rec.frames} frames screencast, ${rec.findings.length} findings`);
        for (const f of rec.findings.slice(0, 12)) log(`    ${JSON.stringify(f)}`);
      } else rec.findings = [];
      if (!synthetic) {
        // Prove the detector on this very page: a full-width strip that
        // re-blends what is behind it, where the owner's band was.
        await freeze(app, cdp);
        const before = decodePNG(await capture(cdp));
        await app.page.evaluate(() => {
          const d = document.createElement("div");
          d.id = "__band";
          d.style.cssText = "position:fixed;left:0;right:0;top:235px;height:230px;z-index:99999;pointer-events:none;backdrop-filter:brightness(1.35) contrast(1.1)";
          document.body.appendChild(d);
        });
        await sleep(250);
        const after = decodePNG(await capture(cdp));
        const still = await stillRects(app.page);
        const cols = still.find((r) => r.sel === "nav.cols") || still[0];
        synthetic = findBands(rowDiff(after, before, cols, TOL)).map((b) => ({ y0: b.y0 + cols.y, y1: b.y1 + cols.y }));
        log(`  planted band 235..465: detector found ${JSON.stringify(synthetic)}`);
        await app.page.evaluate(() => document.getElementById("__band")?.remove());
        await cdp.send("Animation.setPlaybackRate", { playbackRate: 1 });
      }
      report.scenes.push(rec);
      await cdp.detach().catch(() => {});
      await app.close();
    }
    report.synthetic = synthetic;
    if (OUT) fs.writeFileSync(path.join(OUT, "report.json"), JSON.stringify(report, null, 2));
    assert.ok(synthetic && synthetic.some((b) => Math.abs(b.y0 - 235) <= 3 && Math.abs(b.y1 - 465) <= 3), `the planted band was not found where it was: ${JSON.stringify(synthetic)}`);
    for (const s of report.scenes) {
      if (process.env.GPU_LAYERS_ONLY !== "1") assert.ok(s.frames >= 20, `${s.name}: only ${s.frames} frames were checked`);
      assert.equal(s.findings.length, 0, `${s.name}: ${s.findings.length} findings, first ${JSON.stringify(s.findings.slice(0, 5))}`);
      assert.ok(s.layerViewports <= LAYER_BUDGET, `${s.name}: composited layers hold ${s.layerViewports} viewports, budget ${LAYER_BUDGET}`);
      assert.ok(s.biggestViewports <= LAYER_MAX, `${s.name}: one layer is ${s.biggestViewports} viewports, most ${LAYER_MAX}`);
    }
  },
  { timeout: 15 * 60 * 1000 },
);
