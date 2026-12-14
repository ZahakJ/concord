<script>
  // Settings › Voice & video › Speaking ring: the colour and the style of the
  // ring drawn round whoever is talking, for your own screens only. Others see their
  // own choice; nothing here is sent anywhere.
  //
  // The preview is your own face wearing the ring, driven by a made-up voice
  // through the same --lvl the real one writes (lib/speaklevel.js), so every
  // style is seen as it behaves in a call. Under reduced motion it holds a
  // steady level instead.
  import { onDestroy } from "svelte";
  import Avatar from "../Avatar.svelte";
  import Segmented from "../Segmented.svelte";
  import { S, setPref, applyAppearance } from "../lib/state.svelte.js";
  import { motionMode } from "../lib/motion.js";
  import { SPEAK_COLORS, SPEAK_STYLES, speakColorOf, speakStyleOf } from "../lib/speakring.js";

  let { title = "Speaking ring" } = $props();
  // Saved, then stamped on the root at once: no theme crossfade, so dragging
  // the picker repaints the rings and nothing else.
  function set(key, value) {
    setPref(key, value);
    applyAppearance();
  }
  const color = $derived(speakColorOf(S.prefs.speakColor));
  const style = $derived(speakStyleOf(S.prefs.speakStyle));
  const custom = $derived(!!color && !SPEAK_COLORS.some((c) => c.color === color));
  const reduced = $derived(motionMode(S.prefs.motion) === "reduced");

  let face = $state(null);
  let raf = 0;
  const t0 = performance.now();
  // A voice in words: phrases of a second or two with breaths between, and
  // syllables inside them, eased the way the follower eases a real one.
  let drawn = 0;
  function voice(ms) {
    const t = ms / 1000;
    const phrase = (t % 3.4) < 2.3 ? 1 : 0;
    const syll = 0.55 + 0.45 * Math.abs(Math.sin(t * 7.3) * Math.sin(t * 2.9 + 1));
    return phrase * syll;
  }
  function frame(now) {
    const want = voice(now - t0);
    drawn += (want - drawn) * (want > drawn ? 0.35 : 0.08);
    face?.style.setProperty("--lvl", drawn.toFixed(3));
    raf = requestAnimationFrame(frame);
  }
  $effect(() => {
    if (!face) return;
    cancelAnimationFrame(raf);
    if (reduced) face.style.setProperty("--lvl", "0.8");
    else raf = requestAnimationFrame(frame);
    return () => cancelAnimationFrame(raf);
  });
  onDestroy(() => cancelAnimationFrame(raf));
</script>

