<script>
  // WidgetTile — one data widget of a panel (docs/CHANNEL-PANELS.md §11,
  // §14.3): a number, a gauge, a series, a table or a list. It draws what the
  // core sent and nothing else; every field is text or the numbers of an SVG
  // path, and colour says state only: a threshold crossed takes a 2 px bar
  // on the tile's leading edge and the value's ink, and the ground never
  // changes. A value older than three of its intervals dims and its age
  // turns warn.
  import PanelStatus from "./PanelStatus.svelte";
  import SeriesChart from "./SeriesChart.svelte";
  import { formatEta } from "./lib/panels.js";
  import { formatValue, ageText, isStale, emptyText, gaugeFraction, arcPath, lastValue, cellState, levelWord, vizOf, barRows, shareParts, shareSegments } from "./lib/widgets.js";

  let { w, now = Date.now(), gid = "" } = $props();

  const t = $derived(w.w.t);
  const ok = $derived(w.state === "ok");
  const stale = $derived(isStale(w, now));
  const age = $derived(ok && t !== "list" ? ageText(w.at, now) : "");
  const level = $derived(stale ? "" : w.level || "");
  const dec = $derived(w.w.dec);
  const unit = $derived(w.w.unit || "");
  const title = $derived(w.w.title || "");

  const num = $derived(t === "num" ? w.num : t === "gauge" ? w.gauge : null);
  const frac = $derived(t === "gauge" && w.gauge ? gaugeFraction(w.gauge.v, w.w.min, w.w.max) : 0);
  const last = $derived(t === "series" ? lastValue(w.series) : null);

  const cols = $derived(w.w.cols || []);
  const rows = $derived(w.table?.rows || []);
  const LIST_MAX = 10;
  const items = $derived((w.items || []).filter((r) => r.item?.t && !r.item.x));
  // A table drawn as bars or a share (§11.1); "table" when the rows are not
  // all [label, value] pairs.
  const viz = $derived(ok ? vizOf(w) : "table");
  const bars = $derived(viz === "bar" ? barRows(w.pairs, w.w.max, 0.01) : null);
  const share = $derived(viz === "share" ? shareParts(w.pairs) : null);
  let shareW = $state(0);
  const segs = $derived(share && shareW > 0 ? shareSegments(share.parts, shareW) : []);
  const label = $derived([title, ok && num ? `${formatValue(num.v, dec)} ${unit}` : "", levelWord(level), stale ? "stale" : ""].filter(Boolean).join(", "));
</script>

