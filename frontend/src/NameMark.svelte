<script>
  // The name guard's mark (docs/MIGRATION-DISCORD.md 2.16): four characters
  // of the account's fingerprint after a name another name already holds
  // here, in the muted ink of the row's own metadata. It accuses nobody; it
  // only lets two people with one name be told apart. The card says, in
  // words, whom this member is not.
  import { guardTitle } from "./lib/nameguard.js";

  let { guard = null } = $props();
  const title = $derived(guardTitle(guard));
</script>

{#if guard?.mark}<span class="name-mark" {title} aria-label={title} data-testid="name-mark">{guard.mark}</span>{/if}

<style>
  .name-mark {
    flex: none;
    margin-inline-start: 0.4em;
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: 0.78em;
    font-weight: 500;
    letter-spacing: 0.06em;
    color: var(--text-muted);
    white-space: nowrap;
    unicode-bidi: isolate;
    direction: ltr;
    user-select: none;
  }
</style>
