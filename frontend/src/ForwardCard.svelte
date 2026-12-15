<script>
  // A forwarded message, drawn as the message it copies: the original
  // author's face and name, where it was said (only when that is a channel of
  // the guild this copy sits in), when, and then the words and attachments
  // themselves, which the row renders as `children`.
  //
  // When the viewer holds the original's channel the card is a way back to it:
  // the header is a button, and a click anywhere on the card that does not land
  // on something of its own (a link, a picture, a spoiler) does the same.
  // Otherwise the card is only a quote and nothing about it looks clickable.
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import { nameFor, memberByFpr, clockOpts, appLocale, jumpToMessage, forwardTarget } from "./lib/state.svelte.js";
  import { shortWhen } from "./lib/timestamp.js";
  import { tooltip } from "./lib/tooltip.js";

  let { meta, children } = $props();

  const mem = $derived(meta.k ? memberByFpr(meta.k) : null);
  const who = $derived((meta.k ? nameFor(meta.k, meta.n) : meta.n) || "Someone");
  // Recomputed when the guild list changes, so a card becomes a link the
  // moment the viewer joins the channel, and stops being one when they leave.
  const target = $derived(forwardTarget(meta));
  const when = $derived(meta.t ? shortWhen(meta.t, clockOpts()) : "");
  const whenFull = $derived(meta.t ? new Date(meta.t).toLocaleString(appLocale()) : "");

  function go() {
    if (target) jumpToMessage(target.channelId, target.messageId);
  }
  const OWN = "a,button,input,textarea,select,video,audio,img,canvas,iframe,[role=button],[role=link],.spoiler,.mention,.msg-link,.mention-channel";
  function onCardClick(e) {
    if (!target || e.defaultPrevented) return;
    if (e.target.closest?.(OWN)) return;
    // Selecting text is not a click.
    if (String(window.getSelection?.() || "")) return;
    go();
  }
</script>

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<div class="fwd" class:linked={!!target} onclick={onCardClick} data-fwd-linked={target ? "1" : "0"}>
  <div class="fwd-tag"><Icon name="forward" size={11} /> Forwarded</div>
  {#if target}
    <button
      type="button"
      class="fwd-head"
      use:tooltip={"Go to the original message"}
      aria-label="Forwarded from {who}{target.name ? ` in #${target.name}` : ''}. Go to the original message"
      onclick={(e) => {
        e.stopPropagation();
        go();
      }}
    >
      {@render head()}
      <span class="fwd-go" aria-hidden="true"><Icon name="chevron" size={11} /></span>
    </button>
  {:else}
    <div class="fwd-head">{@render head()}</div>
  {/if}
  <div class="fwd-body">{@render children?.()}</div>
</div>

{#snippet head()}
  <span class="fwd-face"
    ><Avatar name={who} emoji={mem?.emoji} color={mem?.color} image={mem?.avatar} size={20} /></span
  >
  <span class="fwd-who"><bdi>{who}</bdi></span>
  {#if target?.name}<span class="fwd-where"><Icon name="hash" size={10} /><bdi>{target.name}</bdi></span>{/if}
  {#if when}<span class="fwd-when" title={whenFull}>{when}</span>{/if}
{/snippet}

<style>
  .fwd {
    position: relative;
    width: fit-content;
    max-width: min(100%, calc(100% - var(--act-gutter, 0px)), 640px);
    min-width: 0;
    margin: 2px 0 4px;
    padding: 8px 12px 8px 14px;
    background: color-mix(in srgb, var(--text) 4%, transparent);
    border: 1px solid color-mix(in srgb, var(--text) 7%, transparent);
    border-radius: var(--radius-md, 10px);
    transition:
      background var(--dur-quick) ease,
      border-color var(--dur-quick) ease;
  }
  /* The spine reply quotes wear, so a quote reads as a quote everywhere. */
  .fwd::before {
    content: "";
    position: absolute;
    inset-block: 8px;
    inset-inline-start: 0;
    width: 3px;
    border-radius: 3px;
    background: color-mix(in srgb, var(--accent) 55%, transparent);
  }
  .fwd.linked {
    cursor: pointer;
  }
  .fwd.linked:hover {
    background: color-mix(in srgb, var(--text) 6.5%, transparent);
    border-color: color-mix(in srgb, var(--accent) 30%, transparent);
  }
  .fwd-tag {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    margin-bottom: var(--sp-1);
    font-size: var(--fs-micro);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text-faint);
  }
  .fwd-head {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    max-width: 100%;
    margin: 0 0 4px;
    padding: 0;
    font: inherit;
    font-size: var(--fs-compact, 13px);
    color: var(--text-muted);
    text-align: start;
    background: none;
    border: none;
  }
  button.fwd-head {
    cursor: pointer;
    border-radius: var(--radius-sm);
  }
  button.fwd-head:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .fwd-face {
    display: inline-flex;
    flex-shrink: 0;
  }
  .fwd-who {
    min-width: 0;
    overflow: hidden;
    font-weight: 600;
    color: var(--text);
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  .fwd-where {
    display: inline-flex;
    align-items: center;
    gap: 1px;
    min-width: 0;
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  .fwd-when {
    flex-shrink: 0;
    color: var(--text-faint);
    font-size: var(--fs-small);
  }
  .fwd-where + .fwd-when::before,
  .fwd-who + .fwd-when::before {
    content: "·";
    margin-inline-end: 6px;
  }
  .fwd-where::before {
    content: "·";
    margin-inline-end: 5px;
    color: var(--text-faint);
  }
  .fwd-go {
    display: inline-flex;
    flex-shrink: 0;
    color: var(--accent-hover);
    opacity: 0;
    transition: opacity var(--dur-quick) ease;
  }
  .fwd.linked:hover .fwd-go,
  button.fwd-head:focus-visible .fwd-go {
    opacity: 1;
  }
  .fwd-body {
    min-width: 0;
  }
  /* The row caps its body at the measure OR the space beside the hover
     actions, a percentage. Inside this card, which sizes to its content, that
     percentage is circular and the text collapsed to one word per line. The
     card itself already keeps clear of the actions, so the body keeps only
     the measure. */
  .fwd .fwd-body :global(.body) {
    max-width: var(--measure, 92ch);
  }
  /* The body's own margins belong to a top-level row, not a quote. */
  .fwd-body > :global(:first-child) {
    margin-top: 0;
  }
  @media (hover: none) {
    /* A touch screen has no hover to reveal the way back: show it. */
    .fwd.linked .fwd-go {
      opacity: 0.8;
    }
    .fwd {
      padding: 8px 10px 8px 12px;
    }
  }
</style>
