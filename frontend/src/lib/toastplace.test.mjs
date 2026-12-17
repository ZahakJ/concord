// Toasts never cover a dialog's buttons or words, nor a control floating over
// the feed (walkthrough 002–005, 029, 042, 080).
import assert from "node:assert/strict";
import { toastSpot, staleToasts } from "./toastplace.js";

const vw = 1440;
const vh = 900;
const home = { x: 1060, y: 760, w: 360, h: 56 };
const overlaps = (s, d, h = 56) => {
  const w = s.width;
  const x = s.left !== undefined ? s.left : vw - s.right - w;
  const y = s.top !== undefined ? s.top : vh - s.bottom - h;
  return x < d.x + d.w && d.x < x + w && y < d.y + d.h && d.y < y + h;
};

// Guild settings (1440×900): the gutter to the right of the dialog.
{
  const dialog = { x: 270, y: 50, w: 900, h: 800 };
  const s = toastSpot({ vw, vh, home, h: 56, dialog });
  assert.equal(s.right, 16);
  assert.ok(s.width >= 238 && s.width <= 360);
  assert.ok(!overlaps(s, dialog), "beside, not over, the dialog");
}
// A narrow window: no gutter, so above the dialog when there is room.
{
  const dialog = { x: 40, y: 120, w: 920, h: 700 };
  const s = toastSpot({ vw: 1000, vh, home, h: 56, dialog });
  assert.ok(s.top !== undefined && s.top + 56 <= dialog.y, "above it");
}
// A phone's full-height sheet: the top edge, never over the bottom buttons.
{
  const dialog = { x: 0, y: 20, w: 390, h: 824 };
  const s = toastSpot({ vw: 390, vh: 844, home, h: 56, dialog });
  assert.equal(s.top, 8);
}
// Over the feed: lifted above "Jump to now".
{
  const jump = { x: 913, y: 794, w: 190, h: 30 };
  const s = toastSpot({ vw, vh, home: { x: 1060, y: 750, w: 360, h: 56 }, h: 56, floats: [jump] });
  assert.ok(s && !overlaps(s, jump), "clear of the floating control");
  assert.equal(toastSpot({ vw, vh, home, h: 56, floats: [{ x: 100, y: 100, w: 10, h: 10 }] }), null, "nothing in the way: the stylesheet's corner");
}
// Going elsewhere lets go of old toasts, keeps fresh ones and an Undo.
{
  const now = 10_000;
  const ts = [
    { id: 1, at: 1000 },
    { id: 2, at: 9_800 },
    { id: 3, at: 1000, action: { label: "Undo" } },
  ];
  assert.deepEqual(staleToasts(ts, now), [1]);
}
console.log("toastplace.js: all tests passed");
