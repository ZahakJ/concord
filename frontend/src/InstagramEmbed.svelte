<script>
  // Click-to-play Instagram post or reel, for an Instagram link in a message.
  // Nothing is fetched from Meta until the tap: the poster is drawn here and
  // contacts nobody, and one tap on it is the consent and the play. Instagram
  // has no thumbnail host we could show without contacting Meta, so there is
  // no autoload at all.
  //
  // The player URL is rebuilt from the post's checked id (lib/embeds.js
  // igEmbed), never taken from the message. The frame is sandboxed exactly like
  // YouTube's: it may not open windows or navigate the app, so leaving for
  // Instagram is the caption's link, ours.
  //
  // Only the media shows. The embed page draws a profile header, a "View
  // more" line, likes and a comment box around it; the frame is cross-origin,
  // so the box crops it instead: the frame is lifted by the header's height
  // and the box ends where the media does. Instagram's media box is the
  // frame's width times the media's aspect, 4:5 for a reel (a 9:16 reel is
  // letterboxed inside it). A post's aspect is read from the height the
  // embed page reports (MEASURE). When that height does not fit the known
  // layout, the uncropped embed is shown whole, as before.
  //
  // `url` rides on the box as data-link-href so holding or right-clicking it
  // offers Open link / Copy link like any other link.
  import { igEmbed, igView, IG_ORIGIN, igCrop, igMeasure, IG_REEL_WIDEN } from "./lib/embeds.js";
  import PlayGlyph from "./PlayGlyph.svelte";

  let { post, url = "" } = $props();
  const label = $derived(post.kind === "reel" ? "Instagram reel" : "Instagram post");
  let playing = $state(false);
  let stalled = $state(false);
  let box;
  let frame = $state(null);
  // Chrome fires the frame's load event for its own "can't reach" page too,
  // and a cross-origin frame can't be looked into. Instagram's embed page
  // posts LOADING and MEASURE messages to its parent as it starts; one of
  // those, from Instagram's origin and from this very frame, is proof the
  // real player is there. Until then a veil covers the box; nothing within
  // PLAYER_WAIT_MS, or going offline, keeps the poster and says so.
  const PLAYER_WAIT_MS = 10000;
  let loaded = $state(false);
  let reached = $state(false);
  // The embed page's own height, from its MEASURE message, and the box's width.
  let measured = $state(0);
  let w = $state(0);
  // A reel's media box is 4:5 with a 9:16 video letterboxed in it. The frame
  // is made wider than the box from the start (the height it reports is for
  // that width), so that the video alone fills the box's width at 9:16, and
  // centred; a post's frame is the box's width.
  const reel = $derived(post.kind === "reel");
  const fw = $derived(reel ? Math.round(w * IG_REEL_WIDEN) : w);
  const crop = $derived(igCrop(post.kind, fw, measured));
  const shift = $derived(reel ? Math.round((fw - w) / 2) : 0);
  const ready = $derived(playing && loaded && reached && !stalled);

  function play() {
    playing = true;
    loaded = reached = false;
    measured = 0;
    stalled = typeof navigator !== "undefined" && navigator.onLine === false;
  }
  function stop() {
    playing = false;
    loaded = reached = false;
    stalled = false;
    queueMicrotask(() => box?.querySelector("button")?.focus());
  }
  $effect(() => {
    if (!playing || stalled) return;
    const onMsg = (e) => {
      if (e.origin !== IG_ORIGIN || !frame || e.source !== frame.contentWindow) return;
      reached = true;
      const h = igMeasure(e.data);
      if (h) measured = h;
    };
    window.addEventListener("message", onMsg);
    return () => window.removeEventListener("message", onMsg);
  });
  $effect(() => {
    if (!playing || ready || stalled) return;
    const t = setTimeout(() => (stalled = true), PLAYER_WAIT_MS);
    return () => clearTimeout(t);
  });
  $effect(() => {
    if (!playing || stalled) return;
    const off = () => (stalled = true);
    window.addEventListener("offline", off);
    return () => window.removeEventListener("offline", off);
  });
  function onKey(e) {
    if (e.key === "Escape" && playing) {
      e.stopPropagation();
      stop();
    }
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<figure class="igw" aria-label={label} onkeydown={onKey}>
  <div
    class="ig"
    class:cropped={ready && crop}
    class:reel
    class:whole={ready && !crop && measured > 0}
    style:height={ready && crop ? `${crop.height}px` : ready && measured > 0 ? `${measured}px` : null}
    data-link-href={url || null}
    bind:this={box}
    bind:clientWidth={w}
  >
    {#if playing && !stalled}
      <iframe
        bind:this={frame}
        src={igEmbed(post)}
        title={label}
        allow="autoplay; fullscreen; picture-in-picture"
        allowfullscreen
        sandbox="allow-scripts allow-same-origin allow-presentation"
        class:ready
        scrolling="no"
        style:top={ready && crop ? `-${crop.top}px` : null}
        style:left={shift ? `-${shift}px` : null}
        style:width={shift ? `${fw}px` : null}
        style:height={ready && measured > 0 ? `${measured}px` : null}
        onload={() => (loaded = true)}
      ></iframe>
      {#if !ready}
        <span class="veil" role="status"><span class="spin" aria-hidden="true"></span><span class="vh">Loading the player</span></span>
      {/if}
    {:else if stalled}
      <div class="fail" role="status">
        <span class="fl">Can't reach Instagram</span>
        <span class="fh">You may be offline. The {post.kind === "reel" ? "reel" : "post"} plays once Instagram can be reached.</span>
        <button type="button" class="again" onclick={play}>Try again</button>
      </div>
    {:else}
      <button type="button" class="poster" onclick={play} aria-label="Play {label} (loads Instagram)">
        <span class="pmark"><PlayGlyph size={60} /></span>
        <span class="pnote">Plays from Instagram · contacts Meta</span>
      </button>
    {/if}
    <!-- One small way out to Instagram, ours, on hover or focus; on a phone,
           holding the box offers Open link. Esc stops the player. -->
    <a class="open" href={igView(post)} target="_blank" rel="noopener noreferrer" aria-label="Open on Instagram" title="Open on Instagram"
      >Instagram<svg width="10" height="10" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.5h6.5V10 M12.5 3.5 4 12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" /></svg></a
    >
  </div>

</figure>

<style>
  .igw {
    margin: 6px 0 0;
    width: min(340px, 100%);
  }
  .ig {
    position: relative;
    width: 100%;
    aspect-ratio: 4 / 5;
    border-radius: var(--radius-md);
    overflow: hidden;
    /* Clips the player's own layers to the rounded corners in Chromium. */
    isolation: isolate;
    background: #0b0c0e;
    border: 1px solid var(--border);
  }
  iframe {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    border: 0;
    display: block;
    opacity: 0;
    transition: opacity var(--dur-standard) ease;
  }
  iframe.ready {
    opacity: 1;
  }
  /* Cropped: the box is the media's height and the frame, as tall as the
     whole embed page, is lifted by the header. Whole: the uncropped embed at
     its own height, so it never scrolls inside the box. */
  .ig.reel {
    aspect-ratio: 9 / 16;
  }
  .ig.cropped,
  .ig.whole {
    aspect-ratio: auto;
  }
  /* Nothing of ours around the media once it shows: no edge, no ground. */
  .ig.cropped {
    border-color: transparent;
    background: transparent;
  }
  .ig.cropped iframe,
  .ig.whole iframe {
    bottom: auto;
  }
  /* The poster contacts nobody: a dark field lit in Instagram's colours,
     the play mark, and one line saying what a tap does. */
  .poster {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    padding: 0;
    border: 0;
    border-radius: 0;
    display: grid;
    place-items: center;
    background:
      radial-gradient(120% 90% at 18% 0%, rgb(214 41 118 / 0.3), transparent 60%),
      radial-gradient(90% 80% at 100% 100%, rgb(250 126 30 / 0.16), transparent 70%),
      linear-gradient(160deg, #1a1c20, #0b0c0e);
    color: #fff;
    cursor: pointer;
  }
  .pmark {
    position: relative;
    display: grid;
    transition: transform var(--dur-standard) var(--ease-spring);
  }
  .pnote {
    position: absolute;
    left: 0;
    right: 0;
    bottom: 10px;
    text-align: center;
    font-size: var(--fs-small);
    color: rgb(255 255 255 / 0.78);
    padding: 0 12px;
  }
  @media (pointer: fine) {
    .poster:hover .pmark {
      transform: scale(1.06);
    }
  }
  .poster:active .pmark {
    transform: scale(0.96);
  }
  .poster:focus-visible {
    outline: none;
  }
  .poster:focus-visible::after {
    content: "";
    position: absolute;
    inset: 0;
    border-radius: inherit;
    box-shadow: inset 0 0 0 3px var(--accent);
  }
  .veil {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    background: #0b0c0e;
  }
  .spin {
    width: 28px;
    height: 28px;
    border-radius: 50%;
    border: 3px solid rgb(255 255 255 / 0.16);
    border-top-color: #fff;
    animation: ig-spin 0.8s linear infinite;
  }
  @keyframes ig-spin {
    to {
      transform: rotate(360deg);
    }
  }
  .vh {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
  }
  .fail {
    isolation: isolate;
    position: absolute;
    inset: 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--sp-1);
    padding: var(--sp-3);
    text-align: center;
    background: linear-gradient(160deg, #1a1c20, #0b0c0e);
    color: #fff;
  }
  .fl {
    font-weight: 600;
    font-size: var(--fs-ui);
  }
  .fh {
    font-size: var(--fs-small);
    color: rgb(255 255 255 / 0.72);
  }
  .again {
    margin-top: 6px;
    min-height: 32px;
    padding: 0 14px;
    border-radius: 999px;
    border: 1px solid rgb(255 255 255 / 0.3);
    background: rgb(255 255 255 / 0.08);
    color: #fff;
    font: inherit;
    font-size: var(--fs-small);
    font-weight: 600;
    cursor: pointer;
  }
  .open {
    position: absolute;
    top: var(--sp-2);
    right: var(--sp-2);
    z-index: 2;
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 3px 8px;
    border-radius: 999px;
    background: rgb(0 0 0 / 0.72);
    border: 1px solid rgb(255 255 255 / 0.18);
    backdrop-filter: blur(6px);
    color: #fff;
    text-shadow: 0 1px 2px rgb(0 0 0 / 0.5);
    font-size: var(--fs-small);
    text-decoration: none;
    opacity: 0;
    transition: opacity var(--dur-standard) ease;
  }
  .ig:hover .open,
  .open:focus-visible {
    opacity: 1;
  }
  .open:focus-visible,
  .again:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 4px;
  }
  :global(:root[data-motion="reduced"]) .pmark {
    transform: none !important;
    transition: none;
  }
  :global(:root[data-motion="reduced"]) .spin {
    animation-duration: 2.4s;
  }
  :global(:root[data-motion="reduced"]) iframe {
    transition: none;
  }
</style>
