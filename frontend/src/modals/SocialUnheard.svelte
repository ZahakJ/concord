<script>
  // A post held back (docs/SOCIAL.md §3.6): this device may not have heard
  // of a shut-out made on another. It goes only on an explicit yes.
  let { verb, busy, onyes, onno } = $props();

  const focus = (node) => {
    node.focus();
    node.closest(".unheard")?.scrollIntoView?.({ block: "nearest" });
  };
</script>

<div class="unheard" role="group" aria-label="This device may be out of date">
  <p role="alert">
    This device has not caught up with your other devices for over two weeks. If you shut someone out on one of them,
    they may still be able to read this.
  </p>
  <div class="row">
    <button type="button" class="link" onclick={onno} use:focus>Not now</button>
    <button type="button" class="ghost yes" disabled={busy} onclick={onyes}>{verb}</button>
  </div>
</div>

<style>
  .unheard {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--warn-soft);
    font-size: var(--fs-small);
    line-height: 1.5;
  }
  p {
    margin: 0;
  }
  .row {
    display: flex;
    justify-content: flex-end;
    align-items: center;
    gap: var(--sp-4);
  }
  .row button {
    min-height: 32px;
  }
  /* A choice the person can take: it must not look switched off. */
  .yes:not(:disabled) {
    color: var(--text);
    border: 1px solid var(--text-muted);
  }
  @media (pointer: coarse) {
    .row button {
      min-height: 44px;
    }
  }
</style>
