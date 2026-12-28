<script>
  // PanelsButton — the channel header's way to the panels in a channel: an
  // icon with a quiet count, shown only when the channel has a panel. It
  // opens the dashboard grid (DashboardView, overlay) over the channel: a
  // side sheet on a desktop, a sheet from the bottom on a phone. It reads the
  // panels the device already holds; nothing is set or sent.
  //
  // Not drawn where the grid is already the channel's body (a dashboard
  // channel showing its grid).
  import { onMount, onDestroy, untrack } from "svelte";
  import { fade, fly } from "svelte/transition";
  import { cubicOut } from "svelte/easing";
  import { api, on } from "./lib/api.js";
  import { S } from "./lib/state.svelte.js";
  import { isPanelAnchor } from "./lib/panels.js";
  import { gridShown } from "./lib/dashview.svelte.js";
  import { tooltip } from "./lib/tooltip.js";
  import Icon from "./Icon.svelte";
  import BottomSheet from "./BottomSheet.svelte";
  import DashboardView from "./DashboardView.svelte";

  let { channel, compact = false } = $props();
  const channelId = $derived(channel?.id || "");

  let count = $state(0);
  let open = $state(false);
  let seq = 0;
  async function load() {
    const ch = channelId;
    const n = ++seq;
    if (!ch) return;
    try {
      const got = await api.channelPanels(ch);
      if (n === seq && ch === channelId) count = (got || []).length;
    } catch {
      if (n === seq) count = 0;
    }
  }
  let timer = 0;
  const soon = () => {
    clearTimeout(timer);
    timer = setTimeout(load, 150);
  };
  $effect(() => {
    channelId;
    untrack(() => {
      count = 0;
      open = false;
      load();
    });
  });
  const anchorKey = $derived(
    (S.messages || [])
      .filter((m) => m.channelId === channelId && isPanelAnchor(m))
      .map((m) => m.id)
      .join(","),
  );
  $effect(() => {
    anchorKey;
    untrack(soon);
  });
  let off;
  onMount(() => {
    off = on("panel", (e) => {
      if (e && e.channelId === channelId) soon();
    });
  });
  onDestroy(() => {
    off?.();
    clearTimeout(timer);
  });

  const shown = $derived(count > 0 && !gridShown(channel));
  $effect(() => {
    if (!shown) open = false;
  });
  const label = $derived(`${count === 1 ? "1 panel" : `${count} panels`} in this channel`);
  const reduced = typeof document !== "undefined" && document.documentElement.dataset.motion === "reduced";

  function onKey(e) {
    if (open && e.key === "Escape" && !S.isMobile && !S.modal) {
      e.stopPropagation();
      open = false;
    }
  }
</script>

<svelte:window onkeydown={onKey} />

{#if shown}
  <button
    class="pb"
    class:compact
    class:on={open}
    aria-label={label}
    aria-expanded={open}
    use:tooltip={label}
    onclick={() => (open = !open)}
  >
    <Icon name="dashboard" size={compact ? 18 : 16} />
    <span class="n">{count}</span>
  </button>
{/if}

{#if open && S.isMobile}
  <BottomSheet title="Panels in #{channel?.name || ''}" maxHeight="calc(92 * var(--dvh))" onClose={() => (open = false)}>
    <DashboardView {channel} overlay />
  </BottomSheet>
{:else if open}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div class="scrim" onclick={() => (open = false)} transition:fade={{ duration: reduced ? 0 : 120 }}></div>
  <div
    class="side"
    role="dialog"
    aria-label="Panels in #{channel?.name || ''}"
    transition:fly={{ x: reduced ? 0 : 24, duration: reduced ? 0 : 180, easing: cubicOut }}
  >
    <header class="side-head">
      <Icon name="dashboard" size={16} />
      <span class="side-title">Panels</span>
      <span class="side-ch">#{channel?.name}</span>
      <button class="side-x" aria-label="Close panels" onclick={() => (open = false)}><Icon name="close" size={14} /></button>
    </header>
    <DashboardView {channel} overlay />
  </div>
{/if}

<style>
  /* The header's icon buttons are 32 px with the count beside the glyph in
     the same ink (the members button): no badge, nothing coloured. */
  .pb {
    display: inline-flex;
    flex: none;
    align-items: center;
    justify-content: center;
    gap: 5px;
    height: 32px;
    min-width: 32px;
    padding: 0 7px;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
    box-shadow: none;
  }
  .pb:hover,
  .pb.on {
    color: var(--text);
    background: var(--bg-3);
  }
  .pb.compact {
    height: 40px;
    min-width: 40px;
    padding: 0 8px;
    background: transparent;
  }
  .n {
    font-size: var(--fs-compact);
    font-variant-numeric: tabular-nums;
  }
  .scrim {
    position: fixed;
    inset: 0;
    z-index: 60;
    background: color-mix(in srgb, #000 28%, transparent);
  }
  .side {
    position: fixed;
    top: 0;
    right: 0;
    bottom: 0;
    z-index: 61;
    display: flex;
    flex-direction: column;
    width: min(1180px, calc(100 * var(--vw) - 300px));
    min-width: min(600px, calc(100 * var(--vw)));
    background: var(--bg-1, var(--bg));
    border-left: 1px solid var(--hairline);
    box-shadow: var(--shadow-pop);
  }
  .side-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    height: 60px;
    flex: none;
    padding: 0 var(--sp-4);
    border-bottom: 1px solid var(--hairline);
    color: var(--text-muted);
  }
  .side-title {
    font-family: var(--display-font);
    font-size: var(--fs-title);
    font-weight: 600;
    color: var(--text);
  }
  .side-ch {
    font-size: var(--fs-compact);
  }
  .side-x {
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    margin-inline-start: auto;
    padding: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
  }
  .side-x:hover {
    color: var(--text);
    background: var(--bg-3);
  }
</style>
