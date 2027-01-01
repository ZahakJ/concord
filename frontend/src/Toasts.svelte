<script>
  // Toast stack (bottom-right). Renders S.toasts — pushed via flash()/toastOk()/
  // toastError() in state.svelte.js — newest at the bottom, capped at 3 visible
  // (older ones stay queued and appear as newer ones expire). One surface for
  // every kind: the lifted ground, a hairline and the float shadow, with the
  // kind carried by the icon's ink alone — no coloured edge, no wash, no
  // draining rail. Enter/exit animations collapse to instant when the user
  // prefers reduced motion.
  import { fly } from "svelte/transition";
  import { cubicOut } from "svelte/easing";
  import { tick } from "svelte";
  import { S, dismissToast } from "./lib/state.svelte.js";
  import Icon from "./Icon.svelte";
  import { reducedMotion } from "./lib/motion.js";
  import { toastSpot, staleToasts } from "./lib/toastplace.js";

  const MAX_VISIBLE = 3;
  const visible = $derived(S.toasts.slice(-MAX_VISIBLE));


  const ICONS = { info: "info", success: "check", error: "alert" };

  // Announcing. Each toast used to be its own role=status/alert element,
  // created with its text already inside it — and a live region that arrives
  // already holding its message is one screen readers routinely never read.
  // Two regions now stay mounted for the life of the app, empty, and a new
  // toast's text is written INTO them: a change to a region that was already
  // there is the case every screen reader announces. Cleared first and filled
  // a frame later so the same message twice is still two announcements.
  // Never over a dialog's buttons or words, nor over a control floating on
  // the feed (lib/toastplace.js). Measured when a toast arrives, when a
  // dialog opens or closes, when the window changes size, and every quarter
  // second while one is up.
  let stackEl = $state(null);
  let spot = $state(null);
  const spotStyle = $derived.by(() => {
    if (!spot) return "";
    const side = (k) => (spot[k] !== undefined ? `${k}:${Math.round(spot[k])}px` : `${k}:auto`);
    return [side("left"), side("right"), side("top"), side("bottom"), `width:${Math.round(spot.width)}px`, "transform:none"].join(";");
  });
  function rectOf(el) {
    const r = el.getBoundingClientRect();
    return { x: r.left, y: r.top, w: r.width, h: r.height };
  }
  function measure() {
    if (!stackEl) return;
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    // The largest open modal is the one on top that matters.
    let dialog = null;
    for (const el of document.querySelectorAll('[role="dialog"][aria-modal="true"], [data-toast-avoid]')) {
      if (stackEl.contains(el)) continue;
      const r = rectOf(el);
      if (r.w > 0 && r.h > 0 && (!dialog || r.w * r.h > dialog.w * dialog.h)) dialog = r;
    }
    const floats = [...document.querySelectorAll("[data-toast-clear]")].map(rectOf);
    // The stylesheet's own corner, measured without the last placement.
    const was = stackEl.getAttribute("style") || "";
    stackEl.setAttribute("style", "");
    const home = rectOf(stackEl);
    stackEl.setAttribute("style", was);
    const h = Math.max(home.h, 56);
    spot = toastSpot({ vw, vh, home: { ...home, h }, h, dialog, floats });
  }
  $effect(() => {
    void visible.length;
    void S.modal;
    if (!visible.length) {
      spot = null;
      return;
    }
    tick().then(() => requestAnimationFrame(measure));
  });
  $effect(() => {
    const on = () => visible.length && measure();
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  });
  // A dialog that opens, animates in or changes page under a toast already
  // on screen moves nothing the effects above can see: while a toast is up,
  // look again a few times a second. Cheap (a handful of rects), and only
  // for the few seconds a toast lives.
  $effect(() => {
    if (!visible.length) return;
    const t = setInterval(measure, 250);
    return () => clearInterval(t);
  });

  // Somewhere else: the toasts that belonged to where the reader was go.
  let place = "";
  $effect(() => {
    const here = `${S.activeGuildId}|${S.activeChannelId}|${S.modal?.kind || ""}|${S.modal?.page || ""}`;
    if (place && here !== place) for (const id of staleToasts(S.toasts, Date.now())) dismissToast(id);
    place = here;
  });

  let polite = $state("");
  let urgent = $state("");
  let said = 0;
  $effect(() => {
    const fresh = S.toasts.filter((t) => t.id > said);
    if (!fresh.length) return;
    said = Math.max(...fresh.map((t) => t.id));
    const last = fresh[fresh.length - 1];
    const err = last.kind === "error";
    if (err) urgent = "";
    else polite = "";
    requestAnimationFrame(() => {
      if (err) urgent = last.text;
      else polite = last.text;
    });
  });
