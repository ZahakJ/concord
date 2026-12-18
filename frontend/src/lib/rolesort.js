// rolesort — moving a role in the list ("highest first") without breaking
// rank. The roles between the old and the new place swap positions among
// themselves: the span keeps exactly the position numbers it had, so no role
// ends above or below anything outside the span, and a manager who could
// edit every role in the span can make every write.
//
// rolesInOrder: roles sorted highest first. Returns [{ role, position }] for
// the roles whose position changes; the caller writes them with UpsertRole.
export function reorderPlan(rolesInOrder, from, to) {
  const n = rolesInOrder.length;
  if (from === to || from < 0 || to < 0 || from >= n || to >= n) return [];
  const lo = Math.min(from, to);
  const hi = Math.max(from, to);
  const span = rolesInOrder.slice(lo, hi + 1);
  const slots = span.map((r) => r.position);
  const moved = [...span];
  const [r] = moved.splice(from - lo, 1);
  moved.splice(to - lo, 0, r);
  return moved.map((role, i) => ({ role, position: slots[i] })).filter(({ role, position }) => role.position !== position);
}

// movable: whether the role at `index` may be dragged, and how far. A manager
// who is not the owner may only touch roles strictly below their own top
// position. Returns the inclusive [min, max] index range it may land in, or
// null.
export function movableRange(rolesInOrder, index, { isOwner, top }) {
  if (isOwner) return [0, rolesInOrder.length - 1];
  if (rolesInOrder[index].position >= top) return null;
  const first = rolesInOrder.findIndex((r) => r.position < top);
  return [first, rolesInOrder.length - 1];
}
