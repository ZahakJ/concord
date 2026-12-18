// burst.js — one-shot celebration effects. The FX engine (lib/fx.js) can only
// LOOP: every keyframe it drives is infinite, which decorates but never
// celebrates. This module is the other half: a particle layer that plays once
// at a moment that earned it — your reaction landing, a poll crowning its
// winner, a message sent with /hearts — and removes itself. Same determinism
// rules as fx.js where it matters: a message effect seeded by the message id
// renders the identical field on every peer's screen.
//
// Primitives, all transform/opacity-only (the codebase's own GPU rule):
//   radialBurst(x, y, opts)    — a small ring of glyphs flying out of a point
//   confettiBurst(opts)        — a fall, once, over the screen; with `from`, a
//                                pop out of that point first
//   heartsBurst(from, seed)    — hearts rising out of a point across the screen
//   fireworksBurst(from, seed) — rockets launched from a point
// All bail entirely under reduced motion (the OS setting or Appearance ›
// Motion, see lib/motion.js), and a global cap keeps a spammed channel from
// stacking layers into a fan-spinner.
//
// ONE OVERLAY. Every effect is a layer inside a single fixed, full-viewport,
// click-through root on <body>. Message effects used to be painted inside the
// message row, and the row's clip (which kept a burst from growing the feed's
// scroll box) chopped every heart and spark off at the row's edges. A fixed
// root with its own `contain: strict` gets both: the effect reaches the whole
// screen, and nothing in the page lays out or scrolls because of it.
//
// PHONES. Every particle is created up front with its own delay, then left to
// the compositor: no timers that add nodes mid-show, no layout reads while it
// runs (the origin is measured once, by the caller, before it starts), and the
// layer is removed by one timer when the last keyframe is done.

import { rng } from "./fx.js";
import { uiZoom, viewport } from "./place.js";
import { reducedMotion } from "./motion.js";

const lerp = (a, b, t) => a + (b - a) * t;

const reduced = reducedMotion;

// At most this many burst layers alive at once; extra requests are dropped
// (not queued — a celebration that plays late celebrates the wrong thing).
const MAX_LIVE = 3;
// And at most this many particles in any one of them.
export const MAX_PARTICLES = 90;
let live = 0;

// The shared root, made on first use and kept: an empty fixed box costs
// nothing, and re-creating it per effect would be a style recalc each time.
let root = null;
function overlay() {
  if (root?.isConnected) return root;
  root = document.createElement("div");
  root.className = "fx-once-root";
  root.setAttribute("aria-hidden", "true");
  document.body.appendChild(root);
  return root;
}

function mountLayer(ttlMs, style = "") {
  const el = document.createElement("div");
  el.className = "fx-once";
  if (style) el.style.cssText = style;
  overlay().appendChild(el);
  live++;
  setTimeout(() => {
    el.remove();
    live--;
  }, ttlMs);
  return el;
}

// A layer that refuses particles past the cap, so no recipe can grow an
// effect past it whatever it asks for.
function adder(el) {
  let n = 0;
  return (cls, g, css) => {
    if (n >= MAX_PARTICLES) return null;
    n++;
    const p = document.createElement("span");
    p.className = `fxo ${cls}`;
    if (g) p.dataset.g = g;
    p.style.cssText = css;
    el.appendChild(p);
    return p;
  };
}

// A point in visual pixels (from a measured rect) to the layout pixels the
// layer is drawn in — see lib/place.js. A missing point falls back to the
// bottom middle, where the newest message is.
function originOf(from, vp, z = uiZoom()) {
  const x = Number.isFinite(from?.x) ? from.x / z : vp.w / 2;
  const y = Number.isFinite(from?.y) ? from.y / z : vp.h * 0.8;
  return { x: Math.max(0, Math.min(vp.w, x)), y: Math.max(0, Math.min(vp.h, y)) };
}

