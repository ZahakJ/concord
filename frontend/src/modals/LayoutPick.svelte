<script>
  // LayoutPick — a text channel's layout, Timeline or Dashboard
  // (docs/CHANNEL-PANELS.md §12.3), as two cards that each draw what the
  // channel will look like. A radio group: one Tab stop, arrows move and
  // choose.
  import Icon from "../Icon.svelte";
  import { LAYOUTS } from "../lib/dashboard.js";

  let { value = "", disabled = false, onPick } = $props();

  function key(e) {
    const d = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    if (!d || disabled) return;
    e.preventDefault();
    const i = (LAYOUTS.findIndex((l) => l.id === value) + d + LAYOUTS.length) % LAYOUTS.length;
    onPick?.(LAYOUTS[i].id);
    e.currentTarget.parentElement.children[i]?.focus();
  }
</script>

<div class="pick" role="radiogroup" aria-label="Layout">
  {#each LAYOUTS as l (l.id)}
    <button
      type="button"
      role="radio"
      class="opt"
      class:sel={value === l.id}
      aria-checked={value === l.id}
      tabindex={value === l.id ? 0 : -1}
      {disabled}
      onclick={() => onPick?.(l.id)}
      onkeydown={key}
    >
      <span class="art" aria-hidden="true">
        {#if l.id === ""}
          {#each [74, 52, 88, 40] as w, i (i)}
            <span class="msg"><i></i><b style:width="{w}%"></b></span>
          {/each}
        {:else}
          <span class="tiles">
            {#each [[3, 2, 1, 4], [1, 3, 2, 1], [2, 0, 1, 3]] as segs, i (i)}
              <span class="t" class:tall={i === 0}>
                <span class="strip">{#each segs as n, j (j)}{#if n}<i class="s{j}" style:flex-grow={n}></i>{/if}{/each}</span>
                <b></b><b></b>{#if i === 0}<b></b><b></b>{/if}
              </span>
            {/each}
          </span>
        {/if}
      </span>
      <span class="cap">
        <Icon name={l.icon} size={14} />
        <span class="name">{l.label}</span>
        {#if value === l.id}<span class="tick"><Icon name="check" size={13} /></span>{/if}
      </span>
      <span class="hint">{l.hint}</span>
    </button>
  {/each}
</div>

<style>
  .pick {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: var(--sp-2);
  }
  .opt {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 6px;
    padding: 8px 8px 10px;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-2);
    color: var(--text-muted);
    text-align: start;
    cursor: pointer;
    transition:
      border-color var(--dur-quick) var(--ease-out),
      box-shadow var(--dur-quick) var(--ease-out);
  }
  .opt:hover:not(:disabled) {
    border-color: var(--border-strong);
  }
  /* The ring is a shadow, so choosing does not move the other card. */
  .opt.sel {
    border-color: transparent;
    box-shadow: inset 0 0 0 2px var(--accent-hover, var(--accent));
    color: var(--text);
  }
  .opt:disabled {
    cursor: default;
    opacity: 0.7;
  }
  .art {
    display: flex;
    flex-direction: column;
    justify-content: flex-end;
    gap: 5px;
    height: 84px;
    padding: 10px;
    border-radius: calc(var(--radius-md) - 3px);
    background: var(--bg-3);
    overflow: hidden;
  }
  .msg {
    display: flex;
    align-items: center;
    gap: 6px;
  }
  .msg i {
    flex: none;
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: color-mix(in srgb, var(--text) 22%, transparent);
  }
  .msg b,
  .t b {
    height: 5px;
    border-radius: var(--radius-pill);
    background: color-mix(in srgb, var(--text) 16%, transparent);
  }
  .tiles {
    display: grid;
    grid-template-columns: 1fr 1fr;
    grid-auto-rows: 1fr;
    gap: 5px;
    height: 100%;
  }
  .t {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding: 5px;
    border-radius: 4px;
    background: var(--bg-2);
    border: 1px solid var(--hairline);
    overflow: hidden;
  }
  .t.tall {
    grid-row: span 2;
  }
  .t b:nth-of-type(2n) {
    width: 70%;
  }
  .strip {
    display: flex;
    gap: 1px;
    height: 3px;
    border-radius: var(--radius-pill);
    overflow: hidden;
    margin-bottom: 1px;
  }
  .strip i {
    height: 100%;
  }
  .s0 {
    background: var(--border-strong);
  }
  .s1 {
    background: var(--warn);
  }
  .s2 {
    background: var(--aurora-2);
  }
  .s3 {
    background: var(--accent);
  }
  .cap {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 2px 2px 0;
    color: var(--text);
  }
  .name {
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  .tick {
    margin-inline-start: auto;
    color: var(--accent);
    display: inline-flex;
  }
  .hint {
    padding: 0 2px;
    font-size: var(--fs-small);
    line-height: 1.4;
    color: var(--text-muted);
  }
</style>
