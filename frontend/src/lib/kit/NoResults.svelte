<script>
  // NoResults — what a search that found nothing says (docs/SETTINGS-DESIGN.md
  // §Kit): one quiet line naming the query, and a way to clear it. Not an
  // EmptyState: nothing is missing, the filter is just too narrow.
  let { query, onClear = undefined } = $props();
</script>

<p class="k-nr" role="status">
  Nothing matches “{query}”.
  {#if onClear}<button class="link" onclick={onClear}>Clear search</button>{/if}
</p>

<style>
  .k-nr {
    margin: 0;
    padding: var(--sp-4) var(--sp-3);
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  .link {
    margin-inline-start: var(--sp-1);
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-hover);
    font: inherit;
    font-weight: 600;
  }
</style>
