<script>
  // WidgetGrid — a panel's data widgets inside its card, pinned or inline in
  // a channel (docs/CHANNEL-PANELS.md §11), on twelve columns of the card's
  // own width, two when it is narrow. The dashboard channel lays its tiles
  // out itself (DashboardView), on the page's columns.
  import { onMount, onDestroy } from "svelte";
  import WidgetTile from "./WidgetTile.svelte";
  import { spanOf, rowsOf, phoneSpanOf } from "./lib/widgets.js";

  let { widgets = [], gid = "" } = $props();

  let now = $state(Date.now());
  let clock = 0;
  onMount(() => {
    clock = setInterval(() => {
      if (!document.hidden) now = Date.now();
    }, 1000);
  });
  onDestroy(() => clearInterval(clock));
</script>

<div class="wg">
  <div class="wg-grid">
    {#each widgets as w, i (w.w.id)}
      <div class="wc r{rowsOf(w)}" style:--wspan={spanOf(w)} style:--pspan2={phoneSpanOf(w)}>
        <WidgetTile {w} {now} gid="{gid}-{i}" />
      </div>
    {/each}
  </div>
</div>

<style>
  .wg {
    container-type: inline-size;
    padding: var(--sp-2) 0 var(--sp-3);
  }
  .wg-grid {
    display: grid;
    grid-template-columns: repeat(12, minmax(0, 1fr));
    grid-auto-rows: minmax(112px, auto);
    grid-auto-flow: row dense;
    gap: var(--sp-3);
  }
  .wc {
    grid-column: span var(--wspan, 3);
    min-width: 0;
    min-height: 0;
  }
  .wc.r1 {
    align-self: start;
    height: 112px;
  }
  .wc.r2 {
    grid-row: span 2;
  }
  @container (max-width: 640px) {
    .wg-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      grid-auto-rows: minmax(104px, auto);
      gap: var(--sp-2);
    }
    .wc {
      grid-column: span var(--pspan2, 2);
    }
    .wc.r1 {
      height: 104px;
    }
  }
</style>
