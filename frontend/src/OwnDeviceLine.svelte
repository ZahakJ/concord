<script>
  // OwnDeviceLine.svelte — the phone's one line for a call another device of
  // this account is in: which device, a live pulse, Switch, and ×.
  //
  // It sits where the call's own pill sits once this phone is in the call
  // (FloatingCall's phone pill, under the top bar), with the same height and
  // shape. So Switch reads as the line turning into the call: it leaves
  // where the pill arrives. It is information, not a ring, so it carries no
  // accent border and covers nothing the top bar holds.
  import { fly, fade } from "svelte/transition";
  import { cubicOut } from "svelte/easing";
  import Icon from "./Icon.svelte";
  import { reducedMotion } from "./lib/motion.js";
  import { haptic } from "./lib/touch.js";

  let { device = "", where = "", at = "top", onSwitch, onDismiss } = $props();

  // A computer's name reads as a screen, anything else as a device.
  const icon = $derived(/desktop|laptop|mac|pc|linux|windows|computer|workstation/i.test(device) ? "screen" : "devices");
  let switching = $state(false);
  let top = $state(52);
  function measure() {
    const bar = document.querySelector(".mtopbar");
    top = bar ? Math.round(bar.getBoundingClientRect().bottom) : 52;
  }
  $effect(() => {
    measure();
    const t = setTimeout(measure, 250);
    return () => clearTimeout(t);
  });
  const enter = (node) => (reducedMotion() ? fade(node, { duration: 0 }) : fly(node, { y: -10, duration: 260, easing: cubicOut, opacity: 0 }));
  // After Switch the line does not slide away: it has already taken the
  // call's colour (.switching) and fades out under the arriving pill, so the
  // two read as one thing changing in place.
  const leave = (node) =>
    reducedMotion() ? fade(node, { duration: 0 }) : switching ? fade(node, { duration: 220, delay: 80 }) : fly(node, { y: -10, duration: 200, easing: cubicOut, opacity: 0 });

  function doSwitch() {
    if (switching) return;
    haptic("medium");
    switching = true;
    onSwitch?.();
  }
</script>

<svelte:window onresize={measure} />

<div class="odl-wrap" class:bottom={at === "bottom"} style={at === "bottom" ? "" : `top:${top}px`} in:enter|global out:leave|global>
  <div class="odl" class:switching role="status">
    <span class="odl-dev" aria-hidden="true">
      <Icon name={icon} size={15} />
      <span class="odl-pulse"></span>
    </span>
    <span class="odl-text">
      <span class="odl-name">In call on <bdi>{device || "your other device"}</bdi></span>
      {#if where}<span class="odl-where"><bdi>{where}</bdi></span>{/if}
    </span>
    <button class="odl-switch" onclick={doSwitch} disabled={switching} aria-label="Switch here">
      <span class="odl-switch-face">
        {#if switching}<span class="odl-spin" aria-hidden="true"></span>{:else}Switch{/if}
      </span>
    </button>
    <button class="odl-x" onclick={() => onDismiss?.()} aria-label="Not now">
      <Icon name="close" size={14} />
    </button>
  </div>
</div>

<style>
  .odl-wrap {
    container-type: inline-size;
    position: fixed;
    left: 0;
    right: 0;
    z-index: var(--z-dock);
    padding: var(--sp-2) var(--sp-3) 0;
    pointer-events: none;
  }
  /* Home: above the tab bar, clear of the guild strip and the header. */
  .odl-wrap.bottom {
    bottom: calc(var(--tabbar-h, 64px) + var(--sp-2));
    padding-top: 0;
  }
  .odl {
    --tint: var(--presence-on);
    pointer-events: auto;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: 48px;
    padding: 0 2px 0 6px;
    border-radius: var(--radius-pill);
    color: var(--text);
  }
  .odl-dev {
    position: relative;
    flex: none;
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    border-radius: 50%;
    color: var(--tint);
    background: color-mix(in srgb, var(--tint) 14%, transparent);
  }
  /* The call over there is live: one soft ring breathing out from the
     device, slow enough to read as alive rather than as an alarm. */
  .odl-pulse {
    position: absolute;
    inset: 0;
    border-radius: 50%;
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--tint) 55%, transparent);
    animation: odl-breathe 2.4s ease-out infinite;
  }
  @keyframes odl-breathe {
    0% {
      box-shadow: 0 0 0 0 color-mix(in srgb, var(--tint) 50%, transparent);
    }
    70%,
    100% {
      box-shadow: 0 0 0 9px color-mix(in srgb, var(--tint) 0%, transparent);
    }
  }
  /* Two tiers inside the one line: the device, and under it the room,
     muted. Side by side a phone's width left "In call o…" and no room. */
  .odl-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    justify-content: center;
    line-height: 1.2;
    white-space: nowrap;
  }
  .odl-name,
  .odl-where {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .odl-name {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .odl-where {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  /* A 44px target around a 36px face, inset from the pill's edge as far as
     the device icon is from the other edge. */
  .odl-switch {
    flex: none;
    display: grid;
    place-items: center;
    min-height: 44px;
    padding: 0;
    background: none;
  }
  .odl-switch-face {
    display: grid;
    place-items: center;
    min-width: 76px;
    height: 36px;
    padding: 0 14px;
    border-radius: var(--radius-pill);
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--accent-contrast, #fff);
    background: var(--accent);
    transition: transform var(--dur-quick) ease, background var(--dur-standard) ease;
  }
  .odl-switch:active .odl-switch-face {
    transform: scale(0.95);
  }
  .odl-x {
    flex: none;
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    margin-left: -6px;
    border-radius: 50%;
    color: var(--text-muted);
    opacity: 0.6;
  }
  .odl-x:active {
    opacity: 1;
    background: var(--bg-3);
  }
  .odl-spin {
    width: 14px;
    height: 14px;
    border-radius: 50%;
    border: 2px solid color-mix(in srgb, currentColor 35%, transparent);
    border-top-color: currentColor;
    animation: odl-spin 0.8s linear infinite;
  }
  @keyframes odl-spin {
    to {
      transform: rotate(360deg);
    }
  }

  /* The call pill's shape, a step lifted off the page and neutral where the
     pill is tinted. On Switch it takes the pill's tint (--dur-calm),
     so the pill arriving in its place is the same object, now live. */
  .odl {
    border: 1px solid var(--border);
    background: color-mix(in srgb, var(--bg-2) 94%, var(--text));
    box-shadow: 0 2px 8px color-mix(in srgb, #000 12%, transparent);
    transition: border-color var(--dur-calm) ease, background var(--dur-calm) ease;
  }
  .odl.switching {
    border-color: color-mix(in srgb, var(--tint) 34%, var(--border));
    background:
      linear-gradient(color-mix(in srgb, var(--tint) 13%, transparent), color-mix(in srgb, var(--tint) 13%, transparent)),
      var(--bg-2);
  }
  .odl.switching .odl-pulse {
    animation-duration: 1s;
  }

  /* Large text on a phone: the device's name needs the room more than
     Switch needs its breadth. */
  @container (max-width: 330px) {
    .odl-switch-face {
      min-width: 0;
      padding: 0 12px;
    }
  }

  :global(:root[data-motion="reduced"]) .odl-pulse,
  :global(:root[data-motion="reduced"]) .odl-spin {
    animation: none;
  }
</style>
