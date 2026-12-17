<script>
  // DashboardView — a dashboard channel's body (docs/CHANNEL-PANELS.md §12.3,
  // §14.3): its panels side by side instead of its timeline. Which panels is
  // the core's rule (DashboardPanels): the anchors in the channel whose author
  // holds Manage Channels now, by the config's ord, then Sent. Every other
  // message, and every other member's panel, is in the timeline, one toggle
  // away in the header.
  //
  // This component owns the grid and its tiles' sizing; each tile's face is
  // PanelCard's, drawn with `tile` (see PanelCard for what that changes).
  import { onMount, onDestroy, untrack } from "svelte";
  import { flip } from "svelte/animate";
  import { api, on } from "./lib/api.js";
  import { S, activeGuild, memberByFpr } from "./lib/state.svelte.js";
  import { isPanelAnchor } from "./lib/panels.js";
  import { mayAddToGrid, managesChannels, hiddenCount, glance } from "./lib/dashboard.js";
  import { setTimeline } from "./lib/dashview.svelte.js";
  import { mirrorOnlyNote } from "./lib/bridgechip.js";
  import PanelCard from "./PanelCard.svelte";
  import WidgetTile from "./WidgetTile.svelte";
  import { spanOf, rowsOf, phoneSpanOf, panelSpan } from "./lib/widgets.js";
  import EmptyState from "./EmptyState.svelte";
  import Icon from "./Icon.svelte";

  // `overlay`: the same grid over any text channel, opened from the header's
  // panels button (PanelsButton). It draws every panel in the channel, by
  // Sent, since nobody curated this channel as a wall; the timeline is still
  // under it, so there is no empty state, footer or New panel tile, and
  // nothing here switches the channel's view.
  let { channel, overlay = false } = $props();
  const channelId = $derived(channel?.id || "");

  let panels = $state([]);
  let loaded = $state(false);
  let seq = 0;

  async function load() {
    const ch = channelId;
    const n = ++seq;
    if (!ch) return;
    try {
      const got = overlay ? await api.channelPanels(ch) : await api.dashboardPanels(ch);
      if (n !== seq || ch !== channelId) return;
      panels = overlay ? [...(got || [])].sort((a, b) => a.sent - b.sent || (a.id < b.id ? -1 : 1)) : got || [];
    } catch {
      if (n !== seq) return;
      panels = [];
    }
    loaded = true;
  }
  // Events come in bursts (a config and its first items; a role change and
  // the roster that follows it): one reload for the burst.
  let timer = 0;
  function soon() {
    clearTimeout(timer);
    timer = setTimeout(load, 120);
  }

  $effect(() => {
    channelId;
    untrack(() => {
      loaded = false;
      panels = [];
      load();
    });
  });

  // A new anchor, a deleted one: the channel's anchors as this page holds them.
  const anchorKey = $derived(
    (S.messages || [])
      .filter((m) => m.channelId === channelId && isPanelAnchor(m))
      .map((m) => m.id)
      .join(","),
  );
  $effect(() => {
    anchorKey;
    untrack(soon);
  });

  // Something you send here lands in the timeline, which the grid does not
  // draw: show it, rather than let it vanish. Only a plain message sent from
  // this page after the grid came up: not a panel's own anchor, not a system
  // note ("created this channel"), not history that loaded late.
  let since = $state(Date.now());
  $effect(() => {
    channelId;
    untrack(() => (since = Date.now()));
  });
  $effect(() => {
    const me = S.identity?.fingerprint;
    const t0 = since;
    const fresh = (S.messages || []).some(
      (m) => m.channelId === channelId && m.sender === me && !m.deleted && !m.kind && !isPanelAnchor(m) && new Date(m.sent).getTime() > t0,
    );
    if (fresh && !overlay) untrack(() => setTimeline(channelId, true));
  });

  const shapeOf = (p) => JSON.stringify([p.ord || 0, p.title || "", (p.widgets || []).map((w) => [w.w.id, w.w.t, w.w.span])]);

  // One panel changed: read that one again, rather than the whole wall. A
  // dashboard fed by a dozen series hears from each every few seconds.
  const pending = new Set();
  let oneTimer = 0;
  function refreshOne(id) {
    pending.add(id);
    if (oneTimer) return;
    oneTimer = setTimeout(async () => {
      oneTimer = 0;
      const ids = [...pending];
      pending.clear();
      const ch = channelId;
      for (const pid of ids) {
        try {
          const next = await api.panel(ch, pid);
          if (ch !== channelId) return;
          const i = panels.findIndex((x) => x.id === pid);
          if (i < 0) continue;
          // A new config can move the panel in the grid or change what it
          // is: read the wall again in its order.
          if (shapeOf(panels[i]) !== shapeOf(next)) {
            soon();
            continue;
          }
          panels[i] = { ...next, channelId: next.channelId || ch };
        } catch {
          soon();
        }
      }
    }, 60);
  }

  // Ages tick once a second; a stale value is judged against this clock.
  let now = $state(Date.now());
  let clock = 0;

  let offPanel, offGuild;
  onMount(() => {
    clock = setInterval(() => {
      if (typeof document === "undefined" || !document.hidden) now = Date.now();
    }, 1000);
    offPanel = on("panel", (e) => {
      if (!e || e.channelId !== channelId) return;
      if (panels.some((x) => x.id === e.panelId)) refreshOne(e.panelId);
      else soon();
    });
    // Roles moved: whose panels the grid holds is read from the roster now.
    offGuild = on("guild-updated", soon);
  });
  onDestroy(() => {
    offPanel?.();
    offGuild?.();
    clearTimeout(timer);
    clearTimeout(oneTimer);
    clearInterval(clock);
  });

  const g = $derived(activeGuild());
  const manager = $derived(managesChannels(g));
  const canAdd = $derived(
    mayAddToGrid({
      guild: g,
      channel,
      bot: !!memberByFpr(S.identity?.fingerprint)?.bot,
      mirrorNote: S.bridge && channel ? mirrorOnlyNote(S.bridge.policy, channel.id) : "",
    }),
  );
  const hidden = $derived(hiddenCount(S.messages, channelId, panels.map((p) => p.id)));
  const reduced = typeof document !== "undefined" && document.documentElement.dataset.motion === "reduced";

  const newPanel = () => (S.modal = { kind: "newPanel", channelId });
  const toTimeline = () => setTimeline(channelId, true);
