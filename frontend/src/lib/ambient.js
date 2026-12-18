// ambient.js — the near field of the window effects, on one canvas.
//
// The near field used to be one DOM element per speck, each with its own CSS
// animation. That is cheap for a dot the compositor can slide, and expensive
// for anything that turns over as it falls: leaves measured 2 ms of main-thread
// work a frame on a throttled phone, the whole budget, for twenty-four emoji.
// And an emoji leaf is a sticker, not a leaf.
//
// So every speck is now drawn on a canvas from a sprite rendered ONCE: a soft
// flake, a petal with its own shading, a veined leaf, a glowing ember or
// firefly, a rain drop. A frame is one clear and a couple of dozen drawImage
// calls with a transform each — no layout, no style, no per-speck element —
// and the sprite is drawn with a real 3D-looking turn (the x scale follows a
// cosine), which a CSS rotate cannot fake.
//
// Rules the engine holds, because the effect sits on top of everything:
//   • few specks (the descriptors in lib/themefx.js are 10–24), gentle speeds;
//   • DPR capped at 1.5 for the window, 2 for the tiny preview cards;
//   • ONE requestAnimationFrame loop for every field on the page (the window
//     and the Appearance previews), stopped entirely when nothing is visible;
//   • paused while the tab is hidden or the window is not focused;
//   • off, canvas cleared, under reduced motion (:root[data-motion]).
//
// Deterministic like the rest of fx: the same seed gives the same field.
import { rng } from "./fx.js";

const lerp = (a, b, t) => a + (b - a) * t;
const TAU = Math.PI * 2;

// ---- sprites ---------------------------------------------------------------
// Drawn once per (shape, colour, size) at device scale and reused by every
// speck. Colours arrive as CSS strings and may be var() references; they are
// resolved against the root before drawing, because a canvas cannot read a
// custom property.

function resolveColor(c, root) {
  const m = /^rgb\(var\((--[\w-]+)\)\)$/.exec(c) || /^var\((--[\w-]+)\)$/.exec(c);
  if (!m) return c;
  const v = getComputedStyle(root).getPropertyValue(m[1]).trim();
  if (!v) return "#ffffff";
  return /^\d/.test(v) ? `rgb(${v})` : v;
}

function rgba(color, a, ctx) {
  // Normalise any CSS colour through the context, then add alpha.
  ctx.fillStyle = "#000";
  ctx.fillStyle = color;
  const n = ctx.fillStyle; // "#rrggbb" or "rgba(...)"
  if (n.startsWith("#")) {
    const r = parseInt(n.slice(1, 3), 16);
    const g = parseInt(n.slice(3, 5), 16);
    const b = parseInt(n.slice(5, 7), 16);
    return `rgba(${r},${g},${b},${a})`;
  }
  return n.replace(/rgba?\(([^)]+)\)/, (_, p) => `rgba(${p.split(",").slice(0, 3).join(",")},${a})`);
}

function makeCanvas(w, h) {
  const c = typeof OffscreenCanvas !== "undefined" ? new OffscreenCanvas(w, h) : document.createElement("canvas");
  c.width = w;
  c.height = h;
  return c;
}

