// speakring.js — the speaking ring's look, chosen on this device (Settings ›
// Voice & video › Speaking ring). Two prefs: speakColor, "" for the presence
// green or a #rrggbb, and speakStyle, one of SPEAK_STYLES. applyAppearance
// stamps them on <html> as --speak-pick and data-speak-style; every ring
// (app.css .speak-ring, the call tiles, the peek cards) reads those.
// Prefs are written by this device and read back from page storage, so each
// is taken only in its one valid shape, and anything else is the default.

export const SPEAK_COLORS = [
  { name: "Presence green", color: "" },
  { name: "Sky", color: "#38b2e8" },
  { name: "Iris", color: "#7a6ff0" },
  { name: "Orchid", color: "#d65ccf" },
  { name: "Coral", color: "#e5566f" },
  { name: "Amber", color: "#e9a43b" },
];

export const SPEAK_STYLES = [
  {
    id: "glow",
    label: "Glow",
    sub: "A ring, and a glow that swells with the voice.",
  },
  { id: "solid", label: "Solid", sub: "Just the ring: no glow." },
  {
    id: "pulse",
    label: "Pulse",
    sub: "The ring holds steady and its glow beats while they talk.",
  },
];

const HEX = /^#[0-9a-f]{6}$/;

export function speakColorOf(v) {
  const s = typeof v === "string" ? v.trim().toLowerCase() : "";
  return HEX.test(s) ? s : "";
}

export function speakStyleOf(v) {
  return SPEAK_STYLES.some((s) => s.id === v) ? v : "glow";
}

// applySpeakRing stamps the two on an element (the document root).
export function applySpeakRing(el, prefs) {
  const c = speakColorOf(prefs?.speakColor);
  if (c) el.style.setProperty("--speak-pick", c);
  else el.style.removeProperty("--speak-pick");
  el.dataset.speakStyle = speakStyleOf(prefs?.speakStyle);
}
