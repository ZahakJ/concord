<script>
  // ListRow — the one list row (docs/SETTINGS-DESIGN.md §Kit).
  //
  // Leading (avatar or icon), a primary line, an optional secondary line, and
  // trailing meta or a control. 56px with one line, 64px with two (phone),
  // 44/52px on desktop. In select mode the leading slot becomes a check and a
  // tap toggles; a long-press (touch) or a right-click asks to enter it.
  // Logical properties throughout, so it mirrors in RTL. class="k-compact"
  // makes a one-line row 48px (40px on desktop), for long lists.
  //
  //   primary, secondary  text
  //   meta                trailing text (standing, a count, a time)
  //   selecting, selected select mode and this row's state
  //   onTap, onLongPress  handlers; onLongPress enters select mode
  //   danger              a destructive row (red text, no leading tint)
  //   leading, trailing   snippets
  import { longpress } from "../touch.js";

  let {
    primary,
    secondary = "",
    meta = "",
    metaTitle = undefined,
    selecting = false,
    selected = false,
    danger = false,
    label = "",
    onTap = undefined,
    onLongPress = undefined,
    leading = undefined,
    trailing = undefined,
    class: cls = "",
    ...rest
  } = $props();

  let pressedAt = 0;
  function tap(e) {
    if (Date.now() - pressedAt < 600) return; // the click a lifted long-press makes
    onTap?.(e.currentTarget, e);
  }
  function long(e) {
    if (!onLongPress) return;
    pressedAt = Date.now();
    onLongPress(e?.target?.closest?.(".k-row") || null, e);
  }
</script>

<div
  class="k-row {cls}"
  class:two={!!secondary}
  class:sel={selected}
  class:danger
  role="listitem"
  tabindex={onTap ? 0 : undefined}
  data-menu-row
  use:longpress={{ handler: long }}
  oncontextmenu={onLongPress ? (e) => (e.preventDefault(), long(e)) : undefined}
  onclick={onTap ? tap : undefined}
  onkeydown={onTap ? (e) => (e.key === "Enter" || e.key === " ") && (e.preventDefault(), onTap(e.currentTarget, e)) : undefined}
  {...rest}
>
  {#if selecting}
    <span class="k-check" role="checkbox" aria-checked={selected} aria-label={label ? `Select ${label}` : "Select"}>
      {#if selected}
        <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true"><path d="M3.5 8.5l3 3 6-7" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" /></svg>
      {/if}
    </span>
  {:else if leading}
    <span class="k-lead">{@render leading()}</span>
  {/if}
  <span class="k-txt">
    <span class="k-1">{primary}</span>
    {#if secondary}<span class="k-2">{secondary}</span>{/if}
  </span>
  {#if meta}<span class="k-meta" title={metaTitle}>{meta}</span>{/if}
  {#if trailing && !selecting}<span class="k-trail">{@render trailing()}</span>{/if}
</div>

<style>
  .k-row {
    position: relative;
    display: flex;
    align-items: center;
    gap: var(--sp-4);
    min-block-size: 56px;
    padding-block: var(--sp-2);
    padding-inline: var(--sp-3);
    border-radius: var(--radius-md);
    color: var(--text);
    -webkit-tap-highlight-color: transparent;
    transition: background var(--dur-quick) ease;
  }
  .k-row[tabindex] {
    cursor: pointer;
  }
  .k-row.two {
    min-block-size: 64px;
  }
  /* Compact: one-line rows in long lists (roles, channels). */
  .k-row:global(.k-compact):not(.two) {
    min-block-size: 48px;
    padding-block: var(--sp-1);
  }
  :global(:root:not([data-phone])) .k-row:global(.k-compact):not(.two) {
    min-block-size: 40px;
  }
  :global(:root:not([data-phone])) .k-row {
    min-block-size: 44px;
    padding-block: 6px;
  }
  :global(:root:not([data-phone])) .k-row.two {
    min-block-size: 52px;
  }
  :global(:root:not([data-phone])) .k-row[tabindex]:hover {
    background: var(--bg-hover);
  }


  .k-row[tabindex]:active,
  .k-row:global(.lp-press) {
    background: var(--bg-hover);
  }
  .k-row.sel {
    background: var(--accent-soft);
  }
  .k-row:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }
  .k-lead {
    flex: none;
    display: grid;
    place-items: center;
    color: var(--text-muted);
  }
  .k-check {
    flex: none;
    inline-size: 40px;
    block-size: 40px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    border: 2px solid var(--border-strong);
    color: var(--accent-fg);
  }
  :global(:root:not([data-phone])) .k-check {
    inline-size: 28px;
    block-size: 28px;
  }


  .k-row.sel .k-check {
    border-color: transparent;
    background: var(--accent);
  }
  .k-txt {
    flex: 1;
    min-inline-size: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .k-1 {
    font-size: var(--fs-ui);
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .k-row.danger .k-1 {
    color: var(--danger-text);
  }
  .k-2 {
    font-size: var(--fs-compact);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .k-meta {
    flex: none;
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .k-trail {
    flex: none;
    display: flex;
    align-items: center;
  }
</style>
