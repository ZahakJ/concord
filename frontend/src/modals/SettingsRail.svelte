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
    const mq = window.matchMedia("(max-width: 768px)");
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

  // "/" from anywhere in Settings, and Ctrl/⌘+F (which outside a dialog is
  // message search, and is refused while one covers the app), put the caret in
  // the box. "/" only when nothing is being typed into.
  function onWindowKey(e) {
    if (collapsed || !searchEl) return;
    const t = e.target;
    const typing = t instanceof HTMLElement && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
    const mod = e.ctrlKey || e.metaKey;
    if ((e.key === "/" && !typing && !mod && !e.altKey) || (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "f")) {
      // Only the topmost dialog's rail answers.
      const dialogs = document.querySelectorAll('[data-modal-overlay] [role="dialog"]');
      if (!nav || dialogs[dialogs.length - 1] !== nav.closest('[role="dialog"]')) return;
      e.preventDefault();
      searchEl.focus();
      searchEl.select();
    }
  }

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

<svelte:window onkeydown={onWindowKey} />

<!-- Plain buttons, one tab stop each: this is a list of links, not a toolbar.
     ↑/↓ also walk it. -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<nav class="rail" aria-label="Settings sections" data-nav-rail bind:this={nav} onkeydown={onNavKey}>
  <!-- Whose settings these are. Not decoration: the account is the thing every
       one of these pages is about, and on a device with several linked it is
       the only place that says which one you are looking at. -->
  <div class="who">
    <Avatar
      name={S.displayName || S.identity.displayName || "You"}
      emoji={S.identity.emoji}
      color={S.identity.color}
      image={S.identity.avatar}
      size={36}
    />
    <span class="who-text">
      <span class="who-name">{S.displayName || S.identity.displayName || "Your account"}</span>
      <span class="who-sub">Settings</span>
    </span>
  </div>

  {#if !collapsed}
    <SettingsSearch bind:query bind:input={searchEl} />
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
            <span class="tile" aria-hidden="true"><Icon name={it.icon} size={15} /></span>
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
    padding: var(--sp-4) var(--sp-3);
    background: color-mix(in srgb, var(--bg-1) 55%, var(--bg-elevated));
    border-right: 1px solid var(--hairline);
    overflow-y: auto;
    overscroll-behavior: contain;
  }
  .who {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 0 var(--sp-1);
    min-width: 0;
    flex: none;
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
    font-size: var(--fs-small);
    color: var(--text-muted);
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
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--text) 7%, transparent);
    color: var(--text-muted);
    transition:
      background var(--dur-quick) ease,
      color var(--dur-quick) ease;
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
    .r-item:hover .tile {
      color: var(--text);
    }
  }
  .r-item:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -2px;
  }
  /* Where you are: the row filled, full ink, and the tile in the accent. */
  .r-item.here {
    background: var(--bg-3);
    color: var(--text);
    font-weight: 550;
  }
  .r-item.here .tile {
    background: var(--accent);
    color: var(--accent-fg);
  }

  /* Narrow windows: the rail keeps its tiles and drops its words, and the
     tooltip is what identifies a glyph then. A guard more than a layout — a
     phone gets the stacked list instead. */
  @media (max-width: 768px) {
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
