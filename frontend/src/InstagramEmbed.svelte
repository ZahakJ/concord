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
  // The box is portrait, sized for a reel, and keeps one size from poster to
  // player, so nothing in the feed moves when it starts.
  //
  // `url` rides on the box as data-link-href so holding or right-clicking it
  // offers Open link / Copy link like any other link.
  import { igEmbed, igView, IG_ORIGIN } from "./lib/embeds.js";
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
  const ready = $derived(playing && loaded && reached && !stalled);

  function play() {
    playing = true;
    loaded = reached = false;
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
      if (e.origin === IG_ORIGIN && frame && e.source === frame.contentWindow) reached = true;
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
  <div class="ig" data-link-href={url || null} bind:this={box}>
    {#if playing && !stalled}
      <iframe
        bind:this={frame}
        src={igEmbed(post)}
        title={label}
        allow="autoplay; fullscreen; picture-in-picture"
        allowfullscreen
        sandbox="allow-scripts allow-same-origin allow-presentation"
        class:ready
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
  </div>
  <figcaption class="cap">
    <span class="src">
      <svg width="13" height="13" viewBox="0 0 24 24" aria-hidden="true"><rect x="2" y="2" width="20" height="20" rx="6" fill="none" stroke="currentColor" stroke-width="2" /><circle cx="12" cy="12" r="4.5" fill="none" stroke="currentColor" stroke-width="2" /><circle cx="17.5" cy="6.5" r="1.3" fill="currentColor" /></svg>
      <span>Instagram</span>
    </span>
    {#if playing}
      <button type="button" class="stop" onclick={stop}>Stop</button>
    {/if}
    <a class="watch" href={igView(post)} target="_blank" rel="noopener noreferrer">View on Instagram<svg width="11" height="11" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.5h6.5V10 M12.5 3.5 4 12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" /></svg></a>
  </figcaption>
</figure>

<style>
  .igw {
    margin: 6px 0 0;
    width: min(340px, 100%);
  }
  .ig {
    position: relative;
    width: 100%;
    aspect-ratio: 9 / 16;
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
  .cap {
    display: flex;
    align-items: center;
    gap: 10px;
    margin-top: 6px;
    padding: 0 2px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .src {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-weight: 600;
    color: var(--text);
    margin-right: auto;
  }
  .watch,
  .stop {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    min-height: 28px;
    padding: 0 2px;
    font: inherit;
    color: var(--text-muted);
    text-decoration: none;
    background: none;
    border: 0;
    cursor: pointer;
  }
  .watch:hover,
  .stop:hover {
    color: var(--text);
  }
  .watch:focus-visible,
  .stop:focus-visible,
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
