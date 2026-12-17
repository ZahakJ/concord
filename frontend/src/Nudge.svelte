<script>
  // The one nudge: a single quiet row asking for one thing — write down the
  // recovery phrase, finish setting up a guild, turn on notifications. One
  // icon, one sentence, one action, and a way to say "later".
  //
  //   <Nudge icon="key" action="Show me" onAction={…} onDismiss={…} dismissLabel="Later">
  //     <strong>Write down your recovery phrase.</strong> It is the only way back in.
  //   </Nudge>
  //
  // Only one is ever on screen (the caller's queue decides which, by priority:
  // connection, then security, then setup, then tips), and it never covers the
  // feed or a dialog. In the flow it is a 40px row on --bg-3; `floating` is for
  // the rare caller that has to lay it over the app, and gives it the lifted
  // surface and the float shadow instead. `tone="warn"` tints the icon for a
  // nudge whose consequence is losing something (the recovery phrase), and
  // nothing else changes: it is still a nudge, not an alarm.
  import Icon from "./Icon.svelte";

  let {
    icon = "info",
    action = "",
    onAction,
    onDismiss,
    dismissLabel = "Dismiss",
    tone = "",
    floating = false,
    children,
  } = $props();
</script>

<div class="nudge" class:floating class:warn={tone === "warn"} role="note">
  <span class="ic" aria-hidden="true"><Icon name={icon} size={16} /></span>
  <span class="txt">{@render children?.()}</span>
  {#if action}
    <button type="button" class="act" class:primary={floating} class:sm={floating} class:word={!floating} onclick={onAction}>{action}</button>
  {/if}
  {#if onDismiss}
    <button type="button" class="iconbtn x" aria-label={dismissLabel} title={dismissLabel} onclick={onDismiss}>
      <Icon name="close" size={14} />
    </button>
  {/if}
</div>

<style>
  /* In a 280px sidebar the sentence and a full action button do not fit
     on one line: the sentence was squeezed into a column a word or two wide.
     The action wraps under the sentence instead, and × stays on the first
     line beside it. */
  .nudge {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px 10px;
    min-height: 40px;
    padding: var(--sp-2) var(--sp-1) var(--sp-2) var(--sp-3);
    color: var(--text);
    font-size: var(--fs-compact);
    /* In a list it is a few words on a hairline, not a box (the owner's
       taste: calm, typographic, container-light). */
    border-bottom: 1px solid var(--hairline);
  }
  .act.word {
    all: unset;
    flex: none;
    order: 3;
    margin-left: auto;
    cursor: pointer;
    color: var(--accent-hover);
    font-weight: 600;
    font-size: var(--fs-compact);
  }
  .act.word:hover {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  .act.word:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 2px;
  }
  .nudge.floating {
    border-bottom: 0;
    border-radius: var(--radius-md);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    box-shadow: var(--shadow-pop);
  }
  .ic {
    display: grid;
    place-items: center;
    flex: none;
    color: var(--text-muted);
  }
  .warn .ic {
    color: var(--warn-text);
  }
  .txt {
    flex: 1 1 150px;
    min-width: 0;
    line-height: 1.35;
  }
  .act {
    flex: none;
    order: 3;
    margin-left: auto;
  }
  .x {
    order: 2;
    flex: none;
    width: 28px;
    height: 28px;
  }
</style>
