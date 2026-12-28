<script>
  // ChipStrip — what is staged for the next message, on a phone.
  //
  // One row of 64-point chips above the field, in the order things were
  // added, scrolling sideways. A chip is the picture itself (or the file's
  // type), with a cross at its corner; tapping the rest of it opens the
  // options a staged attachment already has (edit, spoiler, name,
  // description). A pick still being read shows as a chip with a ring, so a
  // tap in the photo picker is answered at once. A share held for a tap
  // (another app shared more than may be sealed without the person) is a
  // wider chip that says what it is and what to do: its name, cut in the
  // middle so the extension stays, its size, and "Tap to attach".
  import { flip } from "svelte/animate";
  import Icon from "./Icon.svelte";
  import { chipKind, fileExt, fmtDuration, chipLabel, removeLabel, countLabel, deferredSize, nameParts } from "./lib/chips.js";
  import { stageState } from "./lib/stageload.js";
  import { reducedMotion } from "./lib/motion.js";

  // items: Composer's `pending`. staging: picks still being read, each
  // { key, thumb?, kind }. loading: how many other attachments are being read
  // (paste, File, a share). thumbOf / durOf: a picked video's still and
  // length, which a staged video has no other way to show. editing: the id
  // whose options are open.
  let {
    items = [],
    staging = [],
    loading = 0,
    max = 10,
    editing = "",
    thumbOf = () => "",
    durOf = () => 0,
    onOpen,
    onRemove,
  } = $props();

  const total = $derived(items.length + staging.length + loading);
  const count = $derived(countLabel(items.length + staging.length, max));

  // In: 160 ms, the width opening and the chip fading up. Out: 120 ms. Under
  // reduced motion both are an 80 ms fade.
  function chipIn(node) {
    if (reducedMotion()) return { duration: 80, css: (t) => `opacity:${t}` };
    const w = node.offsetWidth || 64;
    return {
      duration: 160,
      easing: (t) => 1 - Math.pow(1 - t, 3),
      css: (t) => `opacity:${t};width:${w * t}px;margin-right:${16 * t - 16}px;transform:scale(${0.85 + 0.15 * t})`,
    };
  }
  function chipOut() {
    if (reducedMotion()) return { duration: 80, css: (t) => `opacity:${t}` };
    return { duration: 120, css: (t) => `opacity:${t};transform:scale(${0.85 + 0.15 * t})` };
  }
  const flipMs = () => (reducedMotion() ? 0 : 160);
</script>

