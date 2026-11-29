<script>
  // MediaGrid — the photos in the Attach panel: newest first, square cells,
  // two-point gutters, the whole cell the target. A tap stages a photo at once
  // (its chip appears above the field) and numbers it here; a second tap
  // takes it back. Thumbnails are asked for only near the screen, and the
  // next page when the last visible row is two from the end. The data is a
  // GridSession (lib/mediagrid.js); this file draws it.
  import Icon from "./Icon.svelte";
  import { gridColumns } from "./lib/dock.js";
  import { nearEnd } from "./lib/mediagrid.js";
  import { cellLabel, fmtDuration } from "./lib/chips.js";

  // grid: the GridSession. tick: bumped on every update, to redraw.
  // badges: handle -> number. staging: handles being staged now. full: no
  // more may be staged. partial: Android's "selected photos only".
  let { grid, tick = 0, badges = new Map(), staging = new Set(), full = false, partial = false, onToggle, onAddMore, onLimit } = $props();

  const GAP = 2;
  let el = $state(null);
  let width = $state(0);
  let height = $state(0);
  let scrollTop = $state(0);
  const cols = $derived(gridColumns(width || 411));
  const cell = $derived(Math.max(1, (width - (cols - 1) * GAP) / cols));
  const items = $derived.by(() => {
    void tick;
    return grid?.items ?? [];
  });
  // The thumbnail for a handle, re-read on every update.
  const thumbOf = (h, _tick) => grid?.thumb(h) || "";
  const lead = $derived(partial ? 1 : 0); // the "Add photos" tile
  const selected = $derived(badges.size);

  // What is on screen, and a row either side: ask for those thumbnails, and
  // the next page near the end.
  $effect(() => {
    void tick;
    if (!grid || !width || !height) return;
    const row = cell + GAP;
    const first = Math.max(0, Math.floor(scrollTop / row) - 1) * cols;
    const last = Math.min(items.length + lead, Math.ceil((scrollTop + height) / row + 1) * cols) - 1;
    const hs = [];
    for (let i = Math.max(first - lead, 0); i <= last - lead && i < items.length; i++) hs.push(items[i].h);
    if (hs.length) grid.want(hs);
    if (!grid.done && nearEnd(last - lead, items.length, cols)) grid.more();
  });

  function tap(it) {
    const on = badges.has(it.h) || staging.has(it.h);
    if (!on && full) {
      onLimit?.();
      return;
    }
    onToggle?.(it, !on);
  }

  // Arrows move between cells, a row at a time up and down; Space and Enter
  // are the buttons' own.
  function onKey(e) {
    const k = e.key;
    if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].includes(k)) return;
    const cells = [...el.querySelectorAll("[data-cell]")];
    const i = cells.indexOf(document.activeElement);
    if (i < 0) return;
    const d = k === "ArrowLeft" ? -1 : k === "ArrowRight" ? 1 : k === "ArrowUp" ? -cols : cols;
    const t = cells[Math.min(cells.length - 1, Math.max(0, i + d))];
    if (t) {
      e.preventDefault();
      t.focus();
    }
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="grid"
  bind:this={el}
  bind:clientWidth={width}
  bind:clientHeight={height}
  onscroll={(e) => (scrollTop = e.currentTarget.scrollTop)}
  onkeydown={onKey}
  style:--cols={cols}
  style:--cell="{cell}px"
