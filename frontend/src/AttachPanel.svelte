<script>
  // AttachPanel — the phone dock's "+" panel.
  //
  // Top to bottom: the photo area, and one row of actions where the thumb is.
  // The photo area is Android's embedded photo picker where the phone has it
  // (PickerSlot, passed in as `photos`), or a state with one way forward that
  // needs no permission either: Android's full picker. "More" swaps the
  // photo area, in place, for everything else "+" offers: same panel, same
  // height, no sheet.
  import Icon from "./Icon.svelte";

  // mode: "attach" or "attach.more". actions: the composer's one ordered
  // list; `row: true` marks the five that live in the bottom row. view: what
  // the photo area shows (see VIEWS below). resting: the dock is not moving.
  // photos: snippet drawing the picker's slot, given whether the picker may
  // be on screen. recent: snippet drawing Concord's own "Recent" row.
  // onEvent: a dock event (tapMore, tapPhotosBack). onPicker: Android's full
  // picker. busy: a pick in flight. grip: ComposerDock's, to grow the panel
  // ({can, tall, start(event, cover)}); onGrip: covers the picker before the
  // panel moves under a finger.
  let {
    mode = "attach",
    actions = [],
    view = "fallback",
    resting = false,
    photos = null,
    recent = null,
    busy = false,
    grip = null,
    onGrip,
    onEvent,
    onPicker,
    onRun,
  } = $props();

  const more = $derived(mode === "attach.more");

  // The row: Photos, Camera, File, Poll, then Thread where a thread can be
  // started or Doodle where not, then More. Five and More fit with labels
  // from 360 wide; narrower, the fifth goes to More (Doodle, or Poll when
  // Thread holds the slot).
  const ORDER = ["media", "camera", "file", "poll", "thread", "doodle"];
  let rowW = $state(411);
  const labels = $derived(rowW >= 340);
  const row = $derived.by(() => {
    let r = actions.filter((a) => a.row && ORDER.includes(a.id));
    if (!r.some((a) => a.id === "thread")) {
      const d = actions.find((a) => a.id === "doodle");
      if (d) r.push(d);
    }
    r.sort((a, b) => ORDER.indexOf(a.id) - ORDER.indexOf(b.id));
    const room = rowW >= 360 ? 5 : 4;
    while (r.length > room) {
      const drop = r.find((a) => a.id === "doodle") || r.find((a) => a.id === "poll") || r[r.length - 1];
      r = r.filter((a) => a !== drop);
    }
    return r;
  });
  const rest = $derived(actions.filter((a) => !row.includes(a)));

  // Short labels for the row; the full ones stay in aria-label and title.
  const SHORT = { media: "Photos", camera: "Camera", file: "File", poll: "Poll", thread: "Thread", doodle: "Doodle" };

  // The picker needs a panel's worth of room (native refuses less than 160
  // tall): a compact landscape panel offers Android's full picker instead.
  const GRIP_H = 20;
  let areaH = $state(0);
  const shown = $derived(view === "picker" && areaH > 0 && areaH < 164 + GRIP_H ? "fallback" : view);
  const showGrip = $derived(shown === "picker" && !more && !!grip?.can);

  // VIEWS, what the photo area can be:
  //   picker    Android's embedded photo picker (Android 14 and later, with a
  //             current photo picker module)
  //   fallback  no embedded picker, or it failed: Android's full picker
  //   web       no photo library at all (a browser, a narrow desktop)
  //   hidden    the screen is shared, or a guest is in the call
</script>

