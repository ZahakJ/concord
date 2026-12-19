// offgrid.js — how Settings → Off-grid links describes a link and a stranded
// guild, each in one line.

// statusLine is a link row's second line: what is true right now.
export function statusLine(l) {
  if (l.error) return `Problem: ${l.error}`;
  if (l.status?.state === "no-hardware") return `Not found${l.status.detail ? ` — ${l.status.detail}` : ""}`;
  if (l.status?.state === "error") return `Not working — ${l.status.detail || "unknown error"}`;
  if (l.enabled && l.queued) return `${l.queued} waiting to be carried`;
  return l.caps?.range ? `Reach: ${l.caps.range}` : "";
}

// usable says whether the switch may be flipped on.
export function usable(l) {
  return l.enabled || l.status?.state === "available";
}

// strandedLine says what a stranded member means for one guild.
export function strandedLine(s) {
  const n = s.behind > 1 ? `${s.behind} commits` : "a commit";
  return `A member is ${n} behind and can read nothing newer until it reaches them`;
}
