<script>
  // ExpressPanel — the phone dock's emoji and GIF panel.
  //
  // A tab row (Emoji | GIF, and search) over the body. Search does not use the
  // composer's field: the row turns into its own search field, the keyboard
  // comes up for it, and the panel shrinks to a strip on top of the keyboard
  // (ComposerDock draws that; `strip` says this is it). A pick lands in the
  // composer and the panel stays, so a run of emoji, or a GIF and then words,
  // needs no reopening.
  import { flushSync } from "svelte";
  import Icon from "./Icon.svelte";
  import EmojiPicker from "./EmojiPicker.svelte";
  import { expressTab, isSearch } from "./lib/dock.js";

  // mode: the dock state (emoji, gif, or their .search). onEvent: a dock event
  // (tabEmoji, tabGif, tapSearch, searchBack). onEmoji: insert at the caret.
  // gif: a snippet drawing the GIF body, given { query, strip }.
  let { mode, strip = false, cramped = false, onEvent, onEmoji, gif = null } = $props();

  const tab = $derived(expressTab(mode));
  const searching = $derived(isSearch(mode));
  // One query per tab, kept across the strip and the full panel.
  let queries = $state({ emoji: "", gif: "" });
  const query = $derived(queries[tab]);

  let inputEl = $state(null);
  function openSearch() {
    onEvent?.("tapSearch");
    // Inside the tap, so the keyboard comes up for the field.
    flushSync();
    inputEl?.focus({ preventScroll: true });
  }
  function closeSearch() {
    inputEl?.blur();
    onEvent?.("searchBack");
  }
  // Back in the full panel (the IME's own back, or the arrow): the field lets
  // go, so the keyboard stays down.
  $effect(() => {
    if (!searching && inputEl && document.activeElement === inputEl) inputEl.blur();
  });

  const tabs = [
    { id: "emoji", label: "Emoji" },
    { id: "gif", label: "GIF" },
  ];
  function chooseTab(id) {
    if (id === tab) return;
    onEvent?.(id === "gif" ? "tabGif" : "tabEmoji");
  }
  // Arrow keys walk the tablist, as a tablist should.
  function tabKey(e) {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    chooseTab(tab === "emoji" ? "gif" : "emoji");
  }
</script>

