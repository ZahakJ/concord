#!/usr/bin/env node
// The GPU render check, mandatory before every release (docs/RELEASING.md,
// scripts/publish-release.sh).
//
//   node scripts/gpu-check.mjs [--out dir] [--no-pressure] [--version vX.Y.Z]
//
// Runs scripts/e2e/specs/gpu-frames.spec.mjs on this machine's real GPU, in
// Chromium's new headless mode (ANGLE over Vulkan, hardware compositing, no
// window on anyone's screen): the built app with fixture guilds, three theme
// scenes, three channels scrolled with the wheel, every frame checked for
// bands and flicker, the composited layers held to a budget, and the band
// detector proved on a band planted in the real page. Then, unless
// --no-pressure, the same spec again while a throwaway Chromium holds video
// memory until about PRESSURE_LEAVE_MIB (default 1536) is left free: the
// condition the 2026-12-26 fault happened under.
//
// The card is asked first. The check refuses to start (exit 3, "skipped")
// when a game is running, and the pressure run is skipped with a note when
// less than 4 GB is free or the card is busy (another job using it
// heavily). It never runs anything else on the GPU.
//
// It writes <out>/report.json per run and a summary line to
// .dev/gpu-check/last.json, which publish-release.sh reads: a release needs
// a pass for its own commit. Exit 0 pass, 1 fail, 3 skipped.
//
// Prerequisites as for the e2e suite: frontend/dist built
// (npm --prefix frontend run build), PLAYWRIGHT_CORE pointing at
// playwright-core, /usr/bin/chromium, nvidia-smi.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPlaywright } from "./playwright.mjs";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const argv = process.argv.slice(2);
const opt = (k, d) => {
  const i = argv.indexOf(k);
  return i >= 0 ? argv[i + 1] : d;
};
const OUT = path.resolve(opt("--out", path.join(ROOT, ".dev", "gpu-check")));
const PRESSURE = !argv.includes("--no-pressure");
const LEAVE = Number(process.env.PRESSURE_LEAVE_MIB || 1536);
const MIN_FREE = 4096;
const BUSY_UTIL = 40; // % GPU utilisation that means someone is using the card

function card() {
  const q = execFileSync("nvidia-smi", ["--query-gpu=memory.used,memory.free,memory.total,utilization.gpu", "--format=csv,noheader,nounits"], { encoding: "utf8" });
  const [used, free, total, util] = q.trim().split("\n")[0].split(",").map((s) => Number(s.trim()));
  return { used, free, total, util };
}
function gameRunning() {
  // Another program asking the same question (a pgrep with this pattern in
  // its own command line) is not a game: it matched and stopped a pressure
  // run on 2026-12-27.
  const r = spawnSync("pgrep", ["-af", "steam_app_[0-9]|SteamLaunch AppId=[0-9]"], { encoding: "utf8" });
  if (r.status !== 0) return "";
  const hit = r.stdout
    .trim()
    .split("\n")
    .find((l) => !/^\d+\s+(\S*\/)?(pgrep|pkill|grep)\s/.test(l));
  return hit ? hit.split(/\s+/)[0] : "";
}
const head = () => {
  try {
    return execFileSync("git", ["rev-parse", "HEAD"], { cwd: ROOT, encoding: "utf8" }).trim();
  } catch {
    return "";
  }
};

function record(result) {
  fs.mkdirSync(path.join(ROOT, ".dev", "gpu-check"), { recursive: true });
  fs.writeFileSync(path.join(ROOT, ".dev", "gpu-check", "last.json"), JSON.stringify({ ...result, commit: head(), at: new Date().toISOString() }, null, 2));
}

// Runs the spec; `watch` (optional) is asked every second and may return a
// reason to stop (a game started, the card ran short), which kills the run.
function runSpec(dir, extraEnv = {}, watch = null) {
  fs.mkdirSync(dir, { recursive: true });
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [path.join(ROOT, "scripts/e2e/run.mjs"), path.join(ROOT, "scripts/e2e/specs/gpu-frames.spec.mjs")], {
      cwd: ROOT,
      stdio: "inherit",
      env: { ...process.env, E2E_GPU: "1", GPU_FRAMES_OUT: dir, E2E_BASE_PORT: process.env.E2E_BASE_PORT || "47700", ...extraEnv },
    });
    let stopped = "";
    const t = watch
      ? setInterval(() => {
          const why = watch();
          if (why && !stopped) {
            stopped = why;
            child.kill("SIGINT");
          }
        }, 1000)
      : null;
    child.on("exit", (code) => {
      if (t) clearInterval(t);
      resolve({ pass: code === 0 && !stopped, stopped });
    });
  });
}

