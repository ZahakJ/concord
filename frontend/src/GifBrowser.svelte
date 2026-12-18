<script>
  // GifBrowser — the GIF tab of the phone's Express panel.
  //
  // With nothing typed: this guild's own pack, two columns of masonry. With a
  // query: the pack's matches (an in-memory substring match; nothing is sent),
  // then results searched through the person's own rendezvous, exactly as the
  // GIF dialog's Search tab does it (lib/gifgrid.js holds what the two share).
  // A result carries opaque handles and its images arrive as data URLs from
  // the core, so no GIF service address ever reaches an <img>. A pick is
  // staged as a chip (onPick) and the panel stays, so text can follow.
  //
  // The dialog (modals/ModalGifs.svelte) keeps what does not fit in a panel:
  // adding to the pack, saving a result to it, and the full explanation of
  // where a search goes ("About GIF search" opens it).
  import Icon from "./Icon.svelte";
  import { S, activeGuild } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { loadAttachment } from "./lib/attachments.js";
  import { ratio, balance, matchPack, DEAD_END, explain } from "./lib/gifgrid.js";

  // query: the panel's search text. strip: the one-row strip above the
  // keyboard. onPick({ dataUrl, name, w, h }): stage it. onAbout: the dialog.
  let { query = "", strip = false, onPick, onAbout } = $props();

  const g = $derived(activeGuild());
  let gifs = $state([]);
  $effect(() => {
    const id = g?.id;
    gifs = [];
    if (!id) return;
    api.guildGifs(id).then(
      (list) => {
        if (activeGuild()?.id === id) gifs = list || [];
      },
      () => {},
    );
  });
  const q = $derived(query.trim());
  const packHits = $derived(matchPack(gifs, q));

  // ---- search through the rendezvous ----
  let status = $state(null);
  let hits = $state([]);
  let next = $state("");
  let searching = $state(false);
  let searchErr = $state(null);
  let gen = 0;
  const usable = $derived(!!status && !DEAD_END.has(status.status));
  const source = $derived(status?.source || "the GIF service");

  async function probe() {
    if (status) return;
    try {
      status = await api.gifSearchStatus();
    } catch (err) {
      status = { status: "unreachable", detail: String(err) };
    }
  }
  let typeTimer = 0;
  $effect(() => {
    const term = q;
    clearTimeout(typeTimer);
    gen++;
    if (term.length < 2) {
      hits = [];
      next = "";
      searching = false;
      searchErr = null;
      return;
    }
    typeTimer = setTimeout(async () => {
      await probe();
      if (usable) runSearch(term, false);
    }, 300);
    return () => clearTimeout(typeTimer);
  });

  async function runSearch(term, more) {
    if (more && (!next || searching)) return;
    const my = ++gen;
    searching = true;
    try {
      const res = await api.searchGifs(term, more ? next : "");
      if (my !== gen) return;
      if (res.source) status = { ...(status || {}), source: res.source };
      if (res.status !== "ok") {
        searchErr = { status: res.status, detail: res.detail };
        if (!more) hits = [];
        return;
      }
      searchErr = null;
      const seen = new Set((more ? hits : []).map((h) => h.id));
      const fresh = (res.results || []).filter((r) => !seen.has(r.id) && seen.add(r.id));
      hits = more ? [...hits, ...fresh] : fresh;
      next = res.next || "";
    } catch (err) {
      if (my === gen) searchErr = { status: "unreachable", detail: String(err) };
    } finally {
      if (my === gen) searching = false;
    }
  }

  // ---- what is drawn ----
  // One list of tiles: the pack's (kind "pack"), then the search's ("hit").
  const tiles = $derived([
    ...packHits.map((x) => ({ key: `p:${x.id}`, kind: "pack", x, w: x.w, h: x.h })),
    ...hits.map((x) => ({ key: `s:${x.id}`, kind: "hit", x, w: x.w, h: x.h })),
  ]);
  const columns = $derived(balance(tiles, 2));

  // Images, fetched only when a tile is near the screen, four at a time.
  let srcs = $state({});
  const started = new Set();
  const queue = [];
  let inflight = 0;
  function want(t) {
    if (started.has(t.key)) return;
    started.add(t.key);
    queue.push(t);
    pump();
  }
  function pump() {
    while (inflight < 4 && queue.length) {
      const t = queue.shift();
      inflight++;
      const p =
        t.kind === "pack"
          ? loadAttachment(S.activeChannelId, { blobId: t.x.id, keys: t.x.keys, subtype: t.x.subtype })
          : api.gifSearchMedia(t.x.preview, false);
      p.then((d) => (srcs[t.key] = d))
        .catch(() => {})
        .finally(() => {
          inflight--;
          pump();
        });
    }
  }
  let root = $state(null);
  function lazy(node, t) {
    if (typeof IntersectionObserver === "undefined") {
      want(t);
      return;
    }
    const io = new IntersectionObserver(
      (es) => {
        if (es.some((e) => e.isIntersecting)) {
          want(t);
          io.disconnect();
        }
      },
      { root, rootMargin: "200px" },
    );
    io.observe(node);
    return { destroy: () => io.disconnect() };
  }
  function autopage(node) {
    const io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && runSearch(q, true), { root, rootMargin: "160px" });
    io.observe(node);
    return { destroy: () => io.disconnect() };
  }

  // ---- picking ----
  let picking = $state("");
  async function pick(t) {
    if (picking) return;
    picking = t.key;
    try {
      const dataUrl = t.kind === "pack" ? srcs[t.key] || (await loadAttachment(S.activeChannelId, { blobId: t.x.id, keys: t.x.keys, subtype: t.x.subtype })) : await api.gifSearchMedia(t.x.full, true);
      await onPick?.({ dataUrl, name: t.x.name || t.x.title || "gif", w: t.x.w || 0, h: t.x.h || 0 });
    } finally {
      picking = "";
    }
  }

  const note = $derived(q.length >= 2 && status && !usable ? explain(status, source) : searchErr ? explain(searchErr, source) : "");
  const empty = $derived(!tiles.length && !searching);
