<script>
  // LoadError — a list that could not be loaded (principle 12): what failed in
  // a few words, the reason the core gave, and Try again. Never the empty
  // state: "Nobody banned" after a failed fetch says something untrue.
  import Icon from "../../Icon.svelte";
  let { what = "this list", reason = "", onRetry = undefined, busy = false } = $props();
</script>

<div class="k-err" role="alert">
  <span class="k-err-ic" aria-hidden="true"><Icon name="alert" size={18} /></span>
  <div class="k-err-t">
    <strong>Couldn't load {what}</strong>
    {#if reason}<span>{reason}</span>{/if}
  </div>
  {#if onRetry}
    <button class="ghost" disabled={busy} onclick={onRetry}>{busy ? "Trying…" : "Try again"}</button>
  {/if}
</div>

<style>
  .k-err {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-3) var(--sp-4);
    border: 1px solid color-mix(in srgb, var(--danger) 30%, var(--hairline));
    border-radius: var(--radius-lg);
    background: color-mix(in srgb, var(--danger) 5%, var(--bg-elevated));
    text-align: start;
  }
  .k-err-ic {
    color: var(--danger-text);
    flex: none;
    display: grid;
  }
  .k-err-t {
    flex: 1;
    min-inline-size: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    font-size: var(--fs-compact);
  }
  .k-err-t span {
    color: var(--text-muted);
    overflow-wrap: anywhere;
  }
  .k-err button {
    flex: none;
    min-block-size: 36px;
  }
</style>