// Each painter draws into a box of side `s` (device px) centred at s/2.
const PAINT = {
  // A soft round flake: bright core, feathered edge.
  flake(g, s, col) {
    const r = s / 2;
    const grd = g.createRadialGradient(r, r, 0, r, r, r);
    grd.addColorStop(0, rgba(col, 1, g));
    grd.addColorStop(0.45, rgba(col, 0.85, g));
    grd.addColorStop(1, rgba(col, 0, g));
    g.fillStyle = grd;
    g.fillRect(0, 0, s, s);
  },
  // A glow: small core, wide halo. Embers and fireflies.
  glow(g, s, col) {
    const r = s / 2;
    const grd = g.createRadialGradient(r, r, 0, r, r, r);
    grd.addColorStop(0, rgba(col, 1, g));
    grd.addColorStop(0.1, rgba(col, 0.95, g));
    grd.addColorStop(0.28, rgba(col, 0.32, g));
    grd.addColorStop(0.6, rgba(col, 0.07, g));
    grd.addColorStop(1, rgba(col, 0, g));
    g.fillStyle = grd;
    g.fillRect(0, 0, s, s);
  },
  // A cherry petal: a rounded teardrop with a notch at the wide end, shaded
  // from a deeper base to a pale tip.
  petal(g, s, col) {
    const w = s * 0.62;
    const h = s * 0.9;
    g.translate(s / 2, s / 2);
    const grd = g.createLinearGradient(0, h / 2, 0, -h / 2);
    grd.addColorStop(0, rgba(col, 1, g));
    grd.addColorStop(1, "rgba(255,244,248,0.95)");
    g.fillStyle = grd;
    g.beginPath();
    g.moveTo(0, h / 2);
    g.bezierCurveTo(w / 2, h / 4, w / 2, -h / 2.4, w / 6, -h / 2);
    g.lineTo(0, -h / 2.6); // the notch
    g.lineTo(-w / 6, -h / 2);
    g.bezierCurveTo(-w / 2, -h / 2.4, -w / 2, h / 4, 0, h / 2);
    g.fill();
  },
  // A leaf: an almond with a pointed tip, a short stem and a midrib.
  leaf(g, s, col) {
    const w = s * 0.5;
    const h = s * 0.92;
    g.translate(s / 2, s / 2);
    g.fillStyle = col;
    g.beginPath();
    g.moveTo(0, -h / 2);
    g.bezierCurveTo(w / 1.4, -h / 4, w / 1.6, h / 4, 0, h / 2.6);
    g.bezierCurveTo(-w / 1.6, h / 4, -w / 1.4, -h / 4, 0, -h / 2);
    g.fill();
    g.strokeStyle = "rgba(60,25,5,0.45)";
    g.lineWidth = Math.max(1, s / 40);
    g.beginPath();
    g.moveTo(0, -h / 2.3);
    g.lineTo(0, h / 2);
    g.stroke();
  },
  // A rain drop: a thin vertical streak, brightest at its leading end.
  drop(g, s, col) {
    const grd = g.createLinearGradient(0, 0, 0, s);
    grd.addColorStop(0, rgba(col, 0, g));
    grd.addColorStop(1, rgba(col, 0.9, g));
    g.fillStyle = grd;
    const w = Math.max(1, s / 14);
    g.fillRect(s / 2 - w / 2, 0, w, s);
  },
};

const spriteCache = new Map();
function sprite(shape, color, px) {
  const s = Math.max(4, Math.ceil(px));
  const key = `${shape}|${color}|${s}`;
  let c = spriteCache.get(key);
  if (!c) {
    c = makeCanvas(s, s);
    const g = c.getContext("2d");
    PAINT[shape](g, s, color);
    spriteCache.set(key, c);
    if (spriteCache.size > 160) spriteCache.delete(spriteCache.keys().next().value);
  }
  return c;
}

// ---- fields ----------------------------------------------------------------

const fields = new Set();
let raf = 0;
let last = 0;
let paused = false;

function reduced() {
  return document.documentElement.dataset.motion === "reduced";
}

function shouldRun() {
  if (paused || document.hidden || reduced()) return false;
  for (const f of fields) if (f.live) return true;
  return false;
}

function loop(now) {
  raf = 0;
  if (!shouldRun()) return;
  // Clamp the step: coming back from a pause must not teleport every speck.
  const dt = Math.min(0.1, last ? (now - last) / 1000 : 1 / 60);
  last = now;
  for (const f of fields) if (f.live) f.frame(dt);
  raf = requestAnimationFrame(loop);
}

function kick() {
  if (!raf && shouldRun()) {
    last = 0;
    raf = requestAnimationFrame(loop);
  }
  if (!shouldRun()) for (const f of fields) if (reduced()) f.clear();
}