// A ring of glyphs bursting out of a viewport point — the reaction payoff.
// Small and brief, so it keeps full opacity.
export function radialBurst(x, y, opts = {}) {
  if (reduced() || live >= MAX_LIVE) return;
  const z = uiZoom();
  x /= z;
  y /= z;
  const {
    glyphs = ["✦"],
    colors = ["var(--accent)"],
    n = 8,
    dist = [26, 58],
    size = [10, 15],
    dur = [0.5, 0.85],
    seed = `${Date.now()}`,
  } = opts;
  const r = rng(seed);
  const add = adder(mountLayer(Math.ceil(dur[1] * 1000) + 60, "opacity:1"));
  for (let i = 0; i < n; i++) {
    // Evenly spread angles with a jittered radius read as a burst; fully
    // random angles read as a glitch.
    const a = (i / n) * Math.PI * 2 + r() * 0.6;
    const d = lerp(dist[0], dist[1], r());
    add(
      "fxo-radial",
      glyphs[Math.floor(r() * glyphs.length)],
      `left:${x}px;top:${y}px;` +
        `--tx:${Math.round(Math.cos(a) * d)}px;--ty:${Math.round(Math.sin(a) * d)}px;` +
        `--sz:${lerp(size[0], size[1], r()).toFixed(1)}px;` +
        `--du:${lerp(dur[0], dur[1], r()).toFixed(2)}s;` +
        `--c:${colors[Math.floor(r() * colors.length)]};` +
        `--rot:${Math.round(lerp(-260, 260, r()))}deg`,
    );
  }
}

// Confetti falling once over the screen. Seed it with something shared (a
// message id) when every peer should see the same sky. With `from`, the pieces
// pop up out of that point first and fall from where they got to: the
// celebration visibly comes out of the message that earned it.
export function confettiBurst(opts = {}) {
  if (reduced() || live >= MAX_LIVE) return;
  const {
    glyphs = ["▰", "▮", "●", "◆"],
    colors = ["#f43f5e", "#f59e0b", "#22c55e", "#3b82f6", "#a855f7", "#14a394"],
    n = 26,
    size = [6, 11],
    dur = [1.7, 2.8],
    drift = 90,
    seed = `${Date.now()}`,
    from = null,
  } = opts;
  const r = rng(seed);
  const vp = viewport();
  const add = adder(mountLayer(Math.ceil(dur[1] * 1000) + 600));
  const pick = (list) => list[Math.floor(r() * list.length)];
  if (!from) {
    for (let i = 0; i < n; i++)
      add(
        "fxo-fall",
        pick(glyphs),
        `left:${(r() * 100).toFixed(1)}%;` +
          `--dx:${Math.round(lerp(-drift, drift, r()))}px;` +
          `--sz:${lerp(size[0], size[1], r()).toFixed(1)}px;` +
          `--du:${lerp(dur[0], dur[1], r()).toFixed(2)}s;` +
          `--d:${(r() * 0.5).toFixed(2)}s;` +
          `--c:${pick(colors)};` +
          `--rot:${Math.round(lerp(-540, 540, r()))}deg`,
      );
    return;
  }
  const o = originOf(from, vp);
  // The pop: up and out in a fan, at most 45% of the screen high and wide.
  const reachX = vp.w * 0.45;
  const reachY = Math.max(80, Math.min(o.y - 24, vp.h * 0.45));
  for (let i = 0; i < n; i++) {
    const bx = lerp(-reachX, reachX, r());
    const by = -lerp(0.35, 1, r()) * reachY;
    // The fall: from the top of the pop to past the bottom of the screen.
    const fall = vp.h - (o.y + by) + 40;
    add(
      "fxo-pop",
      pick(glyphs),
      `left:${o.x}px;top:${o.y}px;` +
        `--bx:${Math.round(bx)}px;--by:${Math.round(by)}px;` +
        `--dx:${Math.round(bx + lerp(-drift, drift, r()) * 0.6)}px;--dy:${Math.round(by + fall)}px;` +
        `--sz:${lerp(size[0], size[1], r()).toFixed(1)}px;` +
        `--du:${lerp(dur[0], dur[1], r()).toFixed(2)}s;` +
        `--d:${(r() * 0.15).toFixed(2)}s;` +
        `--c:${pick(colors)};` +
        `--rot:${Math.round(lerp(-540, 540, r()))}deg`,
    );
  }
}

