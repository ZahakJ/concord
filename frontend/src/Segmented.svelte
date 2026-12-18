<script>
  // A choice of two to four exclusive options, all visible at once: theme,
  // density, an agenda/month toggle, the inbox's filters on a desktop.
  //
  //   <Segmented label="Message density" value={density}
  //     options={[{ value: "compact", label: "Compact" }, …]}
  //     onChange={(v) => setDensity(v)} />
  //
  // There is no track and no thumb: the options sit on the page as words, and
  // the chosen one is told apart by ink, weight and a rule under it (never by
  // colour alone, never by a box inside a box). lib/flat.test.mjs holds that.
  //
  // It is a radio group: one Tab stop (the chosen segment), arrow keys move
  // AND choose, Home/End jump to the ends — the behaviour of the native
  // control it stands in for. `onChange` receives the option's own value.
  let { options = [], value, onChange, label = "", size = "md", disabled = false } = $props();
  let el = $state(null);

  const same = (a, b) => String(a ?? "") === String(b ?? "");

  function onKey(e) {
    const keys = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 };
    let at = options.findIndex((o) => same(o.value, value));
    if (e.key in keys) at = (at + keys[e.key] + options.length) % options.length;
    else if (e.key === "Home") at = 0;
    else if (e.key === "End") at = options.length - 1;
    else return;
    e.preventDefault();
    // Right-to-left reverses the visual order, so it reverses the arrows too.
    if ((e.key === "ArrowRight" || e.key === "ArrowLeft") && el && getComputedStyle(el).direction === "rtl") {
      at = options.findIndex((o) => same(o.value, value)) - keys[e.key];
      at = (at + options.length) % options.length;
    }
    const next = options[at];
    if (!next || next.disabled) return;
    onChange?.(next.value);
    el?.querySelectorAll("button")[at]?.focus();
  }
</script>

<div class="seg {size}" role="radiogroup" aria-label={label || undefined} aria-disabled={disabled || undefined} bind:this={el}>
  {#each options as o (String(o.value))}
    {@const on = same(o.value, value)}
    <button
      type="button"
      role="radio"
      aria-checked={on}
      tabindex={on || (value == null && o === options[0]) ? 0 : -1}
      class:on
      disabled={disabled || o.disabled}
      title={o.title}
      onclick={() => !on && onChange?.(o.value)}
      onkeydown={onKey}>{o.label}</button
    >
  {/each}
</div>

<style>
  .seg {
    display: inline-flex;
    flex: none;
    gap: var(--sp-4);
    height: 32px;
  }
  .seg.sm {
    height: 28px;
    gap: var(--sp-3);
  }
  button {
    position: relative;
    display: grid;
    place-items: center;
    padding: 0 2px;
    border-radius: 0;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    font-weight: 500;
    white-space: nowrap;
  }
  .seg.sm button {
    font-size: var(--fs-small);
  }
  @media (pointer: fine) {
    button:hover:not(.on):not(:disabled) {
      color: var(--text);
    }
  }
  button.on {
    color: var(--text);
    font-weight: 600;
  }
  /* The rule under the chosen word: as wide as the word, in the accent. */
  button.on::after {
    content: "";
    position: absolute;
    inset-inline: 2px;
    bottom: 2px;
    height: 2px;
    border-radius: 2px;
    background: var(--accent-hover);
  }
  button:disabled {
    opacity: 0.45;
  }
  button:focus-visible {
    outline-offset: 2px;
    border-radius: var(--radius-sm);
  }
  @media (pointer: coarse), (max-width: 768px) {
    .seg {
      height: 40px;
    }
    button.on::after {
      bottom: 5px;
    }
  }
</style>
