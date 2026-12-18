<script>
  // The near field of a window effect: one canvas, painted by lib/ambient.js.
  // Fills its parent (the fixed .fx-overlay, or a preview card).
  import { onMount } from "svelte";
  import { startField } from "./lib/ambient.js";

  let { spec, seed = "", scale = 1, mini = false } = $props();
  let canvas = $state(null);

  onMount(() => startField(canvas, spec, { seed, scale, mini }));
</script>

<canvas bind:this={canvas} class="ambient" aria-hidden="true"></canvas>

<style>
  .ambient {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    display: block;
    pointer-events: none;
  }
</style>
