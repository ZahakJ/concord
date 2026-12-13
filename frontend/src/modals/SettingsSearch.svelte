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

  // `shortcut`: this box answers "/" and Ctrl/⌘+F. Only one box in a dialog
  // asks for it (the rail's on a page, the overview's on the overview).
  let { query = $bindable(""), variant = "rail", input = $bindable(null), shortcut = false, onexit = null } = $props();
  let root = $state(null);

  // "/" from anywhere in Settings, and Ctrl/⌘+F (which outside a dialog is
  // message search, and is refused while one covers the app), put the caret in
  // the box. "/" only when nothing is being typed into.
  function onWindowKey(e) {
    if (!shortcut || !input) return;
    const t = e.target;
    const typing = t instanceof HTMLElement && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
    const mod = e.ctrlKey || e.metaKey;
    if ((e.key === "/" && !typing && !mod && !e.altKey) || (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "f")) {
      // Only the topmost dialog's box answers.
      const dialogs = document.querySelectorAll('[data-modal-overlay] [role="dialog"]');
      if (!root || dialogs[dialogs.length - 1] !== root.closest('[role="dialog"]')) return;
      e.preventDefault();
      input.focus();
      input.select();
    }
  }

  const listId = `set-results-${Math.random().toString(36).slice(2, 8)}`;
  // Rows only some installs draw are offered only where they are drawn.
  const has = (w) => (w === "mobile" ? S.isMobile : w === "native" ? asksLazily() : true);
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
    if (e.key === "ArrowDown" && !query && onexit) {
      e.preventDefault();
      onexit();
    } else if (e.key === "ArrowDown" && results.length) {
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

<svelte:window onkeydown={onWindowKey} />

<div class="set-search {variant}" role="search" bind:this={root}>
  <label class="box">
    <Icon name="search" size={variant === "hero" ? 18 : 14} />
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
      placeholder={variant === "hero" ? "Search settings — try “dark mode” or “ringtone”" : "Search settings"}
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
    {:else if variant !== "page"}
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
          <span class="tile" style:--hue={r.hue || null} aria-hidden="true"><Icon name={r.icon} size={variant === "rail" ? 14 : 16} /></span>
          <span class="t">
            <span class="rt">{r.title}</span>
            <span class="rp">{r.page}</span>
          </span>
          {#if variant !== "rail"}<span class="go" aria-hidden="true"><Icon name="chevron" size={14} /></span>{/if}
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
    box-shadow: none;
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
    width: 22px;
    height: 22px;
    min-width: 22px;
    min-height: 22px;
    align-self: center;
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
  /* The page's own colour, the same tile the rail and the overview draw, so
     a result says where it lives before its second line is read. */
  .tile {
    flex: none;
    display: grid;
    place-items: center;
    width: 26px;
    height: 26px;
    border-radius: var(--radius-sm);
    background: linear-gradient(160deg, color-mix(in srgb, var(--hue, var(--accent)) 78%, #fff), var(--hue, var(--accent)));
    color: #fff;
  }
  .go {
    flex: none;
    margin-left: auto;
    display: grid;
    color: var(--text-faint);
    opacity: 0;
    transition: opacity var(--dur-quick) ease;
  }
  .results li.active .go {
    opacity: 1;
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

  /* The phone gets the same box as the overview, 48px for a thumb. */
  /* The overview: the box is the first thing on the page and is drawn like it,
     tall, rounded, lifted; results come up under it as one card. */
  .set-search.hero .box,
  .set-search.page .box {
    height: 48px;
    padding: 0 var(--sp-3) 0 var(--sp-4);
    gap: var(--sp-3);
    border-radius: var(--radius-lg);
    background: var(--bg-input);
    border-color: var(--border);
    box-shadow: 0 1px 2px color-mix(in srgb, #000 8%, transparent);
  }
  .set-search.hero .box input,
  .set-search.page .box input {
    font-size: var(--fs-body);
  }
  .set-search.hero .box:focus-within,
  .set-search.page .box:focus-within {
    border-color: var(--accent);
    box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent) 22%, transparent);
  }
  .set-search.hero .results,
  .set-search.page .results {
    padding: var(--sp-1);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background: color-mix(in srgb, var(--bg-3) 35%, var(--bg-elevated));
  }
  .set-search.hero .results li,
  .set-search.page .results li {
    min-height: 54px;
    gap: var(--sp-3);
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
  }
  .set-search.hero .tile,
  .set-search.page .tile {
    width: 32px;
    height: 32px;
    border-radius: 9px;
  }
  .set-search.hero .rt,
  .set-search.page .rt {
    font-size: var(--fs-body);
  }
</style>
