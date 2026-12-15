<script>
  import { cursive } from "../lib/bidi.js";
  // The overview: what Settings opens on, on a desktop and on a phone.
  //
  // A search box first, because most people who open Settings came for one
  // thing and can name it. Then the account, drawn as the card with your name
  // on it, and a tile for every other page with one honest sentence about what
  // is behind it. Nothing here is a setting: it is the map, and every page it
  // opens onto has the rail (desktop) or a back bar (phone).
  //
  // On a desktop the box is the railed box with no rail in it (Modal `boxed`),
  // so going from a tile to its page changes the contents and nothing else.
  import Modal from "./Modal.svelte";
  import SettingsSearch from "./SettingsSearch.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import { S, openPanel, switchPanel } from "../lib/state.svelte.js";
  import { SETTINGS_ITEMS, settingsItem } from "../lib/settingsnav.js";

  let { onClose } = $props();
  let query = $state("");
  let searchEl = $state(null);
  let grid = $state(null);

  const account = settingsItem("account");
  const doors = SETTINGS_ITEMS.filter((i) => i.kind !== "account");

  function go(kind) {
    if (S.isMobile) openPanel(kind, "settings");
    else switchPanel(kind);
  }

  // ←/→ step through the tiles, ↑/↓ move a row (to the tile nearest above or
  // below, measured, so it holds at any column count), Home/End jump. Enter
  // and Space are the buttons' own. ↑ off the top row goes back to the box.
  function onGridKey(e) {
    if (!["ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) return;
    const items = [...(grid?.querySelectorAll("[data-settings-door]") || [])];
    const at = items.indexOf(document.activeElement);
    if (at < 0) return;
    e.preventDefault();
    const n = items.length;
    let next = at;
    if (e.key === "Home") next = 0;
    else if (e.key === "End") next = n - 1;
    else if (e.key === "ArrowRight") next = Math.min(n - 1, at + 1);
    else if (e.key === "ArrowLeft") next = Math.max(0, at - 1);
    else if (at === 0 && e.key === "ArrowDown") next = Math.min(n - 1, 1); // the account card spans the row
    else {
      const r = items[at].getBoundingClientRect();
      const down = e.key === "ArrowDown";
      const row = items
        .map((el, i) => ({ el, i, b: el.getBoundingClientRect() }))
        .filter(({ b }) => (down ? b.top > r.top + 4 : b.top < r.top - 4));
      if (!row.length) {
        if (!down) searchEl?.focus();
        return;
      }
      const top = down ? Math.min(...row.map((x) => x.b.top)) : Math.max(...row.map((x) => x.b.top));
      const cx = r.left + r.width / 2;
      next = row
        .filter((x) => Math.abs(x.b.top - top) < 4)
        .reduce((best, x) =>
          Math.abs(x.b.left + x.b.width / 2 - cx) < Math.abs(best.b.left + best.b.width / 2 - cx) ? x : best,
        ).i;
    }
    items[next].focus();
  }

  // ↓ from an empty box walks into the tiles.
  function intoGrid() {
    grid?.querySelector("[data-settings-door]")?.focus();
  }

  const name = $derived(S.displayName || S.identity.displayName || "Your account");
</script>

<Modal title={S.isMobile && S.modal?.tab === "you" ? "You" : "Settings"} {onClose} boxed>
  <div class="home">
    <SettingsSearch variant={S.isMobile ? "page" : "hero"} bind:query bind:input={searchEl} shortcut onexit={intoGrid} />

    {#if !query}
      <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
      <nav class="doors" aria-label="Settings pages" data-settings-home bind:this={grid} onkeydown={onGridKey}>
        <!-- The account, as the card with your name on it: everything on its
             page is about keeping exactly this. -->
        <button class="who" data-settings-door="Account" onclick={() => go("account")}>
          <span class="who-av">
            <Avatar
              name={S.displayName || S.identity.displayName || "You"}
              emoji={S.identity.emoji}
              color={S.identity.color}
              image={S.identity.avatar}
              size={S.isMobile ? 52 : 56}
            />
          </span>
          <span class="who-text">
            <span class="who-name" data-cursive={cursive(name)}>{name}</span>
            <span class="who-sub">
              <Icon name="shield" size={12} />
              <span class="title">Account</span>
              <span class="dotsep" aria-hidden="true">·</span>
              <span class="sub">{account.sub}</span>
            </span>
          </span>
          <span class="chev" aria-hidden="true"><Icon name="chevron" size={16} /></span>
        </button>

        <div class="tiles">
          {#each doors as it (it.kind)}
            <button class="tile" data-settings-door={it.title} style:--hue={it.hue} onclick={() => go(it.kind)}>
              <span class="glyph" aria-hidden="true"><Icon name={it.icon} size={S.isMobile ? 18 : 20} /></span>
              <span class="t">
                <span class="title" data-cursive={cursive(it.title)}>{it.title}</span>
                <!-- A phone tile is the glyph and the name; the sentence stays
                     in the data, where settings search still finds it. -->
                {#if !S.isMobile}<span class="sub">{it.sub}</span>{/if}
              </span>
            </button>
          {/each}
        </div>
      </nav>
      {#if !S.isMobile}
        <p class="tip" aria-hidden="true">
          <kbd>/</kbd> to search · <kbd>↑</kbd><kbd>↓</kbd><kbd>←</kbd><kbd>→</kbd> to move · <kbd>Enter</kbd> to open
        </p>
      {/if}
    {/if}
  </div>
</Modal>

<style>
  .home {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
    padding-top: var(--sp-1);
  }
  .doors {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }

  /* ---- the account card ----------------------------------------------------
     The widest thing on the page and the only one with a face on it. */
  .who {
    display: flex;
    align-items: center;
    gap: var(--sp-4);
    width: 100%;
    padding: var(--sp-4) var(--sp-5) var(--sp-4) var(--sp-4);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background:
      radial-gradient(90% 180% at 0% 0%, color-mix(in srgb, var(--accent) 16%, transparent), transparent 62%),
      radial-gradient(70% 140% at 100% 100%, color-mix(in srgb, #5b6ef5 10%, transparent), transparent 60%),
      color-mix(in srgb, var(--bg-3) 40%, var(--bg-elevated));
    color: var(--text);
    text-align: start;
    cursor: pointer;
    transition:
      border-color var(--dur-quick) ease,
      background-color var(--dur-quick) ease,
      translate var(--dur-quick) ease;
  }
  .who-av {
    flex: none;
    display: grid;
    border-radius: 999px;
    box-shadow: 0 0 0 3px color-mix(in srgb, var(--bg-elevated) 80%, transparent);
  }
  .who-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .who-name {
    font-family: var(--display-font);
    font-size: calc(var(--fs-display) + 2px);
    font-weight: 650;
    letter-spacing: -0.015em;
    line-height: 1.15;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .who-sub {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .who-sub .title {
    font-weight: 600;
    color: var(--text);
  }
  .who-sub .sub {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .dotsep {
    color: var(--text-faint);
  }
  .chev {
    flex: none;
    display: grid;
    color: var(--text-faint);
    transition:
      color var(--dur-quick) ease,
      translate var(--dur-quick) ease;
  }

  /* ---- the tiles -----------------------------------------------------------
     Big, quiet boxes: the page's coloured glyph, its name, and the sentence
     that says what is in it. Four across on a desktop, two on a phone. */
  .tiles {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: var(--sp-3);
  }
  .tile {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-3);
    min-height: 148px;
    padding: var(--sp-4);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background: color-mix(in srgb, var(--bg-3) 34%, var(--bg-elevated));
    color: var(--text);
    text-align: start;
    cursor: pointer;
    overflow: hidden;
    isolation: isolate;
    transition:
      border-color var(--dur-quick) ease,
      background-color var(--dur-quick) ease,
      translate var(--dur-quick) ease,
      box-shadow var(--dur-quick) ease;
  }
  /* A wash of the page's colour from the corner its glyph sits in: enough to
     tell the tiles apart at a glance, never enough to fight the words. */
  .tile::before {
    content: "";
    position: absolute;
    inset: 0;
    z-index: -1;
    background: radial-gradient(120% 90% at 0% 0%, color-mix(in srgb, var(--hue) 13%, transparent), transparent 65%);
    opacity: 0.8;
    transition: opacity var(--dur-quick) ease;
  }
  .glyph {
    flex: none;
    display: grid;
    place-items: center;
    width: 40px;
    height: 40px;
    border-radius: 11px;
    background: linear-gradient(160deg, color-mix(in srgb, var(--hue) 75%, #fff), var(--hue));
    color: #fff;
    box-shadow:
      inset 0 0 0 1px color-mix(in srgb, #000 8%, transparent),
      0 6px 14px -6px color-mix(in srgb, var(--hue) 70%, transparent);
  }
  .t {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    min-width: 0;
  }
  .tile .title {
    font-size: var(--fs-body);
    font-weight: 600;
    line-height: 1.25;
    letter-spacing: -0.005em;
  }
  .tile .sub {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }

  @media (pointer: fine) {
    .who:hover,
    .tile:hover {
      border-color: var(--border);
      translate: 0 -1px;
    }
    .tile:hover {
      box-shadow: 0 10px 24px -14px color-mix(in srgb, var(--hue) 55%, transparent);
    }
    .tile:hover::before {
      opacity: 1;
    }
    .who:hover .chev {
      color: var(--text);
      translate: 2px 0;
    }
  }
  .who:active,
  .tile:active {
    translate: 0 0;
    background-color: color-mix(in srgb, var(--bg-3) 60%, var(--bg-elevated));
  }
  .who:focus-visible,
  .tile:focus-visible {
    outline: var(--focus-ring);
    outline-offset: 2px;
  }
  :global(:root[data-motion="reduced"]) .tile,
  :global(:root[data-motion="reduced"]) .who {
    translate: none !important;
  }

  .tip {
    margin: auto 0 0;
    padding-top: var(--sp-2);
    text-align: center;
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .tip kbd {
    display: inline-grid;
    place-items: center;
    min-width: 18px;
    height: 18px;
    padding: 0 4px;
    margin: 0 1px;
    border-radius: 5px;
    border: 1px solid var(--hairline);
    background: var(--bg-3);
    font: inherit;
    font-size: var(--fs-tiny);
    color: var(--text-muted);
  }

  /* A narrow desktop window: three across. */
  @media (max-width: 1150px) {
    .tiles {
      grid-template-columns: repeat(3, minmax(0, 1fr));
    }
  }
  /* The phone: two across, the same boxes a little tighter, every one a
     thumb-sized target. */
  @media (max-width: 768px) {
    .home {
      gap: var(--sp-3);
    }
    .tiles {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 10px;
    }
    .tile {
      min-height: 96px;
      padding: 14px;
      gap: 10px;
    }
    .glyph {
      width: 36px;
      height: 36px;
      border-radius: 10px;
    }
    .who {
      padding: 14px var(--sp-4) 14px 14px;
      gap: var(--sp-3);
    }
    .who-name {
      font-size: var(--fs-display);
    }
    .who-sub .dotsep,
    .who-sub .sub {
      display: none;
    }
  }
</style>
