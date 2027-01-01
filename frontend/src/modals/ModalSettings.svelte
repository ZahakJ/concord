<script>
  import { cursive } from "../lib/bidi.js";
  // The overview: what Settings opens on, on a desktop and on a phone.
  //
  // A search box first, because most people who open Settings came for one
  // thing and can name it. Then the account, as the line with your face and
  // name on it, and every other page as a row under its group's heading: a
  // coloured glyph, the page's name and (on a desktop) one honest sentence
  // about what is behind it. Nothing here is a setting: it is the map, and
  // every page it opens onto has the rail (desktop) or a back bar (phone).
  //
  // It was a grid of bordered tiles. A grid has a last row, and with nine
  // pages the ninth sat alone in it on a phone (two across) and on a desktop
  // (four across). A list under headings has no last row to leave anything
  // alone in, at any count; the groups are settingsnav.js's own, one column
  // on a phone and side by side on a desktop.
  //
  // On a desktop the box is the railed box with no rail in it (Modal `boxed`):
  // the pages' width and top edge, only as tall as the list, so going from a
  // row to its page grows the box downward and moves nothing else.
  import { onMount, onDestroy } from "svelte";
  import Modal from "./Modal.svelte";
  import SettingsSearch from "./SettingsSearch.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import { api, on } from "../lib/api.js";
  import { S, openPanel, switchPanel, personByFpr } from "../lib/state.svelte.js";
  import { SETTINGS_GROUPS, settingsItem } from "../lib/settingsnav.js";
  import { agentOnline, agentsLine } from "../lib/agentbadge.js";

  let { onClose } = $props();
  let query = $state("");
  let searchEl = $state(null);
  let grid = $state(null);

  const account = settingsItem("account");
  // The account is the line at the top, not a row in its group.
  const groups = SETTINGS_GROUPS.map((g) => ({ ...g, items: g.items.filter((i) => i.kind !== "account") }));

  // The Agents row says who is paired and who is up, so the row is the
  // status and nobody opens the page to learn it. Read once, and again when
  // a guild changes (an agent's presence rides its pairing chat).
  let agents = $state([]);
  async function loadAgents() {
    try {
      agents = (await api.agents()) || [];
    } catch {
      /* the row falls back to its sentence */
    }
  }
  let off = null;
  onMount(() => {
    loadAgents();
    off = on("guild-updated", loadAgents);
  });
  onDestroy(() => off?.());
  const agentFaces = $derived(
    agents.map((a) => ({ ...a, name: a.name || "Unnamed", face: personByFpr(a.fingerprint), online: agentOnline(a, S.guilds) })),
  );
  const agentsSay = $derived(agentsLine(agentFaces));

  function go(kind) {
    if (S.isMobile) openPanel(kind, "settings");
    else switchPanel(kind);
  }

  // The doors are walked by where they are drawn, so the same keys hold for
  // one column or four. ↓/↑ go to the nearest door below or above in the same
  // column (the account line spans them all); →/← go to the nearest door in
  // the next column, or, where there is only one, to the next door. Home/End
  // jump. Enter and Space are the buttons' own. ↑ off the top goes back to
  // the search box.
  function onGridKey(e) {
    if (!["ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) return;
    const items = [...(grid?.querySelectorAll("[data-settings-door]") || [])];
    const at = items.indexOf(document.activeElement);
    if (at < 0) return;
    e.preventDefault();
    const n = items.length;
    const boxes = items.map((el, i) => ({ i, b: el.getBoundingClientRect() }));
    const r = boxes[at].b;
    const cy = r.top + r.height / 2;
    let next = at;
    if (e.key === "Home") next = 0;
    else if (e.key === "End") next = n - 1;
    else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      const down = e.key === "ArrowDown";
      const col = boxes.filter(
        ({ i, b }) => i !== at && b.left < r.right - 4 && b.right > r.left + 4 && (down ? b.top >= r.bottom - 4 : b.bottom <= r.top + 4),
      );
      if (!col.length) {
        if (!down) searchEl?.focus();
        return;
      }
      const gap = ({ b }) => (down ? b.top - r.bottom : r.top - b.bottom);
      // The nearest; on a tie (the account line over four columns) the first.
      next = col.reduce((best, x) => (gap(x) < gap(best) - 2 ? x : best)).i;
    } else {
      const rtl = getComputedStyle(grid).direction === "rtl";
      const fwd = (e.key === "ArrowRight") !== rtl;
      const right = e.key === "ArrowRight";
      const side = boxes.filter(({ i, b }) => i !== at && (right ? b.left >= r.right - 4 : b.right <= r.left + 4));
      if (side.length) {
        const dist = ({ b }) => Math.abs(right ? b.left - r.right : r.left - b.right) * 4 + Math.abs(b.top + b.height / 2 - cy);
        next = side.reduce((best, x) => (dist(x) < dist(best) ? x : best)).i;
      } else if (boxes.every(({ b }) => b.left < r.right - 4 && b.right > r.left + 4)) {
        // One column: the keys step through it.
        next = Math.max(0, Math.min(n - 1, at + (fwd ? 1 : -1)));
      }
    }
    items[next].focus();
  }

  // ↓ from an empty box walks into the doors.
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
        <!-- The account, as the line with your name on it: everything on its
             page is about keeping exactly this. -->
        <button class="who" data-settings-door="Account" onclick={() => go("account")}>
          <span class="who-av">
            <Avatar
              name={S.displayName || S.identity.displayName || "You"}
              emoji={S.identity.emoji}
              color={S.identity.color}
              image={S.identity.avatar}
              size={S.isMobile ? 48 : 52}
            />
          </span>
          <span class="who-text">
            <span class="who-name" data-cursive={cursive(name)}>{name}</span>
            <span class="who-sub">
              <span class="title">Account</span>
              <span class="dotsep" aria-hidden="true">·</span>
              <span class="sub">{account.sub}</span>
            </span>
          </span>
          <span class="chev" aria-hidden="true"><Icon name="chevron" size={16} /></span>
        </button>

        <div class="groups">
          {#each groups as g (g.label)}
            <section class="group" aria-label={g.label}>
              <h3 class="g-label">{g.label}</h3>
              {#each g.items as it (it.kind)}
                {@const live = it.kind === "agents" && agentFaces.length > 0}
                <button class="door" data-settings-door={it.title} style:--hue={it.hue} onclick={() => go(it.kind)}>
                  <span class="glyph" aria-hidden="true"><Icon name={it.icon} size={16} /></span>
                  <span class="t">
                    <span class="title" data-cursive={cursive(it.title)}>{it.title}</span>
                    <!-- A phone row is the glyph and the name; the sentence
                         stays in the data, where settings search finds it. -->
                    {#if live}
                      <span class="sub live" data-agents-line>{agentsSay}</span>
                    {:else if !S.isMobile}
                      <span class="sub">{it.sub}</span>
                    {/if}
                  </span>
                  {#if live}
                    <span class="faces" aria-hidden="true">
                      {#each agentFaces.slice(0, 3) as a (a.fingerprint)}
                        <Avatar name={a.name} emoji={a.face?.emoji} color={a.face?.color} image={a.face?.avatar} size={24} online={a.online} />
                      {/each}
                    </span>
                  {/if}
                  <span class="chev" aria-hidden="true"><Icon name="chevron" size={14} /></span>
                </button>
              {/each}
            </section>
          {/each}
        </div>
      </nav>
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
    gap: var(--sp-4);
  }

  /* ---- the account line ----------------------------------------------------
     The only thing on the page with a face on it. No box: the face and the
     display type are what set it apart, and a hairline closes it. */
  .who {
    display: flex;
    align-items: center;
    gap: var(--sp-4);
    width: 100%;
    padding: var(--sp-2) var(--sp-2) var(--sp-4);
    margin-inline: calc(-1 * var(--sp-2));
    width: calc(100% + 2 * var(--sp-2));
    border: 0;
    border-bottom: 1px solid var(--hairline);
    border-radius: var(--radius-md) var(--radius-md) 0 0;
    background: transparent;
    color: var(--text);
    text-align: start;
    cursor: pointer;
  }
  .who-av {
    flex: none;
    display: grid;
  }
  .who-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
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

  /* ---- the groups ----------------------------------------------------------
     settingsnav.js's groups, side by side on a desktop: a small heading and
     its pages under it, every glyph on one line down the column. */
  .groups {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    column-gap: var(--sp-5);
    row-gap: var(--sp-5);
    align-items: start;
  }
  .group {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .g-label {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text-muted);
  }
  .door {
    display: flex;
    align-items: flex-start;
    gap: var(--sp-3);
    width: calc(100% + 2 * var(--sp-2));
    margin-inline: calc(-1 * var(--sp-2));
    padding: var(--sp-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text);
    text-align: start;
    cursor: pointer;
  }
  .glyph {
    flex: none;
    display: grid;
    place-items: center;
    width: 30px;
    height: 30px;
    border-radius: var(--radius-sm);
    background: linear-gradient(160deg, color-mix(in srgb, var(--hue) 78%, #fff), var(--hue));
    color: #fff;
  }
  .t {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
    /* The name sits on the glyph's centre line when it is alone. */
    min-height: 30px;
    justify-content: center;
  }
  .door .title {
    font-size: var(--fs-ui);
    font-weight: 600;
    line-height: 1.3;
    letter-spacing: -0.005em;
  }
  .door .sub {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .door .chev {
    display: none;
    align-self: center;
  }
  /* The paired agents' faces, each with its presence dot. A phone row has
     the width for them; a desktop column says it in words. */
  .faces {
    flex: none;
    display: none;
    align-self: center;
    gap: 6px;
  }

  @media (pointer: fine) {
    .who:hover,
    .door:hover {
      background: color-mix(in srgb, var(--text) 5%, transparent);
    }
    .who:hover .chev {
      color: var(--text);
      translate: 2px 0;
    }
  }
  .who:active,
  .door:active {
    background: color-mix(in srgb, var(--text) 9%, transparent);
  }
  .who:focus-visible,
  .door:focus-visible {
    outline: var(--focus-ring);
    outline-offset: 2px;
  }

  /* A narrow desktop window: the groups two across. */
  @media (max-width: 1150px) {
    .groups {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }
  /* The phone: one list. A heading, then its pages as 48px rows with the
     chevron that says each opens a page; the Agents row carries its faces. */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .home,
    .doors {
      gap: var(--sp-3);
    }
    .groups {
      grid-template-columns: minmax(0, 1fr);
      row-gap: var(--sp-3);
    }
    .who {
      padding: var(--sp-1) var(--sp-2) var(--sp-3);
      gap: var(--sp-3);
    }
    .who-name {
      font-size: var(--fs-display);
    }
    .who-sub .dotsep,
    .who-sub .sub {
      display: none;
    }
    .door {
      align-items: center;
      min-height: 48px;
      padding-block: 6px;
    }
    .door .title {
      font-size: var(--fs-body);
      font-weight: 500;
    }
    .door .chev {
      display: grid;
    }
    .faces {
      display: flex;
    }
    /* One line on a phone: the faces and the chevron say the rest. */
    .door .sub.live {
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
  }
</style>
