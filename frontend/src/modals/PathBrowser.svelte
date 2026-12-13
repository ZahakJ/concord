<script>
  // The in-app path browser: what the import wizard shows where no native
  // chooser can be opened (a browser tab served by a core with no desktop
  // portal, zenity, Finder or Explorer to ask), and what anyone can switch to
  // where one can.
  //
  // The listing comes from the core (BrowseDir, internal/pathpick): names,
  // sizes and times, under the home and the mounted data disks and nowhere
  // else. Folders whose names look like a chat export carry a badge and sort
  // first. Everything is reachable from the keyboard: arrows move, Enter opens
  // a folder or takes a file, Backspace goes up, typing a name jumps to it,
  // and / or Ctrl+F filters.
  import Icon from "../Icon.svelte";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import {
    visibleEntries,
    rowDetail,
    rowDate,
    choosable,
    moveCursor,
    typeAhead,
    fitCrumbs,
    baseName,
    homeRel,
  } from "../lib/pathpicker.js";

  let { start = "", places = [], recent = [], home = "", cancelLabel = "Back", onChoose, onCancel } = $props();

  let listing = $state(null);
  let loading = $state(false);
  let error = $state("");
  let filter = $state("");
  let showHidden = $state(false);
  let cursor = $state(-1);
  let crumbMenu = $state(false);

  let listEl = $state();
  let filterEl = $state();

  const rows = $derived(visibleEntries(listing?.entries, filter, showHidden));
  const crumbs = $derived(fitCrumbs(listing?.crumbs || []));
  const sel = $derived(cursor >= 0 ? rows[cursor] : null);
  // What "Use" takes: the row under the cursor when it can be the answer, or
  // else the folder being looked at.
  const target = $derived(
    sel && choosable(sel)
      ? { path: sel.path, file: !sel.dir, export: !!sel.export, name: sel.name }
      : listing
        ? { path: listing.path, file: false, export: !!listing.export, name: baseName(listing.path) }
        : null,
  );

  let seq = 0;
  async function open(path, focusName = "") {
    const mine = ++seq;
    loading = true;
    error = "";
    try {
      const l = await api.browseDir(path || "", showHidden);
      if (mine !== seq) return;
      listing = l;
      filter = "";
      crumbMenu = false;
      const vis = visibleEntries(l?.entries, "", showHidden);
      const k = focusName ? vis.findIndex((e) => e.name === focusName) : -1;
      // No row is picked on arrival, so "Use" means the folder being looked
      // at until a row is chosen; coming back up re-picks the folder left.
      cursor = k;
      queueMicrotask(() => {
        listEl?.focus({ preventScroll: true });
        scrollToCursor();
      });
    } catch (err) {
      if (mine !== seq) return;
      error = humanError(err);
      if (!listing && path) open(""); // a remembered folder that has gone: start at home
      else if (!showHidden && listing && hiddenBelowRoot(listing)) open(listing.crumbs?.[0]?.path || "");
    } finally {
      if (mine === seq) loading = false;
    }
  }

  $effect(() => {
    open(start);
  });

  // Hidden names come from the core only when asked for, so the toggle
  // reloads the folder; turning it off inside .config climbs back to the root.
  function setHidden(on) {
    showHidden = on;
    if (listing) open(listing.path);
  }

  function hiddenBelowRoot(l) {
    return (l.crumbs || []).slice(1).some((c) => c.name.startsWith("."));
  }

  function up() {
    if (listing?.parent) open(listing.parent, baseName(listing.path));
  }

  function activate(e) {
    if (!e) return;
    if (e.dir) open(e.path);
    else if (choosable(e)) onChoose?.({ path: e.path, file: true, export: !!e.export });
  }

  function use() {
    if (target) onChoose?.(target);
  }

  function scrollToCursor() {
    const el = listEl?.querySelector(`[data-row="${cursor}"]`);
    el?.scrollIntoView({ block: "nearest" });
  }

  let typed = "";
  let typedAt = 0;
  function onListKey(e) {
    if (e.altKey && e.key === "ArrowUp") {
      e.preventDefault();
      up();
      return;
    }
    const to = moveCursor(e.key, cursor, rows.length);
    if (to !== null) {
      e.preventDefault();
      cursor = to;
      scrollToCursor();
      return;
    }
    if (e.key === "Enter") {
      e.preventDefault();
      if (e.ctrlKey || e.metaKey) use();
      else activate(sel);
    } else if (e.key === "ArrowRight" && sel?.dir) {
      e.preventDefault();
      open(sel.path);
    } else if (e.key === "Backspace" || e.key === "ArrowLeft") {
      e.preventDefault();
      up();
    } else if (e.key === "/" || (e.key === "f" && (e.ctrlKey || e.metaKey))) {
      e.preventDefault();
      filterEl?.focus();
    } else if (e.key === "Escape") {
      if (filter) {
        e.preventDefault();
        e.stopPropagation();
        filter = "";
      }
    } else if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      const now = performance.now();
      typed = now - typedAt > 700 ? e.key : typed + e.key;
      typedAt = now;
      const k = typeAhead(rows, typed.length > 1 ? cursor - 1 : cursor, typed);
      if (k >= 0) {
        cursor = k;
        scrollToCursor();
      }
    }
  }

  function onFilterKey(e) {
    if (e.key === "ArrowDown" || e.key === "Enter") {
      e.preventDefault();
      cursor = rows.length ? 0 : -1;
      listEl?.focus();
      if (e.key === "Enter" && rows.length === 1) activate(rows[0]);
    } else if (e.key === "Escape" && filter) {
      e.preventDefault();
      e.stopPropagation();
      filter = "";
    }
  }

  $effect(() => {
    // A filter that leaves the cursor past the end pulls it back.
    if (cursor >= rows.length) cursor = rows.length - 1;
  });

  const placeIcon = (k) =>
    ({ home: "home", downloads: "download", documents: "docpen", desktop: "screen", drive: "drive" })[k] ||
    "folder";
  const here = (p) => listing?.path === p;
