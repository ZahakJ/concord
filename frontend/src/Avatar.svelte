<script>
  import PresenceGlyph from "./PresenceGlyph.svelte";
  import { presenceGlyph, dotGeometry } from "./lib/presence.js";

  // The one avatar. Renders, in priority order: uploaded image, profile emoji,
  // name/fingerprint initials — tinted by the member's accent color, with an
  // optional presence dot or custom-status emoji. Replaces five copy-pasted
  // implementations.
  //
  // Nothing is drawn around it. Rings, decorations and profile effects were
  // removed; a peer on an older build may still send their ids (`frame`,
  // `effect`, `style.dec`), and nothing here reads them, so such a profile
  // draws exactly like one without them.
  let {
    name = "",
    emoji = "",
    color = "",
    image = "",
    size = 32,
    online = null, // null hides the dot; true/false shows connection state
    presence = "", // "" | online | idle | dnd | invisible — shades the dot when connected
    // Custom-status emoji, as a badge on the corner. A voice tile is where this
    // earns its keep: "I'm gaming" has to read at a glance, and the presence
    // dot yields to it because they share the same corner and the emoji is the
    // more specific thing.
    mood = "",
    moodTitle = "",
  } = $props();

  const glyph = $derived(emoji || (name || "?").slice(0, 2));
  const moodSize = $derived(mood ? Math.max(12, Math.min(28, Math.round(size * 0.4))) : 0);
  // Reset per image, so a component reused for a different person (the feed
  // recycles these) does not inherit the last one's failure.
  let failedSrc = $state("");
  const imageFailed = $derived(!!image && failedSrc === image);

  // The dot and the hole cut around it: see dotGeometry. The mood badge takes
  // the same corner with its own, larger hole. The hole, not a border painted
  // in a guess at the surface colour, is what rings the dot: that guess was
  // --bg-1 everywhere, so the ring showed as a dark band on every other ground
  // (the DM list, a hovered or selected row, a dialog, a light pack), and in
  // the rail the active pill's ring was drawn straight across the dot.
  const state = $derived(mood ? null : presenceGlyph(online, presence));
  const geo = $derived(dotGeometry(size, moodSize));
  const cut = $derived(mood || state ? geo.cut : null);
</script>

<span
  class="avatar"
  class:pictured={!!image && !imageFailed}
  style="width:{size}px;height:{size}px;font-size:{Math.max(10, Math.round(size * 0.38))}px"
>
  <span
    class="face"
    class:cut={!!cut}
    style="{color ? `background:${color};` : ''}{cut ? `--cut-c:${cut.c}px;--cut-r:${cut.r}px` : ''}"
  >
    {#if image && !imageFailed}
      <!-- A picture that will not decode falls back to the initials underneath
           it rather than to the browser's broken-image glyph. Ordinary profile
           pictures are validated on the way in, but an ARCHIVE carries author
           portraits copied straight out of somebody else's export: the importer
           checks the size and the declared type, never the pixels, so a truncated
           or mislabelled file reaches this img and there is nothing to be done
           about it after the fact — the manifest is signed. -->
      <img src={image} alt="" onerror={() => (failedSrc = image)} />
    {:else}
      {glyph}
    {/if}
  </span>
  {#if mood}
    <span class="mood" style="--mood:{moodSize}px" title={moodTitle || undefined} aria-hidden="true"
      >{mood}</span
    >
  {:else if state}
    <span class="dot"><PresenceGlyph {state} size={geo.dot} /></span>
  {/if}
</span>

<style>
  /* The box: size, shape, and the corner the dot sits in. It draws nothing
     itself, so a caller's border or opacity on .avatar still lands on it. */
  .avatar {
    position: relative;
    isolation: isolate; /* the mood badge stacks within the avatar, not the page */
    overflow: visible;
    border-radius: 50%;
    display: grid;
    flex-shrink: 0;
    user-select: none;
  }
  /* The face. The tint is the backdrop for INITIALS and an emoji — see
     .pictured below, which takes it away again once there is a picture to
     show. A picture that FAILED to load is not one: the initials come back, so
     the colour has to come back with them (an archived author whose manifest
     avatar 404s was drawn on the default accent while everyone beside them
     wore their own). */
  .face {
    position: absolute;
    inset: 0;
    border-radius: inherit;
    background: var(--accent);
    color: var(--accent-fg);
    display: grid;
    place-items: center;
    font-weight: 600;
    text-transform: uppercase;
  }
  /* The hole the dot (or mood badge) sits in. Half a pixel of feather each
     side of the radius, so the cut edge is anti-aliased like the glyph's. */
  .face.cut {
    mask: radial-gradient(
      circle at calc(100% - var(--cut-c)) calc(100% - var(--cut-c)),
      transparent calc(var(--cut-r) - 0.5px),
      #000 calc(var(--cut-r) + 0.5px)
    );
  }
  /* A picture gets no backplate. object-fit:cover fills the circle, so for an
     opaque image the tint was merely invisible — but a logo or avatar saved as a
     PNG with transparency showed the accent through its gaps, which reads as the
     app colouring in someone's picture. A guild icon on an announcement is the
     obvious case: it should look like a profile picture, not a badge. */
  /* …except the person's OWN colour, when they have one: a picture with a
     transparent cut-out (a crescent moon cut from its tile) showed whatever
     theme surface was behind it, so the same avatar was a moon in dark and an
     empty ring in light. On their own colour it is the same picture in both
     themes, and it is their colour, not the app's. */
  .pictured .face {
    background: transparent;
  }
  img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    border-radius: inherit;
    /* Avatars fade in instead of popping — lists feel settled while loading. */
    animation: img-in var(--dur-move) ease;
  }
  @keyframes img-in {
    from {
      opacity: 0;
    }
  }
  :global(:root[data-motion="reduced"]) img {
    animation: none;
  }
  /* In the corner, inside the box: its centre is on a round avatar's rim. Above
     the face and anything a caller lays over the avatar's own box. */
  .dot {
    position: absolute;
    right: 0;
    bottom: 0;
    z-index: 1;
    line-height: 0;
  }
  .mood {
    position: absolute;
    bottom: -1px;
    right: -1px;
    width: var(--mood);
    height: var(--mood);
    border-radius: 50%;
    display: grid;
    place-items: center;
    font-size: calc(var(--mood) * 0.72);
    font-weight: 400;
    line-height: 1;
    text-transform: none;
    z-index: 2;
  }
</style>
