// rowswipe.js — a list row's two swipes, on a phone: aside to clear it, the
// other way to reply to it.
//
// The same physics as the app's sheets (lib/sheet.js), turned sideways:
//   • pointer events, touch and pen only: a mouse has hover actions and keys;
//   • the gesture is decided in its first few pixels. Mostly sideways and it
//     is a swipe; anything else is left to the scroller for good
//     (`touch-action: pan-y` on the row keeps the browser from taking a
//     sideways move as a scroll of its own);
//   • CLEAR, toward the inline start (leftward in a left-to-right page, the
//     way a row is brushed off a list): the row tracks the finger 1:1. Past a
//     third of its width (capped at 120px) OR flung faster than 0.6 px/ms, it
//     goes: it slides out, the gap closes, then `onClear` runs. Otherwise it
//     springs back;
//   • REPLY, toward the inline end: the row gives a little, at about half the
//     finger's travel and never past 72px, and always springs back; pulled
//     far enough, `onReply` runs as it lands;
//   • a tap that became a swipe does not also click the row.
//
// The row says what will happen with one cue and no chrome: `--swipe` (clear)
// and `--swipe-reply` run from 0 to 1 as the pull commits, and `data-swipe` is
// "armed" or "reply" once letting go would act. The stylesheet does what it
// wants with those; this file moves the row and nothing else.
import { haptic } from "./touch.js";
import { reducedMotion } from "./motion.js";
import { swipeOutcome } from "./digest.js";

const SLOP = 8; // px before the gesture is decided
const EXIT_MS = 190;
const CLOSE_MS = 160;
const REPLY_MAX = 72;
const REPLY_AT = 48;
const SETTLE = "transform 0.24s var(--ease-spring)";
const EXIT = `transform ${EXIT_MS}ms var(--ease-in, ease-in)`;

// `opts`: { clear, onClear, onReply, slide, fields }.
//   clear    whether the row can be cleared
//   onReply  given, the row can be swiped the other way to reply
//   slide    selector of the element that moves (default: the first child),
//            so the cue can sit still behind it
//   fields   let a swipe start on a text field (a composer that is dismissed
//            by swiping it)
export function rowswipe(node, opts) {
  let o = opts || {};
  let id = null;
  let x0 = 0;
  let y0 = 0;
  let lastX = 0;
  let lastT = 0;
  let v = 0;
  let mode = ""; // "" undecided | "clear" | "reply" | "scroll"
  let armed = "";
  let busy = false;
  const rtl = () => getComputedStyle(node).direction === "rtl";
  const slider = () => (o.slide ? node.querySelector(o.slide) : node.firstElementChild) || node;

  // dx > 0 moves toward the clearing side, dx < 0 toward the reply side.
  function place(dx, how = "") {
    const el = slider();
    el.style.transition = how;
    el.style.transform = dx ? `translateX(${rtl() ? dx : -dx}px)` : "";
    const span = Math.max(1, Math.min(120, node.offsetWidth * 0.33));
    node.style.setProperty("--swipe", String(Math.min(1, Math.max(0, dx) / span)));
    node.style.setProperty("--swipe-reply", String(Math.min(1, Math.max(0, -dx) / REPLY_AT)));
  }

  function arm(next) {
    if (next === armed) return;
    armed = next;
    if (armed) {
      node.dataset.swipe = armed;
      haptic("light");
    } else delete node.dataset.swipe;
  }

  function down(e) {
    if (busy || e.pointerType === "mouse" || !e.isPrimary) return;
    if (!o.clear && !o.onReply) return;
    // A field or a control with gestures of its own keeps them.
    if (e.target.closest?.("[data-noswipe]") && !node.matches("[data-noswipe]")) return;
    if (!o.fields && e.target.closest?.("input, textarea")) return;
    id = e.pointerId;
    x0 = lastX = e.clientX;
    y0 = e.clientY;
    lastT = e.timeStamp;
    v = 0;
    mode = "";
  }

  function move(e) {
    if (e.pointerId !== id || mode === "scroll") return;
    const sign = rtl() ? 1 : -1;
    const along = (e.clientX - x0) * sign; // toward the clearing side
    const across = Math.abs(e.clientY - y0);
    if (!mode) {
      if (Math.abs(along) < SLOP && across < SLOP) return;
      if (across > Math.abs(along)) mode = "scroll";
      else if (along > 0 && o.clear) mode = "clear";
      else if (along < 0 && o.onReply) mode = "reply";
      else mode = "scroll";
      if (mode === "scroll") return;
      node.dataset.swiping = mode;
      try {
        node.setPointerCapture(id);
      } catch {
        /* the pointer is already gone */
      }
    }
    const dt = e.timeStamp - lastT;
    if (dt > 0) v = ((e.clientX - lastX) * sign) / dt;
    lastX = e.clientX;
    lastT = e.timeStamp;
    if (mode === "clear") {
      const dx = Math.max(0, along);
      place(dx);
      arm(swipeOutcome(dx, 0, node.offsetWidth) === "clear" ? "armed" : "");
    } else {
      const d = Math.min(REPLY_MAX, Math.max(0, -along) * 0.6);
      place(-d);
      arm(d >= REPLY_AT ? "reply" : "");
    }
    e.preventDefault();
  }

  function eatClick(e) {
    e.stopPropagation();
    e.preventDefault();
  }

  function up(e) {
    if (e.pointerId !== id) return;
    const was = mode;
    const sign = rtl() ? 1 : -1;
    const dx = Math.max(0, (e.clientX - x0) * sign);
    // A finger that stopped before lifting was not flung.
    const vel = e.timeStamp - lastT > 80 ? 0 : v;
    const reply = armed === "reply";
    id = null;
    mode = "";
    if (was !== "clear" && was !== "reply") return;
    // The click a lifted swipe synthesizes belongs to nobody.
    node.addEventListener("click", eatClick, { capture: true, once: true });
    setTimeout(() => node.removeEventListener("click", eatClick, { capture: true }), 350);
    delete node.dataset.swiping;
    const cancelled = e.type === "pointercancel";
    if (was === "clear" && !cancelled && swipeOutcome(dx, vel, node.offsetWidth) === "clear") return commit();
    place(0, reducedMotion() ? "" : SETTLE);
    arm("");
    if (was === "reply" && reply && !cancelled) o.onReply?.();
  }

  // The row leaves, the gap it left closes, and then the list hears about it:
  // the data changes once there is nothing left on screen to snap.
  function commit() {
    busy = true;
    node.dataset.swipe = "gone";
    const done = () => {
      busy = false;
      o.onClear?.();
    };
    if (reducedMotion()) return done();
    place(node.offsetWidth, EXIT);
    setTimeout(() => {
      node.style.height = node.offsetHeight + "px";
      node.style.overflow = "hidden";
      node.style.transition = `height ${CLOSE_MS}ms var(--ease-out), opacity ${CLOSE_MS}ms linear`;
      requestAnimationFrame(() => {
        node.style.height = "0px";
        node.style.opacity = "0";
      });
      setTimeout(done, CLOSE_MS);
    }, EXIT_MS);
  }

  node.addEventListener("pointerdown", down);
  node.addEventListener("pointermove", move);
  node.addEventListener("pointerup", up);
  node.addEventListener("pointercancel", up);
  return {
    update(next) {
      o = next || {};
    },
    destroy() {
      node.removeEventListener("pointerdown", down);
      node.removeEventListener("pointermove", move);
      node.removeEventListener("pointerup", up);
      node.removeEventListener("pointercancel", up);
    },
  };
}
