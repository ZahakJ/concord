<script>
  // TextRow — the labelled text field of a form page (docs/SETTINGS-DESIGN.md
  // §Kit). The label sits above the field on the card's inner line; a hint or
  // an error is one short line under it. Read-only renders the value as text,
  // not a disabled box that looks editable. `multiline` gives a textarea.
  // `leading` is a snippet before the field (a colour well, an icon).
  let {
    label,
    value = $bindable(""),
    placeholder = "",
    maxlength = undefined,
    multiline = false,
    rows = 3,
    readonly = false,
    empty = "",
    hint = "",
    error = "",
    leading = undefined,
    ...rest
  } = $props();
  const id = $props.id();
</script>

<div class="k-text" class:k-err={!!error}>
  <label class="k-lbl" for={id}>{label}</label>
  <div class="k-line">
    {#if leading}{@render leading()}{/if}
    {#if readonly}
      <span class="k-ro" class:k-none={!value} {id}>{value || empty}</span>
    {:else if multiline}
      <textarea {id} bind:value {placeholder} {maxlength} {rows} aria-invalid={!!error} {...rest}></textarea>
    {:else}
      <input {id} bind:value {placeholder} {maxlength} aria-invalid={!!error} {...rest} />
    {/if}
  </div>
  {#if error}<span class="k-hint k-errtext" role="alert">{error}</span>{:else if hint}<span class="k-hint">{hint}</span>{/if}
</div>

<style>
  .k-text {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding-block: var(--sp-3);
    text-align: start;
  }
  .k-text + :global(.k-text) {
    border-top: 1px solid var(--hairline);
  }
  .k-lbl {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .k-line {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .k-line > input,
  .k-line > textarea {
    flex: 1;
    min-inline-size: 0;
    min-block-size: 44px;
  }
  :global(:root:not([data-phone])) .k-line > input {
    min-block-size: 36px;
  }
  .k-line > textarea {
    resize: vertical;
  }
  .k-ro {
    flex: 1;
    min-block-size: 24px;
    color: var(--text);
    overflow-wrap: anywhere;
  }
  .k-ro.k-none {
    color: var(--text-faint);
  }
  .k-hint {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .k-errtext {
    color: var(--danger-text);
  }
  .k-err .k-line > :is(input, textarea) {
    box-shadow: inset 0 0 0 1.5px var(--danger);
  }
</style>