</script>

<div class="sr-only" role="status" aria-live="polite" aria-atomic="true">{polite}</div>
<div class="sr-only" role="alert" aria-live="assertive" aria-atomic="true">{urgent}</div>

<div class="toasts" bind:this={stackEl} style={spotStyle}>
  {#each visible as t (t.id)}
    <div
      class="toast {t.kind}"
      in:fly={{ y: 8, duration: reducedMotion() ? 0 : 150, easing: cubicOut }}
      out:fly={{ y: 4, duration: reducedMotion() ? 0 : 120 }}
    >
      <span class="t-icon"><Icon name={ICONS[t.kind] || "info"} size={16} /></span>
      <span class="t-text">{t.text}</span>
      {#if t.action}
        <button
          class="t-action"
          onclick={() => {
            dismissToast(t.id);
            t.action.run();
          }}>{t.action.label}</button
        >
      {/if}
      <button class="t-close" onclick={() => dismissToast(t.id)} aria-label="Dismiss notification">
        <Icon name="close" size={12} />
      </button>
    </div>
  {/each}
</div>

<style>
  .toasts {
    position: fixed;
    /* Clear of the composer, which is what the bottom-right corner belongs to:
       a 16px offset put every toast on the composer's icon row. --composer-h is
       published by Composer.svelte and unset wherever there is no composer (a
       forum board, the empty state), which is what the fallback covers. */
    bottom: calc(var(--composer-h, 0px) + var(--sp-5));
    right: var(--sp-5);
    /* Above the bottom sheets/scrims (400/401) so a toast fired from a sheet
       action is visible; still under the app lock (500). */
    z-index: var(--z-toast);
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    width: min(360px, calc(100 * var(--vw) - 32px));
    /* The container spans the corner even when empty; only toasts take clicks. */
    pointer-events: none;
  }
  .toast {
    position: relative;
    pointer-events: auto;
    display: flex;
    align-items: flex-start;
    gap: 10px;
    align-items: center;
    padding: 10px 8px 10px 10px;
    color: var(--text);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    font-size: var(--fs-compact);
    line-height: 1.4;
    box-shadow: var(--shadow-pop);
  }
  /* 0.63: the kind is a small tinted disc, read before the words. */
  .toast.error .t-icon {
    color: var(--danger-text);
    background: var(--danger-soft);
  }
  .toast.success .t-icon {
    color: var(--ok-text);
    background: var(--ok-soft);
  }
  .toast.info .t-icon {
    color: var(--accent-hover);
    background: var(--accent-soft);
  }
  .t-icon {
    flex-shrink: 0;
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: 50%;
  }
  .t-text {
    flex: 1;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .t-action {
    flex-shrink: 0;
    align-self: center;
    padding: var(--sp-1) var(--sp-2);
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--accent);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
  }
  @media (pointer: fine) {
    .t-action:hover {
      background: var(--bg-3);
    }
  }
  .t-close {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    padding: 0;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
  }
  @media (pointer: fine) {
    .t-close:hover {
      color: var(--text);
      background: var(--bg-3);
    }
  }
  .t-close:active {
    color: var(--text);
    background: var(--bg-3);
  }

  /* ---- touch adjustments: top-center, below the mobile top bar, so toasts
     never cover the composer or hide behind the keyboard. ---- */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .toasts {
      bottom: auto;
      /* Anchored to the shell's chrome, not to a number. The hardcoded 62px was
         measured against the bare top bar, so the moment the connection bar
         appeared — "Catching up…", "Offline — reconnecting…", the two most
         common phone states — a toast was drawn straight over it, and over the
         search row underneath that. --mchrome is declared in app.css and kept
         up to date by MobileShell, which knows how tall its own chrome is. */
      top: calc(var(--mchrome) + 10px);
      right: 50%;
      transform: translateX(50%);
      width: min(420px, calc(100 * var(--vw) - 24px));
    }
    .toast {
      font-size: var(--fs-ui);
    }
    /* Toasts are short-lived and stacked, so the glyph stays 32px and an
       invisible overlay carries the tap area to 44px. */
    .t-close {
      width: 32px;
      height: 32px;
      position: relative;
    }
    .t-close::after {
      content: "";
      position: absolute;
      inset: -6px;
    }
  }
</style>
