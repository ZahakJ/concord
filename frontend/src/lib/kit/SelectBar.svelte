<script>
  // SelectBar — the contextual action bar of select mode (docs/SETTINGS-
  // DESIGN.md §Kit). It stands where the search was: close, the count, then
  // the actions (text buttons, at most three, plus All/None). Back leaves the
  // mode before it leaves the page (the caller registers the layer).
  import Icon from "../../Icon.svelte";
  let { count, total, onAll, onClose, children } = $props();
</script>

<div class="k-cab" role="toolbar" aria-label="Selection">
  <button class="k-x" aria-label="Leave select mode" onclick={onClose}><Icon name="close" size={18} /></button>
  <strong class="k-cnt">{count} selected</strong>
  {#if onAll}<button class="k-act" onclick={onAll}>{count === total ? "None" : "All"}</button>{/if}
  {@render children?.()}
</div>

<style>
  .k-cab {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    min-block-size: 48px;
    margin-inline: calc(-1 * var(--sp-2));
    padding-inline: var(--sp-1);
    border-radius: var(--radius-md);
    background: var(--accent-soft);
  }
  .k-x {
    inline-size: 44px;
    block-size: 44px;
    display: grid;
    place-items: center;
    background: none;
    border: 0;
    color: var(--text);
  }
  .k-cnt {
    flex: 1;
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .k-cab :global(.k-act) {
    min-block-size: 40px;
    padding-inline: var(--sp-2);
    background: none;
    border: 0;
    color: var(--accent-hover);
    font-weight: 600;
    font-size: var(--fs-compact);
  }
  .k-cab :global(.k-act:disabled) {
    color: var(--text-faint);
  }
</style>
