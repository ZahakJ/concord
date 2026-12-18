// profilelink.js: a face opens the person's profile, wherever it is drawn.
//
//   <span use:profileLink={{ fpr, name }}><Avatar … /></span>
//
// Click or tap opens the profile card; Enter or Space does the same from the
// keyboard (the face is focusable and announced as a button). On a device
// with a real pointer, resting on the face opens the card after the same
// intent delay an @mention uses (Message.svelte), and leaving lets it go.
//
// Most faces sit inside a bigger control (a DM row, a voice channel's member
// row, a call tile) whose own click does something else, so the face's click
// stops there: the face opens the profile, the rest of the row keeps its job.

import { openProfilePopover, scheduleCloseProfilePopover } from "./state.svelte.js";

export const HOVER_DELAY = 320; // ms, as for @mentions

const canHover = () => typeof matchMedia === "function" && matchMedia("(hover: hover) and (pointer: fine)").matches;

// The key presses that activate the face, as a native button's would.
export const activates = (e) => e.key === "Enter" || e.key === " " || e.key === "Spacebar";

export function profileLink(node, opts) {
  let o = opts || {};
  let hovering = false;

  const label = () => (o.name ? `View ${o.name}'s profile` : "View profile");
  const apply = () => {
    if (o.fpr) {
      node.setAttribute("tabindex", "0");
      node.setAttribute("role", "button");
      node.setAttribute("aria-label", label());
      node.dataset.profile = o.fpr;
      node.classList.add("profile-link");
    } else {
      node.removeAttribute("tabindex");
      node.removeAttribute("role");
      node.removeAttribute("aria-label");
      delete node.dataset.profile;
      node.classList.remove("profile-link");
    }
  };

  const open = (e) => {
    if (!o.fpr) return;
    e.preventDefault();
    e.stopPropagation();
    openProfilePopover(o.fpr, node);
  };
  const onClick = (e) => open(e);
  const onKey = (e) => {
    if (activates(e)) open(e);
  };
  // Hover intent, for a mouse only: a touch "hover" is the tap itself.
  const onEnter = (e) => {
    if (!o.fpr || e.pointerType !== "mouse" || !canHover()) return;
    hovering = true;
    openProfilePopover(o.fpr, node, { delay: HOVER_DELAY });
  };
  const onLeave = () => {
    if (!hovering) return;
    hovering = false;
    scheduleCloseProfilePopover();
  };

  apply();
  node.addEventListener("click", onClick);
  node.addEventListener("keydown", onKey);
  node.addEventListener("pointerenter", onEnter);
  node.addEventListener("pointerleave", onLeave);
  return {
    update(next) {
      o = next || {};
      apply();
    },
    destroy() {
      node.removeEventListener("click", onClick);
      node.removeEventListener("keydown", onKey);
      node.removeEventListener("pointerenter", onEnter);
      node.removeEventListener("pointerleave", onLeave);
    },
  };
}
