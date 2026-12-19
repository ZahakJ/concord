// toastrepeat.js — a toast raised again while the same one is still on
// screen. state.svelte.js's flash asks here first: a repeat re-raises the
// toast that is up (its timer starts over) instead of stacking a copy of it.
// Toasts with a button are left alone either way: each one stands for its
// own action, an Undo of this deletion and not of that one.

// repeatOf answers the toast in `toasts` that a new one of this kind, text
// and action would merely repeat, or null.
export function repeatOf(toasts, kind, text, action) {
  if (action) return null;
  return toasts.find((t) => !t.action && t.kind === kind && t.text === text) || null;
}
