// widgets.test.mjs — the drawing half of data widgets.
import assert from "node:assert/strict";
import {
  spanOf,
  vizOf,
  barRows,
  BAR_MAX,
  shareParts,
  shareSegments,
  rowsOf,
  phoneSpanOf,
  panelSpan,
  formatValue,
  intervalOf,
  isStale,
  ageText,
  emptyText,
  gaugeFraction,
  arcPath,
  seriesExtent,
  seriesPaths,
  lastValue,
  seriesShift,
  nearestPoint,
  cellState,
} from "./widgets.js";

// Spans: the config's when it is one of four, else by type.
assert.equal(spanOf({ w: { t: "num", span: 12 } }), 12);
assert.equal(spanOf({ w: { t: "num", span: 5 } }), 3);
assert.equal(spanOf({ w: { t: "series" } }), 6);
assert.equal(spanOf({ w: { t: "list" } }), 6);
assert.equal(rowsOf({ w: { t: "gauge" } }), 1);
assert.equal(rowsOf({ w: { t: "series" } }), 2);
assert.equal(rowsOf({ w: { t: "table" } }), 0);
assert.equal(phoneSpanOf({ w: { t: "num" } }), 1);
assert.equal(phoneSpanOf({ w: { t: "series" } }), 2);
assert.equal(panelSpan([{ w: { t: "num" } }]), 3);
assert.equal(panelSpan([{ w: { t: "num" } }, { w: { t: "gauge" } }]), 6);
assert.equal(panelSpan([{ w: { t: "series", span: 12 } }, { w: { t: "num" } }]), 12);
assert.equal(panelSpan([]), 3);

// Values: decimals from the config or by size, grouping, a real minus.
assert.equal(formatValue(41.66, 1), "41.7");
assert.equal(formatValue(41.66), "41.7");
assert.equal(formatValue(4.166), "4.17");
assert.equal(formatValue(1234), "1,234");
assert.equal(formatValue(-3.5, 1), "−3.5");
assert.equal(formatValue(-0.001, 1), "0.0");
assert.equal(formatValue(2_500_000), "2.5M");
assert.equal(formatValue(2_500_000, 0), "2,500,000");
assert.equal(formatValue(1e20), "1.00e+20");
assert.equal(formatValue(NaN), "–");
assert.equal(formatValue("41"), "–");

// Staleness: three intervals, the config's, else the series' step, else 15 s.
const now = 1_000_000_000_000;
assert.equal(intervalOf({ w: { iv: 60 } }), 60);
assert.equal(intervalOf({ w: {}, series: { dt: 5 } }), 5);
assert.equal(intervalOf({ w: {} }), 15);
assert.equal(isStale({ w: {}, state: "ok", at: now - 44_000 }, now), false);
assert.equal(isStale({ w: {}, state: "ok", at: now - 46_000 }, now), true);
assert.equal(isStale({ w: { iv: 60 }, state: "ok", at: now - 170_000 }, now), false);
assert.equal(isStale({ w: {}, state: "empty", at: 0 }, now), false);
assert.equal(ageText(now - 12_400, now), "12s");
assert.equal(ageText(now - 4 * 60_000, now), "4m");
assert.equal(ageText(now - 3 * 3_600_000, now), "3h");
assert.equal(ageText(now - 2 * 86_400_000, now), "2d");
assert.equal(ageText(now + 5000, now), "0s");
assert.equal(ageText(0, now), "");
assert.equal(emptyText("empty"), "No data yet");
assert.equal(emptyText("new"), "Needs a newer Concord");
assert.equal(emptyText("bad"), "Data this widget cannot read");

// Gauge geometry.
assert.equal(gaugeFraction(50, 0, 100), 0.5);
assert.equal(gaugeFraction(150, 0, 100), 1);
assert.equal(gaugeFraction(-5, 0, 100), 0);
assert.equal(gaugeFraction(30), 0.3);
assert.equal(gaugeFraction(5, 10, 10), 0, "a bad range falls back to 0-100 from min");
assert.equal(arcPath(0), "");
assert.match(arcPath(1), /^M\S+ \S+A40 40 0 1 1 /);
assert.match(arcPath(0.5), /A40 40 0 0 1 50\.00 10\.00$/, "half the arc ends at the top");

// Series geometry: the window spans the box, gaps break the line.
const s = { t0: 100, dt: 10, v: [0, 10, null, 5, 10] };
const lone = seriesPaths({ v: [0, 10, null, 5] }, 100, 50, undefined, undefined, 0);
assert.equal((lone.area.match(/Z/g) || []).length, 1, "a lone point has no area");
const ext = seriesExtent(s);
assert.deepEqual([ext.lo, ext.hi], [0, 10]);
assert.deepEqual(seriesExtent(s, 0, 100).hi, 100);
assert.deepEqual(seriesExtent({ v: [4, 4] }).lo, 3.6);
assert.equal(seriesExtent({ v: [null] }), null);
const p = seriesPaths(s, 100, 50, undefined, undefined, 0);
assert.equal(p.step, 25);
assert.equal(p.points.length, 4);
assert.equal((p.line.match(/M/g) || []).length, 2, "one move per run");
assert.equal((p.area.match(/Z/g) || []).length, 2);
assert.equal(p.points[1].y, 0);
assert.equal(p.points[0].y, 50);
assert.deepEqual(seriesPaths({ v: [] }, 100, 50), { line: "", area: "", step: 0, points: [] });
assert.equal(lastValue(s), 10);
assert.equal(lastValue({ v: [1, null] }), 1);
assert.equal(lastValue({ v: [] }), null);
assert.equal(seriesShift({ t0: 100, dt: 10, v: [1, 2, 3] }, { t0: 110, dt: 10, v: [2, 3, 4] }), 1);
assert.equal(seriesShift({ t0: 100, dt: 10 }, { t0: 100, dt: 10, v: [1] }), 0);
assert.equal(seriesShift({ t0: 100, dt: 10 }, { t0: 100, dt: 5, v: [1] }), 0);
assert.equal(seriesShift({ t0: 100, dt: 10 }, { t0: 5000, dt: 10, v: [1, 2] }), 0, "a new window does not slide");
assert.equal(nearestPoint(p.points, 70).i, 3);
assert.equal(cellState("ok"), "ok");
assert.equal(cellState("OK"), "");
assert.equal(cellState("bad "), "");

