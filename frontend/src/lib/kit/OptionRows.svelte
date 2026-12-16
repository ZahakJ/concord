<script>
  // A choice of one among a few, each on its own row: what it is, an optional
  // line about it, and a check at the trailing end of the chosen one.
  //
  //   <OptionRows label="Availability" value={presence}
  //     options={[{ value: "online", label: "Online", dot: "#3fb46a" }, …]}
  //     onChange={(v) => (presence = v)} />
  //
  // This is what a set of bordered option tiles becomes: the rows share one
  // leading line and one trailing line, there is no box round any of them,
  // and the chosen one is told by the check and full ink, never by a tinted
  // tile. Use Segmented when the options are two to four short words that fit
  // one line; use this when they carry a dot, an icon or a sentence.
  //
  // It is a radio group: one Tab stop, arrows move and choose, Home/End jump.
  // An option's `dot` is a colour drawn as a small disc before its label;
  // `sub` is its one-line description; `disabled` greys it.
  import Icon from "../../Icon.svelte";
  let { options = [], value, onChange, label = "", disabled = false } = $props();
  let el = $state(null);

  const same = (a, b) => String(a ?? "") === String(b ?? "");

  function onKey(e) {
    const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    let at = options.findIndex((o) => same(o.value, value));
    if (step) at = (Math.max(at, 0) + step + options.length) % options.length;
    else if (e.key === "Home") at = 0;
    else if (e.key === "End") at = options.length - 1;
    else return;
    e.preventDefault();
    const next = options[at];
    if (!next || next.disabled) return;
    onChange?.(next.value);
    el?.querySelectorAll("button")[at]?.focus();
  }
</script>

<div class="k-opts" role="radiogroup" aria-label={label || undefined} aria-disabled={disabled || undefined} bind:this={el}>
  {#each options as o (String(o.value))}
    {@const on = same(o.value, value)}
    <button
      type="button"
      role="radio"
      aria-checked={on}
      tabindex={on || (value == null && o === options[0]) ? 0 : -1}
      class="k-opt"
      class:on
      disabled={disabled || o.disabled}
      onclick={() => !on && onChange?.(o.value)}
      onkeydown={onKey}
    >
      {#if o.dot}<span class="k-dot" style:background={o.dot} aria-hidden="true"></span>{/if}
      <span class="k-txt">
        <span class="k-lbl">{o.label}</span>
        {#if o.sub}<span class="k-sub">{o.sub}</span>{/if}
      </span>
      <span class="k-tick" aria-hidden="true">{#if on}<Icon name="check" size={15} />{/if}</span>
    </button>
  {/each}
</div>

<style>
  .k-opts {
    display: flex;
    flex-direction: column;
  }
  .k-opt {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    inline-size: 100%;
    min-block-size: 40px;
    padding: 6px 0;
    border: 0;
    border-radius: 0;
    background: transparent;
    color: var(--text-muted);
    font-weight: 400;
    text-align: start;
    cursor: pointer;
  }
  :global(:root[data-phone]) .k-opt {
    min-block-size: 48px;
  }
  .k-opt + .k-opt {
    border-block-start: 1px solid var(--hairline);
  }
  .k-opt.on {
    color: var(--text);
  }
  .k-opt:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
  @media (pointer: fine) {
    .k-opt:hover:not(:disabled) {
      color: var(--text);
    }
  }
  .k-dot {
    flex: none;
    inline-size: 9px;
    block-size: 9px;
    border-radius: 50%;
  }
  .k-txt {
    flex: 1;
    min-inline-size: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .k-lbl {
    font-size: var(--fs-ui);
    line-height: 1.35;
  }
  .k-opt.on .k-lbl {
    font-weight: 600;
  }
  .k-sub {
    font-size: var(--fs-compact);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .k-tick {
    flex: none;
    display: grid;
    place-items: center;
    inline-size: 20px;
    color: var(--accent-hover);
  }
  .k-opt:focus-visible {
    outline: var(--focus-ring);
    outline-offset: 2px;
    border-radius: var(--radius-sm);
  }
</style>
