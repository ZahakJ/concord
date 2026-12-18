// Presence options + custom-status helpers, shared by the self row and the
// status popover. `color` is a token, never a literal, and the one
// PresenceGlyph.svelte gives the same state: each mark is a SHAPE as well as a
// colour (disc, crescent, barred disc, ring) so the choice reads without
// colour vision.
export const PRESENCE_OPTIONS = [
  { id: "online", label: "Online", desc: "Around and up for a chat", color: "var(--presence-on)" },
  { id: "idle", label: "Idle", desc: "Away from the keyboard for a bit", color: "var(--warn)" },
  // DND is the one presence that changes this client's own behaviour: it
  // silences every ping, mentions included (see lib/notifs.js). Unread badges
  // still light — it's about noise, not about losing your place.
  { id: "dnd", label: "Do not disturb", desc: "Heads-down — nothing pings", color: "var(--danger)" },
  { id: "invisible", label: "Invisible", desc: "Appear offline to everyone else", color: "var(--text-faint)" },
];

// What each state draws: PresenceGlyph's shapes. Invisible looks offline.
export const presenceGlyph = (online, presence) =>
  online === null || online === undefined
    ? null
    : !online || presence === "invisible"
      ? "off"
      : presence === "idle"
        ? "idle"
        : presence === "dnd"
          ? "dnd"
          : "on";

// The presence dot on an avatar of `size` px: the disc about 30% of the width
// (6 to 16px), in the corner with its centre on a round avatar's rim, and the
// hole cut in the face around it, `gap` px clear of the disc. The hole is what
// makes the ring: it is the colour of whatever is behind the avatar, where a
// border painted in a guessed surface colour was wrong on every other ground.
// `cut.c` is the hole's centre measured in from the bottom-right corner on
// both axes, `cut.r` its radius. A mood badge (`moodSize`) takes the same
// corner, 1px outside it, with a 2px gap.
export function dotGeometry(size, moodSize = 0) {
  const dot = Math.min(16, Math.max(6, Math.round(size * 0.3)));
  const gap = size <= 24 ? 1.5 : size >= 64 ? 3 : 2;
  const cut = moodSize ? { c: moodSize / 2 - 1, r: moodSize / 2 + 2 } : { c: dot / 2, r: dot / 2 + gap };
  return { dot, gap, cut };
}

export const presenceLabel = (id) => PRESENCE_OPTIONS.find((p) => p.id === id)?.label || "Online";

// A custom status is stored as one string ("🎮 Gaming"). Split a leading emoji
// (plus its optional variation selector) off so the UI can render and edit the
// two parts separately.
export function splitStatus(s) {
  const m = /^(\p{Extended_Pictographic}\uFE0F?)\s*(.*)$/u.exec(s || "");
  return m ? { emoji: m[1], text: m[2] } : { emoji: "", text: (s || "").trim() };
}

export const joinStatus = (emoji, text) => [emoji, text].filter(Boolean).join(" ").trim();