<div class="attach">
  <div class="area" class:more bind:clientHeight={areaH}>
    {#if showGrip}
      <!-- The grip: drag it up for more photos, down for fewer; a tap
           toggles. Outside the picker's rectangle, so the page gets the touch. -->
      <button
        type="button"
        class="grip"
        aria-label={grip.tall ? "Show fewer photos" : "Show more photos"}
        aria-expanded={grip.tall}
        onpointerdown={(e) => grip.start(e, onGrip)}
        onclick={(e) => e.preventDefault()}
        onkeydown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            grip.toggle();
          }
        }}
      >
        <span class="grip-bar" aria-hidden="true"></span>
      </button>
    {/if}
    {#key more}
      <div class="area-body" class:fadeonly={shown === "picker"}>
        {#if more}
          <div class="more-page" role="group" aria-label="More to add">
            {@render recent?.()}
            <div class="tiles">
              {#each rest as it (it.id)}
                <button
                  type="button"
                  class="tile"
                  class:on={it.pressed}
                  aria-pressed={it.pressed ?? undefined}
                  disabled={it.disabled}
                  title={it.title}
                  onclick={() => onRun?.(it)}
                >
                  <span class="tile-ic" class:glyph={!!it.glyph}>
                    {#if it.glyph}{it.glyph}{:else}<Icon name={it.icon} size={20} />{/if}
                  </span>
                  <span class="tile-lbl">{it.label}</span>
                </button>
              {/each}
            </div>
          </div>
        {:else if shown === "picker"}
          {@render photos?.(resting && !more)}
        {:else if shown === "hidden"}
          <div class="state">
            <div class="state-in">
              <span class="state-ic" aria-hidden="true"><Icon name="screenOff" size={22} /></span>
              <p class="state-h">Hidden while you share your screen</p>
              <p class="state-sub">Your photos come back here when sharing stops.</p>
            </div>
          </div>
        {:else}
          <!-- No embedded picker: three tilted cards in the brand light, then
               one line and Android's full picker. Nothing is asked for. The block is measured
               against the panel (a size container) and steps down as the
               panel gets shorter: smaller cards, then none, then the words
               under the heading, the buttons side by side. -->
          <div class="state invite">
            <div class="state-in">
              <div class="cards" aria-hidden="true">
                <span class="card c1"></span>
                <span class="card c2"><Icon name="image" size={20} /></span>
                <span class="card c3"></span>
              </div>
              {#if shown === "web"}
                <p class="state-h">Add a photo or a file</p>
                <p class="state-sub">Nothing is uploaded until you press Send.</p>
                <div class="acts">
                  <button type="button" class="primary state-btn" onclick={onPicker}>Photo or file</button>
                </div>
              {:else}
                <p class="state-h">Add photos and videos</p>
                <p class="state-sub">Android's picker shows your library. Concord gets only what you pick.</p>
                <div class="acts">
                  <button type="button" class="primary state-btn" onclick={onPicker} disabled={busy}>Choose photos</button>
                </div>
              {/if}
            </div>
          </div>
        {/if}
      </div>
    {/key}
  </div>

  <div class="bar" role="toolbar" aria-label="Add to your message" bind:clientWidth={rowW}>
    {#each row as it (it.id)}
      <button
        type="button"
        class="act"
        disabled={it.disabled}
        aria-label={it.label}
        title={it.title}
        onclick={() => onRun?.(it)}
      >
        <span class="act-ic"><Icon name={it.icon} size={22} /></span>
        {#if labels}<span class="act-lbl">{SHORT[it.id] || it.label}</span>{/if}
      </button>
    {/each}
    <button
      type="button"
      class="act"
      class:on={more}
      aria-label={more ? "Back to photos" : "More to add"}
      aria-expanded={more}
      onclick={() => onEvent?.(more ? "tapPhotosBack" : "tapMore")}
    >
      {#key more}
        <span class="act-ic turn"><Icon name={more ? "back" : "apps"} size={22} /></span>
      {/key}
      {#if labels}<span class="act-lbl">{more ? "Photos" : "More"}</span>{/if}
    </button>
  </div>
</div>

<style>
  .attach {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }
  .area {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }
  .area-body {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    animation: page-in 140ms var(--ease-out);
  }
  @keyframes page-in {
    from {
      opacity: 0;
      transform: translateY(8px);
    }
  }
  /* The photos come back in place: Android draws them over this box at
     once, so the box only fades and never moves under them. */
  .area-body.fadeonly {
    animation-name: fade;
  }
  /* ---- the grip ----
     A short pill on the panel's top edge, the one handle the panel has:
     it grows the photos to about 60% of the screen and back. 20 tall, the
     whole width a target. */
  .grip {
    flex: none;
    display: grid;
    place-items: center;
    width: 100%;
    height: 20px;
    padding: 0;
    background: transparent;
    border: none;
    touch-action: none;
    cursor: ns-resize;
    -webkit-tap-highlight-color: transparent;
  }
  .grip-bar {
    width: 36px;
    height: 4px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--text) 22%, transparent);
    transition:
      background var(--dur-quick) var(--ease-out),
      width var(--dur-quick) var(--ease-out);
  }
  .grip:active .grip-bar {
    width: 44px;
    background: var(--accent);
  }
  .grip:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -2px;
  }
  /* ---- the states ----
     .state fills the grid area and is a size container; .state-in is the
     block, centred by auto margins (so a block taller than the area starts
     at its top and scrolls, never clipped above). Every child keeps its own
     height: nothing is squeezed into, or drawn over, its neighbour. The
     steps below trade the illustration, then the words, for room, against
     the area's height (a 240 panel leaves 184; a compact landscape one,
     104). */
  .state {
    container: state / size;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow-y: auto;
    overscroll-behavior: contain;
    scrollbar-width: none;
  }
  .state-in {
    margin: auto 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    padding: var(--sp-3) var(--sp-5);
    text-align: center;
  }
  .state-in > * {
    flex: none;
  }
  .state-ic {
    display: grid;
    place-items: center;
    width: 48px;
    height: 48px;
    margin-bottom: var(--sp-3);
    border-radius: 50%;
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .state-h {
    margin: 0;
    max-width: 36ch;
    font-size: var(--fs-body);
    font-weight: 650;
    line-height: 1.3;
    color: var(--text);
    letter-spacing: -0.005em;
    text-wrap: balance;
  }
  .state-sub {
    margin: 6px 0 0;
    max-width: 34ch;
    font-size: var(--fs-compact);
    line-height: 1.45;
    color: var(--text-muted);
    text-wrap: pretty;
  }
  .acts {
    display: flex;
    flex-direction: column;
    align-items: center;
    margin-top: var(--sp-4);
  }
  .state-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    min-height: 44px;
    padding: 0 22px;
    border-radius: 999px;
    font-size: var(--fs-ui);
    font-weight: 650;
    white-space: nowrap;
  }
  /* Three cards fanned out, lit by the brand gradient: what will be here. */
  .cards {
    position: relative;
    width: 132px;
    height: 76px;
    margin-bottom: var(--sp-3);
  }

  /* Under 300: the cards at two thirds, the spacing a step tighter. */
  @container state (max-height: 299px) {
    .cards {
      zoom: 0.66;
      margin-bottom: var(--sp-3);
    }
    .acts {
      margin-top: var(--sp-3);
    }
  }
  /* Under 250: no cards; the words and the buttons carry it. (The round
     icon of the hidden and empty states is small enough to stay.) */
  @container state (max-height: 249px) {
    .cards {
      display: none;
    }
    .state-in {
      padding-block: var(--sp-2);
    }
  }
  /* Under 175 (a compact landscape panel): the heading over one row of
     buttons; the icon and the line under the heading go, the buttons say
     enough. */
  @container state (max-height: 174px) {
    .state-sub,
    .state-ic {
      display: none;
    }
    .acts {
      flex-direction: row;
      flex-wrap: wrap;
      justify-content: center;
      gap: var(--sp-1) var(--sp-3);
      margin-top: var(--sp-2);
    }
  }
  .card {
    position: absolute;
    top: 6px;
    left: 38px;
    width: 56px;
    height: 64px;
    border-radius: var(--radius-md);
    display: grid;
    place-items: center;
    color: color-mix(in srgb, white 88%, transparent);
    box-shadow:
      0 1px 2px rgba(0, 0, 0, 0.3),
      0 8px 18px rgba(0, 0, 0, 0.28);
    animation: card-in var(--dur-reveal) var(--ease-spring) both;
  }
  .c1 {
    background: linear-gradient(160deg, var(--aurora-3), color-mix(in srgb, var(--aurora-3) 55%, var(--bg-2)));
    transform: translateX(-34px) rotate(-12deg);
    --from: translateX(-6px) rotate(-2deg);
  }
  .c3 {
    background: linear-gradient(160deg, var(--aurora-2), color-mix(in srgb, var(--aurora-2) 55%, var(--bg-2)));
    transform: translateX(34px) rotate(12deg);
    --from: translateX(6px) rotate(2deg);
  }
  .c2 {
    z-index: 1;
    top: 0;
    background: linear-gradient(160deg, var(--aurora-1), color-mix(in srgb, var(--aurora-1) 60%, var(--aurora-2)));
    --from: translateY(6px);
    animation-delay: 40ms;
  }
  @keyframes card-in {
    from {
      opacity: 0;
      transform: var(--from);
    }
  }

  /* ---- More ---- */
  .more-page {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding-top: var(--sp-2);
  }
  .tiles {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 2px var(--sp-1);
    padding: 0 var(--sp-2) var(--sp-3);
  }
  .tile {
    height: 72px;
    min-width: 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 6px;
    padding: 0 2px;
    background: transparent;
    color: var(--text);
    border: none;
    border-radius: var(--radius-lg);
    -webkit-tap-highlight-color: transparent;
  }
  .tile:active:not(:disabled) .tile-ic {
    transform: scale(0.92);
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .tile:disabled {
    opacity: 0.4;
  }
  .tile-ic {
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    border-radius: var(--radius-lg);
    background: var(--bg-3);
    color: var(--text-muted);
    transition:
      transform var(--dur-quick) var(--ease-out),
      background var(--dur-quick) var(--ease-out);
  }
  .tile-ic.glyph {
    font-size: var(--fs-compact);
    font-weight: 800;
    letter-spacing: 0.02em;
    -webkit-user-select: none;
    user-select: none;
  }
  .tile.on .tile-ic {
    background: var(--accent);
    color: var(--accent-fg);
  }
  .tile-lbl {
    max-width: 100%;
    font-size: var(--fs-small);
    font-weight: 500;
    line-height: 1.15;
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* ---- the action row ----
     No tile grounds: an icon over a word, and the press is a small pill of
     accent behind the icon, the way a navigation bar answers a thumb. */
  .bar {
    flex: none;
    height: 56px;
    display: flex;
    align-items: stretch;
    padding: 0 var(--sp-1);
    border-top: 1px solid var(--hairline);
  }
  .act {
    position: relative;
    flex: 1 1 0;
    min-width: 0;
    min-height: 48px;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 2px;
    padding: 0;
    background: transparent;
    border: none;
    color: var(--text-muted);
    -webkit-tap-highlight-color: transparent;
    -webkit-user-select: none;
    user-select: none;
  }
  .act::before {
    content: "";
    position: absolute;
    top: 50%;
    left: 50%;
    width: 40px;
    height: 32px;
    margin: -24px 0 0 -20px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    opacity: 0;
    transform: scale(0.8);
    transition:
      opacity var(--dur-quick) var(--ease-out),
      transform var(--dur-quick) var(--ease-out);
  }
  .act:not(:has(.act-lbl))::before {
    margin-top: -16px;
  }
  .act:active:not(:disabled)::before,
  .act.on::before {
    opacity: 1;
    transform: none;
  }
  .act.on {
    color: var(--accent-hover);
  }
  .act:disabled {
    opacity: 0.4;
  }
  .act-ic {
    position: relative;
    display: grid;
    place-items: center;
    height: 26px;
  }
  .act-ic.turn {
    animation: turn-in 160ms var(--ease-out);
  }
  @keyframes turn-in {
    from {
      opacity: 0;
      transform: rotate(-30deg) scale(0.8);
    }
  }
  .act-lbl {
    position: relative;
    max-width: 100%;
    font-size: var(--fs-micro);
    font-weight: 600;
    letter-spacing: 0.01em;
    line-height: 1.2;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .act:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -4px;
    border-radius: var(--radius-md);
  }

  :global(:root[data-motion="reduced"]) .area-body,
  :global(:root[data-motion="reduced"]) .card,
  :global(:root[data-motion="reduced"]) .act-ic.turn {
    animation: fade 80ms linear;
  }
  @keyframes fade {
    from {
      opacity: 0;
    }
  }
</style>
