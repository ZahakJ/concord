<script>
  // The one mark for a bot, wherever a name is drawn: the member list, a
  // message's header, the profile card, the @-mention picker and the channel
  // access dialog. A small pill in the accent's light — a robot's head and the
  // word — sized to sit on a name's baseline without shouting over it.
  //
  // `claimed`: the account says it is a bot and no moderator has marked it.
  // Shown only where someone could mark it; outlined and quieter, with a "?".
  //
  // `owner` / `ownerName`: the guild owner's mark says the bot is theirs (an
  // agent they paired; the mark can name nobody else), so the pill reads
  // "Bot · <owner>".
  import { botOwnerLabel } from "./lib/agentbadge.js";
  let { claimed = false, title = "", owner = "", ownerName = "" } = $props();
  const whose = $derived(claimed ? null : botOwnerLabel(owner, ownerName));
  const tip = $derived(
    title ||
      whose?.title ||
      (claimed ? "Says it is a bot; not marked. Mark it from its menu." : "Bot — marked by the guild's moderators"),
  );
</script>

<span
  class="bot-badge"
  class:claimed
  role="img"
  aria-label={claimed ? "Says it is a bot" : whose ? `Bot of ${whose.name}` : "Bot"}
  title={tip}
>
  <svg viewBox="0 0 12 12" width="11" height="11" aria-hidden="true">
    <path d="M6 1.4v1.8" />
    <circle cx="6" cy="1.3" r="0.7" class="fill" />
    <rect x="1.9" y="3.4" width="8.2" height="6.3" rx="2" />
    <circle cx="4.5" cy="6.5" r="0.85" class="fill" />
    <circle cx="7.5" cy="6.5" r="0.85" class="fill" />
  </svg>
  <span class="t">Bot{#if claimed}?{:else if whose}&nbsp;· {whose.name}{/if}</span>
</span>

<style>
  .bot-badge {
    display: inline-flex;
    align-items: center;
    flex: none;
    gap: 3px;
    height: 16px;
    padding: 0 6px 0 4px;
    margin-left: var(--sp-1);
    border-radius: 999px;
    vertical-align: 1px;
    font-size: var(--fs-micro);
    font-weight: 650;
    letter-spacing: 0.02em;
    line-height: 1;
    white-space: nowrap;
    color: var(--accent-hover);
    background: var(--accent-soft);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--accent) 30%, transparent);
    user-select: none;
  }
  svg {
    display: block;
    flex: none;
    fill: none;
    stroke: currentColor;
    stroke-width: 1.2;
    stroke-linecap: round;
  }
  svg .fill {
    fill: currentColor;
    stroke: none;
  }
  .t {
    /* The owner's name makes the pill long; it gives way before the row does. */
    max-width: 14em;
    overflow: hidden;
    text-overflow: ellipsis;
    /* The word sits optically centred on the pill: the x-height, not the
       ascenders, decides where the eye puts the middle. */
    transform: translateY(0.2px);
  }
  .bot-badge.claimed {
    color: var(--text-muted);
    background: transparent;
    box-shadow: inset 0 0 0 1px var(--border-strong);
  }
</style>
