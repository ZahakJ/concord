<script>
  // The unconfirmed mark (docs/PERSONAL-INVITES.md 2.7): a member whose link to
  // an archived persona rests only on a personal invite that nobody has
  // confirmed in Discord yet. Drawn wherever that member's name is drawn in
  // the guild, live rows included, so whoever redeemed a forwarded link
  // cannot speak under the persona's name and face unmarked. Nothing but the
  // owner's next table edition removes it: silence never confirms.
  let { persona = "", compact = false } = $props();
  const tip = $derived(
    `Linked to ${persona ? `the archived ${persona}` : "an archived persona"} by a personal invite, not yet confirmed in Discord`,
  );
</script>

<span class="unconfirmed-mark" class:compact role="img" aria-label="Unconfirmed link" title={tip} data-testid="unconfirmed-mark">
  <svg viewBox="0 0 16 16" width="11" height="11" aria-hidden="true">
    <circle cx="8" cy="8" r="6.25" fill="none" stroke="currentColor" stroke-width="1.5" stroke-dasharray="2.6 2.1" />
    <circle cx="8" cy="8" r="1.6" fill="currentColor" />
  </svg>
  {#if !compact}<span class="t">unconfirmed</span>{/if}
</span>

<style>
  .unconfirmed-mark {
    --amber: #e3a33b;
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
    color: color-mix(in srgb, var(--amber) 84%, var(--text));
    background: color-mix(in srgb, var(--amber) 13%, transparent);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--amber) 34%, transparent);
    user-select: none;
  }
  :global(:root[data-theme="light"][data-ground="light"]) .unconfirmed-mark {
    --amber: #9a5b00;
  }
  .unconfirmed-mark.compact {
    padding: 0 3px;
    height: 15px;
  }
  svg {
    display: block;
    flex: none;
  }
  .t {
    transform: translateY(0.2px);
  }
</style>
