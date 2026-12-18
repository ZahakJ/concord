<script>
  // ListSkeleton — a list that is still loading (docs/SETTINGS-DESIGN.md,
  // principle 12): rows of the size the real rows will be, so nothing jumps
  // when they arrive. A shimmer, still under reduced motion. Announced once.
  let { rows = 6, label = "Loading" } = $props();
</script>

<div class="k-skel" role="status" aria-label={label}>
  {#each { length: rows } as _, i (i)}
    <div class="k-sk-row" aria-hidden="true">
      <span class="k-sk-lead"></span>
      <span class="k-sk-text" style:inline-size="{38 + ((i * 23) % 40)}%"></span>
    </div>
  {/each}
</div>

<style>
  .k-skel {
    display: flex;
    flex-direction: column;
  }
  .k-sk-row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    block-size: 48px;
    padding-inline: var(--sp-3);
  }
  :global(:root:not([data-phone])) .k-sk-row {
    block-size: 40px;
  }
  .k-sk-lead,
  .k-sk-text {
    display: block;
    border-radius: var(--radius-sm);
    background: linear-gradient(
      90deg,
      var(--bg-3) 0%,
      color-mix(in srgb, var(--bg-3) 55%, var(--bg-elevated)) 50%,
      var(--bg-3) 100%
    );
    background-size: 200% 100%;
    animation: k-sk 1.4s ease-in-out infinite;
  }
  .k-sk-lead {
    inline-size: 24px;
    block-size: 24px;
    border-radius: 50%;
    flex: none;
  }
  .k-sk-text {
    block-size: 12px;
  }
  @keyframes k-sk {
    from {
      background-position: 100% 0;
    }
    to {
      background-position: -100% 0;
    }
  }
  :global(:root[data-motion="reduced"]) .k-sk-lead,
  :global(:root[data-motion="reduced"]) .k-sk-text {
    animation: none;
  }
</style>
