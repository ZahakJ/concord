<script>
  // The Discord mark on a mirrored row (docs/DISCORD-BRIDGE.md 3.1 rule 3,
  // 9.4): a small pill with Discord's glyph and the word, after the name where
  // an archived row says "imported". It is always drawn on a mirrored row;
  // nothing turns it off. `tip` names the server and the original time.
  //
  // The glyph is Discord's own (from Simple Icons, CC0), in Discord's blurple,
  // so the row says where it came from at a glance and in any theme.
  let { tip = "Mirrored from Discord", compact = false } = $props();
</script>

<span class="mirror-mark" class:compact role="img" aria-label="Mirrored from Discord" title={tip}>
  <svg viewBox="0 0 24 24" width="12" height="12" aria-hidden="true">
    <path
      d="M20.317 4.37a19.79 19.79 0 0 0-4.885-1.515.074.074 0 0 0-.079.037c-.21.375-.444.865-.608 1.25a18.27 18.27 0 0 0-5.487 0 12.64 12.64 0 0 0-.617-1.25.077.077 0 0 0-.079-.037A19.74 19.74 0 0 0 3.677 4.37a.07.07 0 0 0-.032.028C.533 9.046-.32 13.58.099 18.058a.082.082 0 0 0 .031.056 19.9 19.9 0 0 0 5.993 3.03.078.078 0 0 0 .084-.028c.462-.63.874-1.295 1.226-1.994a.076.076 0 0 0-.041-.106 13.1 13.1 0 0 1-1.872-.892.077.077 0 0 1-.008-.128c.126-.094.252-.192.372-.291a.074.074 0 0 1 .078-.01c3.928 1.793 8.18 1.793 12.062 0a.074.074 0 0 1 .078.009c.12.1.246.198.373.292a.077.077 0 0 1-.006.128 12.3 12.3 0 0 1-1.873.891.077.077 0 0 0-.041.107c.36.698.772 1.363 1.225 1.993a.076.076 0 0 0 .084.029 19.84 19.84 0 0 0 6.002-3.03.077.077 0 0 0 .032-.055c.5-5.177-.838-9.674-3.549-13.66a.061.061 0 0 0-.031-.029ZM8.02 15.331c-1.183 0-2.157-1.086-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.095 2.157 2.42 0 1.332-.956 2.418-2.157 2.418Zm7.975 0c-1.183 0-2.157-1.086-2.157-2.419 0-1.333.955-2.419 2.157-2.419 1.21 0 2.176 1.095 2.157 2.42 0 1.332-.946 2.418-2.157 2.418Z"
    />
  </svg>
  {#if !compact}<span class="t">Discord</span>{/if}
</span>

<style>
  .mirror-mark {
    /* Discord's blurple, lifted on dark grounds (the default) so the glyph
       keeps its contrast against a near-black row; the brand value on light. */
    --blurple: #8b93f8;
    display: inline-flex;
    align-items: center;
    flex: none;
    gap: var(--sp-1);
    height: 16px;
    padding: 0 6px 0 5px;
    border-radius: 999px;
    vertical-align: 1px;
    font-size: var(--fs-micro);
    font-weight: 650;
    letter-spacing: 0.02em;
    line-height: 1;
    white-space: nowrap;
    color: color-mix(in srgb, var(--blurple) 82%, var(--text));
    background: color-mix(in srgb, var(--blurple) 13%, transparent);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--blurple) 32%, transparent);
    user-select: none;
  }
  :global(:root[data-theme="light"][data-ground="light"]) .mirror-mark {
    --blurple: #4752e0;
  }
  .mirror-mark.compact {
    padding: 0 4px;
    height: 15px;
  }
  svg {
    display: block;
    flex: none;
    fill: currentColor;
  }
  .t {
    transform: translateY(0.2px);
  }
</style>
