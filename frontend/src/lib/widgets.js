// widgets.js — the drawing half of a panel's data widgets
// (docs/CHANNEL-PANELS.md §11, §14.3). The core parses, cleans and binds
// every widget to its register (Panel, DashboardPanels); this turns the
// numbers it sends into text and geometry. Nothing here fetches, evaluates
// or builds markup: every value is drawn by the caller as text, or as the
// numbers of an SVG path.

/** The grid's spans: what a widget may take of 12 columns. */
export const SPANS = [3, 4, 6, 12];

/** How many of 12 columns a widget takes on a desktop. */
export function spanOf(w) {
  const s = w?.w?.span;
  return SPANS.includes(s) ? s : w?.w?.t === "num" || w?.w?.t === "gauge" ? 3 : 6;
}

/** How many rows of the grid a widget takes: 1 for a number or gauge, 2
 *  for a series, and the content's height for a table or list (0). */
export function rowsOf(w) {
  switch (w?.w?.t) {
    case "num":
    case "gauge":
      return 1;
    case "series":
      return 2;
  }
  return 0;
}

/** On a phone: num and gauge take one of two columns, the rest both. */
export const phoneSpanOf = (w) => (w?.w?.t === "num" || w?.w?.t === "gauge" ? 1 : 2);

/** A panel's desktop span: its widgets side by side, at most the row. */
export function panelSpan(widgets) {
  let n = 0;
  for (const w of widgets || []) n += spanOf(w);
  return Math.max(3, Math.min(12, n));
}

/** Decimals to show: the config's, else by size. */
export function decimalsFor(v, dec) {
  if (Number.isInteger(dec) && dec >= 0 && dec <= 6) return dec;
  const a = Math.abs(v);
  if (Number.isInteger(v) || a >= 100) return 0;
  if (a >= 10) return 1;
  return 2;
}

/** A value as text: fixed decimals, thousands grouped, a real minus sign.
 *  Very large and very small values go to engineering suffixes. */
export function formatValue(v, dec) {
  if (typeof v !== "number" || !Number.isFinite(v)) return "–";
  const a = Math.abs(v);
  if (a >= 1e15 || (a > 0 && a < 1e-6)) return v.toExponential(2).replace("-", "−");
  if (a >= 1e6 && !Number.isInteger(dec)) {
    const units = [
      [1e12, "T"],
      [1e9, "G"],
      [1e6, "M"],
    ];
    for (const [d, u] of units) if (a >= d) return formatValue(v / d, a / d >= 100 ? 0 : 1) + u;
  }
  const d = decimalsFor(v, dec);
  const s = Math.abs(v).toLocaleString("en-US", { minimumFractionDigits: d, maximumFractionDigits: d });
  return (v < 0 && Number(s.replace(/,/g, "")) !== 0 ? "−" : "") + s;
}

/** The seconds a widget's value is expected every: the config's iv, else a
 *  series' own step, else 15 (the interval the bot tooling suggests). */
export function intervalOf(w) {
  const iv = w?.w?.iv;
  if (Number.isInteger(iv) && iv > 0) return iv;
  const dt = w?.series?.dt;
  if (Number.isInteger(dt) && dt > 0) return dt;
  return 15;
}

/** Whether a value is stale: older than three of its intervals (§14.3). */
export function isStale(w, now = Date.now()) {
  if (!w?.at || w.state !== "ok") return false;
  return now - w.at > 3 * intervalOf(w) * 1000;
}

