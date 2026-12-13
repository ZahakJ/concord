<script>
  // The persona card (docs/DISCORD-BRIDGE.md 9.4): who a mirrored row's author
  // is, as the Discord server shows them. Not a member here, so no profile,
  // no DM and no mention: a name, a portrait, the display roles, and where
  // they are from. Claiming a persona ("This is me") comes with linking over
  // the mirror (S10).
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import BotBadge from "./BotBadge.svelte";
  import MirrorMark from "./MirrorMark.svelte";
  import { tintFor } from "./lib/state.svelte.js";

  let { card, onclose } = $props();
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div class="persona-card" role="dialog" aria-label="{card.name} on Discord" tabindex="-1"
  onkeydown={(e) => e.key === "Escape" && onclose?.()}>
  <div class="pc-head">
    <Avatar name={card.name} image={card.avatar} color={tintFor(card.name)} size={44} />
    <div class="pc-id">
      <strong class="pc-name">{card.name}{#if card.bot}<BotBadge title="A bot on Discord" />{/if}</strong>
      <span class="pc-on"><MirrorMark compact tip="On Discord" /> on Discord</span>
    </div>
    <button type="button" class="pc-x" aria-label="Close" onclick={() => onclose?.()}><Icon name="close" size={14} /></button>
  </div>
  <p class="pc-sub">{card.sub}</p>
  {#if card.roles.length}
    <div class="pc-roles">
      {#each card.roles as r, i (i)}
        <span class="pc-role"><span class="pc-dot" style:background={r.color || "var(--text-faint)"}></span>{r.name}</span>
      {/each}
    </div>
  {/if}
</div>

<style>
  .persona-card {
    position: relative;
    z-index: 5;
    margin: var(--sp-1) 0 var(--sp-2);
    width: min(340px, 100%);
    padding: var(--sp-3);
    border-radius: var(--radius-md, 10px);
    background: var(--bg-3);
    border: 1px solid var(--border);
    box-shadow: 0 10px 28px rgba(0, 0, 0, 0.28);
  }
  .pc-head {
    display: flex;
    gap: var(--sp-3);
    align-items: center;
  }
  .pc-id {
    display: flex;
    flex-direction: column;
    gap: 3px;
    min-width: 0;
    flex: 1;
  }
  .pc-name {
    font-size: var(--fs-ui);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pc-on {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .pc-x {
    background: none;
    border: 0;
    color: var(--text-faint);
    cursor: pointer;
    align-self: flex-start;
    padding: 2px;
    border-radius: var(--radius-sm);
  }
  .pc-sub {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
    line-height: 1.45;
  }
  .pc-roles {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
    margin-top: var(--sp-2);
  }
  .pc-role {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 2px 8px;
    border-radius: 999px;
    font-size: var(--fs-small);
    background: var(--bg-2);
  }
  .pc-dot {
    width: 9px;
    height: 9px;
    border-radius: 50%;
  }
</style>