// A range across nearly the whole of float64 draws, without NaN.
const huge = seriesPaths({ v: [-1e308, 0, 1e308, 1.7e308] }, 100, 40);
assert.ok(!/NaN|Infinity/.test(huge.line + huge.area), huge.line);
assert.equal(huge.points.length, 4);
assert.ok(Number.isFinite(gaugeFraction(0, -1e308, 1e308)));
assert.equal(gaugeFraction(0, -1e308, 1e308), 0.5);

// Bars and shares (§11.1).
{
  const bw = (pairs, viz = "bar") => ({ w: { t: "table", viz }, pairs });
  assert.equal(vizOf(bw([{ l: "a", v: 1 }])), "bar");
  assert.equal(vizOf(bw([{ l: "a", v: 1 }], "share")), "share");
  assert.equal(vizOf(bw([])), "table", "no pairs: the table it is");
  assert.equal(vizOf(bw(undefined)), "table");
  assert.equal(vizOf({ w: { t: "num", viz: "bar" }, pairs: [{ l: "a", v: 1 }] }), "table");
  assert.equal(vizOf(bw([{ l: "a", v: 1 }], "pie")), "table");

  const b = barRows([{ l: "a", v: 10 }, { l: "b", v: 5 }, { l: "c", v: 0 }, { l: "d", v: 0.0001 }], undefined, 0.01);
  assert.deepEqual(b.rows.map((r) => r.f), [1, 0.5, 0, 0.01]);
  assert.equal(barRows([{ l: "a", v: 10 }], 40).rows[0].f, 0.25, "max widens the scale");
  assert.equal(barRows([{ l: "a", v: 10 }], 5).rows[0].f, 1, "a smaller max does not clip");
  assert.deepEqual(barRows([{ l: "z", v: 0 }]).rows[0].f, 0, "all zero draws nothing, not NaN");
  const many = barRows(Array.from({ length: 20 }, (_, i) => ({ l: `r${i}`, v: i })));
  assert.equal(many.rows.length, BAR_MAX);
  assert.equal(many.more, 8);

  const s = shareParts([{ l: "liked", v: 14 }, { l: "hated", v: 2 }, { l: "redone", v: 3 }, { l: "no word", v: 1 }]);
  assert.equal(s.total, 20);
  assert.deepEqual(s.parts.map((p) => p.pct), ["70%", "10%", "15%", "5%"]);
  assert.deepEqual(s.parts.map((p) => p.slot), [1, 2, 3, 4]);
  const o = shareParts([1, 2, 3, 4, 5, 6].map((v) => ({ l: `p${v}`, v })));
  assert.deepEqual(o.parts.map((p) => p.l), ["p1", "p2", "p3", "Other"]);
  assert.equal(o.parts[3].v, 15);
  assert.equal(o.parts[3].slot, 4);
  const sliver = shareParts([{ l: "a", v: 1e6 }, { l: "b", v: 1 }, { l: "c", v: 0 }]);
  assert.deepEqual(sliver.parts.map((p) => p.pct), ["100%", "<1%", "0%"]);
  const zero = shareParts([{ l: "a", v: 0 }, { l: "b", v: 0 }]);
  assert.equal(zero.total, 0);
  assert.ok(zero.parts.every((p) => p.f === 0 && p.pct === "0%"));
  assert.deepEqual(shareSegments(zero.parts, 300), []);
  const big = shareParts([1e15, 1e15, 1e15, 1e15, 1e15].map((v, i) => ({ l: `${i}`, v })));
  assert.ok(Number.isFinite(big.total) && big.parts.every((p) => Number.isFinite(p.f)));

  // Segments: gaps only between drawn parts, a sliver keeps 2 px, the
  // whole fits the width.
  const seg = shareSegments(sliver.parts, 300);
  assert.equal(seg.length, 2);
  assert.equal(seg[1].w, 2);
  assert.ok(Math.abs(seg[1].x + seg[1].w - 300) < 1e-6, JSON.stringify(seg));
  const seg4 = shareSegments(s.parts, 300);
  assert.equal(seg4.length, 4);
  assert.ok(Math.abs(seg4[3].x + seg4[3].w - 300) < 1e-6);
  assert.equal(seg4[1].x - (seg4[0].x + seg4[0].w), 2);
}

console.log("widgets.test.mjs: ok");
