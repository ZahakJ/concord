<script>
  // FilterChips — one-choice filter chips in a row that scrolls sideways
  // (docs/SETTINGS-DESIGN.md §Kit). Where a filter has three to a dozen
  // values; past that, or for a value that is a setting, use Select.
  //
  //   label    the group's accessible name
  //   options  [{ value, label, n?, color? }]
  //   value, onPick
  let { label, options, value, onPick } = $props();
</script>

<div class="k-chips" role="radiogroup" aria-label={label}>
  {#each options as c (c.value)}
    <button class="k-chip" role="radio" aria-checked={value === c.value} onclick={() => onPick(c.value)}>
      {#if c.color}<span class="k-dot" style="--rc:{c.color}"></span>{/if}
      {c.label}{#if c.n != null}<span class="k-n">{c.n}</span>{/if}
    </button>
  {/each}
</div>

<style>
  .k-chips {
    display: flex;
    gap: var(--sp-4);
    overflow-x: auto;
    scrollbar-width: none;
    margin-inline: calc(-1 * var(--sp-1));
    padding-inline: var(--sp-1);
  }
  .k-chips::-webkit-scrollbar {
    display: none;
  }
  /* A filter is a word (and its count); the chosen one is inked and
     underlined. They were outlined pills. */
  .k-chip {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-block-size: 32px;
    padding-inline: 2px;
    border-radius: 0;
    border: 0;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    font-weight: 500;
    white-space: nowrap;
    transition: color var(--dur-quick) ease;
  }
  :global(:root:not([data-phone])) .k-chip {
    min-block-size: 28px;
  }
  :global(:root:not([data-phone])) .k-chip:hover {
    color: var(--text);
  }
  .k-chip[aria-checked="true"] {
    color: var(--text);
    font-weight: 600;
    box-shadow: inset 0 -2px 0 var(--accent-hover);
  }
  .k-dot {
    inline-size: 8px;
    block-size: 8px;
    border-radius: 50%;
    background: var(--rc);
  }
  .k-n {
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .k-chip[aria-checked="true"] .k-n {
    color: inherit;
  }
</style>