<section class="dev ring-set" aria-labelledby="ring-title">
  <div class="dev-head">
    <span class="dev-title" id="ring-title">{title}</span>
    <span class="local">Only you see it</span>
  </div>
  <div class="ring-body">
    <div class="stage" aria-hidden="true" data-testid="speak-preview">
      <span class="aura"></span>
      <span class="face speak-ring speaking" bind:this={face}>
        <Avatar name={S.displayName} emoji={S.identity.emoji} color={S.identity.color} image={S.identity.avatar} size={72} />
      </span>
      <span class="who">{S.displayName || "You"}</span>
    </div>
    <div class="ctrls">
      <div class="ctrl">
        <span class="lbl" id="ring-colour">Colour</span>
        <div class="swatches" role="radiogroup" aria-labelledby="ring-colour">
          {#each SPEAK_COLORS as c (c.name)}
            <button
              class="swatch"
              class:base={!c.color}
              class:sel={color === c.color}
              role="radio"
              aria-checked={color === c.color}
              title={c.name}
              aria-label={c.name}
              style={c.color ? `--sw:${c.color}` : ""}
              onclick={() => set("speakColor", c.color)}
            ></button>
          {/each}
          <label class="swatch pick" class:sel={custom} title="Any colour" style={custom ? `--sw:${color}` : ""}>
            <input
              type="color"
              aria-label="Any colour"
              value={color || "#3fb46a"}
              oninput={(e) => set("speakColor", speakColorOf(e.currentTarget.value))}
            />
          </label>
        </div>
      </div>
      <div class="ctrl">
        <span class="lbl">Style</span>
        <Segmented
          label="Speaking ring style"
          value={style}
          onChange={(v) => set("speakStyle", v)}
          options={SPEAK_STYLES.map((s) => ({ value: s.id, label: s.label }))}
        />
        <span class="hint">{SPEAK_STYLES.find((s) => s.id === style)?.sub}{style === "pulse" && reduced ? " Motion is reduced, so it holds still." : ""}</span>
      </div>
    </div>
  </div>
</section>

<style>
  .dev {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-4);
    background: color-mix(in srgb, var(--bg-3) 50%, var(--bg-elevated));
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    margin-top: var(--sp-1);
  }
  .dev-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .dev-title {
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
  }
  .local {
    margin-inline-start: auto;
    font-size: var(--fs-xs);
    color: var(--text-muted);
    padding: 2px var(--sp-2);
    border-radius: 999px;
    background: color-mix(in srgb, var(--text) 6%, transparent);
  }
  .ring-body {
    display: grid;
    grid-template-columns: 168px minmax(0, 1fr);
    gap: var(--sp-4);
    align-items: center;
  }
  /* A small stage: a dim floor with a wash of the ring's own colour behind
     the face, so the preview reads as "a call", not as a form control. */
  .stage {
    position: relative;
    display: grid;
    place-items: center;
    align-content: center;
    gap: var(--sp-2);
    height: 168px;
    border-radius: var(--radius-lg);
    background: var(--bg-1);
    border: 1px solid var(--hairline);
    overflow: hidden;
  }
  .aura {
    position: absolute;
    inset: 0;
    background: radial-gradient(60% 55% at 50% 42%, color-mix(in srgb, var(--speak-pick, var(--presence-on)) 16%, transparent), transparent 70%);
    pointer-events: none;
  }
  .face {
    --ring-gap: 4px;
    display: grid;
    place-items: center;
  }
  .who {
    position: relative;
    font-size: var(--fs-sm);
    font-weight: 600;
    color: var(--text);
    max-width: 140px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ctrls {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
    min-width: 0;
  }
  .ctrl {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    align-items: flex-start;
  }
  .lbl {
    font-size: var(--fs-sm);
    font-weight: 600;
    color: var(--text-muted);
  }
  .hint {
    font-size: var(--fs-sm);
    color: var(--text-muted);
  }
  .swatches {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
  .swatch {
    position: relative;
    width: 28px;
    height: 28px;
    min-height: 0;
    padding: 0;
    border: none;
    border-radius: 50%;
    background: var(--sw);
    cursor: pointer;
    transition: transform var(--dur-quick) ease;
  }
  .swatch:hover {
    transform: scale(1.08);
  }
  .swatch.base {
    background: var(--presence-on);
    color: transparent;
  }
  .swatch.sel {
    box-shadow:
      0 0 0 2px var(--bg-elevated),
      0 0 0 4px var(--text);
  }
  /* Any colour: a colour wheel until one is chosen, then that colour. */
  .swatch.pick {
    background: conic-gradient(#e5566f, #e9a43b, #e8d63b, #3fb46a, #38b2e8, #7a6ff0, #d65ccf, #e5566f);
  }
  .swatch.pick.sel {
    background: var(--sw);
  }
  .swatch.pick input {
    position: absolute;
    inset: 0;
    width: 100%;
    min-width: 0;
    height: 100%;
    min-height: 0;
    opacity: 0;
    cursor: pointer;
  }
  .swatch.pick:focus-within {
    outline: 2px solid var(--accent);
    outline-offset: 3px;
  }
  @media (max-width: 768px) {
    .ring-body {
      grid-template-columns: minmax(0, 1fr);
    }
    .stage {
      height: 152px;
    }
    /* The phone's tap floor (app.css) lifts every button's min-height;
       a swatch stays round at the larger size instead. */
    .swatches .swatch {
      flex: none;
      width: 36px;
      min-width: 36px;
      height: 36px;
      min-height: 36px;
      max-height: 36px;
    }
    .ctrl :global(.seg),
    .ctrl :global([role="radiogroup"].segmented) {
      width: 100%;
    }
  }
  @media (forced-colors: active) {
    .swatch {
      forced-color-adjust: none;
    }
    .swatch.sel {
      outline: 3px solid Highlight;
      outline-offset: 2px;
    }
  }
</style>