<section class="wt t-{t} lvl-{level}" class:stale aria-label={label || title || "Widget"} data-testid="widget" data-widget={w.w.id}>
  <header class="top">
    {#if title}<h4 class="ttl">{title}</h4>{/if}
    {#if t === "series" && ok && last !== null}
      <span class="last v-{level}">{formatValue(last, dec)}{#if unit}<small>{unit}</small>{/if}</span>
    {/if}
    {#if age}<span class="age" class:old={stale} title={stale ? "No new value for a while" : "Since the last value"}>{age}</span>{/if}
  </header>

  {#if !ok}
    <p class="none">{emptyText(w.state)}</p>
  {:else if t === "num"}
    <div class="body num">
      <span class="val v-{level}">{formatValue(num.v, dec)}</span>{#if unit}<span class="unit">{unit}</span>{/if}
    </div>
    {#if num.s}<p class="st">{num.s}</p>{/if}
  {:else if t === "gauge"}
    <div class="body gauge">
      <svg viewBox="0 0 100 84" preserveAspectRatio="xMidYMid meet" aria-hidden="true">
        <path class="track" d={arcPath(1)} />
        {#if frac > 0}<path class="arc v-{level}" d={arcPath(frac)} />{/if}
      </svg>
      <span class="gv v-{level}">{formatValue(num.v, dec)}{#if unit}<small>{unit}</small>{/if}</span>
    </div>
  {:else if t === "series"}
    <div class="body series">
      <SeriesChart series={w.series} min={w.w.min} max={w.w.max} {dec} {unit} {level} {gid} />
    </div>
  {:else if viz === "bar"}
    <div class="body bars" role="list" aria-label={title || "Bars"}>
      {#each bars.rows as r (r.i)}
        <div class="br" role="listitem" aria-label={`${r.l}: ${formatValue(r.v, dec)}${unit ? ` ${unit}` : ""}`}>
          <span class="bl">{r.l}</span>
          <svg class="bt" aria-hidden="true" preserveAspectRatio="none">
            {#if r.f > 0}<rect class="bf" x="0" y="0" height="100%" width="{(r.f * 100).toFixed(3)}%" rx="2" />{/if}
          </svg>
          <span class="bv">{formatValue(r.v, dec)}{#if unit}<small>{unit}</small>{/if}</span>
        </div>
      {/each}
      {#if bars.more}<p class="more">{bars.more} more</p>{/if}
    </div>
  {:else if viz === "share"}
    <div class="body share">
      <div class="sbar" bind:clientWidth={shareW}>
        <svg width="100%" height="10" aria-hidden="true">
          {#if share.total > 0}
            {#each segs as g (g.i)}<rect class="c{g.slot}" x={g.x} y="0" width={g.w} height="10" rx="2" />{/each}
          {:else}
            <rect class="track" x="0" y="0" width="100%" height="10" rx="2" />
          {/if}
        </svg>
      </div>
      {#if share.total > 0}
        <ul class="legend" aria-label={title || "Share"}>
          {#each share.parts as p (p.i)}
            <li>
              <svg class="sw" width="8" height="8" aria-hidden="true"><rect class="c{p.slot}" width="8" height="8" rx="2" /></svg>
              <span class="ll">{p.l}</span>
              <span class="lv">{formatValue(p.v, dec)}{#if unit}<small>{unit}</small>{/if}</span>
              <span class="lp">{p.pct}</span>
            </li>
          {/each}
        </ul>
      {:else}
        <p class="none">Nothing counted yet</p>
      {/if}
    </div>
  {:else if t === "table"}
    <div class="body table" role="table" aria-label={title || "Table"}>
      {#if cols.length}
        <div class="tr th" role="row">
          {#each cols as c, i (i)}<span class="td" role="columnheader">{c}</span>{/each}
        </div>
      {/if}
      {#each rows as r, ri (ri)}
        <div class="tr" role="row">
          {#each r as c, ci (ci)}
            {@const st = cellState(c)}
            <span class="td" role="cell">
              {#if st}<i class="dot d-{st}" title={c}></i><span class="sr">{c}</span>{:else}{c}{/if}
            </span>
          {/each}
        </div>
      {:else}
        <p class="none">No rows</p>
      {/each}
    </div>
  {:else if t === "list"}
    <div class="body list">
      {#each items.slice(0, LIST_MAX) as r (`${r.author}:${r.slot}`)}
        {@const eta = formatEta(r.item.eta, r.item.st, new Date(now))}
        <div class="li" class:done={r.item.st === "shipped"}>
          <PanelStatus st={r.item.st} size={12} />
          <span class="lt">{r.item.t}</span>
          {#if eta.text}<span class="eta" class:late={eta.late}>{eta.text}</span>{/if}
        </div>
      {:else}
        <p class="none">Nothing tracked yet</p>
      {/each}
      {#if items.length > LIST_MAX}<p class="more">{items.length - LIST_MAX} more</p>{/if}
    </div>
  {/if}
</section>

<style>
  .wt {
    position: relative;
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
    min-height: 0;
    height: 100%;
    padding: var(--sp-3);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-md);
    background: var(--bg-2);
    overflow: hidden;
  }
  /* A threshold crossed: a bar on the leading edge; the ground stays. */
  .wt.lvl-warn::before,
  .wt.lvl-bad::before {
    content: "";
    position: absolute;
    inset-block: 0;
    inset-inline-start: 0;
    width: 2px;
    background: var(--warn);
  }
  .wt.lvl-bad::before {
    background: var(--danger);
  }
  .top {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
    line-height: 16px;
  }
  .ttl {
    flex: 1 1 auto;
    min-width: 0;
    margin: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .age {
    flex: none;
    margin-inline-start: auto;
    font-family: var(--mono-font);
    font-size: var(--fs-micro);
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .age.old {
    color: var(--warn-text);
  }
  .stale .body,
  .stale .st,
  .stale .last {
    opacity: 0.55;
  }
  .none {
    margin: auto 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .v-warn {
    color: var(--warn-text);
  }
  .v-bad {
    color: var(--danger-text);
  }

  /* Number: the value large, the unit after it. */
  /* Top-aligned under the title, so the values of a row of tiles share a
     line whether or not each has a status. */
  .num {
    display: flex;
    align-items: baseline;
    gap: var(--sp-1);
    min-width: 0;
    margin-top: 6px;
  }
  .val {
    font-family: var(--display-font);
    font-size: 32px;
    font-weight: 600;
    line-height: 1;
    letter-spacing: -0.01em;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .unit {
    font-size: 14px;
    color: var(--text-muted);
  }
  .st {
    margin: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .t-num .st {
    margin-top: -2px;
  }

  /* Gauge: a 270° arc with the number in its middle. The stroke keeps its
     6 px at any size (vector-effect). */
  .gauge {
    position: relative;
    flex: 1 1 auto;
    min-height: 0;
  }
  .gauge svg {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    overflow: visible;
  }
  .gauge path {
    fill: none;
    stroke-width: 6px;
    stroke-linecap: round;
    vector-effect: non-scaling-stroke;
  }
  .track {
    stroke: var(--bg-3);
  }
  .arc {
    stroke: var(--accent);
  }
  .arc.v-warn {
    stroke: var(--warn);
  }
  .arc.v-bad {
    stroke: var(--danger);
  }
  /* The arc's centre is 50 of the box's 84 units down. */
  .gv {
    position: absolute;
    left: 50%;
    top: calc(100% * 50 / 84);
    transform: translate(-50%, -50%);
    font-family: var(--display-font);
    font-size: var(--fs-display);
    font-weight: 600;
    line-height: 1;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .gv small,
  .last small {
    margin-inline-start: 2px;
    font-size: var(--fs-micro);
    font-weight: 500;
    color: var(--text-muted);
  }
  .gv small {
    position: absolute;
    left: 50%;
    top: 100%;
    transform: translateX(-50%);
    margin: 4px 0 0;
  }

  /* Series: the last value at the top right, the line under it. */
  .last {
    flex: none;
    font-family: var(--display-font);
    font-size: 15px;
    font-weight: 600;
    line-height: 1;
    font-variant-numeric: tabular-nums;
  }
  .series {
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    flex-direction: column;
    padding-top: 2px;
  }

  /* Table: 28 px rows, hairlines between them. */
  .table {
    display: flex;
    flex-direction: column;
    min-width: 0;
    margin: 0 -2px;
  }
  .tr {
    display: grid;
    grid-auto-columns: minmax(0, 1fr);
    grid-auto-flow: column;
    gap: var(--sp-3);
    align-items: center;
    min-height: 28px;
    padding: 0 2px;
    border-top: 1px solid var(--hairline);
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
  }
  .tr:first-child {
    border-top: 0;
  }
  .tr .td:first-child {
    color: var(--text);
  }
  .td {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-muted);
  }
  .th {
    min-height: 22px;
  }
  .th .td,
  .th .td:first-child {
    font-size: var(--fs-micro);
    font-weight: 600;
    color: var(--text-faint);
  }
  .dot {
    display: inline-block;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    vertical-align: middle;
  }
  .d-ok {
    background: var(--presence-on);
  }
  .d-warn {
    background: var(--warn);
  }
  .d-bad {
    background: var(--danger);
  }
  .sr {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }

  /* List: the panel's items, one line each. */
  .list {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .li {
    display: flex;
    align-items: center;
    gap: 10px;
    min-height: 28px;
    min-width: 0;
    border-top: 1px solid var(--hairline);
    font-size: var(--fs-ui);
  }
  .li:first-child {
    border-top: 0;
  }
  .lt {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .done .lt {
    color: var(--text-muted);
  }
  .eta {
    flex: none;
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .eta.late {
    color: var(--warn-text);
  }
  .more {
    margin: 4px 0 0 22px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }

  /* Bars (§11.1): label, a thin bar on the tile's own ground, the value as
     text. No track, no box: the length is the only mark. */
  .bars {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .br {
    display: grid;
    grid-template-columns: minmax(0, 9em) minmax(0, 1fr) auto;
    align-items: center;
    gap: var(--sp-3);
    min-height: 22px;
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
  }
  .bl {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text);
  }
  .bt {
    width: 100%;
    height: 8px;
    overflow: visible;
  }
  .bf {
    fill: var(--chart-1);
  }
  .bv,
  .lv {
    color: var(--text-muted);
    white-space: nowrap;
  }
  .bv small,
  .lv small {
    margin-inline-start: 2px;
    font-size: var(--fs-micro);
    color: var(--text-faint);
  }

  /* Share: one stacked bar, then every part named beside its number. */
  .share {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    min-width: 0;
    padding-top: var(--sp-1);
  }
  .sbar {
    width: 100%;
    height: 10px;
  }
  .sbar svg {
    display: block;
  }
  .c1 {
    fill: var(--chart-1);
  }
  .c2 {
    fill: var(--chart-2);
  }
  .c3 {
    fill: var(--chart-3);
  }
  .c4 {
    fill: var(--text-muted);
  }
  .share .track {
    fill: var(--bg-3);
  }
  .legend {
    display: flex;
    flex-direction: column;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .legend li {
    display: grid;
    grid-template-columns: 8px minmax(0, 1fr) auto 3.2em;
    align-items: center;
    gap: var(--sp-2);
    min-height: 22px;
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
  }
  .ll {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text);
  }
  .lp {
    text-align: end;
    color: var(--text-faint);
  }
</style>
