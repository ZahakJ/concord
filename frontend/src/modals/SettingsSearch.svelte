<script>
  // Search across every setting, in the rail on a desktop and at the top of the
  // settings list on a phone. One box, results under it, a pick goes to the
  // page and lights the row (lib/settingsearch.js does the landing).
  //
  // It is a combobox over a listbox: the caret stays in the box while ↑/↓ move
  // the highlight, Enter takes it, Escape clears the box before it ever closes
  // the dialog. That is how a search field behaves everywhere else in the app
  // and how a screen reader expects one to.
  //
  // type="text", not "search": the WebView's own clear button and its search
  // styling fight the app's, and nothing else here wants them.
  import Icon from "../Icon.svelte";
  import Kbd from "../Kbd.svelte";
  import { S, switchPanel, openPanel } from "../lib/state.svelte.js";
  import { asksLazily } from "../lib/notify.js";
  import { searchSettings, requestJump, takeJump, runJump, topSettingsRoot } from "../lib/settingsearch.js";

  let { query = $bindable(""), variant = "rail", input = $bindable(null) } = $props();

  const listId = `set-results-${Math.random().toString(36).slice(2, 8)}`;
  // Rows only some installs draw are offered only where they are drawn.
  const has = (w) =>
    w === "mobile" ? S.isMobile : w === "native" ? asksLazily() : w === "ownaddress" ? location.hostname.endsWith(".localhost") : true;
  const results = $derived(searchSettings(query, { has }));
  let active = $state(0);
  $effect(() => {
    void query;
    active = 0;
  });

  function go(r) {
    if (!r) return;
    requestJump(r);
    const here = S.modal?.kind;
    query = "";
    if (here === r.kind) {
      // Already standing on the page: nothing will mount to collect the
      // wish, so land now.
      const j = takeJump(r.kind);
      if (j) runJump(topSettingsRoot, j.title, { reduced: reduced() });
    } else if (S.isMobile) {
      openPanel(r.kind, "settings");
    } else {
      switchPanel(r.kind);
    }
  }
  const reduced = () => document.documentElement.dataset.motion === "reduced";

  function onKey(e) {
    if (e.key === "ArrowDown" && results.length) {
      e.preventDefault();
      active = (active + 1) % results.length;
    } else if (e.key === "ArrowUp" && results.length) {
      e.preventDefault();
      active = (active - 1 + results.length) % results.length;
    } else if (e.key === "Enter") {
      e.preventDefault();
      go(results[active]);
    } else if (e.key === "Escape" && query) {
      // The first Escape is the box's; only an empty box lets it reach the
      // dialog.
      e.preventDefault();
      e.stopPropagation();
      query = "";
    }
  }
</script>

<div class="set-search {variant}" role="search">
  <label class="box">
    <Icon name="search" size={14} />
    <input
      bind:this={input}
      bind:value={query}
      type="text"
      role="combobox"
      aria-label="Search settings"
      aria-autocomplete="list"
      aria-expanded={!!query}
      aria-controls={listId}
      aria-activedescendant={query && results.length ? `${listId}-${active}` : undefined}
      placeholder="Search settings"
      autocomplete="off"
      spellcheck="false"
      enterkeyhint="go"
      data-no-initial-focus
      onkeydown={onKey}
    />
    {#if query}
      <button type="button" class="clear" aria-label="Clear search" onclick={() => ((query = ""), input?.focus())}>
        <Icon name="close" size={12} />
      </button>
    {:else if variant === "rail"}
      <span class="hint" aria-hidden="true"><Kbd>/</Kbd></span>
    {/if}
  </label>

  {#if query}
    <ul class="results" id={listId} role="listbox" aria-label="Matching settings">
      {#each results as r, i (r.kind + r.title)}
        <!-- svelte-ignore a11y_click_events_have_key_events -->
        <li
          id="{listId}-{i}"
          role="option"
          aria-selected={i === active}
          class:active={i === active}
          onclick={() => go(r)}
          onpointermove={() => (active = i)}
        >
          <span class="tile" aria-hidden="true"><Icon name={r.icon} size={14} /></span>
          <span class="t">
            <span class="rt">{r.title}</span>
            <span class="rp">{r.page}</span>
          </span>
        </li>
      {/each}
    </ul>
    {#if !results.length}
      <p class="none" role="status">Nothing in Settings matches “{query}”.</p>
    {/if}
  {/if}
</div>

<style>
  .set-search {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    flex: none;
  }
  .box {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    height: 34px;
    padding: 0 var(--sp-2) 0 10px;
    border-radius: var(--radius-sm);
    background: var(--bg-input);
    border: 1px solid var(--hairline);
    color: var(--text-muted);
    cursor: text;
    transition:
      border-color var(--dur-quick) ease,
      background var(--dur-quick) ease;
  }
  .box:focus-within {
    border-color: var(--accent);
    background: var(--bg-elevated);
  }
  .box input {
    flex: 1;
    min-width: 0;
    height: 100%;
    padding: 0;
    border: 0;
    outline: none;
    background: transparent;
    color: var(--text);
    font: inherit;
    font-size: var(--fs-ui);
  }
  /* The box draws the focus edge; the field inside it does not draw a second. */
  .box input:focus,
  .box input:focus-visible {
    outline: none;
  }
  .box input::placeholder {
    color: var(--text-muted);
  }
  .hint {
    flex: none;
    display: inline-flex;
  }
  .clear {
    flex: none;
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    padding: 0;
    border-radius: 999px;
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .clear:hover {
    color: var(--text);
  }

  .results {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .results li {
    display: flex;
    align-items: center;
    gap: 10px;
    min-height: 40px;
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-sm);
    cursor: pointer;
    color: var(--text);
  }
  .results li.active {
    background: var(--bg-3);
  }
  .tile {
    flex: none;
    display: grid;
    place-items: center;
    width: 26px;
    height: 26px;
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--text) 7%, transparent);
    color: var(--text-muted);
  }
  .results li.active .tile {
    background: var(--accent);
    color: var(--accent-fg);
  }
  .t {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .rt {
    font-size: var(--fs-ui);
    font-weight: 500;
    line-height: 1.3;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .rp {
    font-size: var(--fs-small);
    color: var(--text-muted);
    line-height: 1.3;
  }
  .none {
    margin: 0;
    padding: var(--sp-2);
    font-size: var(--fs-compact);
    color: var(--text-muted);
    line-height: 1.45;
  }

  /* The phone: a full-width field at the top of the list, 44px for a thumb,
     results as rows with room to breathe. */
  .set-search.page .box {
    height: 44px;
    border-radius: var(--radius-md);
    padding-left: var(--sp-3);
  }
  .set-search.page .results li {
    min-height: 52px;
    padding: var(--sp-2) var(--sp-3);
  }
  .set-search.page .tile {
    width: 30px;
    height: 30px;
  }
</style>