{#if total > 0}
  <div class="chips" role="list" aria-label="Attached to this message">
    {#if count}<span class="count" aria-label="{items.length + staging.length} of {max} attached">{count}</span>{/if}
    {#each items as p, i (p.id)}
      {@const kind = chipKind(p)}
      {@const thumb = kind === "image" ? p.dataUrl || p.preview : thumbOf(p)}
      {@const st = stageState(p)}
      <div class="chip-wrap" class:held={p.large && p.ls.deferred} role="listitem" in:chipIn out:chipOut animate:flip={{ duration: flipMs() }}>
        {#if p.large && p.ls.deferred}
          {@const np = nameParts(p.name)}
          {@const size = deferredSize(p)}
          <button
            type="button"
            class="chip held"
            aria-label={chipLabel(p, i, items.length)}
            disabled={p.ls.busy}
            onclick={() => onOpen?.(p.id)}
          >
            <span class="held-glyph" aria-hidden="true">
              <Icon name={kind === "video" ? "play" : "attach"} size={18} />
              <span class="ext">{fileExt(p.name) || "FILE"}</span>
            </span>
            <span class="held-text" aria-hidden="true">
              <span class="held-name"><bdi class="head">{np.head}</bdi>{#if np.tail}<bdi class="tail">{np.tail}</bdi>{/if}</span>
              <span class="held-sub">
                {#if p.ls.busy}Adding…{:else}{#if size}<span class="held-size">{size}</span><span class="dot">·</span>{/if}<span class="held-cta">Tap to attach</span>{/if}
              </span>
            </span>
          </button>
        {:else}
          <button
            type="button"
            class="chip"
            class:open={editing === p.id}
            class:spoiler={p.spoiler}
            aria-label={chipLabel(p, i, items.length)}
            aria-expanded={editing === p.id}
            onclick={() => onOpen?.(p.id)}
          >
            {#if thumb}
              <img src={thumb} alt="" draggable="false" decoding="async" />
            {:else if p.large}
              <span class="glyph large"><span class="ext">{fileExt(p.name) || "FILE"}</span></span>
            {:else}
              <span class="glyph">
                <Icon name={kind === "video" ? "play" : "attach"} size={20} />
                {#if kind === "file" && fileExt(p.name)}<span class="ext">{fileExt(p.name)}</span>{/if}
              </span>
            {/if}
            {#if p.spoiler}<span class="veil" aria-hidden="true"><Icon name="spoiler" size={18} /></span>{/if}
            {#if st === "loading"}
              <span class="shade" aria-hidden="true"></span>
              <svg class="ring" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="10" /></svg>
            {:else if st === "failed"}
              <span class="shade again" aria-hidden="true"><Icon name="alert" size={16} /> Retry</span>
            {:else if p.large}
              <!-- A large file being prepared in the core: a ring filling to
                   its edge, then a tick when it can be sent. -->
              <span class="prep" class:ready={!!p.ls.stagedId} style={`--p:${Math.floor(p.ls.pct)}`} aria-hidden="true">
                <!-- The svg turns -90° so the arc starts at the top; cx 40 lands the ring at (32, 24). -->
                <svg viewBox="0 0 64 64"><circle class="trk" cx="40" cy="32" r="17" /><circle class="arc" cx="40" cy="32" r="17" pathLength="100" /></svg>
                {#if p.ls.stagedId}<span class="tick"><Icon name="check" size={16} /></span>{:else}<span class="pct">{Math.floor(p.ls.pct)}%</span>{/if}
              </span>
            {/if}
            {#if kind === "video" && fmtDuration(durOf(p))}
              <span class="dur">{fmtDuration(durOf(p))}</span>
            {/if}
          </button>
        {/if}
        <button type="button" class="x" aria-label={removeLabel(p, i)} onclick={() => onRemove?.(p.id)}>
          <span class="x-disc" aria-hidden="true"><Icon name="close" size={12} /></span>
        </button>
      </div>
    {/each}
    {#each staging as s (s.key)}
      <div class="chip-wrap" role="listitem" in:chipIn out:chipOut>
        <span class="chip busy" aria-label="Adding {s.kind === 'video' ? 'a video' : 'a photo'}">
          {#if s.thumb}<img src={s.thumb} alt="" draggable="false" />{/if}
          <span class="shade" aria-hidden="true"></span>
          <svg class="ring" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="10" /></svg>
        </span>
      </div>
    {/each}
    {#each Array.from({ length: loading }, (_, k) => k) as k (k)}
      <div class="chip-wrap" role="listitem" in:chipIn out:chipOut>
        <span class="chip busy" aria-label="Adding an attachment">
          <span class="shade" aria-hidden="true"></span>
          <svg class="ring" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="10" /></svg>
        </span>
      </div>
    {/each}
  </div>
{/if}

<style>
  /* 80 high: 64 chips, 12 above (room for the cross's reach) and 4 below. */
  .chips {
    display: flex;
    align-items: center;
    /* 12 above the chips (room for the cross's target) and 8 below: the
       64 px chips kept 4 off the strip's foot, closer than any control may
       sit to its panel's edge. */
    height: 84px;
    box-sizing: border-box;
    padding: var(--sp-3) var(--sp-3) var(--sp-2);
    gap: var(--sp-4);
    /* Edge to edge: the composer's form pads its sides by --sp-3, and the
       strip's own 12 leading padding is measured from the screen. */
    margin: 0 calc(-1 * var(--sp-3));
    overflow-x: auto;
    overflow-y: hidden;
    overscroll-behavior-x: contain;
    scrollbar-width: none;
    -webkit-overflow-scrolling: touch;
  }
  .chips::-webkit-scrollbar {
    display: none;
  }
  .count {
    flex: none;
    margin-right: calc(-1 * var(--sp-1));
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
    white-space: nowrap;
  }
  .chip-wrap {
    position: relative;
    flex: none;
    width: 64px;
    height: 64px;
  }
  .chip {
    position: relative;
    display: grid;
    place-items: center;
    width: 64px;
    height: 64px;
    padding: 0;
    overflow: hidden;
    border: none;
    border-radius: var(--radius-md);
    background: var(--bg-3);
    color: var(--text-muted);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--text) 8%, transparent);
    -webkit-tap-highlight-color: transparent;
    transition:
      transform var(--dur-quick) var(--ease-out),
      box-shadow var(--dur-quick) var(--ease-out);
  }
  /* A share held for a tap: as tall as a chip, wide enough to say what it
     is at a phone's width, and never wider than the strip leaves room for
     beside the count. */
  .chip-wrap.held {
    width: min(240px, calc(100 * var(--vw) - 96px));
  }
  .chip.held {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: flex-start;
    gap: var(--sp-2);
    padding: 0 var(--sp-5) 0 var(--sp-2);
    text-align: start;
    box-shadow: inset 0 0 0 1.5px color-mix(in srgb, var(--accent) 45%, transparent);
  }
  .chip.held:disabled {
    opacity: 1;
  }
  .held-glyph {
    flex: none;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 2px;
    width: 44px;
    height: 48px;
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    color: var(--accent-hover);
  }
  .held-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }
  .held-name {
    display: flex;
    min-width: 0;
    font-size: var(--fs-ui);
    font-weight: 600;
    line-height: 1.25;
    color: var(--text);
    white-space: nowrap;
  }
  .held-name .head {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .held-name .tail {
    flex: none;
  }
  .held-sub {
    display: flex;
    align-items: baseline;
    gap: var(--sp-1);
    min-width: 0;
    font-size: var(--fs-small);
    line-height: 1.25;
    color: var(--text-muted);
    white-space: nowrap;
  }
  .held-size {
    font-variant-numeric: tabular-nums;
  }
  .held-cta {
    font-weight: 600;
    color: var(--accent-hover);
  }
  .chip:active {
    transform: scale(0.95);
  }
  .chip.open {
    box-shadow: 0 0 0 2px var(--accent);
  }
  .chip img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
  }
  .chip.spoiler img {
    filter: blur(10px) saturate(0.8);
    transform: scale(1.15);
  }
  .glyph {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 2px;
    color: var(--accent-hover);
  }
  .ext {
    font-size: var(--fs-micro);
    font-weight: 700;
    letter-spacing: 0.04em;
    color: var(--text-muted);
  }
  .veil {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    color: #fff;
    background: rgba(0, 0, 0, 0.25);
  }
  .dur {
    position: absolute;
    left: 4px;
    bottom: 4px;
    padding: 1px 5px;
    border-radius: 999px;
    background: rgba(0, 0, 0, 0.6);
    color: #fff;
    font-size: var(--fs-micro);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    line-height: 1.35;
  }
  /* The cross: a 20 disc near the corner, inside a 48 target centred 12 in
     from it, so the target reaches 12 past the chip's top and right edges
     (the strip's 12 top padding and 16 gap leave it room). */
  /* The cross's touch target reaches past the chip's corner, out where
     nothing else is, and stops short of the chip's middle: at 48 px square
     it covered the centre of the 64 px picture, so the natural tap on a
     photo (to open its options) removed it instead. 42 × 44 still makes a
     generous target; the disc sits where it always did. */
  .x {
    position: absolute;
    top: -12px;
    right: -12px;
    width: 42px;
    height: 44px;
    padding: 0;
    background: transparent;
    border: none;
    -webkit-tap-highlight-color: transparent;
    z-index: 1;
  }
  .x-disc {
    position: absolute;
    top: 14px;
    right: 14px;
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    border-radius: 50%;
    background: rgba(0, 0, 0, 0.6);
    color: #fff;
    box-shadow: 0 0 0 1.5px color-mix(in srgb, var(--bg-2) 70%, transparent);
    transition: transform var(--dur-quick) var(--ease-out);
  }
  .x:active .x-disc {
    transform: scale(0.85);
    background: color-mix(in srgb, var(--danger) 80%, black);
  }
  .x:focus-visible {
    outline: none;
  }
  .x:focus-visible .x-disc {
    outline: var(--focus-ring);
    outline-offset: 2px;
  }
  /* A pick being read: a 40% scrim and a 2-wide ring. */
  .chip.busy {
    pointer-events: none;
  }
  /* Over the picture itself: black on every theme, as on a photograph. */
  .shade {
    position: absolute;
    inset: 0;
    background: rgba(0, 0, 0, 0.4);
  }
  .shade.again {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 2px;
    background: rgba(0, 0, 0, 0.6);
    color: #fff;
    font-size: var(--fs-micro);
    font-weight: 700;
  }
  .ring {
    position: absolute;
    width: 24px;
    height: 24px;
    animation: ring-turn 0.9s linear infinite;
  }
  .ring circle {
    fill: none;
    stroke: #fff;
    stroke-width: 2;
    stroke-linecap: round;
    stroke-dasharray: 44 63;
  }
  @keyframes ring-turn {
    to {
      transform: rotate(360deg);
    }
  }
  :global(:root[data-motion="reduced"]) .ring {
    animation-duration: 2.4s;
  }
  .prep {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    pointer-events: none;
  }
  .prep svg {
    position: absolute;
    inset: 0;
    transform: rotate(-90deg);
  }
  .prep circle {
    fill: none;
    stroke-width: 3;
  }
  .prep .trk {
    stroke: color-mix(in srgb, var(--aurora-2) 18%, transparent);
  }
  .prep .arc {
    stroke: var(--aurora-2);
    stroke-linecap: round;
    stroke-dasharray: calc(var(--p) * 1px) 100px;
    opacity: min(1, var(--p));
    transition: stroke-dasharray 0.4s ease;
  }
  .prep.ready .arc {
    stroke: var(--accent);
  }
  .prep.ready {
    color: var(--accent);
  }
  .glyph.large {
    align-self: end;
    margin-bottom: var(--sp-1);
  }
  /* Centred on the ring (cy 24 of the 64-point chip), not the chip. */
  .prep .tick,
  .pct {
    position: absolute;
    top: 24px;
    left: 50%;
    transform: translate(-50%, -50%);
    display: grid;
    place-items: center;
    line-height: 1;
  }
  .pct {
    font-size: var(--fs-micro);
    font-weight: 700;
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
  }
</style>
