// brandmark.js — the Concord mark, the one source for every place it appears.
//
// The app's screens draw it through Mark.svelte; the boot screen and the
// favicon in index.html are filled in from here at build time (vite.config.js);
// scripts/brand-assets.mjs writes it into public/favicon.svg, the PWA and
// desktop icons, the Android launcher and splash drawables and the site's
// pages, and brandmark.test.mjs fails while any of them has drifted. To wear
// another mark everywhere, change MARK below and run `npm run build` (which
// runs the generator) once.

// The jet, front view, in a 64-unit box. The cockpit panes are evenodd holes.
export const JET =
  "M32 6C31.1 6 30.6 6.7 30.6 8.2L30.2 17C27.3 17.8 25.2 20.5 25.2 23.8L25.2 27.6L4.6 41.6C3.4 42.4 4.1 44.3 5.5 44L24 40.7C24.7 41.9 25.8 42.8 27.1 43.3L26.2 50.6C26.1 51.6 26.9 52.2 27.7 51.7L30.3 45.9L31 55.2C31 56 31.4 56.4 32 56.4C32.6 56.4 33 56 33 55.2L33.7 45.9L36.3 51.7C37.1 52.2 37.9 51.6 37.8 50.6L36.9 43.3C38.2 42.8 39.3 41.9 40 40.7L58.5 44C59.9 44.3 60.6 42.4 59.4 41.6L38.8 27.6L38.8 23.8C38.8 20.5 36.7 17.8 33.8 17L33.4 8.2C33.4 6.7 32.9 6 32 6ZM28.4 22.3L31 22.3L31 27.2L27.4 27.2L27.4 24.3C27.4 23.3 27.7 22.3 28.4 22.3ZM33 22.3L35.6 22.3C36.3 22.3 36.6 23.3 36.6 24.3L36.6 27.2L33 27.2Z";

// The marks Concord has worn. `ink` is the jet's fill, one colour or the
// stops of a diagonal gradient; `edge` draws the tile's rim in the ink.
export const MARKS = {
  // The lock and first-run screen's: the jet in the aurora's light on a
  // near-black tile.
  aurora: { tile: "#0f1518", ink: ["#3fe0cc", "#5aaef0", "#a58cff"], edge: true },
  // The old favicon and boot screen's: a white jet on a dark tile.
  white: { tile: "#16181c", ink: ["#ffffff"], edge: false },
  // The old welcome screen's: a dark jet on a teal-tinted tile.
  tinted: { tile: "#9fdcd2", ink: ["#0f1518"], edge: false },
};

// THE switch: which of MARKS is Concord's mark everywhere.
export const MARK = "aurora";

export const mark = () => MARKS[MARK];

// Where the jet sits on the tile, in the 64-unit box.
export const JET_TRANSFORM = "translate(6.4 6.6) scale(0.8)";

// markSVG is the mark as an SVG string: the tile and the jet, or the jet
// alone (tile: false), at `size` pixels (omitted: it fills its box). `id`
// names the gradient; two marks on one page need two ids.
export function markSVG({ size = 0, id = "concord-mark", tile = true, xmlns = false, attrs = "" } = {}) {
  const m = mark();
  const grad = m.ink.length > 1;
  const fill = grad ? `url(#${id})` : m.ink[0];
  const dims = size ? ` width="${size}" height="${size}"` : "";
  const ns = xmlns ? ` xmlns="http://www.w3.org/2000/svg"` : "";
  const defs = grad
    ? `<defs><linearGradient id="${id}" x1="0" y1="0" x2="1" y2="1">${m.ink
        .map((c, i) => `<stop offset="${+(i / (m.ink.length - 1)).toFixed(2)}" stop-color="${c}"/>`)
        .join("")}</linearGradient></defs>`
    : "";
  const ground = tile
    ? `<rect x="1" y="1" width="62" height="62" rx="17" fill="${m.tile}"/>` +
      (m.edge ? `<rect x="1.5" y="1.5" width="61" height="61" rx="16.5" fill="none" stroke="${fill}" stroke-opacity="0.55"/>` : "")
    : "";
  return (
    `<svg${ns} viewBox="0 0 64 64"${dims}${attrs ? " " + attrs : ""}>` +
    defs +
    ground +
    `<path fill="${fill}" fill-rule="evenodd" transform="${JET_TRANSFORM}" d="${JET}"/>` +
    `</svg>`
  );
}
