<script>
  // StickyBar — the bar that stays at the top of a long list while it scrolls
  // (docs/SETTINGS-DESIGN.md §Kit): search, filters, the list's one action.
  // It pins just under the dialog's own title strip, whatever that strip's
  // height is on this platform, and starts 12px under it (the pane's gap).
  let { children } = $props();

  function pin(node) {
    const strip = node.closest('[role="dialog"]')?.querySelector(".sheet-top");
    if (!strip) return;
    const set = () => node.style.setProperty("--k-top", strip.offsetHeight + "px");
    const ro = new ResizeObserver(set);
    ro.observe(strip);
    set();
    return { destroy: () => ro.disconnect() };
  }
</script>

<div class="k-sticky" use:pin>{@render children()}</div>

<style>
  .k-sticky {
    position: sticky;
    inset-block-start: calc(var(--k-top, 0px) - 1px);
    z-index: 2;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    margin-inline: calc(-1 * var(--dlg-pad, var(--sp-4)));
    padding-block: 0 var(--sp-2);
    padding-inline: var(--dlg-pad, var(--sp-4));
    background: var(--bg-elevated);
  }
</style>
