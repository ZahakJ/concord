<script>
  // Every railed page is this. It is a Modal with a rail bolted to its left,
  // and it exists so that the pages do not each have to know how the surface is
  // shaped — they say which page they are and hand over their content.
  //
  // There are two rails now and one shell, which is why this is no longer
  // called SettingsShell. Settings was rebuilt first; the guild hub was the
  // same dialog with the same fault (a box that swung 380↔460 wide and 168↔810
  // tall between panels, drilled into one row at a time) and it gets the same
  // answer. The two tables — lib/settingsnav.js and lib/guildnav.js — are the
  // only difference between them.
  //
  // It is also what the dialogs that hang OFF a railed page use. Those pass no
  // `here`, and the rail is worked out from the trail instead: Blocked users
  // reached from Privacy keeps the rail and the one constant box, and the same
  // dialog reached from a DM row is just a dialog. Without that, the first
  // thing anybody clicks on the Account page snaps the surface from 1000x660
  // down to 460 — the exact resize this was built to stop.
  //
  // On a phone there is no rail (there is no room for one, and the drill-down
  // list is the right shape for a thumb), so this degrades to exactly the
  // dialog it was before: Modal ignores the rail when S.isMobile, the panel
  // keeps its ‹, and nothing else changes.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import SettingsRail from "./SettingsRail.svelte";
  import HubRail from "./HubRail.svelte";
  import { S, activeGuild } from "../lib/state.svelte.js";
  import { railFor, settingsItem } from "../lib/settingsnav.js";
  import { takeJump, runJump, topSettingsRoot } from "../lib/settingsearch.js";
  import { onMount } from "svelte";
  import { guildItem, guildRailFor, onGuildTrail } from "../lib/guildnav.js";

  // `sheet`: a short flow (a confirmation) that stays a bottom sheet on a
  // phone; everything else here is a settings page, pushed full-height.
  let { title, onClose, here = null, wide = false, size = "", lead: showLead = false, sheet = false, action = undefined, menu = null, onBack = undefined, children } = $props();

  // Read once, at mount, like the entrance direction: a dialog must not grow or
  // lose a rail underneath somebody because the trail changed behind it.
  //
  // The guild trail is asked FIRST and answers with a stamp rather than a kind
  // list, because most guild panels are reachable from somewhere that is not
  // the hub (Events from the header, Roles from the member panel, Stats from a
  // keyboard shortcut) and those must stay ordinary dialogs. Settings pages
  // name themselves with `here`, which is why that wins over either trail.
  const hub = onGuildTrail(S.modal, S.modalStack);
  const hubAt = hub ? guildRailFor(S.modal, S.modalStack) : "";
  const at = hub ? "" : (here ?? railFor(S.modal, S.modalStack));

  // A settings page says what it is for under its title, in the same words the
  // phone list and the rail's tooltip use, so nobody has to open a page to
  // learn whether it is the one they wanted. Only a page that names itself:
  // a dialog hanging off one (Blocked users) has its own title to explain.
  // A guild hub page does the same, with the line its rail entry carries
  // (lib/guildnav.js), so the two settings surfaces read as one system.
  // Only on the hub page itself: a dialog hanging off it (a channel's editor
  // under Channels) keeps the rail lit but has its own title to explain.
  const hubSub = hub && hubAt && S.modal?.kind === hubAt ? guildItem(hubAt)?.sub : null;
  const lead = hub
    ? (typeof hubSub === "function" ? hubSub(activeGuild()) : hubSub) || ""
    : here
      ? settingsItem(here)?.sub || ""
      : "";
  // The page's tile beside that line: the same colour and glyph it wears on
  // the overview and in the rail, so arriving looks like where you clicked.
  const page = hub ? null : settingsItem(here);

  // Arriving from settings search: the wish was parked before this page
  // existed (lib/settingsearch.js). Collect it and land on the row.
  onMount(() => {
    if (hub || !here) return;
    const j = takeJump(here);
    if (j) runJump(topSettingsRoot, j.title, { reduced: document.documentElement.dataset.motion === "reduced" }, j.or);
  });
</script>

{#snippet rail()}
  {#if hub}
    <HubRail here={hubAt} />
  {:else}
    <SettingsRail here={at} />
  {/if}
{/snippet}

{#if hub || at}
  <Modal {title} {onClose} {rail} pushed={!sheet} {action} {menu} {onBack}>
    {#if lead && showLead}
      <div class="page-lead" class:tiled={!!page}>
        {#if page}<span class="lead-tile" style:--hue={page.hue} aria-hidden="true"><Icon name={page.icon} size={18} /></span>{/if}
        <p>{lead}</p>
      </div>
    {/if}
    {@render children()}
  </Modal>
{:else}
  <Modal {title} {onClose} {wide} {size} pushed={!sheet} {action} {menu} {onBack}>
    {@render children()}
  </Modal>
{/if}

<style>
  /* The page's one-line purpose, tucked up under the pinned title: it
     scrolls away with the page, the title stays. */
  .page-lead {
    margin: calc(-1 * var(--sp-3)) 0 var(--sp-2);
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .page-lead p {
    margin: 0;
    font-size: var(--fs-compact);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .page-lead.tiled {
    margin-top: calc(-1 * var(--sp-2));
    padding: 0 0 var(--sp-1);
  }
  .page-lead.tiled p {
    font-size: var(--fs-ui);
    color: var(--text-muted);
  }
  .lead-tile {
    flex: none;
    display: grid;
    place-items: center;
    width: 36px;
    height: 36px;
    border-radius: 10px;
    background: linear-gradient(160deg, color-mix(in srgb, var(--hue) 78%, #fff), var(--hue));
    color: #fff;
    box-shadow:
      inset 0 0 0 1px color-mix(in srgb, #000 8%, transparent),
      0 4px 12px -4px color-mix(in srgb, var(--hue) 60%, transparent);
  }
  /* What a settings search landed on: a soft accent tint over the element's
     own fill, inside its own corners. An inset shadow rather than a
     background, so a card keeps its surface and the tint follows whatever
     radius the row or card already has. It fades in quickly and out slowly
     (set-jump-out, lib/settingsearch.js); reduced motion keeps the tint and
     loses only the fades. */
  :global(.set-jump) {
    box-shadow: inset 0 0 0 100vmax color-mix(in srgb, var(--accent) 11%, transparent) !important;
    transition: box-shadow var(--dur-calm) ease-out;
  }
  :global(.set-jump.set-jump-out) {
    box-shadow: inset 0 0 0 100vmax color-mix(in srgb, var(--accent) 0%, transparent) !important;
    transition: box-shadow 650ms ease-in;
  }
</style>