// Hearts: a loose stream rising out of the emoji, swaying wider as it climbs
// and fading before the top. Rising, not falling: a heart that drops reads as
// a heart that broke.
export function heartsBurst(from, seed = `${Date.now()}`) {
  if (reduced() || live >= MAX_LIVE) return;
  const r = rng(seed);
  const vp = viewport();
  const o = originOf(from, vp);
  const colors = ["#f43f5e", "#fb7185", "#f0abfc", "#e11d48"];
  const add = adder(mountLayer(4400));
  const climb = Math.max(160, o.y * 0.92);
  const sway = Math.min(vp.w * 0.42, 220);
  for (let i = 0; i < 18; i++) {
    add(
      "fxo-rise",
      r() < 0.6 ? "❤" : "♥",
      `left:${(o.x + lerp(-14, 14, r())).toFixed(1)}px;top:${o.y}px;` +
        `--dx:${Math.round(lerp(-sway, sway, r()))}px;--dy:${Math.round(-climb * lerp(0.45, 1, r()))}px;` +
        `--sz:${lerp(13, 24, r()).toFixed(1)}px;` +
        `--du:${lerp(2.2, 3.4, r()).toFixed(2)}s;` +
        `--d:${(r() * 0.8).toFixed(2)}s;` +
        `--c:${colors[Math.floor(r() * colors.length)]};` +
        `--rot:${Math.round(lerp(-30, 30, r()))}deg`,
    );
  }
}

// Fireworks: rockets climb out of the emoji to shells spread across the
// screen above it, each a white core flash and a colored ring that droops
// under gravity, then a two-shell finale. One layer (a show is one
// celebration, not six against the cap), every piece scheduled up front by
// animation-delay, and the timeline tops out ~3.8s.
export function fireworksBurst(from, seed = `${Date.now()}`) {
  if (reduced() || live >= MAX_LIVE) return;
  const r = rng(seed);
  const vp = viewport();
  const o = originOf(from, vp);
  const colors = ["#f43f5e", "#f59e0b", "#22c55e", "#3b82f6", "#a855f7", "#22d3ee"];
  const add = adder(mountLayer(4200));
  // Shell size follows the screen: a phone gets the same show at its scale.
  const k = Math.max(0.6, Math.min(1, vp.w / 900));

  const shell = (t0, x, y, c, big) => {
    for (let i = 0; i < 3; i++) {
      const a = (i / 3) * Math.PI * 2 + r();
      const d = lerp(14, 30, r()) * (big ? 1.5 : 1) * k;
      add(
        "fxo-glow fxo-radial",
        "✦",
        `left:${x}px;top:${y}px;--tx:${Math.round(Math.cos(a) * d)}px;--ty:${Math.round(Math.sin(a) * d)}px;` +
          `--sz:${(lerp(9, 13, r()) * k).toFixed(1)}px;--du:0.45s;--d:${t0.toFixed(2)}s;--c:#fff;--rot:0deg`,
      );
    }
    const n = big ? 16 : 12;
    for (let i = 0; i < n; i++) {
      const a = (i / n) * Math.PI * 2 + r() * 0.4;
      const d = lerp(55, 120, r()) * (big ? 1.35 : 1) * k;
      add(
        "fxo-glow fxo-shell",
        r() < 0.3 ? "✧" : "●",
        `left:${x}px;top:${y}px;--tx:${Math.round(Math.cos(a) * d)}px;--ty:${Math.round(Math.sin(a) * d)}px;` +
          `--sz:${(lerp(7, 12, r()) * k).toFixed(1)}px;--du:${lerp(1.1, 1.6, r()).toFixed(2)}s;--d:${t0.toFixed(2)}s;` +
          `--c:${c};--rot:${Math.round(lerp(-180, 180, r()))}deg`,
      );
    }
  };

  // Apexes sit above the emoji (for an emoji near the top of the screen, in
  // the band below the header), spread across the width in three lanes.
  const top = vp.h * 0.12;
  const low = Math.max(top + 40, Math.min(o.y - 90, vp.h * 0.5));
  const shoot = (t0, big, lane) => {
    const x = vp.w * (big ? lerp(0.35, 0.65, r()) : lerp(0.12 + lane * 0.26, 0.36 + lane * 0.26, r()));
    const y = lerp(top, low, r());
    const c = colors[Math.floor(r() * colors.length)];
    const rise = lerp(0.5, 0.7, r());
    const dx = x - o.x;
    const dy = y - o.y;
    add(
      "fxo-glow fxo-shot",
      "",
      `left:${o.x}px;top:${o.y}px;--rx:${Math.round(dx)}px;--ry:${Math.round(dy)}px;` +
        `--tilt:${Math.round((Math.atan2(dx, -dy) * 180) / Math.PI)}deg;--du:${rise.toFixed(2)}s;--d:${t0.toFixed(2)}s;--c:${c}`,
    );
    shell(t0 + rise, x, y, c, big);
  };

  for (let i = 0; i < 3; i++) shoot(i * 0.45 + r() * 0.12, false, i);
  // The finale: two big shells nearly together, center stage.
  shoot(1.75, true, 1);
  shoot(1.9, true, 1);
}
