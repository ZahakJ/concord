// themefx.js — the catalogue of stackable visual effects.
//
// An effect is a SEPARATE axis from the theme pack: it composes with whichever
// pack is active rather than belonging to one, so "Gruvbox with snow" and
// "Paper with scanlines" are both reachable. The pref is one string id in
// S.prefs.themeFx ("" = none), device-local like every other appearance pref.
//
// Each effect is built from up to two things, and most use both:
//
//   sheets    — how many tiled-gradient layers app.css paints for it. Cheap
//               and dense: one composited texture the GPU slides, however many
//               specks are drawn on it. But every speck on a sheet moves at
//               one speed, and the tile repeats, so a sheet on its own reads
//               as a moving wallpaper.
//   particle  — a descriptor for the shared engine (lib/fx.js), which gives
//               every speck its OWN size, speed, drift and starting phase.
//               Irregular, but one element each, so it stays sparse.
//
// Sheets behind, particles in front, is the answer to both problems: the
// far field is dense and free, the near field is where the eye looks and
// nothing in it is on a grid or in step. Games have done parallax weather this
// way for thirty years.
//
// Nothing here is fetched. Every speck is a gradient or a glyph the browser
// already has; there is no image, no sprite sheet and no animation library
// anywhere in the feature.

// Particle colours defer to --fx-ink, the same token the sheets use, so a near
// flake is the same colour as the far ones on both dark and light grounds. The
// engine writes this straight into `--c`, and custom properties substitute
// lazily, so it resolves against whatever ground is active.
const INK = "rgb(var(--fx-ink))";

// The near field has two renderers, chosen per effect by what it has to do.
//
//   css     one element per speck, each sliding on its own composited CSS
//           animation (lib/fx.js + FxLayer.svelte). For a dot that only
//           translates this is nearly free on the main thread — snow, rain
//           and embers measured 0.3 ms a frame — so dots stay here.
//   canvas  sprites drawn on one canvas at 30 fps (lib/ambient.js). For a
//           shape that turns over as it falls, CSS cannot composite the turn
//           and the emoji leaves it replaced cost 2 ms a frame on a throttled
//           phone; the canvas draws a shaded petal or a veined leaf with a
//           real 3D-looking flip for well under half of that.
//
// Canvas descriptors:
//   kind     fall | rise | wander
//   shape    the sprite: flake, drop, glow, leaf, petal
//   n        specks on a desktop window (a preview card draws fewer)
//   size     px range, far → near (depth also sets speed and opacity)
//   dur      seconds to cross the window, slowest → fastest
//   drift    px of sideways sway
//   spin     radians a second a speck turns
//   flip     how fast it turns over, the narrowing of a petal seen edge-on
//   pulse    alpha breathes
// Low density and slow on purpose: these sit over text.
const PARTICLE = {
  snow: { engine: "css", kind: "fall", n: 14, colors: [INK], size: [2.5, 5], dur: [11, 22], opacity: [0.35, 0.8], drift: 70, glow: 0 },
  // "rain" is a css-engine kind: it draws the speck as an elongated drop.
  rain: { engine: "css", kind: "rain", n: 12, colors: [INK], size: [4, 9], dur: [1, 1.9], opacity: [0.25, 0.5], drift: 22, glow: 0 },
  embers: {
    engine: "css",
    kind: "rise",
    n: 12,
    // The one field that can't be --fx-ink: a grey ember is not an ember. It
    // gets its own trio of tokens, flipped for the daylight packs (app.css,
    // --fx-ember-*).
    colors: ["var(--fx-ember-mid)", "var(--fx-ember-low)", "var(--fx-ember-hot)"],
    size: [1.5, 3.5],
    dur: [8, 17],
    opacity: [0.4, 0.85],
    drift: 60,
    glow: 0,
  },
  leaves: {
    engine: "canvas",
    kind: "fall",
    shape: "leaf",
    n: 12,
    colors: ["#c2410c", "#d97706", "#b45309", "#a16207"],
    size: [18, 30],
    dur: [13, 23],
    opacity: [0.6, 0.9],
    drift: 60,
    spin: 0.8,
    flip: 1.1,
  },
  petals: {
    engine: "canvas",
    kind: "fall",
    shape: "petal",
    n: 14,
    colors: ["#f2a3be", "#f6b9cf", "#e98bae"],
    size: [14, 22],
    dur: [14, 25],
    opacity: [0.65, 0.95],
    drift: 48,
    spin: 0.5,
    flip: 1.5,
  },
  fireflies: {
    engine: "canvas",
    kind: "wander",
    shape: "glow",
    n: 12,
    colors: ["var(--fx-firefly)"],
    size: [3.5, 5.5],
    dur: [20, 30],
    opacity: [0.6, 1],
    drift: 34,
    pulse: true,
  },
};

// Each one is a different KIND of motion — falling, sheeting, twinkling,
// rising, rolling, tumbling, fluttering, wandering — so no two read as the
// same idea in a different colour. `group` is how the Appearance picker sorts
// them. Picking an effect never changes your pack, and the reverse.
//
// Seasonal is not an effect of its own: it is one of the others, chosen by
// this device's clock (resolveFx).
export const THEME_FX = [
  { id: "", label: "None", note: "No overlay", sheets: 0, group: "" },
  { id: "seasonal", label: "Seasonal", note: "Snow, petals or leaves, by month", sheets: 0, group: "" },
  { id: "snow", label: "Snow", note: "Drifting flakes", sheets: 3, particle: PARTICLE.snow, group: "Weather" },
  { id: "rain", label: "Rain", note: "A soft, steady fall", sheets: 3, particle: PARTICLE.rain, group: "Weather" },
  { id: "stars", label: "Starfield", note: "Slow, faint, twinkling", sheets: 3, group: "Weather" },
  // No sheets: a tiled gradient has no per-speck turn, and a petal or a leaf
  // that does not turn over is confetti.
  { id: "petals", label: "Petals", note: "Cherry blossom, fluttering", sheets: 0, particle: PARTICLE.petals, group: "Nature" },
  { id: "leaves", label: "Leaves", note: "Tumbling, autumn", sheets: 0, particle: PARTICLE.leaves, group: "Nature" },
  { id: "fireflies", label: "Fireflies", note: "A few, glowing, wandering", sheets: 0, particle: PARTICLE.fireflies, group: "Nature" },
  { id: "embers", label: "Embers", note: "Warm motes rising", sheets: 3, particle: PARTICLE.embers, group: "Nature" },
  { id: "crt", label: "CRT", note: "Scanlines, roll, flicker", sheets: 2, group: "Screen" },
];

const BY_ID = new Map(THEME_FX.map((f) => [f.id, f]));

// A pref saved by a newer build (or hand-edited) must not paint an unstyled
// layer, so anything unrecognised reads as off.
export function validFx(id) {
  return BY_ID.has(id) ? id : "";
}

// What Seasonal is this month, by this device's clock. The same months the
// rail drift used: snow in December and January, petals in March and April,
// leaves in October and November, and nothing in between.
export function seasonFx(date = new Date()) {
  const m = date.getMonth();
  if (m === 11 || m === 0) return "snow";
  if (m === 2 || m === 3) return "petals";
  if (m === 9 || m === 10) return "leaves";
  return "";
}

// The effect actually drawn for a pref: Seasonal resolved, the rest as is.
export function resolveFx(id, date = new Date()) {
  const v = validFx(id);
  return v === "seasonal" ? seasonFx(date) : v;
}

// The spec for a pref or an already-resolved id.
export function fxSpec(id) {
  return BY_ID.get(resolveFx(id)) || BY_ID.get("");
}
