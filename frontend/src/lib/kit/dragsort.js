// dragsort — drag a row by its handle to a new place in its list, by touch,
// mouse or pen (pointer events), or by the arrow keys on the focused handle.
// The row follows the pointer; on release the list's owner gets
// onMove(from, to) and re-renders in the new order. Near the scroller's edge
// the list scrolls under the row.
//
//   use:dragsort={{ index, count, onMove, label }}   on the handle button
//
// The row is the handle's closest [data-sort-row]; every row in one list has
// the same height (kit ListRow, compact), which is what dropIndex assumes.

// dropIndex: where a row that started at `index` lands after moving `dy`
// pixels in a list of `count` rows each `h` tall.
export function dropIndex(index, dy, h, count) {
  if (!(h > 0) || count < 1) return index;
  return Math.max(0, Math.min(count - 1, index + Math.round(dy / h)));
}

function scrollerOf(el) {
  for (let n = el.parentElement; n; n = n.parentElement) {
    const o = getComputedStyle(n).overflowY;
    if ((o === "auto" || o === "scroll") && n.scrollHeight > n.clientHeight) return n;
  }
  return document.scrollingElement;
}

export function dragsort(handle, opts) {
  let o = opts;
  let drag = null;

  function frame() {
    if (!drag) return;
    const r = drag.scroller.getBoundingClientRect();
    const edge = 48;
    let v = 0;
    if (drag.y < r.top + edge) v = -Math.ceil((r.top + edge - drag.y) / 4);
    else if (drag.y > r.bottom - edge) v = Math.ceil((drag.y - (r.bottom - edge)) / 4);
    if (v) drag.scroller.scrollTop += v;
    paint();
    drag.raf = requestAnimationFrame(frame);
  }
  function dy() {
    return drag.y - drag.y0 + (drag.scroller.scrollTop - drag.s0);
  }
  function paint() {
    const d = dy();
    drag.row.style.transform = `translateY(${d}px)`;
    const to = dropIndex(o.index, d, drag.h, o.count);
    if (to !== drag.to) {
      drag.to = to;
      handle.setAttribute("aria-valuenow", String(to + 1));
    }
  }
  function down(e) {
    if (e.button > 0) return;
    const row = handle.closest("[data-sort-row]");
    if (!row) return;
    e.preventDefault();
    handle.setPointerCapture?.(e.pointerId);
    const scroller = scrollerOf(row);
    drag = { row, scroller, y0: e.clientY, y: e.clientY, s0: scroller.scrollTop, h: row.getBoundingClientRect().height, to: o.index, raf: 0 };
    row.classList.add("k-dragging");
    drag.raf = requestAnimationFrame(frame);
  }
  function move(e) {
    if (!drag) return;
    e.preventDefault();
    drag.y = e.clientY;
  }
  function up() {
    if (!drag) return;
    cancelAnimationFrame(drag.raf);
    const d = drag;
    drag = null;
    d.row.classList.remove("k-dragging");
    d.row.style.transform = "";
    if (d.to !== o.index) o.onMove(o.index, d.to);
  }
  function key(e) {
    const step = e.key === "ArrowUp" ? -1 : e.key === "ArrowDown" ? 1 : 0;
    if (!step) return;
    e.preventDefault();
    const to = o.index + step;
    if (to >= 0 && to < o.count) o.onMove(o.index, to);
  }

  handle.addEventListener("pointerdown", down);
  handle.addEventListener("pointermove", move);
  handle.addEventListener("pointerup", up);
  handle.addEventListener("pointercancel", up);
  handle.addEventListener("keydown", key);
  handle.style.touchAction = "none";
  return {
    update(n) {
      o = n;
    },
    destroy() {
      if (drag) cancelAnimationFrame(drag.raf);
      handle.removeEventListener("pointerdown", down);
      handle.removeEventListener("pointermove", move);
      handle.removeEventListener("pointerup", up);
      handle.removeEventListener("pointercancel", up);
      handle.removeEventListener("keydown", key);
    },
  };
}
