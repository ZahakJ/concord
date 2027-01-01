<script>
  // The desktop settings rail: every destination visible at once, on the left,
  // permanently.
  //
  // What it replaces was a list of eight chevron rows in a 460px card. To reach
  // the microphone you clicked a row, the whole dialog swapped its contents AND
  // its size (380 → 460 → 1080 wide, depending on which panel you landed on),
  // you read one screen, then you clicked ‹ and it all swapped back. Eight
  // destinations, sixteen full-surface transitions to see them, and the box
  // under the cursor resizing on every one of them. That is the "nauseous".
  //
  // A rail fixes it by not moving: the dialog is one constant size for every
  // destination, the rail is always on screen, and going somewhere changes only
  // the pane on the right. Where you are is a thing you can SEE rather than a
  // thing you have to remember, and going back is looking at the rail.
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import { SETTINGS_GROUPS } from "../lib/settingsnav.js";
  import { S, switchPanel } from "../lib/state.svelte.js";
  import { tooltip } from "../lib/tooltip.js";
  import { PHONE_QUERY } from "../lib/phonequery.js";

  let { here = "" } = $props();
  // The words stay for every desktop and tablet width: an 820px window has
  // room for the 224px rail beside a 560px pane, and nine unlabelled glyphs
  // made the panes unguessable there. A phone (768px and under) gets the
  // drill-down page instead, so the icon-only form below is a guard, not a
  // layout anyone is meant to see. When it does apply, how
  // you learn what one means IS the tooltip. It was the NATIVE tooltip until
  // now — the one lib/tooltip.js opens by explaining is the wrong tool for an
  // icon-only column: the OS sits on it for about a second and paints it in the
  // platform's theme rather than ours. delay 80, side right, the same numbers
  // the guild rail passes, because identifying a glyph should feel instant.
  // The aria-label goes on with it: the label IS the tip, so the two cannot
  // drift, and a rail of nine unnamed buttons had nothing for a screen reader
  // either.
  import SettingsSearch from "./SettingsSearch.svelte";

  const railTip = { side: "right", delay: 80 };
  let collapsed = $state(false);
  $effect(() => {
    const mq = window.matchMedia(PHONE_QUERY);
    const sync = () => (collapsed = mq.matches);
    sync();
    mq.addEventListener("change", sync);
    return () => mq.removeEventListener("change", sync);
  });

  // Search. While there is a query the rail shows results in place of the
  // sections — the same column, so the eye does not travel to a popup — and
  // an empty box brings the sections straight back.
  let query = $state("");
  let searchEl = $state(null);
  let nav = $state(null);

  // ↑/↓ (and Home/End) walk the sections; Enter and Space are the buttons'
  // own. Tab still steps through them one at a time, as before.
  function onNavKey(e) {
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
    const items = [...(nav?.querySelectorAll("button.r-item") || [])];
    const at = items.indexOf(document.activeElement);
    if (at < 0) return;
    e.preventDefault();
    const n = items.length;
    const next = e.key === "Home" ? 0 : e.key === "End" ? n - 1 : (at + (e.key === "ArrowDown" ? 1 : -1) + n) % n;
    items[next].focus();
  }
</script>

