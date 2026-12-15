// What the page tells the local call log (internal/calllog) about a call:
// states, candidate TYPES and whether an address is private or public, the
// relay, failures and timings. Never an address, an SDP or a credential: the
// page sends classes, and the core drops whatever its allowlist does not know.
// Plain functions, no Svelte, so the tests can drive them.

// netClass is what kind of address a candidate has, never the address.
export function netClass(address, type) {
  if (type === "relay") return "relay";
  if (!address) return "unknown";
  if (address.endsWith(".local")) return "mdns";
  const a = address.replace(/^\[|\]$/g, "").toLowerCase();
  if (a === "::1" || /^127\./.test(a)) return "loopback";
  if (/^10\./.test(a) || /^192\.168\./.test(a) || /^172\.(1[6-9]|2\d|3[01])\./.test(a) || /^169\.254\./.test(a) || /^100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\./.test(a)) return "private";
  if (/^f[cd]/.test(a) || /^fe80:/.test(a)) return "private";
  if (/^[\d.]+$/.test(a) || a.includes(":")) return "public";
  return "unknown";
}

// candidateFields describes an RTCIceCandidate (or a stats candidate) for the
// log: its type, protocol and the class of its address.
export function candidateFields(c) {
  if (!c) return {};
  const type = c.type || c.candidateType;
  return { cand: type, proto: c.protocol, net: netClass(c.address, type) };
}

// selectedPair describes the pair ICE settled on, from getStats.
export async function selectedPair(pc) {
  try {
    const st = await pc.getStats();
    let out = null;
    st.forEach((r) => {
      if (out || r.type !== "transport" || !r.selectedCandidatePairId) return;
      const p = st.get(r.selectedCandidatePairId);
      const l = st.get(p?.localCandidateId);
      const rc = st.get(p?.remoteCandidateId);
      if (!l || !rc) return;
      out = {
        local: l.candidateType,
        remote: rc.candidateType,
        proto: l.protocol,
        relayVia: l.relayProtocol,
        localNet: netClass(l.address, l.candidateType),
        farNet: netClass(rc.address, rc.candidateType),
      };
    });
    return out;
  } catch {
    return null;
  }
}

// errToken turns an error's name into a log token ("InvalidStateError" →
// "invalid-state-error").
export function errToken(err) {
  const name = String(err?.name || "error");
  return (
    name
      .replace(/([a-z])([A-Z])/g, "$1-$2")
      .toLowerCase()
      .replace(/[^a-z0-9-]/g, "")
      .slice(0, 32) || "error"
  );
}

// throttled wraps send so a storm of events (a flapping connection) costs at
// most `burst` calls per second. Candidates are counted apart from the rest:
// one connection gathers seventeen or more in its first half second, and
// sharing one budget, they used up the second in which the same connection
// went checking, connected and complete. A real log (2026-12-15) held four
// connections and not one state change of any of them.
export function throttled(send, burst = 20, now = () => Date.now()) {
  const windows = new Map(); // "cand" | "rest" -> { start, n }
  return (kind, fields) => {
    const t = now();
    const key = kind === "ice.candidate" ? "cand" : "rest";
    let w = windows.get(key);
    if (!w || t - w.start >= 1000) windows.set(key, (w = { start: t, n: 0 }));
    if (++w.n > burst) return;
    try {
      Promise.resolve(send(kind, fields)).catch(() => {});
    } catch {}
  };
}
