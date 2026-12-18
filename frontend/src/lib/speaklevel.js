// How loud each speaker is, drawn the same way everywhere a speaker is shown:
// the call tiles, the focused picture, the floating dock, the phone stage, the
// sidebar's voice list and your own card at the foot of the sidebar.
//
// Two halves. The first is an envelope follower, run per speaker at the voice
// mesh's sampling cadence (lib/voice.js): it rises with the voice in tens of
// milliseconds and falls away over a few hundred, so words light the ring
// without the ring flickering between syllables. A gate with hysteresis and a
// short hold decides who is "speaking" for the badges, the sidebar marks and
// the peek booleans; the intensity itself is the envelope in decibels, so a
// voice twice as loud does not look twice as bright, it looks as much louder
// as it sounds.
//
// The second half draws it. Elements bind to a speaker with speakLevel (a
// Svelte action) and get a CSS custom property, --lvl, from 0 to 1. One
// requestAnimationFrame loop eases each speaker's drawn value toward the last
// sample and writes the property straight onto the bound elements: no Svelte
// state changes per frame, and the stylesheets animate only opacity and
// transform from it. The loop runs only while somebody's value is above zero;
// a silent call costs no frames at all.

// Attack and release time constants of the follower, in milliseconds.
export const ATTACK_MS = 40;
export const RELEASE_MS = 320;
// The gate: opens above OPEN, closes once the envelope has stayed below CLOSE
// for HOLD_MS. The gap between the two thresholds is the hysteresis.
export const OPEN = 0.035;
export const CLOSE = 0.02;
export const HOLD_MS = 160;
// The decibel range the intensity spans: zero at the gate's closing level, so
// the drawn value reaches nothing exactly where the gate shuts, and full at
// a raised voice.
const FLOOR_DB = 20 * Math.log10(CLOSE);
const CEIL_DB = -12;

export function follower() {
  return { env: 0, open: false, below: 0 };
}

// follow advances one speaker's state by a sample of RMS level taken dt
// milliseconds after the previous one, and returns the state.
export function follow(st, rms, dt) {
  const tau = rms > st.env ? ATTACK_MS : RELEASE_MS;
  st.env += (rms - st.env) * (1 - Math.exp(-Math.max(0, dt) / tau));
  if (!st.open) {
    if (st.env > OPEN) {
      st.open = true;
      st.below = 0;
    }
  } else if (st.env < CLOSE) {
    st.below += dt;
    if (st.below >= HOLD_MS) st.open = false;
  } else st.below = 0;
  return st;
}

// intensity maps an envelope level to 0..1 on a decibel scale.
export function intensity(env) {
  if (!(env > 0)) return 0;
  const db = 20 * Math.log10(env);
  return Math.max(0, Math.min(1, (db - FLOOR_DB) / (CEIL_DB - FLOOR_DB)));
}

// ---- drawing ----

// How quickly the drawn value catches up with the sampled one: a little under
// a sampling period, so the steps between samples become a curve.
const DRAW_TAU_MS = 28;
const targets = new Map(); // key → latest intensity
const shown = new Map(); // key → value currently drawn
const nodes = new Map(); // key → Set of elements
let frame = 0;
let lastFrame = 0;

const raf = (fn) => (typeof requestAnimationFrame === "function" ? requestAnimationFrame(fn) : setTimeout(() => fn(performance.now()), 16));

function write(key, v) {
  const set = nodes.get(key);
  if (!set) return;
  const s = v.toFixed(3);
  for (const n of set) n.style.setProperty("--lvl", s);
}

function tick(now) {
  frame = 0;
  const dt = lastFrame ? Math.min(100, now - lastFrame) : 16;
  lastFrame = now;
  const k = 1 - Math.exp(-dt / DRAW_TAU_MS);
  let moving = false;
  for (const key of new Set([...targets.keys(), ...shown.keys()])) {
    const t = targets.get(key) || 0;
    const was = shown.get(key) || 0;
    let v = was + (t - was) * k;
    if (Math.abs(t - v) < 0.002) v = t;
    if (v === 0) shown.delete(key);
    else shown.set(key, v);
    if (v !== was) write(key, v);
    if (v !== t) moving = true;
  }
  if (moving) frame = raf(tick);
  else lastFrame = 0;
}

function kick() {
  if (!frame) frame = raf(tick);
}

// ANY is the loudest of everyone in the call: what a meter for the call as a
// whole follows (the phone's call pill).
export const ANY = "*";

// setLevels takes the latest intensity per speaker key ("self" or a peer id);
// a key left out is silent.
export function setLevels(next) {
  next = new Map(next);
  next.delete(ANY);
  let top = 0;
  for (const v of next.values()) top = Math.max(top, v);
  if (top > 0) next.set(ANY, top);
  for (const key of targets.keys()) if (!next.has(key)) targets.delete(key);
  for (const [key, v] of next) {
    if (v > 0) targets.set(key, v);
    else targets.delete(key);
  }
  kick();
}

// levelOf is the value currently drawn for a speaker (for tests and for
// elements bound after the fact).
export function levelOf(key) {
  return shown.get(key) || 0;
}

// What a face shows when it is marked speaking but no level is known for it:
// a room this device only peeks at, where the sharer sends who is talking but
// never the sound. A steady middle value, so the ring is drawn and still.
const UNKNOWN = "0.500";

// The action: use:speakLevel={key}. A falsy key binds nothing and holds the
// steady UNKNOWN value.
export function speakLevel(node, key) {
  let k = null;
  const bind = (nk) => {
    if (k) nodes.get(k)?.delete(node);
    k = nk || null;
    if (!k) {
      node.style.setProperty("--lvl", UNKNOWN);
      return;
    }
    if (!nodes.has(k)) nodes.set(k, new Set());
    nodes.get(k).add(node);
    node.style.setProperty("--lvl", levelOf(k).toFixed(3));
  };
  bind(key);
  return {
    update: bind,
    destroy() {
      if (k) {
        const set = nodes.get(k);
        set?.delete(node);
        if (set && !set.size) nodes.delete(k);
      }
    },
  };
}
