// toastplace.js — where the toast stack goes so it never covers a dialog's
// buttons or words (walkthrough 002–005, 029, 042) or a control floating
// over the feed, such as "Jump to now" (080).
//
// Pure: Toasts.svelte measures the open dialog and the floating controls and
// asks here. Rects are {x, y, w, h} in CSS pixels; the answer is a style
// object for the stack ({left|right, top|bottom, width}, in px), or null
// for "the stylesheet's own corner is fine".

const GUTTER_MIN = 200; // narrowest toast worth putting beside a dialog

function hits(a, b) {
  return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
}

// toastSpot
//   vw, vh     the viewport
//   home       the stack's own box where the stylesheet puts it ({x,y,w,h})
//   h          the stack's height (the home box's, or an estimate)
//   dialog     the open modal's rect, or null
//   floats     small controls over the content the stack must clear
//   pad        the inset from the viewport's edge and from a dialog
export function toastSpot({ vw, vh, home, h, dialog = null, floats = [], pad = 16 }) {
  const want = Math.min(360, vw - 2 * pad);
  if (dialog && dialog.w > 0 && dialog.h > 0) {
    // Beside the dialog, in the wider gutter, at the bottom of the window.
    const right = vw - (dialog.x + dialog.w) - 2 * pad;
    const left = dialog.x - 2 * pad;
    if (right >= GUTTER_MIN && right >= left) return { right: pad, bottom: pad, width: Math.min(want, right) };
    if (left >= GUTTER_MIN) return { left: pad, bottom: pad, width: Math.min(want, left) };
    // Above it, then below it, centred.
    const x = Math.max(pad, (vw - want) / 2);
    if (dialog.y >= h + 2 * pad - 8) return { left: x, top: Math.max(8, (dialog.y - h) / 2), width: want };
    const under = vh - (dialog.y + dialog.h);
    if (under >= h + 2 * pad - 8) return { left: x, bottom: Math.max(8, (under - h) / 2), width: want };
    // No room anywhere (a phone's full-height sheet): the top edge, where a
    // sheet has its title, not its buttons.
    return { left: x, top: 8, width: want };
  }
  if (!home) return null;
  // Over the feed: lift the stack above any floating control it would cover.
  let box = { ...home, h };
  let moved = false;
  for (let i = 0; i < 4; i++) {
    const f = floats.find((r) => r && r.w > 0 && r.h > 0 && hits(box, r));
    if (!f) break;
    box = { ...box, y: f.y - 8 - h };
    moved = true;
  }
  if (!moved) return null;
  return { right: vw - (home.x + home.w), bottom: Math.max(pad, vh - (box.y + h)), width: home.w };
}

// staleToasts: the ids to let go when the reader goes somewhere else (another
// channel, guild or dialog). A toast born in the same moment as the move is
// its answer and stays; one with a button (Undo) stays its course.
export function staleToasts(toasts, now, graceMs = 600) {
  return (toasts || []).filter((t) => !t.action && now - (t.at || 0) > graceMs).map((t) => t.id);
}