<!-- Plain buttons, one tab stop each: this is a list of links, not a toolbar.
     ↑/↓ also walk it. -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<nav class="rail" aria-label="Settings sections" data-nav-rail bind:this={nav} onkeydown={onNavKey}>
  <!-- Whose settings these are. Not decoration: the account is the thing every
       one of these pages is about, and on a device with several linked it is
       the only place that says which one you are looking at. -->
  <!-- The way back to the overview: whose settings these are, and a press
       on it returns to every page at once. -->
  <button class="who" aria-label="All settings" onclick={() => switchPanel("settings")}>
    <Avatar
      name={S.displayName || S.identity.displayName || "You"}
      emoji={S.identity.emoji}
      color={S.identity.color}
      image={S.identity.avatar}
      size={36}
    />
    <span class="who-text">
      <span class="who-name">{S.displayName || S.identity.displayName || "Your account"}</span>
      <span class="who-sub"><Icon name="apps" size={11} /> All settings</span>
    </span>
  </button>

  {#if !collapsed}
    <SettingsSearch bind:query bind:input={searchEl} shortcut />
  {/if}

  {#if !query}
    {#each SETTINGS_GROUPS as g (g.label)}
      <div class="grp" role="group" aria-label={g.label}>
        <div class="glabel" aria-hidden="true">{g.label}</div>
        {#each g.items as it (it.kind)}
          <button
            class="r-item"
            class:here={here === it.kind}
            aria-current={here === it.kind ? "page" : undefined}
            aria-label={collapsed ? it.title : undefined}
            use:tooltip={collapsed ? railTip : undefined}
            onclick={() => switchPanel(it.kind)}
          >
            <span class="tile" style:--hue={it.hue} aria-hidden="true"><Icon name={it.icon} size={15} /></span>
            <span class="r-title">{it.title}</span>
          </button>
        {/each}
      </div>
    {/each}
  {/if}
</nav>

<style>
  /* The rail: recessed from the pane (--bg-1 mixed into the raised ground)
     behind a hairline. Who it is about, the search box, then the sections:
     a quiet tile per page, and the page you are on lit in the accent. */
  .rail {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-4) var(--sp-3) var(--sp-6);
    background: color-mix(in srgb, var(--bg-1) 55%, var(--bg-elevated));
    border-right: 1px solid var(--hairline);
    overflow-y: auto;
    overscroll-behavior: contain;
    /* Fade the scroll edge, so a rail longer than the box says it goes on. */
    -webkit-mask-image: linear-gradient(to top, transparent 0, black var(--sp-6));
    mask-image: linear-gradient(to top, transparent 0, black var(--sp-6));
  }
  .who {
    display: flex;
    align-items: center;
    gap: 10px;
    width: 100%;
    padding: var(--sp-1);
    margin: calc(-1 * var(--sp-1)) 0 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text);
    text-align: start;
    min-width: 0;
    flex: none;
    transition: background var(--dur-quick) ease;
  }
  @media (pointer: fine) {
    .who:hover {
      background: color-mix(in srgb, var(--bg-3) 70%, transparent);
    }
    .who:hover .who-sub {
      color: var(--text);
    }
  }
  .who:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -2px;
  }
  .who-text {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .who-name {
    font-family: var(--display-font);
    font-size: var(--fs-body);
    font-weight: 600;
    line-height: 1.2;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .who-sub {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text-muted);
    transition: color var(--dur-quick) ease;
  }

  .grp {
    display: flex;
    flex-direction: column;
    gap: 2px;
    flex: none;
  }
  .glabel {
    padding: var(--sp-1) var(--sp-2);
    font-size: var(--fs-small);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text-muted);
  }
  .r-item {
    display: flex;
    align-items: center;
    gap: 10px;
    width: 100%;
    min-height: 36px;
    padding: 0 var(--sp-1);
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
    text-align: start;
    font-size: var(--fs-ui);
    font-weight: 450;
    transition:
      background var(--dur-quick) ease,
      color var(--dur-quick) ease;
  }
  .tile {
    flex: none;
    display: grid;
    place-items: center;
    width: 26px;
    height: 26px;
    border-radius: 7px;
    /* Each page wears its own colour, as on the overview: nine grey squares
       had to be read, nine coloured ones can be found. */
    background: linear-gradient(160deg, color-mix(in srgb, var(--hue) 78%, #fff), var(--hue));
    color: #fff;
    box-shadow: inset 0 0 0 1px color-mix(in srgb, #000 8%, transparent);
  }
  .r-title {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  @media (pointer: fine) {
    .r-item:hover {
      background: color-mix(in srgb, var(--bg-3) 70%, transparent);
      color: var(--text);
    }
  }
  .r-item:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -2px;
  }
  /* Where you are: the row filled and in full ink. */
  .r-item.here {
    background: var(--bg-3);
    color: var(--text);
    font-weight: 550;
  }


  /* Narrow windows: the rail keeps its tiles and drops its words, and the
     tooltip is what identifies a glyph then. A guard more than a layout — a
     phone gets the stacked list instead. */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .rail {
      align-items: center;
      padding: var(--sp-3) 7px var(--sp-4);
    }
    .who-text,
    .glabel,
    .r-title {
      display: none;
    }
    .who {
      padding: 0;
      justify-content: center;
    }
    .grp {
      width: 100%;
    }
    .grp + .grp {
      border-top: 1px solid var(--hairline);
      padding-top: var(--sp-2);
    }
    .r-item {
      justify-content: center;
      padding: 0;
      min-height: 40px;
    }
  }
</style>
