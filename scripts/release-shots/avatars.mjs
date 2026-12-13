// Portraits for the release-shot cast, drawn here rather than taken from
// anyone: a painted head and shoulders on a soft ground, one per person,
// the same every run. Rasterised by ImageMagick (librsvg) to a small WebP
// data URI, which is what SetProfile takes as an avatar.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

// skin, hair, shirt, ground (two stops), hair style
const LOOKS = {
  maya: ["#8d5a3b", "#1b1210", "#2f6f73", ["#f3d9b8", "#e7b98f"], "curls"],
  tomas: ["#c68863", "#2b1d16", "#3b4a7a", ["#cfe0f2", "#9fbde0"], "short"],
  lina: ["#d9a77f", "#3a2418", "#a0463c", ["#f6e3d3", "#eac0a2"], "long"],
  jonas: ["#f0c9a8", "#c99a5b", "#47614a", ["#dfe8d5", "#b9cfa9"], "swept"],
  priya: ["#a8714f", "#120c0b", "#6b4a8a", ["#ece0f3", "#cdb6e2"], "bun"],
  ledger: null, // a bot: a mark, not a face
};

function hairPath(style, hair) {
  switch (style) {
    case "curls":
      return `<g fill="${hair}">${[
        [70, 70],
        [92, 56],
        [118, 50],
        [144, 56],
        [166, 70],
        [178, 94],
        [60, 94],
        [176, 118],
        [62, 118],
      ]
        .map(([x, y]) => `<circle cx="${x}" cy="${y}" r="24"/>`)
        .join("")}</g>`;
    case "short":
      return `<path fill="${hair}" d="M70 104c-6-40 22-62 52-62s56 18 50 60c-8-18-24-28-50-28s-42 10-52 30z"/>`;
    case "long":
      return `<path fill="${hair}" d="M64 112c-8-46 20-74 56-74s64 26 56 74l8 86h-34l-6-80c-8-14-16-20-24-22-10 4-18 10-26 22l-6 80H56z"/>`;
    case "swept":
      return `<path fill="${hair}" d="M68 100c-2-38 26-60 58-58 30 2 50 22 46 54-14-22-40-30-70-24-14 4-26 14-34 28z"/>`;
    case "bun":
      return `<g fill="${hair}"><circle cx="120" cy="34" r="20"/><path d="M68 108c-6-40 20-64 52-64s58 22 52 64c-10-22-28-34-52-34s-42 12-52 34z"/></g>`;
  }
  return "";
}

export function portraitSVG(key) {
  const look = LOOKS[key];
  if (!look) {
    // The bot: a ledger glyph on a calm ground.
    return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 240 240">
<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#3a7bd5"/><stop offset="1" stop-color="#1f4f99"/></linearGradient></defs>
<rect width="240" height="240" fill="url(#g)"/>
<rect x="70" y="58" width="100" height="124" rx="14" fill="#fff" opacity=".95"/>
<g stroke="#1f4f99" stroke-width="8" stroke-linecap="round"><path d="M92 92h56M92 118h56M92 144h34"/></g>
</svg>`;
  }
  const [skin, hair, shirt, [g1, g2], style] = look;
  const back = style === "long" ? hairPath("long", hair) : "";
  const front = style === "long" ? "" : hairPath(style, hair);
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 240 240">
<defs>
<linearGradient id="bg" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="${g1}"/><stop offset="1" stop-color="${g2}"/></linearGradient>
<radialGradient id="face" cx=".42" cy=".38" r=".7"><stop offset="0" stop-color="#fff" stop-opacity=".18"/><stop offset="1" stop-color="#000" stop-opacity=".10"/></radialGradient>
<linearGradient id="shirt" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="${shirt}"/><stop offset="1" stop-color="#000" stop-opacity=".25"/></linearGradient>
</defs>
<rect width="240" height="240" fill="url(#bg)"/>
${back}
<path d="M38 240c4-44 38-68 82-68s78 24 82 68z" fill="${shirt}"/>
<path d="M38 240c4-44 38-68 82-68s78 24 82 68z" fill="url(#shirt)" opacity=".35"/>
<path d="M104 150h32v28c0 8-32 8-32 0z" fill="${skin}"/>
<path d="M104 166c10 6 22 6 32 0v6c-10 6-22 6-32 0z" fill="#000" opacity=".12"/>
<ellipse cx="120" cy="112" rx="44" ry="52" fill="${skin}"/>
<ellipse cx="120" cy="112" rx="44" ry="52" fill="url(#face)"/>
<ellipse cx="76" cy="116" rx="7" ry="11" fill="${skin}"/><ellipse cx="164" cy="116" rx="7" ry="11" fill="${skin}"/>
<g fill="#231815"><ellipse cx="103" cy="114" rx="4.2" ry="5"/><ellipse cx="137" cy="114" rx="4.2" ry="5"/></g>
<g stroke="${hair}" stroke-width="3.4" stroke-linecap="round" opacity=".85"><path d="M94 101q9-5 18 0M128 101q9-5 18 0"/></g>
<path d="M120 118q-4 12 2 14" stroke="#000" stroke-opacity=".18" stroke-width="2.4" fill="none" stroke-linecap="round"/>
<path d="M107 138q13 9 26 0" stroke="#7a3b2e" stroke-width="3.2" fill="none" stroke-linecap="round"/>
<g fill="#e0716a" opacity=".16"><circle cx="96" cy="130" r="8"/><circle cx="144" cy="130" r="8"/></g>
${front}
</svg>`;
}

// A data:image/webp URI of the portrait, at most `size` px.
export function avatarURI(key, size = 192) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "concord-avatar-"));
  try {
    const svg = path.join(dir, "a.svg");
    const out = path.join(dir, "a.webp");
    fs.writeFileSync(svg, portraitSVG(key));
    execFileSync("magick", ["-background", "none", "-density", "192", svg, "-resize", `${size}x${size}`, "-quality", "82", out]);
    return `data:image/webp;base64,${fs.readFileSync(out).toString("base64")}`;
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}