</script>

<section
  class="dash"
  class:phone={S.isMobile}
  class:overlay
  aria-label="{overlay ? 'Panels in' : 'Dashboard of'} #{channel?.name || ''}"
  data-testid={overlay ? "panels-overlay" : "dashboard"}
>
  {#if !loaded}
    <div class="grid" aria-hidden="true">
      {#each [0, 1, 2] as i (i)}
        <div class="tile skel"><i></i><b></b><b></b><b></b></div>
      {/each}
    </div>
  {:else if panels.length === 0 && overlay}
    <p class="none">No panels in #{channel?.name} now.</p>
  {:else if panels.length === 0}
    <div class="empty-wrap">
      <EmptyState
        icon="dashboard"
        headline={manager ? `Start the #${channel?.name} dashboard` : "Nothing on this dashboard yet"}
        sub={manager
          ? "Add a panel for each project, release or incident. They sit here side by side, and every change shows for everyone as it is made."
          : "Panels from people who manage this channel appear here. Messages and other panels are in the timeline."}
      >
        {#snippet actions()}
          {#if canAdd}
            <button class="primary" onclick={newPanel}><Icon name="plus" size={14} /> New panel</button>
          {/if}
          <button class="ghost" onclick={toTimeline}><Icon name="list" size={14} /> Show timeline</button>
        {/snippet}
      </EmptyState>
      <div class="preview" aria-hidden="true">
        {#each [["Projects", [3, 2, 1, 5]], ["Release 0.70", [1, 3, 2, 2]], ["Incidents", [2, 1, 0, 4]]] as [t, segs] (t)}
          <div class="pv">
            <span class="pv-t">{t}</span>
            <span class="pv-strip">
              {#each segs as n, i (i)}{#if n}<i class="s{i}" style:flex-grow={n}></i>{/if}{/each}
            </span>
            {#each t === "Projects" ? [0, 1, 2, 3, 4, 5] : [0, 1, 2] as r (r)}<span class="pv-row"><i class="s{(r + t.length) % 4}"></i><b style:width="{72 - ((r * 17) % 40)}%"></b></span>{/each}
          </div>
        {/each}
      </div>
    </div>
  {:else}
    <div class="grid">
      {#each panels as p (p.id)}
        {@const wide = !!p.widgets?.length}
        <!-- A panel of widgets: its title as a label, its tiles on the page's
             own 12 columns (subgrid), so tiles of panels side by side line
             up. Any other panel is its card. -->
        <div
          class={wide ? "pw" : "cell"}
          style:--pspan={wide ? panelSpan(p.widgets) : null}
          animate:flip={{ duration: reduced ? 0 : 180 }}
          role={wide ? "group" : undefined}
          aria-label={wide ? p.title || "Panel" : undefined}
          data-testid={wide ? "widget-panel" : undefined}
        >
          {#if wide}
            <h3 class="pw-t">{p.title || "Untitled panel"}</h3>
            {#each p.widgets as w, i (w.w.id)}
              <div class="wcell r{rowsOf(w)}" style:--wspan={spanOf(w)} style:--pspan2={phoneSpanOf(w)}>
                <WidgetTile {w} {now} gid="{p.id}-{i}" />
              </div>
            {/each}
          {:else}
            <PanelCard tile channelId={p.channelId || channelId} panelId={p.id} onMissing={soon} />
            {#if S.isMobile}
              <!-- The phone's row says how far along; this says what is moving,
                   so the wall can be read without opening every sheet. A tap
                   opens the row's sheet, as the row does. -->
              {@const rows = glance(p.items, 3)}
              {@const moving = glance(p.items, 999).length}
              <button class="glance" onclick={(e) => e.currentTarget.parentElement.querySelector(".h-main")?.click()} aria-label="Open {p.title || 'panel'}">
                {#if !(p.items || []).some((r) => !r.item?.x)}
                  <span class="g-quiet">Nothing tracked yet</span>
                {:else if !rows.length}
                  <span class="g-quiet">Everything shipped</span>
                {:else}
                  {#each rows as r (r.key)}
                    <span class="g-row">
                      <i class="g-dot st-{r.st}"></i>
                      <span class="g-t">{r.t}</span>
                      {#if r.eta.text}<span class="g-eta" class:late={r.eta.late}>{r.eta.text}</span>{/if}
                    </span>
                  {/each}
                  {#if moving > rows.length}<span class="g-more">{moving - rows.length} more in motion</span>{/if}
                {/if}
              </button>
            {/if}
          {/if}
        </div>
      {/each}
      {#if canAdd && !overlay}
        <button class="cell add" onclick={newPanel}>
          <Icon name="plus" size={16} />
          <span>New panel</span>
        </button>
      {/if}
    </div>
    {#if hidden > 0 && !overlay}
      <button class="foot" onclick={toTimeline}>
        <Icon name="list" size={13} />
        <span>{hidden === 1 ? "1 message" : `${hidden} messages`} in the timeline</span>
        <span class="foot-go">Show timeline</span>
      </button>
    {/if}
  {/if}
</section>

<style>
  .dash {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: var(--sp-4);
    container-type: inline-size;
  }
  .dash.phone {
    padding: 10px 10px 16px;
  }
  /* §14.3: a 12-column grid, 12 px gaps. A status card is built for about
     540 px and up (§14.1's row grid), so it spans the whole row until two fit
     at that width, half the row from there, and a third on a wide window. */
  .grid {
    display: grid;
    grid-template-columns: repeat(12, minmax(0, 1fr));
    gap: var(--sp-3);
    align-items: stretch;
  }
  .cell,
  .tile {
    grid-column: span 6;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  @container (max-width: 1099px) {
    .cell,
    .tile {
      grid-column: span 12;
    }
  }
  @container (min-width: 1700px) {
    .cell,
    .tile {
      grid-column: span 4;
    }
  }
  /* A panel of widgets (§14.3): no box, a label over tiles on the page's
     columns. Spans come from the core's whitelist (3, 4, 6 or 12). */
  .grid {
    grid-auto-flow: row dense;
  }
  .pw {
    grid-column: span var(--pspan, 12);
    display: grid;
    grid-template-columns: subgrid;
    /* The label's row is its own height; every row after it is a tile's
       112 px, or a table's or list's content where that is taller. §14.3
       says 88 px; a value of 32 px with its status line under it and the
       tile's top line does not fit in 88 at the app's type sizes. */
    grid-template-rows: auto;
    grid-auto-rows: minmax(112px, auto);
    grid-auto-flow: row dense;
    gap: var(--sp-3);
    align-content: start;
    min-width: 0;
  }
  .pw-t {
    grid-column: 1 / -1;
    align-self: end;
    margin: 6px 0 -4px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text);
    line-height: 16px;
  }
  .wcell {
    grid-column: span var(--wspan, 3);
    min-width: 0;
    min-height: 0;
  }
  /* A number or gauge is one row high even beside a taller table. */
  .wcell.r1 {
    align-self: start;
    height: 112px;
  }
  .wcell.r2 {
    grid-row: span 2;
  }
  /* Without subgrid, a panel's tiles run on its own columns, as many as
     it spans. */
  @supports not (grid-template-columns: subgrid) {
    .pw {
      grid-template-columns: repeat(var(--pspan, 12), minmax(0, 1fr));
    }
  }
  @container (max-width: 1099px) {
    .pw {
      grid-column: span 12;
    }
  }
  /* Narrow, and on a phone: two columns; a number or gauge takes one,
     everything else both. */
  @container (max-width: 640px) {
    .pw {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      grid-auto-rows: minmax(104px, auto);
    }
    .wcell.r1 {
      height: 104px;
    }
    .wcell {
      grid-column: span var(--pspan2, 2);
    }
  }
  .phone .pw {
    grid-column: span 12;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    grid-auto-rows: minmax(104px, auto);
    gap: var(--sp-2);
  }
  .phone .wcell.r1 {
    height: 104px;
  }
  .phone .wcell {
    grid-column: span var(--pspan2, 2);
  }
  .none {
    margin: 0;
    color: var(--text-muted);
    font-size: var(--fs-ui);
  }
  .overlay.phone {
    padding: 0 0 var(--sp-4);
  }
  .phone .grid {
    gap: var(--sp-2);
  }
  /* A phone cell is one surface: the card's row on top, the glance under it. */
  .phone .cell {
    background: var(--bg-2);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-md);
    overflow: hidden;
  }
  .phone .cell :global(.card.tile.phone) {
    border: 0;
    background: transparent;
  }
  .glance {
    display: flex;
    flex-direction: column;
    gap: 2px;
    width: 100%;
    padding: 4px 14px 10px 14px;
    border: 0;
    border-radius: 0;
    background: transparent;
    color: var(--text);
    text-align: start;
  }
  .g-row {
    display: flex;
    align-items: center;
    gap: 10px;
    min-height: 28px;
    min-width: 0;
  }
  .g-dot {
    flex: none;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--text-faint);
  }
  .st-asked {
    background: var(--border-strong);
  }
  .st-building {
    background: var(--warn);
  }
  .st-review {
    background: var(--aurora-2);
  }
  .g-t {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: 14px;
  }
  .g-eta {
    flex: none;
    font-family: var(--mono-font);
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
  }
  .g-eta.late {
    color: var(--warn-text);
  }
  .g-quiet,
  .g-more {
    padding: 4px 0 0 17px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .g-quiet {
    padding-left: 0;
  }
  .phone .cell,
  .phone .tile {
    grid-column: span 12;
  }

  /* The last tile: where the next panel goes, drawn as its outline. */
  .add {
    flex-direction: row;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    min-height: 120px;
    border: 1px dashed var(--border);
    border-radius: var(--radius-lg);
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-ui);
    font-weight: 500;
    transition:
      color var(--dur-quick) var(--ease-out),
      border-color var(--dur-quick) var(--ease-out),
      background var(--dur-quick) var(--ease-out);
  }
  .add:hover,
  .add:focus-visible {
    color: var(--text);
    border-color: var(--border-strong);
    background: color-mix(in srgb, var(--text) 3%, transparent);
  }
  .phone .add {
    min-height: 48px;
    border-radius: var(--radius-md);
  }

  /* Loading: three tiles at 40 %, the card's own skeleton rows. */
  .skel {
    gap: 10px;
    padding: 14px 14px 18px;
    min-height: 160px;
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background: var(--bg-2);
    opacity: 0.4;
  }
  .skel i {
    width: 40%;
    height: 12px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
  }
  .skel b {
    height: 10px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
  }
  .skel b:nth-of-type(2) {
    width: 80%;
  }
  .skel b:nth-of-type(3) {
    width: 64%;
  }
  .phone .skel {
    min-height: 44px;
    padding: var(--sp-3);
  }
  .phone .skel b {
    display: none;
  }

  .empty-wrap {
    display: grid;
    grid-template-columns: minmax(0, 520px) minmax(0, 360px);
    justify-content: center;
    align-items: center;
    gap: 40px;
    max-width: 1000px;
    min-height: min(100%, 520px);
    margin: 0 auto;
    padding: var(--sp-5) var(--sp-2);
  }
  @container (max-width: 760px) {
    .empty-wrap {
      grid-template-columns: minmax(0, 1fr);
      gap: var(--sp-2);
      padding: 8px 0;
    }
  }
  /* What the wall will look like, drawn as quiet outlines: the status card's
     own anatomy (title, strip, rows) and nothing that pretends to be data. */
  .preview {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 10px;
    padding: var(--sp-1);
    opacity: 0.85;
    pointer-events: none;
    user-select: none;
    mask-image: linear-gradient(to bottom, #000 70%, transparent);
  }
  .pv {
    display: flex;
    flex-direction: column;
    gap: 9px;
    padding: var(--sp-3);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-md);
    background: var(--bg-2);
  }
  .pv:first-child {
    grid-row: span 2;
  }
  .pv-t {
    font-family: var(--display-font);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .pv-strip {
    display: flex;
    gap: 1px;
    height: 4px;
    border-radius: var(--radius-pill);
    overflow: hidden;
  }
  .pv-row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .pv-row b {
    height: 6px;
    border-radius: var(--radius-pill);
    background: var(--bg-3);
  }
  .pv-row i {
    flex: none;
    width: 6px;
    height: 6px;
    border-radius: 50%;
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
  .pv-strip i {
    height: 100%;
  }
  .phone .preview {
    display: none;
  }

  .foot {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    margin-top: 14px;
    padding: 10px 12px;
    border: 0;
    border-top: 1px solid var(--hairline);
    border-radius: 0;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-small);
    text-align: start;
  }
  .foot-go {
    margin-inline-start: auto;
    color: var(--text);
    font-weight: 500;
  }
  .foot:hover .foot-go {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
</style>