<div class="express" class:strip class:cramped>
  <div class="xrow" class:searching>
      {#if searching}
        <div class="xsearch" role="search">
          <button type="button" class="xicon" aria-label="Back to {tab === 'gif' ? 'GIFs' : 'emoji'}" onclick={closeSearch}>
            <Icon name="back" size={20} />
          </button>
          <input
            bind:this={inputEl}
            class="xfield"
            type="search"
            enterkeyhint="search"
            autocomplete="off"
            placeholder={tab === "gif" ? "Search GIFs" : "Search emoji"}
            aria-label={tab === "gif" ? "Search GIFs" : "Search emoji"}
            value={query}
            oninput={(e) => (queries = { ...queries, [tab]: e.currentTarget.value })}
            onkeydown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                closeSearch();
              }
            }}
          />
          {#if query}
            <button
              type="button"
              class="xicon"
              aria-label="Clear the search"
              onpointerdown={(e) => e.preventDefault()}
              onclick={() => (queries = { ...queries, [tab]: "" })}
            >
              <Icon name="close" size={16} />
            </button>
          {/if}
        </div>
      {:else}
        <div class="xseg" role="tablist" aria-label="Emoji or GIF" tabindex="-1" onkeydown={tabKey}>
          {#each tabs as t (t.id)}
            <button
              type="button"
              role="tab"
              class="xtab"
              class:on={tab === t.id}
              aria-selected={tab === t.id}
              tabindex={tab === t.id ? 0 : -1}
              onclick={() => chooseTab(t.id)}
            >
              <span class="xtab-face">{t.label}</span>
            </button>
          {/each}
          <span class="xseg-thumb" class:right={tab === "gif"} aria-hidden="true"></span>
        </div>
        {#if query}
          <!-- A query kept from the strip: shown, and one tap from clearing. -->
          <button type="button" class="xquery" onclick={openSearch} aria-label="Search: {query}. Edit">
            <Icon name="search" size={14} />
            <span>{query}</span>
          </button>
        {/if}
        <button type="button" class="xicon xsearch-btn" aria-label={tab === "gif" ? "Search GIFs" : "Search emoji"} onclick={openSearch}>
          <Icon name="search" size={20} />
        </button>
      {/if}
  </div>

  {#key tab}
    <div class="xbody">
      {#if tab === "emoji"}
        <EmojiPicker docked {strip} {query} onPick={onEmoji} onClose={() => {}} />
      {:else}
        {@render gif?.({ query, strip })}
      {/if}
    </div>
  {/key}
</div>

<style>
  .express {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }
  .xrow {
    flex: none;
    height: 48px;
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 0 var(--sp-1) 0 var(--sp-2);
  }
  /* ---- Emoji | GIF ----
     Two 72-wide, 48-high targets; the visible track is a 34-high pill inside
     them, and the selected face is a thumb that slides between the two. */
  .xseg {
    position: relative;
    display: flex;
    height: 48px;
    align-items: center;
    outline: none;
  }
  .xseg::before {
    content: "";
    position: absolute;
    inset: 7px 0;
    border-radius: 999px;
    background: var(--bg-3);
  }
  .xtab {
    position: relative;
    z-index: 1;
    width: 72px;
    height: 48px;
    padding: 0;
    display: grid;
    place-items: center;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-ui);
    font-weight: 600;
    letter-spacing: 0.01em;
    -webkit-tap-highlight-color: transparent;
    -webkit-user-select: none;
    user-select: none;
    transition: color var(--dur-quick) var(--ease-out);
  }
  .xtab.on {
    color: var(--text);
  }
  .xseg-thumb {
    position: absolute;
    top: 10px;
    left: 3px;
    width: 66px;
    height: 28px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--bg-3), white 9%);
    box-shadow:
      inset 0 0 0 1px color-mix(in srgb, var(--border-strong) 55%, transparent),
      0 1px 2px rgba(0, 0, 0, 0.25);
    transition: transform var(--dur-standard) var(--ease-out);
  }
  .xseg-thumb.right {
    transform: translateX(72px);
  }
  :global(:root[data-theme="light"][data-ground="light"]) .xseg-thumb {
    background: #fff;
  }
  .xtab:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -6px;
    border-radius: 999px;
  }
  .xicon {
    flex: none;
    width: 48px;
    height: 48px;
    padding: 0;
    display: grid;
    place-items: center;
    background: transparent;
    color: var(--text-muted);
    border-radius: 50%;
    -webkit-tap-highlight-color: transparent;
  }
  .xicon:active {
    background: var(--accent-soft);
    color: var(--text);
  }
  .xsearch-btn {
    margin-left: auto;
  }
  .xquery {
    min-width: 0;
    max-width: 50%;
    height: 32px;
    margin-left: auto;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 0 12px;
    border-radius: 999px;
    background: var(--accent-soft);
    color: var(--accent-hover);
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  .xquery span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .xquery + .xsearch-btn {
    margin-left: 0;
  }
  /* ---- the search row ---- */
  .xsearch {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 2px;
    animation: xin 140ms var(--ease-out);
  }
  .xfield {
    flex: 1;
    min-width: 0;
    height: 36px;
    padding: 0 14px;
    border: none;
    border-radius: 18px;
    background: var(--bg-3);
    color: var(--text);
    font-size: 16px; /* no zoom on focus */
  }
  .xfield::-webkit-search-cancel-button {
    display: none;
  }
  .xfield:focus {
    outline: none;
    box-shadow: inset 0 0 0 1.5px color-mix(in srgb, var(--accent) 60%, transparent);
  }
  .xbody {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    animation: xin 140ms var(--ease-out);
  }
  @keyframes xin {
    from {
      opacity: 0;
      transform: translateY(8px);
    }
  }
  .strip .xbody {
    animation: none;
  }
  /* A cramped screen: the field and the results share one row, so the strip
     is no taller than the results (56 for emoji, 96 for GIFs). */
  .express.strip.cramped {
    flex-direction: row;
    align-items: center;
  }
  .express.strip.cramped .xrow {
    flex: 0 0 46%;
    padding-right: 0;
  }
  .express.strip.cramped .xbody {
    align-self: stretch;
  }
  :global(:root[data-motion="reduced"]) .xbody,
  :global(:root[data-motion="reduced"]) .xsearch {
    animation: xfade 80ms linear;
  }
  :global(:root[data-motion="reduced"]) .xseg-thumb {
    transition: none;
  }
  @keyframes xfade {
    from {
      opacity: 0;
    }
  }
</style>
