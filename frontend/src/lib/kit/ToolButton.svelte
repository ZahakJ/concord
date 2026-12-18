<script>
  // ToolButton — a labelled toolbar button for the desktop (docs/SETTINGS-
  // DESIGN.md §Kit): an icon and a word, at the bar's height. `primary` is the
  // surface's one main action; the rest are quiet.
  import Icon from "../../Icon.svelte";
  let { icon, label, primary = false, onclick, ...rest } = $props();
</script>

<button class="k-tb" class:primary class:ghost={!primary} {onclick} {...rest}>
  <Icon name={icon} size={14} />
  <span>{label}</span>
</button>

<style>
  .k-tb {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-block-size: 34px;
    padding-inline: var(--sp-3);
    white-space: nowrap;
  }
</style>
