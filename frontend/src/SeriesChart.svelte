<script>
  // SeriesChart — a series widget's line (docs/CHANNEL-PANELS.md §14.3),
  // drawn as inline SVG by this code and nothing else: a 1.5 px line in the
  // accent, an area under it fading from 14 % to nothing, no grid, the range
  // labelled at the right edge. Hovering shows a hairline and the value at
  // that point. A new push slides the line left by the steps it moved, over
  // --dur-move, unless motion is reduced.
  import { seriesPaths, seriesShift, nearestPoint, formatValue, pointTime } from "./lib/widgets.js";

  let { series, min = undefined, max = undefined, dec = undefined, unit = "", level = "", gid = "" } = $props();

  // The box the path is drawn in. The SVG stretches it to the tile; the
  // stroke keeps its width (vector-effect).
  const W = 100;
  const H = 40;
  const paths = $derived(seriesPaths(series, W, H, min, max));
  const lo = $derived.by(() => {
    let v = Infinity;
    for (const x of series?.v || []) if (typeof x === "number" && x < v) v = x;
    return v === Infinity ? null : v;
  });
  const hi = $derived.by(() => {
    let v = -Infinity;
    for (const x of series?.v || []) if (typeof x === "number" && x > v) v = x;
    return v === -Infinity ? null : v;
  });

  const reduced = typeof document !== "undefined" && document.documentElement.dataset.motion === "reduced";
  let shift = $state(0);
  let sliding = $state(false);
  let prev = null;
  $effect(() => {
    const next = series;
    const k = seriesShift(prev, next);
    prev = next ? { t0: next.t0, dt: next.dt } : null;
    if (!k || reduced || !paths.step) return;
    sliding = false;
    shift = k * paths.step;
    requestAnimationFrame(() =>
      requestAnimationFrame(() => {
        sliding = true;
        shift = 0;
      }),
    );
  });

  let hover = $state(null);
  function move(e) {
    const r = e.currentTarget.querySelector("svg")?.getBoundingClientRect();
    if (!r?.width) return;
    const x = ((e.clientX - r.left) / r.width) * W;
    hover = nearestPoint(paths.points, x);
  }
  const hoverTime = $derived(hover ? new Date(pointTime(series, hover.i)).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }) : "");
</script>

<div class="chart lvl-{level}" onpointermove={move} onpointerleave={() => (hover = null)} role="img" aria-label="Series from {formatValue(lo, dec)} to {formatValue(hi, dec)} {unit}">
  <svg viewBox="0 0 {W} {H}" preserveAspectRatio="none" aria-hidden="true">
    <defs>
      <linearGradient id="wfade-{gid}" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" stop-color="currentColor" stop-opacity="0.14" />
        <stop offset="1" stop-color="currentColor" stop-opacity="0" />
      </linearGradient>
    </defs>
    <g class:slide={sliding} style:transform="translateX({shift}px)">
      {#if paths.area}<path class="area" d={paths.area} fill="url(#wfade-{gid})" />{/if}
      {#if paths.line}<path class="line" d={paths.line} />{/if}
      {#if paths.points.length === 1}
        <circle class="dot" cx={paths.points[0].x} cy={paths.points[0].y} r="1.2" />
      {/if}
    </g>
  </svg>
  {#if hi !== null}
    <span class="rng top">{formatValue(hi, dec)}</span>
    <span class="rng bot">{formatValue(lo, dec)}</span>
  {/if}
  {#if hover}
    <i class="hair" style:left="calc((100% - 34px) * {hover.x / W})"></i>
    <span class="tip" class:flip={hover.x > 60} style:left="calc((100% - 34px) * {hover.x / W})">
      <b>{formatValue(hover.v, dec)}{unit ? ` ${unit}` : ""}</b>
      <span>{hoverTime}</span>
    </span>
  {/if}
</div>

<style>
  .chart {
    position: relative;
    flex: 1 1 auto;
    min-height: 0;
    color: var(--accent);
    /* Room at the right edge for the range labels. */
    padding-inline-end: 34px;
    touch-action: pan-y;
  }
  .lvl-warn {
    color: var(--warn);
  }
  .lvl-bad {
    color: var(--danger);
  }
  svg {
    display: block;
    width: 100%;
    height: 100%;
    overflow: visible;
  }
  .line {
    fill: none;
    stroke: currentColor;
    stroke-width: 1.5px;
    stroke-linejoin: round;
    stroke-linecap: round;
    vector-effect: non-scaling-stroke;
  }
  .dot {
    fill: currentColor;
  }
  .slide {
    transition: transform var(--dur-move) var(--ease-out);
  }
  :global(:root[data-motion="reduced"]) .slide {
    transition: none;
  }
  .rng {
    position: absolute;
    inset-inline-end: 0;
    font-family: var(--mono-font);
    font-size: var(--fs-micro);
    line-height: 1;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .rng.top {
    top: 0;
  }
  .rng.bot {
    bottom: 0;
  }
  .hair {
    position: absolute;
    top: 0;
    bottom: 0;
    width: 1px;
    margin-inline-start: -0.5px;
    background: var(--border-strong);
    pointer-events: none;
  }
  .tip {
    position: absolute;
    top: -2px;
    display: flex;
    flex-direction: column;
    gap: 1px;
    padding-inline-start: 6px;
    font-size: var(--fs-micro);
    color: var(--text-muted);
    white-space: nowrap;
    pointer-events: none;
    font-variant-numeric: tabular-nums;
  }
  .tip.flip {
    transform: translateX(-100%);
    padding-inline: 0 6px;
    text-align: end;
  }
  .tip b {
    font-family: var(--display-font);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text);
  }
</style>
