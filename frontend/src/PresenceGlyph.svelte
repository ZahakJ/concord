<script>
  // The presence mark, by SHAPE as well as colour, so it reads without colour
  // vision: online a filled disc, idle a crescent, do-not-disturb a disc with a
  // bar, offline (and invisible, which looks the same to everyone else) a
  // hollow ring. Drawn as vector paths, not CSS: the crescent was a hard-stop
  // radial gradient and the bar a pseudo-element, and both turned to mush at the
  // 6–10px an avatar's dot actually is. The bite, the bar and the ring's middle
  // are holes, so whatever is behind the glyph shows through them.
  let { state = "on", size = 12 } = $props();

  // A ring about 2px wide at any size: thinner melts into its own anti-aliasing
  // on a small dot, thicker fills a large one in.
  const ring = $derived(((size <= 8 ? 1.5 : size >= 14 ? 2.5 : 2) * 20) / size);
</script>

<svg class="glyph {state}" width={size} height={size} viewBox="0 0 20 20" aria-hidden="true">
  {#if state === "idle"}
    <!-- The disc less a circle of r 6.6 centred at (4.6, 4.6); the two meet at
         (9.353, 0.021) and (0.021, 9.353). -->
    <path d="M9.353 .021A10 10 0 1 1 .021 9.353A6.6 6.6 0 0 0 9.353 .021Z" />
  {:else if state === "dnd"}
    <path
      fill-rule="evenodd"
      d="M10 0a10 10 0 1 1 0 20a10 10 0 1 1 0-20ZM6 8a2 2 0 0 0 0 4h8a2 2 0 0 0 0-4Z"
    />
  {:else if state === "off"}
    <circle cx="10" cy="10" r={10 - ring / 2} fill="none" stroke="currentColor" stroke-width={ring} />
  {:else}
    <circle cx="10" cy="10" r="10" />
  {/if}
</svg>

<style>
  .glyph {
    display: block;
    flex-shrink: 0;
    /* The disc touches the viewBox edge; its anti-aliased rim must not be
       clipped flat by the viewport. */
    overflow: visible;
    fill: currentColor;
    /* Green, not --ok: --ok is the ink in the default packs. */
    color: var(--presence-on);
  }
  .idle {
    color: var(--warn);
  }
  .dnd {
    color: var(--danger);
  }
  .off {
    color: var(--text-faint);
  }
</style>
