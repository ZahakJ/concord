<script>
  // AttachPanel — the phone dock's "+" panel.
  //
  // Top to bottom: the grid area, and one row of actions where the thumb is.
  // The grid area is the photo grid when Concord may show it (MediaGrid,
  // passed in as `grid`), or one of the states that explain why not, each with
  // a way forward that needs no permission (Android's own picker). "More"
  // swaps the grid area, in place, for everything else "+" offers: same
  // panel, same height, no sheet.
  import Icon from "./Icon.svelte";

  // mode: "attach" or "attach.more". actions: the composer's one ordered
  // list; `row: true` marks the five that live in the bottom row. view: what
  // the grid area shows (see VIEWS below). partial: the person allowed some
  // photos only. grid: snippet drawing the grid. recent: snippet drawing
  // Concord's own "Recent" row. onEvent: a dock event (tapMore,
  // tapPhotosBack). onAsk / onPicker / onSettings / onCamera: the grid area's
  // buttons. busy: an ask in flight.
  let {
    mode = "attach",
    actions = [],
    view = "unsupported",
    partial = false,
    count = 0,
    max = 10,
    grid = null,
    recent = null,
    busy = false,
    onEvent,
    onAsk,
    onPicker,
    onSettings,
    onCamera,
    onRun,
  } = $props();

  const more = $derived(mode === "attach.more");

  // The row: up to five, in the order given, then More. Thread only where a
  // thread can be started; otherwise Doodle takes its slot.
  const row = $derived.by(() => {
    const r = actions.filter((a) => a.row);
    if (!r.some((a) => a.id === "thread")) {
      const d = actions.find((a) => a.id === "doodle");
      if (d) r.push(d);
    }
    return r.slice(0, 5);
  });
  const rest = $derived(actions.filter((a) => !row.includes(a)));

  // Short labels for the row; the full ones stay in aria-label and title.
  const SHORT = { media: "Photos", camera: "Camera", file: "File", poll: "Poll", thread: "Thread", doodle: "Doodle" };

  let rowW = $state(411);
  const labels = $derived(rowW >= 360);

  // VIEWS, what the grid area can be:
  //   grid         the photos (full or partial access)
  //   empty        allowed, and there are none
  //   ask          not allowed yet, and Android may still ask
  //   declined     "don't ask again": Settings is the only way to allow
  //   unsupported  Android 12 and older (no narrow permission exists there)
  //   web          no photo library at all (a browser, a narrow desktop)
  //   hidden       the screen is shared, or a guest is in the call
  //   loading      the access state is being read
</script>

<div class="attach">
  <div class="area" class:more>
    {#key more}
      <div class="area-body">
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
        {:else if view === "grid"}
          {#if partial}
            <div class="partial-line">
              <span>Showing the photos you chose</span>
              <span aria-hidden="true">·</span>
              <button type="button" class="link" onclick={onAsk} disabled={busy}>Manage</button>
            </div>
          {/if}
          <div class="grid-slot">{@render grid?.()}</div>
          {#if count >= max}
            <p class="limit" role="status">{max} at most per message</p>
          {/if}
        {:else if view === "hidden"}
          <div class="state">
            <div class="state-in">
              <span class="state-ic" aria-hidden="true"><Icon name="screenOff" size={22} /></span>
              <p class="state-h">Hidden while you share your screen</p>
              <p class="state-sub">Your photos come back here when sharing stops.</p>
            </div>
          </div>
        {:else if view === "empty"}
          <div class="state">
            <div class="state-in">
              <span class="state-ic" aria-hidden="true"><Icon name="image" size={22} /></span>
              <p class="state-h">No photos on this phone yet</p>
              <div class="acts">
                <button type="button" class="primary state-btn" onclick={onCamera}>
                  <Icon name="camera" size={16} /> Take a photo
                </button>
              </div>
            </div>
          </div>
        {:else if view === "loading"}
          <div class="state" aria-busy="true"></div>
        {:else}
          <!-- No thumbnails: three tilted cards in the brand light, then
               what the grid would be and how to get there. Nothing here asks
               for anything until a button is pressed. The block is measured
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
              {#if view === "ask"}
                <p class="state-h">Your recent photos, right here</p>
                <p class="state-sub">Concord reads them on this phone only. Nothing is uploaded until you press Send.</p>
                <div class="acts">
                  <button type="button" class="primary state-btn" onclick={onAsk} disabled={busy}>Show recent photos</button>
                  <button type="button" class="link quiet" onclick={onPicker}>Choose with Android's picker</button>
                </div>
              {:else if view === "web"}
                <p class="state-h">Add a photo or a file</p>
                <p class="state-sub">Nothing is uploaded until you press Send.</p>
                <div class="acts">
                  <button type="button" class="primary state-btn" onclick={onPicker}>Photo or file</button>
                </div>
              {:else}
                <p class="state-h">Add photos and videos</p>
                <p class="state-sub">Android's picker shows your library. Concord gets only what you pick.</p>
                <div class="acts">
                  <button type="button" class="primary state-btn" onclick={onPicker}>Choose photos</button>
                  {#if view === "declined"}
                    <button type="button" class="link quiet" onclick={onSettings}>Allow recent photos in Settings</button>
                  {/if}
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
  .grid-slot {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  /* ---- partial access ---- */
  .partial-line {
    flex: none;
    height: 32px;
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 0 var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .link {
    padding: 0;
    min-height: 32px;
    background: none;
    border: 0;
    color: var(--accent-hover);
    font: inherit;
    font-weight: 600;
  }
  .limit {
    position: absolute;
    left: 50%;
    bottom: var(--sp-3);
    transform: translateX(-50%);
    margin: 0;
    padding: 6px 14px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--bg-0) 88%, transparent);
    color: var(--text);
    font-size: var(--fs-small);
    font-weight: 600;
    white-space: nowrap;
    box-shadow: var(--shadow-rest);
    pointer-events: none;
    animation: page-in var(--dur-quick) var(--ease-out);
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
  .link.quiet {
    min-height: 44px;
    margin-top: 2px;
    padding: 0 var(--sp-3);
    font-size: var(--fs-compact);
    font-weight: 550;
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
    .link.quiet {
      min-height: 40px;
      margin-top: 0;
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
    .link.quiet {
      min-height: 36px;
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
    .link.quiet {
      min-height: 44px;
    }
  }
  .card {
    position: absolute;
    top: 6px;
    left: 38px;
    width: 56px;
    height: 64px;
    border-radius: 12px;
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
