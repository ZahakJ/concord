<script>
  // Global search results panel: filter chips, match-highlighted hits across
  // every conversation, and jump-to-message. Rendered above the feed while a
  // search is open (S.searchResults !== null) or in flight.
  import { tick } from "svelte";
  import Icon from "./Icon.svelte";
  import Avatar from "./Avatar.svelte";
  import EmptyState from "./EmptyState.svelte";
  import {
    S,
    jumpToChannel,
    jumpToArchived,
    jumpToMessage,
    memberByFpr,
    flash,
    clockOpts,
    setPref,
    archiveFace,
    appLocale,
    nameFor,
  } from "./lib/state.svelte.js";
  import { removeChip, closeSearch, insertFilter, FILTERS, searchTheRest, cancelSearchTheRest } from "./lib/search.js";
  import { coverage } from "./lib/archivefetch.js";
  import { drawnName, isMirrored } from "./lib/mirror.js";
  import { BYLINE_ARCHIVE, BYLINE_MIRROR } from "./lib/provenance.js";
  import { plainSnippet } from "./lib/snippet.js";
  import { termsRegex } from "./lib/arfold.js";
  import { syncLayer } from "./lib/navstack.svelte.js";

  const open = $derived(S.searchResults !== null || S.searchLoading || !!S.searchHint);
  // Results cover the whole feed; back closes them rather than the app.
  syncLayer("panel", () => open, closeSearch);
  const results = $derived(S.searchResults ?? []);
  // Results grouped by the conversation they are in, in the order each
  // conversation first appears: a flat list made the reader re-read the
  // "#channel · guild" tag on every row to see where they were.
  const groups = $derived.by(() => {
    const by = new Map();
    for (const m of results) {
      if (!by.has(m.channelId)) by.set(m.channelId, []);
      by.get(m.channelId).push(m);
    }
    return [...by.entries()].map(([channelId, hits]) => ({ channelId, where: whereFor(channelId), hits }));
  });

  // While results own the column, a docked inspector beside them is a third
  // column about a conversation nobody is looking at: it steps aside and comes
  // back when search closes.
  let hidInspector = false;
  $effect(() => {
    if (open && !hidInspector && S.prefs.memberPanel && !S.isMobile) {
      hidInspector = true;
      setPref("memberPanel", false);
    } else if (!open && hidInspector) {
      hidInspector = false;
      setPref("memberPanel", true);
    }
  });
  // The archive pass. It is a separate store with separate coverage, so it gets
  // its own section and its own sentence about what it actually looked at —
  // see SearchChronicle. Absent when the guild has no archive at all.
  const arc = $derived(S.searchArchive);
  const arcHits = $derived(arc?.hits ?? []);
  const unsearched = $derived(Math.max(0, (arc?.total ?? 0) - (arc?.searched ?? 0)));

  function fmtTime(iso) {
    try {
      return new Date(iso).toLocaleString(appLocale(), {
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        // Honor the 12/24h preference here too — the pref promises "the feed,
        // pins and search", and search was the one place not keeping it.
        ...clockOpts(),
      });
    } catch {
      return "";
    }
  }

  // whereFor: human label for the conversation a hit lives in — "#channel ·
  // guild" for guilds, the counterpart's name for DMs.
  function whereFor(chId) {
    for (const g of S.guilds) {
      const c = g.channels.find((x) => x.id === chId);
      if (!c) continue;
      if (g.kind === "dm") return { icon: "bubble", label: g.name || "Direct message" };
      return { icon: "hash", label: `${c.name} · ${g.name}` };
    }
    return { icon: "hash", label: "unknown channel" };
  }

  // snippet: readable preview windowed around the first matched term, so the
  // hit is visible even in a long message.
  function snippet(content) {
    // Through the shared flattener first: a result read "> **the** plan" where
    // the message says "the plan", so the one line whose whole job is to show
    // you the words you searched for was showing you the syntax around them.
    // lib/snippet.js also names a card and tokenises a fenced block, which the
    // markdown stripper alone flattens into someone's code with the newlines
    // taken out.
    const text = plainSnippet(content);
    // The core matches Arabic however it was spelled (internal/textnorm), so
    // the hit is found the same way here (lib/arfold.js), not by indexOf.
    const terms = S.searchTerms.filter(Boolean);
    const hit = terms.length ? termsRegex(terms, "i").exec(text) : null;
    const idx = hit ? hit.index : -1;
    const start = idx > 70 ? Math.max(0, idx - 40) : 0;
    let s = text.slice(start, start + 160);
    if (start > 0) s = "…" + s;
    if (start + 160 < text.length) s += "…";
    return s;
  }

  // segs: split a snippet into plain/matched runs. A single capture group
  // around the alternation makes String.split alternate miss/hit segments.
  function segs(text) {
    const terms = S.searchTerms;
    if (!terms.length) return [{ t: text, hit: false }];
    const re = termsRegex(terms);
    return text.split(re).map((t, i) => ({ t, hit: i % 2 === 1 }));
  }

  // Jump: close the panel, land in the hit's conversation, then flash the row.
  // The double-rAF runs after selectChannel's own scroll-to-bottom rAF, so the
  // jump wins the race.
  async function openResult(m) {
    const { id, channelId } = m;
    // No focus homing: the jump lands on the row and owns focus from there.
    closeSearch({ home: false });
    await jumpToMessage(channelId, id);
  }

  // An archived hit lands in the live channel the archive sits above, at the
  // top of its scrollback, which is where the archive begins. It is a jump to
  // the RIGHT PLACE rather than to the right line: seeding the archive pager at
  // an arbitrary point in history is a bigger change than this panel, and
  // landing a reader at the seam with the phrase in hand is the difference
  // between "0 results" and "here, keep scrolling".
  async function openArchiveHit(h) {
    const target = h.mapped;
    closeSearch({ home: false });
    if (!target) {
      flash("That channel wasn't mapped into this guild — open the archive to read it", "info");
      return;
    }
    // At the hit, as the Media tab opens one; an older core's hit has no id.
    if (h.id && (await jumpToArchived(target, h.id, h.nano))) return;
    await jumpToChannel(target);
    await tick();
    S.jumpToArchive = target;
  }

  function fmtNano(nano) {
    try {
      return new Date(Number(nano) / 1e6).toLocaleString(appLocale(), {
        year: "numeric",
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        ...clockOpts(),
      });
    } catch {
      return "";
    }
  }

  // The results are a list you walk with the arrows, entered from the search
  // box with ↓ (ChatHeader) and left back to it with ↑ from the first hit.
  // Before this, ↓ did nothing in the box and Tab walked the header and then
  // the feed hidden UNDER this panel; no result was reachable at all.
  function onListKey(e) {
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    const hits = [...e.currentTarget.querySelectorAll(".sp-hit")];
    const i = hits.indexOf(document.activeElement);
    if (i < 0) return;
    let next = null;
    if (e.key === "ArrowDown") next = hits[Math.min(hits.length - 1, i + 1)];
    else if (e.key === "ArrowUp") next = i === 0 ? document.querySelector(".search-box") : hits[i - 1];
    else if (e.key === "Home") next = hits[0];
    else if (e.key === "End") next = hits[hits.length - 1];
    if (!next) return;
    e.preventDefault();
    next.focus();
  }
