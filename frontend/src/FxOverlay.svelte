<script>
  // The stackable-effect layer: snow, rain, a starfield, embers, a CRT grille
  // or tumbling leaves, drawn OVER the app so it composes with every theme
  // pack instead of belonging to one (app.css, "Stackable effects" — that
  // section carries the reasoning for the z-index, the seamless-loop rule and
  // the reduced-motion behaviour).
  //
  // Two mechanisms, usually both at once: tiled gradient sheets for the far
  // field (dense and nearly free, but every speck on a sheet moves in step)
  // and a canvas for the near field (lib/ambient.js: every speck its own
  // speed, depth, sway and turn, which is what stops the whole thing reading
  // as a moving wallpaper). lib/themefx.js says which effect gets what.
  //
  // The same component paints the real thing and the Appearance picker's
  // preview cards. `mini` switches it from viewport-fixed to card-absolute and
  // `s` shrinks every periodic length, so a card runs the actual effect at
  // ~40% scale rather than a hand-drawn impression of it.
  import AmbientCanvas from "./AmbientCanvas.svelte";
  import FxLayer from "./FxLayer.svelte";
  import { fxSpec, resolveFx } from "./lib/themefx.js";

  let { fx = "", mini = false, s = 1, scale = 1 } = $props();

  // Seasonal is drawn as whichever effect this month is (lib/themefx.js).
  const shown = $derived(resolveFx(fx));
  const spec = $derived(fxSpec(shown));
  const sheets = $derived(Array.from({ length: spec.sheets }, (_, i) => i));

  // Weather in a window nobody is looking at is power spent on nothing: the
  // sheets pause while the window is unfocused or the tab hidden (the canvas
  // near field does the same on its own). Previews follow the window too.
  let paused = $state(false);
  $effect(() => {
    const sync = () => (paused = document.hidden || !document.hasFocus());
    sync();
    document.addEventListener("visibilitychange", sync);
    window.addEventListener("blur", sync);
    window.addEventListener("focus", sync);
    return () => {
      document.removeEventListener("visibilitychange", sync);
      window.removeEventListener("blur", sync);
      window.removeEventListener("focus", sync);
    };
  });
</script>

{#if shown}
  <div
    class="fx-overlay fxo-{shown}"
    class:mini
    class:paused
    style={s === 1 ? null : `--fx-s:${s}`}
    aria-hidden="true"
  >
    <!-- `fo` carries the shared geometry. It has to be a class and not
         `.fx-overlay > span`: the particle engine's own root is a <span> too,
         and a descendant selector that catches it inflates the field well past
         the window, so most of a drift falls outside the clip. -->
    {#each sheets as i (i)}
      <span class="fo fo-{i}"></span>
    {/each}
    {#if spec.particle}
      <!-- Seeded by the effect id, so the field is the same on every reload
           and does not reshuffle when an unrelated re-render happens. -->
      <!-- Keyed on the effect, so switching effects starts a fresh field. -->
      {#if spec.particle.engine === "canvas"}
        {#key shown}
          <AmbientCanvas spec={spec.particle} seed={shown} {scale} {mini} />
        {/key}
      {:else}
        <FxLayer fx={spec.particle} seed={shown} {scale} />
      {/if}
    {/if}
  </div>
{/if}
