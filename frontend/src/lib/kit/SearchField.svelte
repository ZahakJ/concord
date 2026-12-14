<script>
  // SearchField — the one search box (docs/SETTINGS-DESIGN.md §Kit): a glass
  // icon, the field, a clear button once there is text. 48px on a phone,
  // 34px on desktop, the kit's radius on both (the pill belongs to an app's
  // top-level search, not to a field inside a page). The glass sits on the
  // page's leading column: 12px in from the inset, like a row's icon. It never takes focus on its own on a phone (no keyboard
  // over a sheet that has just opened).
  import Icon from "../../Icon.svelte";
  let { value = $bindable(""), label, placeholder = label, autofocus = false } = $props();
</script>

<label class="k-search">
  <Icon name="search" size={16} />
  <input bind:value aria-label={label} {placeholder} type="search" enterkeyhint="search" data-no-initial-focus={!autofocus || undefined} />
  {#if value}
    <button type="button" class="k-clear" aria-label="Clear search" onclick={() => (value = "")}><Icon name="close" size={14} /></button>
  {/if}
</label>

<style>
  .k-search {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-block-size: 48px;
    padding-inline: var(--sp-3) var(--sp-1);
    background: var(--bg-input);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    color: var(--text-faint);
    transition: border-color var(--dur-standard) ease;
  }
  :global(:root:not([data-phone])) .k-search {
    min-block-size: 34px;
    padding-inline-end: 2px;
  }


  .k-search:focus-within {
    border-color: var(--accent-hover);
  }
  .k-search input {
    flex: 1;
    min-inline-size: 0;
    border: 0;
    background: none;
    box-shadow: none;
    outline: none;
    padding: 0;
    color: var(--text);
    font-size: var(--fs-ui);
  }
  .k-search input::-webkit-search-cancel-button {
    display: none;
  }
  .k-clear {
    inline-size: 40px;
    block-size: 40px;
    display: grid;
    place-items: center;
    border: 0;
    background: none;
    color: var(--text-muted);
  }
  :global(:root:not([data-phone])) .k-clear {
    inline-size: 28px;
    block-size: 28px;
  }


</style>
