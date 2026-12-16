<script>
  // PanelStatus — an item's status as a small drawn mark: an open ring for
  // asked, a ring half filled for building, three-quarters for review, a
  // filled disc with a tick for shipped. Line art in the status colour, so a
  // list can be scanned by shape as well as by hue, and nothing has to be a
  // coloured box to say where an item stands.
  import { statusKey } from "./lib/panels.js";

  let { st = "", size = 14 } = $props();
  const k = $derived(statusKey(st));
</script>

<svg class="pstat s-{k}" width={size} height={size} viewBox="0 0 14 14" aria-hidden="true">
  {#if k === "shipped"}
    <circle cx="7" cy="7" r="6" fill="currentColor" />
    <path class="tick" d="M4.3 7.2 6.2 9.1 9.8 5.1" fill="none" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
  {:else}
    <circle cx="7" cy="7" r="5.25" fill="none" stroke="currentColor" stroke-width="1.5" />
    {#if k === "building"}
      <path d="M7 3.7a3.3 3.3 0 0 1 0 6.6z" fill="currentColor" />
    {:else if k === "review"}
      <path d="M7 3.7a3.3 3.3 0 1 1-3.3 3.3H7z" fill="currentColor" />
    {:else if k === "other"}
      <circle cx="7" cy="7" r="1.5" fill="currentColor" />
    {/if}
  {/if}
</svg>

<style>
  .pstat {
    flex: none;
    display: block;
    color: var(--text-muted);
  }
  .s-asked {
    color: var(--border-strong);
  }
  .s-building {
    color: var(--warn);
  }
  .s-review {
    color: var(--aurora-2);
  }
  .s-shipped {
    color: var(--accent);
  }
  .tick {
    stroke: var(--bg-2);
  }
</style>