let wired = false;
function wire() {
  if (wired) return;
  wired = true;
  const sync = () => {
    paused = !document.hasFocus();
    kick();
  };
  document.addEventListener("visibilitychange", kick);
  window.addEventListener("blur", sync);
  window.addEventListener("focus", sync);
  // Reduced motion (and theme changes, which retint the ink) both land on the
  // root's attributes.
  new MutationObserver(() => {
    for (const f of fields) f.retint();
    kick();
  }).observe(document.documentElement, { attributes: true, attributeFilter: ["data-motion", "data-theme", "data-ground", "data-pack"] });
  paused = !document.hasFocus();
}

// startField paints `spec` (a lib/themefx.js particle descriptor) on `canvas`
// and returns a stop function. `mini` is a preview card: its own DPR cap, and
// the specks scaled by `scale`.
export function startField(canvas, spec, { seed = "", scale = 1, mini = false } = {}) {
  wire();
  const ctx = canvas.getContext("2d", { alpha: true });
  const root = document.documentElement;
  let dpr = 1;
  let W = 0;
  let H = 0;
  let colors = [];
  let parts = [];

  const r = rng(seed + spec.kind);
  const n = Math.max(3, Math.round(spec.n * (mini ? 0.45 : 1)));
  // A preview card is ~150px wide: specks at window scale x 0.3 are dust.
  scale = mini ? Math.max(scale, 0.6) : scale;

  function resize() {
    dpr = Math.min(window.devicePixelRatio || 1, mini ? 2 : 1.5);
    const box = canvas.getBoundingClientRect();
    W = Math.max(1, box.width);
    H = Math.max(1, box.height);
    canvas.width = Math.round(W * dpr);
    canvas.height = Math.round(H * dpr);
  }

  function retint() {
    colors = (spec.colors || ["#fff"]).map((c) => resolveColor(c, root));
    for (const p of parts) p.color = colors[p.ci % colors.length];
  }

  function spawn(p, initial) {
    // depth 0 far … 1 near: nearer specks are bigger, faster, more opaque.
    // One number driving all three is what reads as parallax.
    p.z = r();
    const [s0, s1] = spec.size;
    p.size = lerp(s0, s1, p.z) * scale;
    const [d0, d1] = spec.dur;
    p.speed = (H + 40) / lerp(d1, d0, p.z); // px/s across the field
    p.alpha = lerp(spec.opacity[0], spec.opacity[1], p.z);
    p.x = r() * W;
    p.phase = r() * TAU;
    p.sway = (spec.drift || 0) * scale * lerp(0.4, 1, r());
    p.swayRate = lerp(0.25, 0.6, r());
    p.rot = r() * TAU;
    p.spin = lerp(-1, 1, r()) * (spec.spin || 0);
    p.flip = r() * TAU;
    p.flipRate = lerp(0.6, 1.4, r()) * (spec.flip || 0);
    p.ci = Math.floor(r() * 1e6);
    p.color = colors[p.ci % colors.length];
    const span = H + p.size * 4;
    if (spec.kind === "rise") p.y = initial ? r() * span : H + p.size * 2;
    else if (spec.kind === "wander") p.y = r() * H;
    else p.y = initial ? r() * span - p.size * 2 : -p.size * 2;
  }

  function init() {
    resize();
    retint();
    parts = Array.from({ length: n }, () => ({}));
    for (const p of parts) spawn(p, true);
  }

  let t = 0;
  // 30 fps. These move a few pixels a second; the second half of a 60 Hz
  // frame rate buys nothing anyone can see and doubles the cost.
  const step = 1 / (spec.fps || 30);
  let acc = step;
  // Last frame's speck boxes, in device px. Clearing only those instead of
  // the whole canvas is most of the frame's cost where the canvas is
  // rasterised on the CPU: two dozen small rects instead of a window of
  // pixels.
  let dirty = [];
  let next = [];
  function frame(dtRaw) {
    acc += dtRaw;
    if (acc < step) return;
    const dt = Math.min(0.1, acc);
    acc = 0;
    t += dt;
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    for (let i = 0; i < dirty.length; i += 4) ctx.clearRect(dirty[i], dirty[i + 1], dirty[i + 2], dirty[i + 3]);
    next.length = 0;
    const shape = spec.shape || "flake";
    for (const p of parts) {
      if (spec.kind === "rise") p.y -= p.speed * dt;
      else if (spec.kind === "wander") {
        p.y += Math.sin(t * p.swayRate * 0.7 + p.phase * 2) * 8 * dt * scale;
      } else p.y += p.speed * dt;
      const sx = Math.sin(t * p.swayRate + p.phase) * p.sway;
      p.rot += p.spin * dt;
      const off = p.y > H + p.size * 3 || p.y < -p.size * 3;
      if (off && spec.kind !== "wander") {
        spawn(p, false);
        continue;
      }
      let a = p.alpha;
      if (spec.pulse) a *= 0.35 + 0.65 * (0.5 + 0.5 * Math.sin(t * p.swayRate * 2.2 + p.phase));
      // Fade in where a speck enters and out before it leaves, so nothing
      // pops into existence or vanishes at an edge.
      if (spec.kind !== "wander") {
        const from = spec.kind === "rise" ? H - p.y : p.y + p.size;
        const to = spec.kind === "rise" ? p.y : H - p.y;
        a *= Math.max(0, Math.min(1, from / (H * 0.08), to / (H * 0.18)));
      }
      if (a <= 0.01) continue;
      const img = sprite(shape, p.color, p.size * dpr * (shape === "glow" ? 5 : 1));
      const d = img.width / dpr;
      const fx = p.flipRate ? Math.cos(t * p.flipRate + p.flip) : 1;
      const c = Math.cos(p.rot);
      const s = Math.sin(p.rot);
      ctx.globalAlpha = a;
      // translate · rotate · scale(fx, 1), at device scale.
      ctx.setTransform(c * fx * dpr, s * fx * dpr, -s * dpr, c * dpr, (p.x + sx) * dpr, p.y * dpr);
      ctx.drawImage(img, -d / 2, -d / 2, d, d);
      const rad = Math.ceil(d * 0.72 * dpr) + 2;
      next.push((p.x + sx) * dpr - rad, p.y * dpr - rad, rad * 2, rad * 2);
    }
    ctx.globalAlpha = 1;
    [dirty, next] = [next, dirty];
  }

  function clear() {
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    dirty.length = 0;
  }

  const field = { frame, retint, clear, live: !mini };
  init();
  // A preview card holds still until pointed at, like every other preview in
  // Appearance: one still frame now, motion only under the pointer or focus.
  let host = null;
  const wake = () => ((field.live = true), kick());
  const sleep = () => (field.live = false);
  if (mini) {
    if (!reduced()) {
      acc = step;
      frame(0);
    }
    host = canvas.closest("button") || canvas.parentElement;
    host?.addEventListener("pointerenter", wake);
    host?.addEventListener("pointerleave", sleep);
    host?.addEventListener("focusin", wake);
    host?.addEventListener("focusout", sleep);
  }

  const ro = new ResizeObserver(() => {
    const oldW = W;
    const oldH = H;
    resize();
    // Keep the field spread over the new size rather than re-seeding it.
    for (const p of parts) {
      p.x = (p.x / oldW) * W;
      p.y = (p.y / oldH) * H;
    }
    // Resizing a canvas wipes it: put the still frame back.
    dirty.length = 0;
    if (!reduced()) {
      acc = step;
      frame(0);
    }
  });
  ro.observe(canvas);

  fields.add(field);
  kick();
  return () => {
    fields.delete(field);
    ro.disconnect();
    host?.removeEventListener("pointerenter", wake);
    host?.removeEventListener("pointerleave", sleep);
    host?.removeEventListener("focusin", wake);
    host?.removeEventListener("focusout", sleep);
    clear();
  };
}

// For tests: is the shared loop running?
export function ambientRunning() {
  return !!raf;
}
