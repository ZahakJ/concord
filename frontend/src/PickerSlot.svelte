<script>
  // PickerSlot — the Attach panel's photo area when Android draws it.
  //
  // This box is where the embedded photo picker goes (lib/embedpicker.js).
  // The picker itself is a system surface laid over it by the native side;
  // what is drawn here is only seen while the picker is not on it: as the
  // panel slides in or out, while it switches to Express or More, and in the
  // moment before the first session has drawn. So it is drawn to look like
  // the picker at rest, a quiet grid of empty cells on the panel's ground,
  // and the hand-over either way reads as the photos arriving, not as a box
  // being swapped.
  //
  // active: the panel is at rest and showing the photos. ctl: the composer's
  // EmbedPicker. expanded: the panel is grown. night: the app's theme is
  // dark. keep: the keys still staged from this session, for a session
  // reopened after a pause.
  import { onDestroy } from "svelte";
  import { rectOf, sameRect } from "./lib/embedpicker.js";

  let { ctl = null, active = false, expanded = false, night = false, keep = () => [] } = $props();

  // Whether a running animation moves or resizes the box (a fade does not:
  // the picker is drawn over it at full strength either way, and waiting for
  // the panel's cross-fade would show the placeholder for its length).
  const moves = (a) => {
    try {
      return a.effect.getKeyframes().some((k) => "transform" in k || "translate" in k || "scale" in k || "height" in k);
    } catch {
      return true;
    }
  };

  let el = $state(null);
  let last = null;
  let raf = 0;
  let warmed = false;
  let shownGrown = false;

  function sync() {
    cancelAnimationFrame(raf);
    raf = requestAnimationFrame(() => {
      if (!ctl || !el) return;
      const r = rectOf(el.getBoundingClientRect());
      if (!r) return;
      if (!active) {
        // Sliding in: its size is already final (only a transform moves the
        // panel), so the session can open now and be ready at rest.
        if (!warmed) {
          warmed = true;
          ctl.open(r, { night, keep: keep() });
        }
        if (ctl.showing) ctl.cover();
        last = null;
        return;
      }
      if (ctl.showing && sameRect(r, last) && shownGrown === expanded) return;
      // A CSS animation still moving or fading the panel's body (the page
      // cross-fade, the More page's slide): show once it has finished, so the
      // picker lands on the box where it will stay.
      const moving = (document.getAnimations?.() || []).filter(
        (a) => a.playState === "running" && a.effect?.target instanceof Element && a.effect.target.contains(el) && moves(a),
      );
      if (moving.length) {
        Promise.all(moving.map((a) => a.finished.catch(() => {}))).then(sync);
        return;
      }
      last = r;
      shownGrown = expanded;
      ctl.show(r, { night, keep: keep(), expanded });
    });
  }

  $effect(() => {
    active;
    night;
    expanded;
    sync();
  });

  $effect(() => {
    if (!el || !ctl) return;
    ctl.onCovered = () => {
      last = null;
      sync();
    };
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(sync) : null;
    ro?.observe(el);
    window.addEventListener("resize", sync);
    return () => {
      ro?.disconnect();
      window.removeEventListener("resize", sync);
      if (ctl.onCovered) ctl.onCovered = null;
    };
  });

  onDestroy(() => {
    cancelAnimationFrame(raf);
    ctl?.cover({ idle: true });
  });
</script>

<div class="slot" bind:this={el} data-testid="picker-slot" aria-label="Your photos, shown by Android" role="region">
  <!-- Grown, the picker draws its own tabs and leaves parts of its surface
       clear: the empty cells would show through there, so none are drawn. -->
  {#if !(expanded && active)}
    <div class="cells" aria-hidden="true">
      {#each { length: 12 } as _}<span></span>{/each}
    </div>
  {/if}
</div>

<style>
  .slot {
    position: relative;
    flex: 1;
    min-height: 0;
    overflow: hidden;
    background: var(--bg-2);
  }
  /* The picker's collapsed grid: square cells, a hairline apart. Faint
     enough to read as "photos go here", never as content. */
  .cells {
    display: grid;
    grid-template-columns: repeat(var(--pick-cols, 3), 1fr);
    gap: 2px;
    padding: 0 2px;
  }
  .cells span {
    aspect-ratio: 1;
    border-radius: 4px;
    background: color-mix(in srgb, var(--text) 5%, transparent);
  }
</style>