</script>

<div class="pb" class:loading>
  <nav class="side" aria-label="Places">
    <p class="side-h">Places</p>
    {#each places as p (p.path)}
      <button class="place" class:on={here(p.path)} onclick={() => open(p.path)} title={p.path}>
        <Icon name={placeIcon(p.kind)} size={15} />
        <span>{p.name}</span>
      </button>
    {/each}
    {#if recent.length}
      <p class="side-h">Recent</p>
      {#each recent as r (r.path)}
        <button
          class="place"
          onclick={() => (r.file ? onChoose?.({ path: r.path, file: true }) : open(r.path))}
          title={r.path}
        >
          <Icon name={r.file ? "file" : "clock"} size={15} />
          <span>{baseName(r.path)}</span>
        </button>
      {/each}
    {/if}
    <label class="hidden-tg">
      <input type="checkbox" checked={showHidden} onchange={(e) => setHidden(e.currentTarget.checked)} /> Show hidden
    </label>
  </nav>

  <div class="main">
    <div class="bar">
      <button
        class="icon-btn"
        onclick={up}
        disabled={!listing?.parent}
        aria-label="Up one folder"
        title="Up one folder (Backspace)"
      >
        <Icon name="back" size={15} />
      </button>
      <ol class="crumbs" aria-label="Folder path">
        {#each crumbs.head as c, i (c.path)}
          <li>
            {#if i > 0}<span class="sep"><Icon name="chevron" size={11} /></span>{/if}
            <button class="crumb" class:last={!crumbs.tail.length && i === crumbs.head.length - 1} onclick={() => open(c.path)}>{c.name}</button>
          </li>
        {/each}
        {#if crumbs.hidden.length}
          <li class="more-wrap">
            <span class="sep"><Icon name="chevron" size={11} /></span>
            <button class="crumb" aria-label="More folders" aria-expanded={crumbMenu} onclick={() => (crumbMenu = !crumbMenu)}>…</button>
            {#if crumbMenu}
              <div class="crumb-menu" role="menu">
                {#each crumbs.hidden as c (c.path)}
                  <button role="menuitem" onclick={() => open(c.path)}><Icon name="folder" size={13} /> {c.name}</button>
                {/each}
              </div>
            {/if}
          </li>
        {/if}
        {#each crumbs.tail as c, i (c.path)}
          <li>
            <span class="sep"><Icon name="chevron" size={11} /></span>
            <button class="crumb" class:last={i === crumbs.tail.length - 1} onclick={() => open(c.path)}>{c.name}</button>
          </li>
        {/each}
      </ol>
      <label class="filter">
        <Icon name="search" size={13} />
        <input
          bind:this={filterEl}
          bind:value={filter}
          onkeydown={onFilterKey}
          placeholder="Filter"
          aria-label="Filter this folder"
          spellcheck="false"
        />
      </label>
    </div>

    {#if listing?.export}
      <div class="here-export">
        <span class="badge"><Icon name="check" size={11} /> Export</span>
        This folder looks like a chat export.
        <button class="link" onclick={() => onChoose?.({ path: listing.path, file: false, export: true })}>Use it</button>
      </div>
    {/if}

    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <div
      class="list"
      role="listbox"
      tabindex="0"
      aria-label="Folder contents"
      aria-activedescendant={cursor >= 0 ? `pb-row-${cursor}` : undefined}
      bind:this={listEl}
      onkeydown={onListKey}
    >
      {#if error && !rows.length}
        <p class="empty err"><Icon name="alert" size={14} /> {error}</p>
      {:else if listing && !rows.length}
        <p class="empty">{filter ? `Nothing here matches “${filter}”.` : "This folder is empty."}</p>
      {/if}
      {#each rows as e, i (e.path)}
        <div
          id={`pb-row-${i}`}
          data-row={i}
          role="option"
          tabindex="-1"
          aria-selected={i === cursor}
          class="row"
          class:cur={i === cursor}
          class:dim={!choosable(e)}
          class:exp={e.export}
          onclick={() => (cursor = i)}
          ondblclick={() => activate(e)}
          onkeydown={() => {}}
        >
          <span class="ico" class:folder={e.dir}>
            <Icon name={e.dir ? "folder" : "file"} size={16} />
          </span>
          <span class="name">
            <span class="nm">{e.name}</span>
            {#if e.export}<span class="badge"><Icon name="check" size={10} /> Export</span>{/if}
          </span>
          <span class="detail">{rowDetail(e)}</span>
          <span class="date">{rowDate(e.mod)}</span>
          {#if e.dir}
            <button class="go" tabindex="-1" aria-label={`Open ${e.name}`} onclick={(ev) => { ev.stopPropagation(); open(e.path); }}>
              <Icon name="chevron" size={13} />
            </button>
          {/if}
        </div>
      {/each}
      {#if listing?.truncated}
        <p class="empty">Only the first 5,000 entries are shown. Filter to find the rest.</p>
      {/if}
    </div>

    <div class="foot">
      <div class="pick">
        {#if target}
          <Icon name={target.file ? "file" : "folder"} size={14} />
          <span class="pick-path" title={target.path}><bdi>{homeRel(target.path, home)}</bdi></span>
          {#if target.export}<span class="badge">Export</span>{/if}
        {/if}
      </div>
      <button class="ghost" onclick={onCancel}>{cancelLabel}</button>
      <button class="primary" disabled={!target} onclick={use}>
        {target?.file ? "Use this file" : "Use this folder"}
      </button>
    </div>
  </div>
</div>

<style>
  .pb {
    display: grid;
    grid-template-columns: 168px minmax(0, 1fr);
    min-height: 0;
    height: min(460px, 58vh);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    background: var(--bg-1);
    overflow: hidden;
  }
  .side {
    display: flex;
    flex-direction: column;
    gap: 1px;
    padding: var(--sp-2);
    background: var(--bg-0);
    border-right: 1px solid var(--border);
    overflow-y: auto;
  }
  .side-h {
    margin: var(--sp-2) var(--sp-2) 4px;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .side-h:first-child {
    margin-top: 2px;
  }
  .place {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    padding: 6px var(--sp-2);
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    text-align: left;
    cursor: pointer;
  }
  .place span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .place:hover {
    background: var(--bg-2);
    color: var(--text);
  }
  .place.on {
    background: var(--accent-soft);
    color: var(--text);
  }
  .place.on :global(svg) {
    color: var(--accent);
  }

  .main {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
  }
  .bar {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2);
    border-bottom: 1px solid var(--border);
  }
  .icon-btn {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    flex-shrink: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-muted);
    cursor: pointer;
  }
  .icon-btn:hover:not(:disabled) {
    background: var(--bg-2);
    color: var(--text);
  }
  .icon-btn:disabled {
    opacity: 0.35;
    cursor: default;
  }
  .crumbs {
    display: flex;
    align-items: center;
    flex: 1;
    min-width: 0;
    margin: 0;
    padding: 0;
    list-style: none;
    overflow: hidden;
  }
  .crumbs li {
    display: flex;
    align-items: center;
    min-width: 3.2em;
    flex-shrink: 1;
  }
  .crumbs li:first-child {
    flex-shrink: 0;
    min-width: 0;
  }
  .crumbs li:last-child {
    flex-shrink: 0;
    max-width: 60%;
  }
  .sep {
    display: grid;
    color: var(--text-faint);
    padding: 0 1px;
  }
  .crumb {
    min-width: 0;
    padding: 3px 6px;
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    cursor: pointer;
  }
  .crumb:hover {
    background: var(--bg-2);
    color: var(--text);
  }
  .crumb.last {
    color: var(--text);
    font-weight: 600;
  }
  .more-wrap {
    position: relative;
  }
  .crumb-menu {
    position: absolute;
    top: calc(100% + 4px);
    left: 0;
    z-index: 5;
    display: flex;
    flex-direction: column;
    min-width: 160px;
    padding: var(--sp-1);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-elevated);
    box-shadow: var(--shadow-pop);
  }
  .crumb-menu button {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 6px 8px;
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text);
    font-size: var(--fs-compact);
    text-align: left;
    cursor: pointer;
  }
  .crumb-menu button:hover {
    background: var(--bg-2);
  }
  .filter {
    display: flex;
    align-items: center;
    gap: 6px;
    width: 132px;
    flex-shrink: 0;
    padding: 0 8px;
    height: 28px;
    border: 1px solid var(--border);
    border-radius: var(--radius-pill);
    background: var(--bg-input);
    color: var(--text-faint);
  }
  .filter:focus-within {
    border-color: var(--accent);
    box-shadow: 0 0 0 3px var(--accent-soft);
  }
  .filter input {
    flex: 1;
    min-width: 0;
    padding: 0;
    border: 0;
    outline: 0;
    background: none;
    box-shadow: none;
    color: var(--text);
    font-size: var(--fs-compact);
  }

  .here-export {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: 7px var(--sp-3);
    background: var(--ok-soft);
    color: var(--text);
    font-size: var(--fs-small);
    border-bottom: 1px solid var(--border);
  }
  .link {
    margin-left: auto;
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent);
    font-weight: 600;
    font-size: var(--fs-small);
    cursor: pointer;
  }

  .list {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: var(--sp-1);
    outline: none;
  }
  .list:focus-visible .row.cur {
    box-shadow: inset 0 0 0 1.5px var(--accent);
  }
  .row {
    display: grid;
    grid-template-columns: 26px minmax(0, 1fr) auto 84px 24px;
    align-items: center;
    gap: var(--sp-2);
    height: 34px;
    padding: 0 6px 0 8px;
    border-radius: var(--radius-sm);
    color: var(--text);
    font-size: var(--fs-compact);
    cursor: default;
    user-select: none;
  }
  .row:hover {
    background: var(--bg-2);
  }
  .row.cur {
    background: var(--accent-soft);
  }
  .row.dim {
    color: var(--text-faint);
  }
  .ico {
    display: grid;
    place-items: center;
    color: var(--text-faint);
  }
  .ico.folder {
    color: var(--accent);
  }
  .row.exp .ico {
    color: var(--ok-text);
  }
  .name {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-width: 0;
  }
  .nm {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
    padding: 1px 7px 1px 6px;
    border-radius: var(--radius-pill);
    background: var(--ok-soft);
    color: var(--ok-text);
    font-size: var(--fs-tiny);
    font-weight: 600;
    letter-spacing: 0.01em;
  }
  .detail,
  .date {
    color: var(--text-faint);
    font-size: var(--fs-small);
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .date {
    text-align: right;
  }
  .go {
    display: grid;
    place-items: center;
    width: 24px;
    height: 24px;
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-faint);
    cursor: pointer;
    opacity: 0;
  }
  .row:hover .go,
  .row.cur .go {
    opacity: 1;
  }
  .go:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  .empty {
    display: flex;
    align-items: center;
    gap: 6px;
    justify-content: center;
    margin: var(--sp-6) var(--sp-3);
    color: var(--text-faint);
    font-size: var(--fs-small);
    text-align: center;
  }
  .empty.err {
    color: var(--danger-text);
  }
  .loading .list {
    opacity: 0.6;
    transition: opacity var(--dur-standard) var(--dur-quick);
  }

  .foot {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2);
    border-top: 1px solid var(--border);
    background: var(--bg-0);
  }
  .pick {
    display: flex;
    align-items: center;
    gap: 6px;
    flex: 1;
    min-width: 0;
    color: var(--text-muted);
  }
  .pick-path {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    direction: rtl;
    text-align: left;
    font-family: var(--mono-font);
    font-size: var(--fs-small);
  }
  .hidden-tg {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-top: auto;
    padding: var(--sp-2) var(--sp-2) 2px;
    color: var(--text-faint);
    font-size: var(--fs-small);
    white-space: nowrap;
    cursor: pointer;
  }

  @media (max-width: 640px) {
    .pb {
      grid-template-columns: 1fr;
      grid-template-rows: auto minmax(0, 1fr);
      height: min(560px, 68vh);
    }
    .side {
      flex-direction: row;
      gap: 6px;
      padding: var(--sp-2);
      border-right: 0;
      border-bottom: 1px solid var(--border);
      overflow-x: auto;
      scrollbar-width: none;
    }
    .side-h {
      display: none;
    }
    .place {
      width: auto;
      flex-shrink: 0;
      padding: 6px 10px;
      border: 1px solid var(--border);
      border-radius: var(--radius-pill);
    }
    .filter {
      width: 110px;
    }
    .row {
      grid-template-columns: 26px minmax(0, 1fr) auto 24px;
      height: 44px;
    }
    .date {
      display: none;
    }
    .hidden-tg {
      display: none;
    }
  }
</style>
