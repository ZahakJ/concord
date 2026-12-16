<script>
  // ViewToggle — a dashboard channel's switch between its grid and its
  // timeline (docs/CHANNEL-PANELS.md §12.3), in the channel header. This
  // device's choice, remembered per channel; the channel's layout itself is
  // set in Channel settings. Drawn only for a dashboard channel.
  //
  // `compact` is the phone's one icon button, which shows where a tap goes.
  import Icon from "./Icon.svelte";
  import { tooltip } from "./lib/tooltip.js";
  import { isDashboard } from "./lib/dashboard.js";
  import { wantsTimeline, setTimeline } from "./lib/dashview.svelte.js";

  let { channel, compact = false } = $props();
  const on = $derived(isDashboard(channel));
  const timeline = $derived(on && wantsTimeline(channel.id));
</script>

{#if on}
  {#if compact}
    <button
      class="icon-btn vt-one"
      aria-label={timeline ? "Show dashboard" : "Show timeline"}
      onclick={() => setTimeline(channel.id, !timeline)}
    >
      <Icon name={timeline ? "dashboard" : "list"} size={18} />
    </button>
  {:else}
    <span class="vt" role="radiogroup" aria-label="Channel view">
      <button
        role="radio"
        aria-checked={!timeline}
        aria-label="Dashboard"
        class:on={!timeline}
        use:tooltip={"Dashboard"}
        onclick={() => setTimeline(channel.id, false)}
      >
        <Icon name="dashboard" size={14} />
      </button>
      <button
        role="radio"
        aria-checked={timeline}
        aria-label="Timeline"
        class:on={timeline}
        use:tooltip={"Timeline"}
        onclick={() => setTimeline(channel.id, true)}
      >
        <Icon name="list" size={14} />
      </button>
    </span>
  {/if}
{/if}

<style>
  /* Two segments, 28 px, the chosen one lifted onto the raised ground with a
     control-edge ring: told apart by more than colour (Segmented's rule). */
  .vt {
    display: inline-flex;
    flex: none;
    align-items: center;
    gap: 2px;
    height: 28px;
    padding: 2px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
  }
  .vt button {
    display: grid;
    place-items: center;
    width: 28px;
    height: 24px;
    padding: 0;
    border: 0;
    border-radius: calc(var(--radius-sm) - 2px);
    background: transparent;
    color: var(--text-muted);
    transition:
      color var(--dur-quick) var(--ease-out),
      background var(--dur-quick) var(--ease-out);
  }
  .vt button:hover {
    color: var(--text);
  }
  .vt button.on {
    background: var(--bg-2);
    color: var(--text);
    box-shadow:
      inset 0 0 0 1px var(--border-strong),
      0 1px 1px rgba(0, 0, 0, 0.08);
  }
  .vt button:focus-visible {
    outline: 2px solid var(--focus, var(--accent));
    outline-offset: 1px;
  }
</style>
