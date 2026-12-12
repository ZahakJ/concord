// Hover intent for peeks: when does resting the pointer on a voice row mean
// "show me", and when is it just the pointer passing through?
//
// A pure state machine over pointer events and time (peekintent.test.mjs
// drives it with a clock of its own). The card opens after the pointer has
// rested on a row for REST ms, moving slower than SPEED px/s over the last
// WINDOW ms; the connection starts CONNECT ms after that; moving from the row
// to the card keeps it (GRACE ms to cross the gap); leaving both closes it.

export const PEEK_INTENT = { rest: 350, speed: 150, window: 100, connect: 100, grace: 200 };

export class HoverIntent {
  constructor({ onOpen, onConnect, onClose, ...opts } = {}) {
    this.o = { ...PEEK_INTENT, ...opts };
    this.onOpen = onOpen || (() => {});
    this.onConnect = onConnect || (() => {});
    this.onClose = onClose || (() => {});
    this.reset();
  }

  reset() {
    this.row = null; // the row under the pointer
    this.since = 0; // when the pointer arrived on it
    this.samples = []; // recent { x, y, t }
    this.open = null; // the row whose card is open
    this.openAt = 0;
    this.connected = false;
    this.leftAt = 0; // when the pointer left the open row and card
  }

  // speed in px/s over the last window; a pointer that sent no movement is
  // standing still.
  speed(t) {
    const w = this.samples.filter((s) => t - s.t <= this.o.window);
    if (w.length < 2) return 0;
    let d = 0;
    for (let i = 1; i < w.length; i++) d += Math.hypot(w[i].x - w[i - 1].x, w[i].y - w[i - 1].y);
    const dt = Math.max(1, t - w[0].t);
    return (d / dt) * 1000;
  }

  // move: the pointer is at (x, y) over `target`: a row id, "card", or null
  // for anything else.
  move(target, x, y, t) {
    if (target === "card") {
      if (this.open) this.leftAt = 0;
      this.row = null;
      this.samples = [];
      return;
    }
    if (target !== this.row) {
      this.row = target;
      this.since = t;
      this.samples = [];
    }
    if (target != null) this.samples.push({ x, y, t });
    if (this.samples.length > 32) this.samples.splice(0, this.samples.length - 32);
    if (this.open) {
      if (target === this.open) this.leftAt = 0;
      else if (target != null) this._close(); // another row: one card at a time
      else if (!this.leftAt) this.leftAt = t;
    }
    this.tick(t);
  }

  // leave: the pointer left the list and the card altogether.
  leave(t) {
    this.row = null;
    this.samples = [];
    if (this.open && !this.leftAt) this.leftAt = t;
    this.tick(t);
  }

  // tick advances time with the pointer where it is.
  tick(t) {
    if (this.open && this.leftAt && t - this.leftAt >= this.o.grace) this._close();
    if (!this.open && this.row != null && t - this.since >= this.o.rest && this.speed(t) < this.o.speed) {
      this.open = this.row;
      this.openAt = t;
      this.connected = false;
      this.leftAt = 0;
      this.onOpen(this.open);
    }
    if (this.open && !this.connected && t - this.openAt >= this.o.connect) {
      this.connected = true;
      this.onConnect(this.open);
    }
  }

  // cancel: a drag started, a menu opened, or the trigger was turned off.
  cancel() {
    if (this.open) this._close();
    this.row = null;
    this.samples = [];
  }

  // openNow: the keyboard (P) or a menu item, with no intent to wait for.
  openNow(row, t) {
    if (this.open && this.open !== row) this._close();
    this.open = row;
    this.openAt = t;
    this.connected = false;
    this.leftAt = 0;
    this.onOpen(row);
    this.tick(t);
  }

  _close() {
    const row = this.open;
    this.open = null;
    this.connected = false;
    this.leftAt = 0;
    if (row != null) this.onClose(row);
  }
}
