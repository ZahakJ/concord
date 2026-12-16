<script>
  // The app's own <select>.
  //
  // A native select drops OS chrome — its own radius, its own chevron, its own
  // type size, and on Linux its own font — into the middle of a sheet where
  // every neighbouring control is drawn by this codebase. G-E replaced the
  // three in the audio dialog by hand and G-F the import wizard's, each with a
  // Menu and a bespoke trigger; the remaining eleven live in seven files, which
  // is where hand-rolling stops being cheaper than a component.
  //
  // This is that trigger, factored out. It wraps Menu, so it inherits the whole
  // dropdown-on-desktop / bottom-sheet-on-a-phone split, the outside-click and
  // Escape handling, the navstack layer and the arrow-key walk — none of which
  // a native select gives you on a phone either.
  //
  // `options` is `[{ value, label, sub? }]`. Values are compared as strings, so
  // a numeric option list bound to a numeric variable still matches; `onPick`
  // receives the option's ORIGINAL value, not the stringified one, because a
  // caller that stored numbers wants numbers back.
  import Menu from "./Menu.svelte";
  import Icon from "./Icon.svelte";

  let {
    options = [],
    value = "",
    onPick,
    label = "Choose",
    placeholder = "",
    disabled = false,
    align = "left",
    wide = true,
    // `plain`: the chosen value as words and a chevron, no fill, for a picker
    // at the trailing end of a list row (the row is the field).
    plain = false,
  } = $props();

  const same = (a, b) => String(a ?? "") === String(b ?? "");
  const current = $derived(options.find((o) => same(o.value, value)));
</script>

{#if disabled}
  <!-- A disabled Menu trigger would still open. The control keeps its shape and
       loses its behaviour, which is what "disabled" has to mean here: the
       birthday day list is unusable until a month is picked, and an empty
       dropdown that opens is worse than one that plainly will not. -->
  <span class="pick off" class:wide class:plain aria-disabled="true">
    <span class="pick-name faint">{placeholder || label}</span>
    <span class="pick-chev"><Icon name="chevron" size={12} /></span>
  </span>
{:else}
  <Menu {label} wide={wide && !plain} align={plain ? "right" : align} name={`${label}: ${current?.label ?? (placeholder || "none")}`}>
    {#snippet trigger()}
      <span class="pick" class:wide={wide && !plain} class:plain>
        <span class="pick-name" class:faint={!current}>{current?.label ?? placeholder ?? label}</span>
        <span class="pick-chev"><Icon name="chevron" size={12} /></span>
      </span>
    {/snippet}
    {#each options as o (String(o.value))}
      <button type="button" class="menu-item" class:active={same(o.value, value)} onclick={() => onPick?.(o.value)}>
        <span class="opt-txt">
          {o.label}
          {#if o.sub}<span class="opt-sub">{o.sub}</span>{/if}
        </span>
        {#if same(o.value, value)}<span class="opt-tick" aria-hidden="true"><Icon name="check" size={13} /></span>{/if}
      </button>
    {/each}
  </Menu>
{/if}

<style>
  /* The fill app.css draws for a text input (no border), so a picker and the
     field beside it read as the same species of control. */
  .pick {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: 38px;
    padding: 8px 10px 8px 12px;
    background: var(--field);
    color: var(--text);
    border-radius: var(--radius-md);
    font-size: var(--fs-ui);
    text-align: left;
    transition:
      box-shadow var(--dur-standard) ease,
      background var(--dur-standard) ease;
  }
  .pick.wide {
    width: 100%;
  }
  .pick.off {
    opacity: 0.5;
  }
  .pick.plain {
    min-height: 0;
    padding: 6px 0 6px var(--sp-2);
    gap: 6px;
    background: transparent;
    box-shadow: none;
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  .pick.plain .pick-name {
    flex: none;
    max-width: 100%;
  }
  :global(.trigger.own:hover) .pick.plain,
  :global(.trigger.own[aria-expanded="true"]) .pick.plain {
    background: transparent;
    box-shadow: none;
    color: var(--text);
  }
  @media (pointer: fine) {
    :global(.trigger.own:hover) .pick {
      background: var(--field-hover);
    }
  }
  /* Open reads as focused: the field's accent ring. */
  :global(.trigger.own[aria-expanded="true"]) .pick {
    background: var(--field-hover);
    box-shadow: var(--field-ring);
  }
  .pick-name {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* A placeholder in a picker is a placeholder: the muted tier, as on a
     field (faint is reserved for meta). */
  .faint {
    color: var(--text-muted);
  }
  /* The shared chevron points right; a dropdown's points down. Rotating at the
     call site is the app's existing idiom for direction (MobileShell's back and
     down chevrons do the same), so there is one glyph and no second path to
     keep in sync. */
  .pick-chev {
    display: grid;
    place-items: center;
    color: var(--text-muted);
    transform: rotate(90deg);
  }
  .opt-txt {
    display: flex;
    flex-direction: column;
    gap: 1px;
    flex: 1;
    min-width: 0;
  }
  .opt-sub {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
  }
  .opt-tick {
    color: var(--accent-hover);
    font-weight: 600;
    margin-left: auto;
  }
  @media (pointer: coarse), (max-width: 768px) {
    .pick {
      min-height: var(--tap-min);
    }
  }
</style>
