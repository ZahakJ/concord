<script>
  // The head the guild dialogs share (Invite people, Create a guild): the
  // guild's face, drawn the way the rail draws it, and beside it whatever the
  // dialog says about that guild. One component so the two dialogs cannot
  // drift apart in size, radius or spacing.
  //
  //   g        { id, name, icon, banner } — the guild, or the one being made
  //   color    the tile's ground when it has no icon; defaults to the rail's
  //   onPick   makes the face the icon control (Create), with a camera badge
  //   pickLabel its accessible name
  import Icon from "../Icon.svelte";
  import GuildMark from "../GuildMark.svelte";
  import { tileColor } from "../lib/guildaccent.js";

  let { g = null, color = "", onPick = null, pickLabel = "", children } = $props();
  const ground = $derived(color || tileColor(g));
  const named = $derived(!!String(g?.name || "").trim());
</script>

{#snippet face()}
  {#if g?.icon}
    <img src={g.icon} alt="" />
  {:else if named}
    <GuildMark {g} size={24} />
  {:else}
    <Icon name="spark" size={22} />
  {/if}
{/snippet}

<div class="ghead">
  {#if onPick}
    <button type="button" class="gface pick" class:blank={!named && !g?.icon} style="--g:{ground}" aria-label={pickLabel} onclick={onPick}>
      {@render face()}
      <span class="cam" aria-hidden="true"><Icon name="image" size={12} /></span>
    </button>
  {:else}
    <span class="gface" style="--g:{ground}" aria-hidden="true">{@render face()}</span>
  {/if}
  <div class="ghead-body">{@render children?.()}</div>
</div>

<style>
  .ghead {
    display: flex;
    align-items: center;
    gap: var(--sp-4);
    min-width: 0;
  }
  .ghead-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  /* The rail's tile at dialog size: the guild's colour washed into the
     surface, the mark in that colour, a soft inner edge. */
  .gface {
    position: relative;
    flex: none;
    width: 56px;
    height: 56px;
    padding: 0;
    border: 0;
    border-radius: var(--radius-lg);
    display: grid;
    place-items: center;
    font-size: 24px;
    color: color-mix(in srgb, var(--g) 70%, var(--text));
    background: color-mix(in srgb, var(--g) 22%, var(--bg-3));
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--g) 30%, transparent);
  }
  .gface img {
    width: 100%;
    height: 100%;
    border-radius: inherit;
    object-fit: cover;
  }
  .gface.blank {
    color: var(--text-muted);
    background: var(--bg-2);
    box-shadow: inset 0 0 0 1px var(--border-strong);
    outline: 1px dashed var(--border-strong);
    outline-offset: -1px;
  }
  .pick {
    cursor: pointer;
    transition: box-shadow var(--dur-quick) ease;
  }
  .pick:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  /* Says it is a control before a pointer is on it; a finger never hovers. */
  .cam {
    position: absolute;
    right: -4px;
    bottom: -4px;
    width: 22px;
    height: 22px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: var(--bg-1);
    border: 1px solid var(--border);
    color: var(--text-muted);
  }
  .pick:hover .cam {
    color: var(--text);
    border-color: var(--accent);
  }
</style>
