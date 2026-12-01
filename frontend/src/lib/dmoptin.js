// dmoptin.js — "Direct messages in Jayb", as the page sees it (DM-SLICE §6).
//
// The switch lives natively (ConcordDmPlugin): the page only asks. Turning it
// on runs a strong-biometric prompt the phone's unlock window cannot satisfy;
// script cannot turn it on without the owner's finger. Turning it off is
// immediate. Off the phone, or on an older shell, there is no switch.

function plugin() {
  return (typeof window !== "undefined" && window.Capacitor?.Plugins?.ConcordDm) || null;
}

const NONE = { supported: false, on: false, available: false, reads: 0, sends: 0, images: 0, refused: 0 };

// shape keeps only what the row shows, as numbers and booleans.
export function shape(r) {
  if (!r || typeof r !== "object") return { ...NONE };
  const n = (v) => (Number.isFinite(Number(v)) && Number(v) > 0 ? Math.floor(Number(v)) : 0);
  return {
    supported: true,
    on: r.on === true,
    available: r.available === true,
    reads: n(r.reads),
    sends: n(r.sends),
    images: n(r.images),
    refused: n(r.refused),
  };
}

export async function dmState() {
  const p = plugin();
  if (!p || typeof p.state !== "function") return { ...NONE };
  try {
    return shape(await p.state());
  } catch {
    return { ...NONE };
  }
}

// setDm asks for on (behind the prompt) or off. Resolves {code, state}.
export async function setDm(on) {
  const p = plugin();
  if (!p) return { code: "unavailable", state: { ...NONE } };
  try {
    const r = await (on ? p.enable() : p.disable());
    return { code: r?.code || "failed", state: shape(r) };
  } catch {
    return { code: "failed", state: await dmState() };
  }
}

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// countsLine is the small print beside the switch: what Jayb has done, and
// any second client Concord turned away.
export function countsLine(s) {
  if (!s || !s.supported) return "";
  const parts = [plural(s.reads, "read", "reads"), plural(s.sends, "send", "sends"), plural(s.images, "picture", "pictures")];
  let line = `So far: ${parts.join(", ")}.`;
  if (s.refused > 0) line += ` ${plural(s.refused, "second client", "second clients")} refused.`;
  return line;
}
