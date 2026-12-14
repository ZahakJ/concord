<script>
  // SectionHeader — a list's section label (docs/SETTINGS-DESIGN.md §Kit):
  // sentence case, small, muted, 40px tall, with an optional count at the
  // trailing edge (fainter, so "Studio 1" and "50" never read as one) and one
  // trailing action. Given onToggle it is a disclosure: a chevron on the
  // leading column, and a tap folds the section away. Not a card: for a group
  // of settings use SettingsSection.
  import Icon from "../../Icon.svelte";
  let { label, count = null, expanded = true, onToggle = undefined, controls = undefined, action = undefined } = $props();
</script>

<div class="k-sh">
  {#if onToggle}
    <button class="k-shb" aria-expanded={expanded} aria-controls={controls} onclick={onToggle}>
      <span class="k-chev" class:open={expanded} aria-hidden="true"><Icon name="chevron" size={14} /></span>
      <h3>{label}</h3>
      {#if count != null}<span class="k-shn">{count}</span>{/if}
    </button>
  {:else}
    <h3>{label}</h3>
    {#if count != null}<span class="k-shn">{count}</span>{/if}
  {/if}
  {#if action}{@render action()}{/if}
</div>

<style>
  .k-sh {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    min-block-size: 40px;
    padding-inline: var(--sp-3);
  }
  .k-shb {
    flex: 1;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    align-self: stretch;
    margin-inline: calc(-1 * var(--sp-3));
    padding-inline: var(--sp-3);
    border: 0;
    border-radius: var(--radius-md);
    background: none;
    color: inherit;
    text-align: start;
  }
  .k-shb:active {
    background: var(--bg-hover);
  }
  :global(:root:not([data-phone])) .k-shb:hover {
    background: var(--bg-hover);
  }


  .k-chev {
    display: grid;
    color: var(--text-faint);
    transform: rotate(0deg);
    transition: transform var(--dur-quick) ease;
  }
  .k-chev.open {
    transform: rotate(90deg);
  }
  :global([dir="rtl"]) .k-chev:not(.open) {
    transform: rotate(180deg);
  }
  h3 {
    flex: 1;
    margin: 0;
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text-muted);
  }
  .k-shn {
    margin-inline-start: auto;
    font-size: var(--fs-small);
    font-weight: 500;
    color: var(--text-faint);
    opacity: 0.8;
    font-variant-numeric: tabular-nums;
  }
</style>
