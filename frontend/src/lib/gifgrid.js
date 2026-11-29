// gifgrid.js — what the GIF dialog (modals/ModalGifs.svelte) and the phone's
// GIF tab (GifBrowser.svelte) share: the masonry packing, the pack's local
// match, and the sentence for each state of search. Both say the same thing
// about where a search goes, because both send it the same way: to the
// person's own rendezvous, which asks the GIF service on their behalf.

// One number for both the packer's height estimate and the tile's rendered
// aspect-ratio — if they ever disagree, the column balance is a lie. The
// clamp stops a 10:1 banner or a 1:10 strip from wrecking a column; 0x0
// means the record didn't know, and 4:3 is the least-wrong guess.
export function ratio(x) {
  const r = x.w > 0 && x.h > 0 ? x.w / x.h : 4 / 3;
  return Math.min(2.2, Math.max(0.55, r));
}

// Columns are balanced in order (shortest column takes the next tile), so
// the same prefix of a list always lands in the same place and paging in
// more only ever adds.
export function balance(list, n) {
  const cols = Array.from({ length: n }, () => []);
  const hts = Array(n).fill(0);
  for (const x of list) {
    let k = 0;
    for (let i = 1; i < n; i++) if (hts[i] < hts[k]) k = i;
    cols[k].push(x);
    hts[k] += 1 / ratio(x);
  }
  return cols;
}

// The pack's search: a substring match over name and tags, in memory.
// Nothing is sent anywhere.
export function matchPack(gifs, query) {
  const q = String(query || "").trim().toLowerCase();
  if (!q) return gifs;
  const terms = q.split(/\s+/);
  return gifs.filter((x) => {
    const hay = `${x.name} ${(x.tags || []).join(" ")}`.toLowerCase();
    return terms.every((t) => hay.includes(t));
  });
}

// No rendezvous, no key, switched off: retrying cannot change these, so they
// are the states that take the search controls away.
export const DEAD_END = new Set(["no_rendezvous", "unavailable", "off"]);
// Somebody's settled choice rather than something going wrong: shown plainly.
export const SOFT = new Set(["unavailable", "off"]);

// explain turns a search status into the sentence shown in place of results,
// with what to do about it. `source` is the provider the node reports.
export function explain(st, source = "the GIF service") {
  if (!st) return "";
  switch (st.status) {
    case "off":
      return "GIF search is switched off, so nothing you type here is sent anywhere. The terms would go to your own rendezvous, which asks a GIF service on your behalf — the service never sees you, but whoever runs the node can see what you searched for.";
    case "no_rendezvous":
      return "You have no rendezvous configured, so there is nothing to search through. Add one under Settings → Connection — or use this guild's own GIFs, which need no server at all.";
    case "unreachable":
      return "Your rendezvous didn't answer, so there is nothing to search through right now. This guild's own GIFs still work — they come from members, not from a server.";
    case "unavailable":
      // The node's own detail names the provider it is configured for and the
      // variable to set; only the node knows how it was configured.
      return st.detail
        ? `Your rendezvous is reachable but can't search: ${st.detail}.`
        : "Your rendezvous is reachable but has no GIF search key, so it can't search. Whoever runs it can set CONCORD_GIF_KEY on the rendezvous — with a key from developers.giphy.com — to turn this on.";
    case "rate_limited":
      return "Your rendezvous is limiting GIF requests right now. Wait a few seconds and try again.";
    case "expired":
      return "Those results went stale — the rendezvous restarted since you searched. Search again.";
    case "upstream":
      return `Your rendezvous couldn't reach ${source}${st.detail ? ` (${st.detail})` : ""}. That's between it and ${source}; nothing on your machine is wrong.`;
    case "bad_request":
      return st.detail || "That search couldn't be run.";
    default:
      return st.detail || "GIF search isn't working right now.";
  }
}

// A staged GIF's file name: the pack's name or the result's title, made safe.
export function gifFileName(x) {
  const base = String(x?.name || x?.title || "gif")
    .replace(/[^\w -]+/g, "")
    .trim()
    .replace(/\s+/g, "-")
    .slice(0, 48);
  return `${base || "gif"}.gif`;
}