</script>

{#if open}
  <div class="search-panel" role="region" aria-label="Search results">
    <div class="sp-head">
      <!-- A status: "11 results" is the answer to what was just typed, and
           without a live region nothing said it out loud. -->
      <span class="sp-title" role="status">
        <Icon name="search" size={13} />
        {#if S.searchLoading}
          Searching…
        {:else if S.searchHint}
          {S.searchHint}
        {:else}
          {results.length} result{results.length === 1 ? "" : "s"}
          <!-- The archived count belongs in the headline, not only in the band
               below it. A panel reading "0 results" above fifty archived
               matches is the same lie it used to tell by leaving them out. -->
          {#if arcHits.length}<span class="sp-plus">+ {arcHits.length} archived</span>{/if}
        {/if}
      </span>
      <span
        class="sp-scope"
        title={arc
          ? "Every channel and DM in this workspace, plus the archived pages this device holds"
          : "Search covers every channel and DM, not just this one"}
      >
        {arc ? "conversations + archive" : "all conversations"}
      </span>
    </div>

    <!-- The operator vocabulary, clickable. It used to live in a native title=
         on the input: a tooltip nobody hovers a text field long enough to see,
         and one a touch device cannot open at all. A chip that types the prefix
         teaches the syntax by using it. -->
    <div class="sp-syntax">
      <span class="sp-syntax-lead">Narrow it</span>
      {#each FILTERS as f (f.prefix)}
        <button class="sp-add" title="Types {f.prefix}" onclick={() => insertFilter(f.prefix)}>{f.label}</button>
      {/each}
    </div>

    {#if S.searchChips.length}
      <div class="sp-chips" aria-label="Active search filters">
        {#each S.searchChips as c (c.raw)}
          <span class="sp-chip">
            {c.label}
            <button
              class="sp-chip-x"
              aria-label={`Remove filter ${c.label}`}
              title="Remove filter"
              onclick={() => removeChip(c)}
            >
              <Icon name="close" size={9} />
            </button>
          </span>
        {/each}
      </div>
    {/if}

    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="sp-list" class:dim={S.searchLoading} onkeydown={onListKey}>
      {#if S.searchLoading && !results.length}
        {#each [0, 1, 2] as i (i)}
          <div class="sp-skel" aria-hidden="true">
            <span class="sk-dot"></span>
            <span class="sk-lines"><span class="sk-a"></span><span class="sk-b"></span></span>
          </div>
        {/each}
      {:else}
        {#each groups as grp (grp.channelId)}
          <div class="sp-group"><Icon name={grp.where.icon} size={13} /><span>{grp.where.label}</span></div>
          {#each grp.hits as m (m.id)}
          {@const mem = isMirrored(m) ? (m.mirror.link?.look ? memberByFpr(m.mirror.link.member) : null) : memberByFpr(m.sender)}
          <button class="sp-hit" onclick={() => openResult(m)} title="Jump to message">
            <Avatar
              name={isMirrored(m) ? drawnName(m, nameFor) : m.senderName || m.sender.slice(0, 2)}
              emoji={mem?.emoji}
              color={mem?.color}
              image={mem?.avatar || (isMirrored(m) && !mem ? m.mirror.avatar || "" : "")}
              size={30}
            />
            <span class="sp-body">
              <span class="sp-meta">
                {#if isMirrored(m)}
                  <strong>{drawnName(m, nameFor)}</strong>
                  <span class="sp-where" data-testid="byline">· {BYLINE_MIRROR}</span>
                {:else}
                  <strong>{m.senderName || m.sender.slice(0, 9)}</strong>
                {/if}
                <span class="sp-time">{fmtTime(m.sent)}</span>
              </span>
              <span class="sp-text">
                {#each segs(snippet(m.content)) as p, i (i)}{#if p.hit}<mark>{p.t}</mark>{:else}{p.t}{/if}{/each}
              </span>
            </span>
          </button>
          {/each}
        {:else}
          {#if !arcHits.length}
            <div class="sp-empty">
              <EmptyState
                icon="search"
                headline="No matches"
                sub={arc
                  ? "Nothing in the live conversations, and nothing in the archived pages this device holds."
                  : "Nothing in any conversation matches that — try fewer words or drop a filter."}
              />
            </div>
          {/if}
        {/each}

        <!-- THE ARCHIVE. Imported history lives in sealed chunks, not in the
             messages table, so it was invisible to a panel that says ALL
             CONVERSATIONS — 1,981 messages scrolling on the screen behind it,
             answering "0 results" to phrases read straight off them. -->
        {#if arc && (arcHits.length || unsearched > 0)}
          <div class="sp-arc-head" role="heading" aria-level="3">
            <Icon name="clock" size={11} />
            <span class="sp-arc-title">
              Archived history
              {#if arcHits.length}· {arcHits.length} match{arcHits.length === 1 ? "" : "es"}{/if}
            </span>
          </div>
          {#if unsearched > 0 || (arc.pages && arc.pagesHeld < arc.pages)}
            <!-- The coverage sentence. An archive arrives page by page as
                 people scroll to it and is evicted under a cache cap, so on
                 every device except the one that imported it this number is
                 large — and saying nothing about it would be the old lie in a
                 new place. "Search the rest" brings the missing pages, one at
                 a time, bounded and cancelable (lib/archivefetch.js). -->
            <p class="sp-arc-note" data-testid="arc-coverage">
              {#if arc.pages}{coverage(arc)}{:else}{unsearched.toLocaleString(appLocale())} of {(arc.total || 0).toLocaleString(appLocale())} archived messages
              aren't on this device, so they weren't searched.{/if}
              {#if arc.truncated}The search stopped early on this one.{/if}
            </p>
            {#if arc.pages && arc.pagesHeld < arc.pages}
              <div class="sp-arc-rest">
                {#if S.archiveFetch}
                  <span class="sp-arc-prog" role="status">Fetching pages… {S.archiveFetch.done} of {S.archiveFetch.target}</span>
                  <button class="ghost sm" onclick={cancelSearchTheRest}>Stop</button>
                {:else}
                  <button class="ghost sm" onclick={searchTheRest}>Search the rest</button>
                {/if}
              </div>
            {/if}
          {/if}
          {#each arcHits as h, i (h.channelId + ":" + h.nano + ":" + i)}
            {@const hf = archiveFace(h.authorIx ?? -1, h.author, h.avatar)}
            <button class="sp-hit sp-arc-hit" onclick={() => openArchiveHit(h)} title="Open the archive here">
              <Avatar name={hf.name || "?"} image={hf.image} color={hf.color} size={30} />
              <span class="sp-body">
                <span class="sp-meta">
                  <strong>{hf.name || "Unknown"}</strong>
                  <span class="sp-where" data-testid="byline">· {BYLINE_ARCHIVE}</span>
                  <span class="sp-where">#{h.channelName || "archive"}</span>
                  <span class="sp-time">{fmtNano(h.nano)}</span>
                </span>
                <span class="sp-text">
                  {#each segs(snippet(h.content)) as p, j (j)}{#if p.hit}<mark>{p.t}</mark>{:else}{p.t}{/if}{/each}
                </span>
              </span>
            </button>
          {/each}
        {:else if S.searchArchiveLoading}
          <p class="sp-arc-note">Searching the archived pages on this device…</p>
        {/if}
      {/if}
    </div>
  </div>
{/if}

<style>
  /* The results OWN the column while they are open.
     They used to be a 380px band in the flow with the live channel continuing
     underneath at full brightness — poll, messages, composer, all still
     readable and clickable — and the band's hard bottom edge landed wherever it
     landed, which was usually through the middle of a message row. A container
     that ends mid-row reads as a rendering fault, not as a panel, and a set of
     results with a different conversation showing under them is not a set of
     results anyone can read.
     Absolute rather than replacing the feed, because the feed must still be
     mounted and laid out: unmounting it would throw away the scroll position
     you were reading at, so closing the search would drop you at the bottom of
     the channel. It is covered, not destroyed. */
  .search-panel {
    position: absolute;
    inset: 0;
    /* Over the covered view, which the shells isolate into one stacking
       context (.pane-view) so nothing inside it can outbid this. */
    z-index: var(--z-raised);
    border-bottom: 1px solid var(--border);
    /* Opaque, which is the whole point of the paragraph above — and --bg-1 is
       not, on the packs that let a live backdrop through. */
    background: var(--bg-elevated, var(--bg-1));
    display: flex;
    flex-direction: column;
    box-shadow: var(--shadow-pop);
  }
  .sp-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: 8px var(--sp-edge) 6px;
    font-size: var(--fs-compact);
  }
  .sp-title {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-weight: 600;
    color: var(--text);
  }
  .sp-scope {
    margin-right: auto;
    padding: 1px 8px;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--bg-2);
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    letter-spacing: 0.03em;
    white-space: nowrap;
  }


  .sp-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    padding: 0 var(--sp-edge) 8px;
  }
  /* Quieter than the active-filter chips above them on purpose: these are an
     offer, those are state. */
  .sp-syntax {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 5px;
    padding: 0 var(--sp-edge) 8px;
  }
  .sp-syntax-lead {
    font-size: var(--fs-tiny);
    color: var(--text-faint);
    margin-right: 2px;
  }
  .sp-add {
    display: inline-flex;
    align-items: baseline;
    gap: 5px;
    padding: 2px 9px;
    border-radius: 999px;
    background: var(--bg-3);
    border: 1px solid var(--border);
    color: var(--text-muted);
    font-size: var(--fs-small);
    line-height: 1.5;
    transition:
      border-color var(--dur-quick) ease,
      color var(--dur-quick) ease;
  }
  .sp-add:hover,
  .sp-add:focus-visible {
    border-color: var(--text-faint);
    color: var(--text);
  }
  /* A conversation's results sit under one header, 32px, like the inbox. */
  .sp-group {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    height: 32px;
    padding: 0 var(--sp-3);
    margin-top: var(--sp-2);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .sp-group span {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .sp-chip {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 2px 4px 2px 9px;
    border-radius: 999px;
    background: var(--bg-3);
    border: 1px solid var(--border-strong);
    color: var(--text);
    font-size: var(--fs-small);
    font-weight: 600;
    line-height: 1.5;
  }
  .sp-chip-x {
    position: relative;
    padding: 2px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: transparent;
    color: inherit;
  }
  /* A 13px ✕ hanging off the end of a filter pill. A pad rather than a bigger
     dot, so the pill keeps its height; kept modest on purpose — chips sit 6px
     apart and an overlapping pad would put one chip's remove button on top of
     its neighbour's. The phone block below grows the pill itself instead. */
  .sp-chip-x::after {
    content: "";
    position: absolute;
    inset: -9px -3px;
  }
  .sp-chip-x:hover {
    background: var(--border);
  }
  .sp-list {
    overflow-y: auto;
    -webkit-overflow-scrolling: touch;
    overscroll-behavior-y: contain;
    padding: 0 10px 8px;
    display: flex;
    flex-direction: column;
    gap: 2px;
    transition: opacity var(--dur-standard) ease;
  }
  .sp-list.dim {
    opacity: 0.55;
    pointer-events: none;
  }
  /* The archive's own band. Separated from the live results by a rule and a
     heading rather than mixed in, because they answer different questions: the
     live list is "what is in this workspace", the archive is "what was in the
     history somebody imported into it", and a reader deciding whether to keep
     scrolling needs to know which they are looking at. */
  /* The archived tally, beside the live one and quieter than it: it is a second
     answer to the same question, not a second question. */
  .sp-plus {
    margin-left: 5px;
    color: var(--text-faint);
    font-weight: 500;
  }
  .sp-arc-head {
    display: flex;
    align-items: center;
    gap: 6px;
    margin: 10px 0 2px;
    padding-top: 9px;
    border-top: 1px solid var(--border);
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  .sp-arc-title {
    font-weight: 600;
    letter-spacing: 0.02em;
  }
  .sp-arc-note {
    margin: 0 0 4px;
    padding: 0 2px;
    color: var(--text-faint);
    font-size: var(--fs-compact);
    line-height: 1.45;
  }
  .sp-arc-rest {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: 0 0 var(--sp-2);
    padding: 0 2px;
  }
  .sp-arc-prog {
    color: var(--text-muted);
    font-size: var(--fs-compact);
    font-variant-numeric: tabular-nums;
  }
  /* A hairline down the left of an archived hit, the same signal the feed uses
     for the stretch of history that came from outside this guild. */
  .sp-arc-hit {
    border-left: 2px solid var(--border);
    padding-left: var(--sp-2);
    border-top-left-radius: 0;
    border-bottom-left-radius: 0;
  }
  .sp-hit {
    display: flex;
    /* A row of a scrolling flex column shrinks to share the height unless told
       not to: on a phone every hit was squeezed to 48px while its two-line
       snippet needed 70, and the second line was drawn over the next result. */
    flex-shrink: 0;
    align-items: flex-start;
    gap: 9px;
    padding: 7px 8px;
    background: transparent;
    color: var(--text);
    text-align: left;
    border-radius: var(--radius-sm);
    font-size: var(--fs-ui);
    transition:
      background var(--dur-quick) ease,
      transform var(--dur-quick) ease;
    animation: sp-in 0.2s ease backwards;
  }
  /* Entrance stagger, capped after the first rows — anything past the fold
     shouldn't hold a long animation chain. */
  .sp-hit:nth-child(2) { animation-delay: 0.025s; }
  .sp-hit:nth-child(3) { animation-delay: 0.05s; }
  .sp-hit:nth-child(4) { animation-delay: 0.075s; }
  .sp-hit:nth-child(5) { animation-delay: 0.1s; }
  .sp-hit:nth-child(6) { animation-delay: 0.125s; }
  .sp-hit:nth-child(7) { animation-delay: var(--dur-standard); }
  .sp-hit:nth-child(n + 8) { animation-delay: 0.17s; }
  @keyframes sp-in {
    from {
      opacity: 0;
      transform: translateY(5px);
    }
  }
  /* Android's WebView holds :hover after a tap, so an ungated rule left the
     result you just jumped from nudged 2px sideways and highlighted for the
     rest of the session. :active covers the touch feedback instead. */
  @media (pointer: fine) {
    .sp-hit:hover {
      background: var(--bg-3);
      transform: translateX(2px);
    }
  }
  .sp-hit:active {
    background: var(--bg-3);
  }
  .sp-body {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
    flex: 1;
  }
  .sp-meta {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }
  .sp-meta strong {
    flex-shrink: 0;
  }
  .sp-where {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    color: var(--text-muted);
    font-size: var(--fs-small);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
  .sp-time {
    margin-left: auto;
    color: var(--text-faint);
    font-size: var(--fs-tiny);
    flex-shrink: 0;
  }
  .sp-text {
    color: var(--text-muted);
    overflow: hidden;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    line-height: 1.4;
    overflow-wrap: anywhere;
  }
  .sp-text mark {
    background: var(--accent-soft);
    color: var(--text);
    font-weight: 600;
    border-radius: 3px;
    padding: 0 1px;
  }
  /* The illustrated EmptyState centers itself content-wise; this wrapper only
     centers it inside the results strip (EmptyState leaves that to parents). */
  .sp-empty {
    display: grid;
    place-items: center;
  }
  /* Loading skeleton: three shimmering placeholder rows. */
  .sp-skel {
    display: flex;
    align-items: center;
    gap: 9px;
    padding: 7px 8px;
  }
  .sk-dot {
    width: 30px;
    height: 30px;
    border-radius: 50%;
    flex-shrink: 0;
  }
  .sk-lines {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 5px;
  }
  .sk-a,
  .sk-b {
    height: 9px;
    border-radius: var(--radius-sm);
  }
  .sk-a {
    width: 38%;
  }
  .sk-b {
    width: 82%;
  }
  .sk-dot,
  .sk-a,
  .sk-b {
    /* Skeletons pulse, they do not shimmer (no gradient sweep). */
    background: var(--bg-3);
    animation: sp-pulse 1.2s ease-in-out infinite alternate;
  }
  @keyframes sp-pulse {
    from {
      opacity: 0.6;
    }
  }
  /* Touch: roomier hit rows and more of the (full-screen) column for results;
     drop the scope pill to keep the top bar to one clean line. */
  @media (max-width: 768px) {
    .sp-hit {
      padding: 10px 8px;
      min-height: var(--tap-min);
    }
    .sp-scope {
      display: none;
    }
    /* The pill grows rather than the ✕ growing a pad: the pads on chips 6px
       apart would overlap and one chip's remove button would sit over its
       neighbour's. */
    .sp-chips {
      gap: var(--sp-2);
    }
    /* One row that scrolls sideways: five thumb-height pills wrapped onto two
       rows took a fifth of the screen before the first result. */
    .sp-syntax {
      flex: none;
      flex-wrap: nowrap;
      overflow-x: auto;
      scrollbar-width: none;
    }
    .sp-syntax-lead {
      flex: none;
    }
    .sp-add {
      flex: none;
      align-items: center;
      min-height: var(--tap-min);
      padding: 0 12px;
      font-size: var(--fs-ui);
      white-space: nowrap;
    }
    .sp-chip {
      min-height: 40px;
      padding: 0 4px 0 12px;
      font-size: var(--fs-ui);
    }
    .sp-chip-x {
      width: 32px;
      height: 32px;
    }
    .sp-chip-x::after {
      inset: -6px;
    }
  }
</style>
