// pickrange.js: the pure half of picking several messages (lib/msgpick.svelte.js
// holds the live state). Kept rune-free so plain node can test it.

// rangeBetween(order, from, to): the ids from `from` to `to` inclusive, in
// feed order, whichever way round they were picked. A missing end (scrolled
// out of the loaded page) falls back to just `to`.
export function rangeBetween(order, from, to) {
  const a = order.indexOf(from);
  const b = order.indexOf(to);
  if (a < 0 || b < 0) return [to];
  return order.slice(Math.min(a, b), Math.max(a, b) + 1);
}

// inFeedOrder(picked, order): the picked messages oldest first. `order` is the
// feed's ids; anything not in it (an archive row) sorts by when it was sent.
export function inFeedOrder(picked, order) {
  const at = new Map(order.map((id, i) => [id, i]));
  const when = (m) => Date.parse(m.sent) || 0;
  return [...picked].sort((x, y) => {
    const i = at.get(x.id);
    const j = at.get(y.id);
    if (i !== undefined && j !== undefined) return i - j;
    return when(x) - when(y);
  });
}