>
  <ul class="cells" aria-label="Recent photos and videos">
    {#if partial}
      <li>
        <button type="button" class="cell add" data-cell onclick={onAddMore} aria-label="Choose more photos Concord may show">
          <Icon name="plus" size={24} />
          <span>Add photos</span>
        </button>
      </li>
    {/if}
    {#each items as it (it.h)}
      {@const n = badges.get(it.h) || 0}
      {@const busy = staging.has(it.h)}
      {@const thumb = thumbOf(it.h, tick)}
      <li>
        <button
          type="button"
          class="cell"
          class:on={n > 0 || busy}
          class:dim={full && !n && !busy}
          data-cell
          aria-pressed={n > 0 || busy}
          aria-label={cellLabel({ kind: it.kind, durMs: it.durMs, taken: it.taken }, n, selected)}
          onclick={() => tap(it)}
        >
          <span class="pic">
            {#if thumb}<img src={thumb} alt="" draggable="false" />{/if}
          </span>
          {#if it.kind === "video" && fmtDuration(it.durMs)}
            <span class="dur">{fmtDuration(it.durMs)}</span>
          {/if}
          <span class="badge" aria-hidden="true">{n || ""}</span>
        </button>
      </li>
    {/each}
  </ul>
  {#if grid?.loading && !items.length}
    <div class="wait" aria-hidden="true"></div>
  {/if}
</div>

<style>
  .grid {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    scrollbar-width: none;
    -webkit-overflow-scrolling: touch;
  }
  .grid::-webkit-scrollbar {
    display: none;
  }
  .cells {
    display: grid;
    grid-template-columns: repeat(var(--cols), minmax(0, 1fr));
    grid-auto-rows: var(--cell);
    gap: 2px;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .cells li {
    min-width: 0;
  }
  .cell {
    position: relative;
    display: block;
    width: 100%;
    height: 100%;
    padding: 0;
    border: none;
    border-radius: 0;
    background: var(--bg-3);
    overflow: hidden;
    -webkit-tap-highlight-color: transparent;
    transition: opacity var(--dur-quick) var(--ease-out);
  }
  .cell.on {
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .cell.dim {
    opacity: 0.4;
  }
  .cell:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -3px;
    z-index: 1;
  }
  /* The picture: full bleed, and inset to 0.86 with rounded corners once it
     is chosen, on a cell tinted with the accent. */
  .pic {
    position: absolute;
    inset: 0;
    overflow: hidden;
    transition:
      transform var(--dur-standard) var(--ease-spring),
      border-radius var(--dur-standard) var(--ease-out);
  }
  .cell.on .pic {
    transform: scale(0.86);
    border-radius: var(--radius-md);
  }
  .cell:active:not(.on) .pic {
    transform: scale(0.96);
  }
  .pic img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
    animation: thumb-in var(--dur-quick) var(--ease-out);
  }
  @keyframes thumb-in {
    from {
      opacity: 0;
    }
  }
  .dur {
    position: absolute;
    left: 6px;
    bottom: 6px;
    padding: 1px 5px;
    border-radius: 999px;
    background: rgba(0, 0, 0, 0.55);
    color: #fff;
    font-size: var(--fs-micro);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    line-height: 1.35;
    pointer-events: none;
  }
  /* The badge: a ring on a light veil when free, the accent with its number
     when chosen; shape and number say it, not only colour. */
  .badge {
    position: absolute;
    top: 6px;
    right: 6px;
    width: 24px;
    height: 24px;
    box-sizing: border-box;
    display: grid;
    place-items: center;
    border-radius: 50%;
    border: 1.5px solid #fff;
    background: rgba(0, 0, 0, 0.25);
    color: #fff;
    font-size: var(--fs-ui);
    font-weight: 700;
    font-variant-numeric: tabular-nums;
    box-shadow: 0 1px 3px rgba(0, 0, 0, 0.35);
    pointer-events: none;
    transition:
      background var(--dur-quick) var(--ease-out),
      transform var(--dur-quick) var(--ease-out);
  }
  .cell.on .badge {
    background: var(--accent);
    border-color: var(--accent);
    color: var(--accent-fg);
    animation: badge-pop var(--dur-standard) var(--ease-spring);
  }
  @keyframes badge-pop {
    from {
      transform: scale(0.6);
    }
  }
  /* "Add photos", first in a partial grid. */
  .cell.add {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 6px;
    background: var(--bg-3);
    color: var(--accent-hover);
    font-size: var(--fs-small);
    font-weight: 600;
  }
  .cell.add:active {
    background: var(--accent-soft);
  }
  .wait {
    height: 100%;
  }
  :global(:root[data-motion="reduced"]) .pic,
  :global(:root[data-motion="reduced"]) .badge {
    transition: none;
  }
  :global(:root[data-motion="reduced"]) .cell.on .badge {
    animation: none;
  }
</style>
