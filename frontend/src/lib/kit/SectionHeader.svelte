<script>
  // SectionHeader — a list's section label (docs/SETTINGS-DESIGN.md §Kit):
  // sentence case, small, muted, with an optional count and one trailing
  // action. Given onToggle it is a disclosure: a chevron, and a tap folds the
  // section away. Not a card: for a group of settings use SettingsSection.
  import Icon from "../../Icon.svelte";
  let { label, count = null, expanded = true, onToggle = undefined, controls = undefined, action = undefined } = $props();
</script>

<div class="k-sh">
  {#if onToggle}
    <button class="k-shb" aria-expanded={expanded} aria-controls={controls} onclick={onToggle}>
      <span class="k-chev" class:open={expanded} aria-hidden="true"><Icon name="chevron" size={14} /></span>
      <h3>{label}{#if count != null}<span class="k-shn">{count}</span>{/if}</h3>
    </button>
  {:else}
    <h3>{label}{#if count != null}<span class="k-shn">{count}</span>{/if}</h3>
  {/if}
  {#if action}{@render action()}{/if}
</div>

<style>
  .k-sh {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    min-block-size: 36px;
    padding-inline: var(--sp-3);
  }
  .k-shb {
    flex: 1;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-block-size: 40px;
    margin-inline-start: calc(-1 * var(--sp-2));
    padding-inline: var(--sp-2);
    border: 0;
    border-radius: var(--radius-md);
    background: none;
    color: inherit;
    text-align: start;
  }
  .k-shb:active {
    background: var(--bg-hover);
  }
  @media (pointer: fine) {
    .k-shb:hover {
      background: var(--bg-hover);
    }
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
    display: flex;
    gap: 0.5em;
    margin: 0;
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text-muted);
  }
  .k-shn {
    font-weight: 500;
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
</style>