/** A value's age, short: 4s, 12m, 3h, 2d. Never negative. */
export function ageText(at, now = Date.now()) {
  if (!at) return "";
  const s = Math.max(0, Math.floor((now - at) / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

/** The words for a widget with nothing to draw. */
export function emptyText(state) {
  switch (state) {
    case "new":
      return "Needs a newer Concord";
    case "kind":
    case "bad":
      return "Data this widget cannot read";
  }
  return "No data yet";
}

/** A gauge's place between its min and max, 0 to 1. Without a range, 0 to
 *  100. */
export function gaugeFraction(v, min, max) {
  const lo = Number.isFinite(min) ? min : 0;
  const hi = Number.isFinite(max) && max > lo ? max : lo + 100;
  if (!Number.isFinite(v)) return 0;
  return Math.min(1, Math.max(0, (v / 2 - lo / 2) / (hi / 2 - lo / 2)));
}

/** The 270° gauge arc as an SVG path on a circle of radius r centred at
 *  (c, c), from the lower left round to the lower right, for a fraction f.
 *  An empty arc is "". */
export function arcPath(f, r = 40, c = 50) {
  const start = 135; // degrees, clockwise from +x
  const sweep = 270 * Math.min(1, Math.max(0, f));
  if (sweep <= 0) return "";
  const rad = (d) => (d * Math.PI) / 180;
  const x0 = c + r * Math.cos(rad(start));
  const y0 = c + r * Math.sin(rad(start));
  const x1 = c + r * Math.cos(rad(start + sweep));
  const y1 = c + r * Math.sin(rad(start + sweep));
  const large = sweep > 180 ? 1 : 0;
  return `M${x0.toFixed(2)} ${y0.toFixed(2)}A${r} ${r} 0 ${large} 1 ${x1.toFixed(2)} ${y1.toFixed(2)}`;
}

/** A series' extent: the config's min and max where given, else the data's,
 *  widened when flat so a line of one value sits mid-height. */
export function seriesExtent(series, min, max) {
  let lo = Infinity;
  let hi = -Infinity;
  for (const v of series?.v || []) {
    if (typeof v !== "number") continue;
    if (v < lo) lo = v;
    if (v > hi) hi = v;
  }
  const dataLo = lo;
  const dataHi = hi;
  if (Number.isFinite(min)) lo = Math.min(min, lo === Infinity ? min : lo);
  if (Number.isFinite(max)) hi = Math.max(max, hi === -Infinity ? max : hi);
  if (lo === Infinity || hi === -Infinity) return null;
  if (lo === hi) {
    const pad = lo === 0 ? 1 : Math.abs(lo) * 0.1;
    lo -= pad;
    hi += pad;
  }
  return { lo, hi, dataLo, dataHi };
}

/** The line and area of a series in a w × h box, as SVG path data. Gaps
 *  (null points) break the line and the area. The x of point i is fixed by
 *  its step across the whole window, so a new push moves every point left by
 *  one step. Returns { line, area, step, points }. */
export function seriesPaths(series, w, h, min, max, pad = 2) {
  const v = series?.v || [];
  const ext = seriesExtent(series, min, max);
  const n = v.length;
  if (!ext || n === 0) return { line: "", area: "", step: 0, points: [] };
  const step = n > 1 ? w / (n - 1) : 0;
  // Halves, so a range near ±1.8e308 does not overflow to Infinity and
  // put NaN in the path.
  const half = ext.hi / 2 - ext.lo / 2;
  const y = (x) => pad + (h - 2 * pad) * (1 - (x / 2 - ext.lo / 2) / half);
  const fx = (i) => (n > 1 ? i * step : w);
  let line = "";
  let area = "";
  let run = [];
  const points = [];
  const flush = () => {
    if (!run.length) return;
    line += run.map(([x, yy], j) => `${j ? "L" : "M"}${x.toFixed(1)} ${yy.toFixed(1)}`).join("");
    if (run.length > 1) {
      area += `M${run[0][0].toFixed(1)} ${h}` + run.map(([x, yy]) => `L${x.toFixed(1)} ${yy.toFixed(1)}`).join("") + `L${run[run.length - 1][0].toFixed(1)} ${h}Z`;
    }
    run = [];
  };
  for (let i = 0; i < n; i++) {
    if (typeof v[i] !== "number") {
      flush();
      continue;
    }
    const p = [fx(i), y(v[i])];
    run.push(p);
    points.push({ i, x: p[0], y: p[1], v: v[i] });
  }
  flush();
  return { line, area, step, points };
}

/** The last value of a series that is a number, or null. */
export function lastValue(series) {
  const v = series?.v || [];
  for (let i = v.length - 1; i >= 0; i--) if (typeof v[i] === "number") return v[i];
  return null;
}

/** How many steps a series moved on between two windows: the shift to slide
 *  the line by. 0 when it is a new window (another step, or moved back). */
export function seriesShift(prev, next) {
  if (!prev || !next || prev.dt !== next.dt || !next.dt) return 0;
  const k = (next.t0 - prev.t0) / next.dt;
  return Number.isInteger(k) && k > 0 && k < (next.v || []).length ? k : 0;
}

/** The point nearest an x in a drawn series, for the hover hairline. */
export function nearestPoint(points, x) {
  let best = null;
  for (const p of points || []) if (!best || Math.abs(p.x - x) < Math.abs(best.x - x)) best = p;
  return best;
}

/** The time of point i of a series, unix ms. */
export const pointTime = (series, i) => (series.t0 + i * series.dt) * 1000;

/** A table cell that is a state word, drawn as a dot of its colour. */
export function cellState(text) {
  return text === "ok" || text === "warn" || text === "bad" ? text : "";
}

/** The visible text of a widget's level, for its accessible name. */
export const levelWord = (level) => (level === "bad" ? "critical" : level === "warn" ? "warning" : "");

/** How a table widget draws (§11.1): "bar" or "share" when the config asks
 *  and the core read every row as a [label, value] pair; else "table". */
export function vizOf(w) {
  const v = w?.w?.viz;
  return w?.w?.t === "table" && (v === "bar" || v === "share") && Array.isArray(w.pairs) && w.pairs.length ? v : "table";
}

/** Bars drawn before "n more". */
export const BAR_MAX = 12;

/** The bars of a pair list: at most BAR_MAX, each with its length as a
 *  fraction of the largest value (or of max, when larger). A value above 0
 *  is at least minFrac long, so it never vanishes. */
export function barRows(pairs, max, minFrac = 0) {
  const ps = (pairs || []).filter((p) => p && typeof p.v === "number" && Number.isFinite(p.v) && p.v >= 0);
  let top = 0;
  for (const p of ps) if (p.v > top) top = p.v;
  if (Number.isFinite(max) && max > top) top = max;
  const rows = ps.slice(0, BAR_MAX).map((p, i) => {
    let f = top > 0 ? p.v / top : 0;
    if (p.v > 0) f = Math.max(f, minFrac);
    return { i, l: p.l, v: p.v, f: Math.min(1, f) };
  });
  return { rows, more: Math.max(0, ps.length - BAR_MAX) };
}

/** A share's parts: up to four rows as they are; past four, the first three
 *  and the rest summed as "Other". Each with its fraction of the whole, its
 *  percentage as words ("<1%" for a sliver), and its colour slot 1 to 4 (4
 *  is the neutral). total 0 means nothing is counted yet. */
export function shareParts(pairs) {
  const ps = (pairs || []).filter((p) => p && typeof p.v === "number" && Number.isFinite(p.v) && p.v >= 0);
  let parts = ps;
  if (ps.length > 4) {
    let rest = 0;
    for (const p of ps.slice(3)) rest += p.v;
    parts = [...ps.slice(0, 3), { l: "Other", v: rest, other: true }];
  }
  let total = 0;
  for (const p of parts) total += p.v;
  return {
    total,
    parts: parts.map((p, i) => {
      const f = total > 0 ? p.v / total : 0;
      const pct = p.v <= 0 ? "0%" : f < 0.01 ? "<1%" : `${Math.round(f * 100)}%`;
      return { i, l: p.l, v: p.v, f, pct, slot: p.other ? 4 : i + 1 };
    }),
  };
}

/** The drawn segments of a share across width w with a gap between them:
 *  parts of 0 take no segment and no gap; a part above 0 is at least minW
 *  wide. Returns [{ i, slot, x, w }]. */
export function shareSegments(parts, w, gap = 2, minW = 2) {
  const live = (parts || []).filter((p) => p.v > 0 && p.f > 0);
  if (!live.length) return [];
  const room = Math.max(0, w - gap * (live.length - 1));
  // Give every sliver its floor, then share what is left by value.
  const floor = live.map((p) => Math.max(minW, p.f * room));
  const over = floor.reduce((a, b) => a + b, 0) - room;
  const big = live.reduce((a, p, k) => a + (floor[k] > minW ? p.f : 0), 0);
  let x = 0;
  return live.map((p, k) => {
    let ww = floor[k];
    if (over > 0 && ww > minW && big > 0) ww = Math.max(minW, ww - (over * p.f) / big);
    const seg = { i: p.i, slot: p.slot, x, w: ww };
    x += ww + gap;
    return seg;
  });
}
