<script>
  // ReorderBar — the bar of reorder mode (docs/SETTINGS-DESIGN.md §Kit): it
  // stands where the search was and says what is being moved, with Done.
  let { what, onDone } = $props();
</script>

<div class="k-rb" role="toolbar" aria-label="Reorder">
  <strong>Drag to reorder {what}</strong>
  <button class="primary" onclick={onDone}>Done</button>
</div>

<style>
  .k-rb {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-block-size: 48px;
    padding-inline: var(--sp-3) var(--sp-1);
    border-radius: var(--radius-md);
    background: var(--accent-soft);
  }
  strong {
    flex: 1;
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  :global(:root:not([data-phone])) .k-rb {
    min-block-size: 36px;
  }
</style>