// Holds video memory in a throwaway GPU Chromium until `leave` MiB are free:
// 64 MiB textures, each drawn once so the driver really backs it.
async function holdMemory(leave) {
  const pw = await loadPlaywright();
  const b = await pw.chromium.launch({
    executablePath: fs.existsSync("/usr/bin/chromium") ? "/usr/bin/chromium" : undefined,
    args: ["--headless=new", "--use-angle=vulkan", "--enable-features=Vulkan", "--ignore-gpu-blocklist", "--no-sandbox", "--force-gpu-mem-available-mb=16000"],
    ignoreDefaultArgs: ["--headless"],
  });
  try {
  const page = await b.newPage();
  await page.setContent("<canvas id=c width=64 height=64></canvas>");
  await page.evaluate(() => {
    const gl = document.getElementById("c").getContext("webgl2");
    window.__tex = [];
    window.__grab = (n) => {
      for (let i = 0; i < n; i++) {
        const t = gl.createTexture();
        gl.bindTexture(gl.TEXTURE_2D, t);
        gl.texStorage2D(gl.TEXTURE_2D, 1, gl.RGBA8, 4096, 4096);
        const fb = gl.createFramebuffer();
        gl.bindFramebuffer(gl.FRAMEBUFFER, fb);
        gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, t, 0);
        gl.clearColor(Math.random(), 0.5, 0.5, 1);
        gl.clear(gl.COLOR_BUFFER_BIT);
        window.__tex.push(t);
      }
      gl.finish();
      return { n: window.__tex.length, lost: gl.isContextLost() };
    };
  });
  let held = 0;
  for (let guard = 0; guard < 400; guard++) {
    const free = card().free;
    if (free - 64 * 4 < leave) break;
    const r = await page.evaluate(() => window.__grab(4));
    held = r.n;
    if (r.lost) break;
    await new Promise((res) => setTimeout(res, 150));
  }
  return { held: held * 64, free: card().free, close: () => b.close() };
  } catch (e) {
    await b.close().catch(() => {});
    throw e;
  }
}

// A pass is for a commit: refuse a tree with changes, or a frontend/dist
// older than the last commit (the app the check drives would not be HEAD's).
const dirty = execFileSync("git", ["status", "--porcelain", "--untracked-files=no"], { cwd: ROOT, encoding: "utf8" }).trim();
const headTime = Number(execFileSync("git", ["log", "-1", "--format=%ct"], { cwd: ROOT, encoding: "utf8" }).trim()) * 1000;
const distTime = fs.existsSync(path.join(ROOT, "frontend/dist/index.html")) ? fs.statSync(path.join(ROOT, "frontend/dist/index.html")).mtimeMs : 0;
const unclean = dirty ? "uncommitted changes" : distTime < headTime ? "frontend/dist is older than HEAD: npm --prefix frontend run build" : "";
record({ status: "running" });

const g = gameRunning();
if (g) {
  console.log(`gpu-check: SKIPPED, a game is running (${g}). Run it when the card is free.`);
  record({ status: "skipped", why: `game running: ${g}` });
  process.exit(3);
}
let c0;
try {
  c0 = card();
} catch (e) {
  console.log(`gpu-check: SKIPPED, no nvidia-smi (${e.message.split("\n")[0]})`);
  record({ status: "skipped", why: "no nvidia-smi" });
  process.exit(3);
}
console.log(`gpu-check: card ${c0.used}/${c0.total} MiB used, ${c0.free} free, ${c0.util}% busy`);

const summary = { status: "pass", pressure: "skipped", runs: [] };
const plain = await runSpec(path.join(OUT, "plain"));
summary.runs.push({ name: "plain", pass: plain.pass });

if (PRESSURE) {
  // The plain run's own Chromium has just let go of the card, and the
  // utilization nvidia-smi reports trails by a sample period: read it again
  // for a few seconds before calling the card busy.
  let c1 = card();
  for (let i = 0; i < 10 && c1.util >= BUSY_UTIL; i++) {
    await new Promise((r) => setTimeout(r, 1000));
    c1 = card();
  }
  const g2 = gameRunning();
  if (g2 || c1.free < MIN_FREE || c1.util >= BUSY_UTIL) {
    const why = g2 ? `a game is running (${g2})` : c1.free < MIN_FREE ? `only ${c1.free} MiB free (needs ${MIN_FREE})` : `card ${c1.util}% busy`;
    console.log(`gpu-check: pressure run SKIPPED: ${why}`);
    summary.runs.push({ name: "pressure", skipped: why });
  } else {
    const h = await holdMemory(LEAVE);
    console.log(`gpu-check: holding ${h.held} MiB in a throwaway process; ${h.free} MiB left free`);
    try {
      if (h.free > LEAVE + 512) {
        // The card would not give the memory up (a lost context, a driver
        // that refused): no pressure, so no pressure pass either.
        console.log(`gpu-check: pressure run SKIPPED: could only bring free memory to ${h.free} MiB`);
        summary.runs.push({ name: "pressure", skipped: `free memory stayed at ${h.free} MiB` });
      } else {
        // Someone else needs the card while we hold it: let go at once.
        const watch = () => {
          const gg = gameRunning();
          if (gg) return `a game started (${gg})`;
          const f = card().free;
          return f < 700 ? `free memory fell to ${f} MiB` : "";
        };
        const r = await runSpec(path.join(OUT, "pressure"), { GPU_PRESSURE_MIB: String(h.held) }, watch);
        if (r.stopped) {
          console.log(`gpu-check: pressure run STOPPED: ${r.stopped}`);
          summary.runs.push({ name: "pressure", skipped: r.stopped });
        } else {
          summary.pressure = "ran";
          summary.runs.push({ name: "pressure", pass: r.pass, heldMiB: h.held, freeMiB: h.free });
        }
      }
    } finally {
      await h.close();
    }
  }
}
if (summary.runs.some((r) => r.pass === false)) summary.status = "fail";
else if (unclean) summary.status = "unclean";
if (unclean) summary.why = unclean;
record(summary);
console.log(`gpu-check: ${summary.status.toUpperCase()} (pressure ${summary.pressure}) ${JSON.stringify(summary.runs)}${unclean ? ` — not a release pass: ${unclean}` : ""}`);
process.exit(summary.status === "pass" ? 0 : 1);