</script>

{#snippet tile(t)}
  <button
    type="button"
    class="gif"
    class:busy={picking === t.key}
    style:aspect-ratio={ratio(t)}
    aria-label={t.x.name || t.x.title || "GIF"}
    onclick={() => pick(t)}
    use:lazy={t}
  >
    {#if srcs[t.key]}<img src={srcs[t.key]} alt="" draggable="false" />{/if}
    {#if picking === t.key}<span class="ring" aria-hidden="true"></span>{/if}
  </button>
{/snippet}

<div class="gifs" class:strip bind:this={root} aria-busy={searching}>
  {#if strip}
    <div class="row" role="list" aria-label="GIFs">
      {#each tiles as t (t.key)}
        <div role="listitem">{@render tile(t)}</div>
      {/each}
      {#if next && usable}<span class="more-hook" use:autopage></span>{/if}
      {#if empty}
        <p class="strip-note">{note || (q ? "No GIFs match" : "Type to search")}</p>
      {/if}
    </div>
  {:else}
    {#if tiles.length}
      <div class="masonry">
        {#each columns as col, ci (ci)}
          <div class="col">
            {#each col as t (t.key)}{@render tile(t)}{/each}
          </div>
        {/each}
      </div>
      {#if next && usable}<div class="more-hook" use:autopage></div>{/if}
    {/if}
    {#if note}
      <p class="note">{note}</p>
    {:else if empty}
      <div class="empty">
        <span class="empty-ic" aria-hidden="true"><Icon name="image" size={22} /></span>
        <p>{q ? "No GIFs match" : g ? "This guild has no GIFs yet. Search for one." : "Search for a GIF."}</p>
      </div>
    {/if}
    {#if hits.length}
      <p class="via">Searched through your rendezvous; {source} never sees you.</p>
    {/if}
    <button type="button" class="about" onclick={onAbout}>About GIF search</button>
  {/if}
</div>

<style>
  .gifs {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: var(--sp-1);
    scrollbar-width: none;
  }
  .gifs::-webkit-scrollbar {
    display: none;
  }
  .masonry {
    display: flex;
    gap: var(--sp-1);
    align-items: flex-start;
  }
  .col {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .gif {
    position: relative;
    display: block;
    width: 100%;
    padding: 0;
    border: none;
    border-radius: var(--radius-md);
    overflow: hidden;
    background: var(--bg-3);
    -webkit-tap-highlight-color: transparent;
    transition: transform var(--dur-quick) var(--ease-out);
  }
  .gif:active {
    transform: scale(0.96);
  }
  .gif img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
    animation: gif-in var(--dur-quick) var(--ease-out);
  }
  @keyframes gif-in {
    from {
      opacity: 0;
    }
  }
  .gif.busy img {
    opacity: 0.5;
  }
  .ring {
    position: absolute;
    top: 50%;
    left: 50%;
    width: 22px;
    height: 22px;
    margin: -11px 0 0 -11px;
    border-radius: 50%;
    border: 2px solid #fff;
    border-right-color: transparent;
    animation: spin 0.9s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  /* The strip: one row, 96 high, sideways. */
  .gifs.strip {
    overflow: hidden;
    padding: 0;
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    height: 100%;
    padding: 0 var(--sp-2);
    overflow-x: auto;
    scrollbar-width: none;
  }
  .row::-webkit-scrollbar {
    display: none;
  }
  .row .gif {
    height: 80px;
    width: auto;
  }
  .more-hook {
    display: block;
    flex: none;
    width: 1px;
    height: 1px;
  }
  .strip-note {
    margin: 0 var(--sp-2);
    font-size: var(--fs-small);
    color: var(--text-muted);
    white-space: nowrap;
  }
  .note,
  .via {
    margin: var(--sp-3) var(--sp-3) 0;
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .via {
    color: var(--text-faint);
  }
  .empty {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-5) var(--sp-4) var(--sp-2);
    text-align: center;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .empty p {
    margin: 0;
  }
  .empty-ic {
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    border-radius: 50%;
    background: var(--bg-3);
  }
  .about {
    display: block;
    margin: var(--sp-2) auto var(--sp-3);
    min-height: 44px;
    padding: 0 var(--sp-3);
    background: none;
    border: none;
    color: var(--accent-hover);
    font: inherit;
    font-size: var(--fs-small);
    font-weight: 600;
  }
  :global(:root[data-motion="reduced"]) .ring {
    animation-duration: 2.4s;
  }
</style>
