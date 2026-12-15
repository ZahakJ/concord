<script>
  // PanelStrip — the channel's sticky panel: the newest pinned panel anchor,
  // under the header and above the feed, with the others behind a switcher
  // (docs/CHANNEL-PANELS.md §2, §14.1).
  import { onMount, onDestroy, untrack } from "svelte";
  import { api, on } from "./lib/api.js";
  import { S } from "./lib/state.svelte.js";
  import { isPanelAnchor } from "./lib/panels.js";
  import PanelCard from "./PanelCard.svelte";

  let { channelId } = $props();
  let pinned = $state([]);
  let chosen = $state("");

  async function load() {
    const ch = channelId;
    if (!ch) {
      pinned = [];
      return;
    }
    try {
      const all = await api.channelPanels(ch);
      if (ch !== channelId) return;
      pinned = (all || []).filter((p) => p.pinned).sort((a, b) => b.sent - a.sent);
    } catch {
      pinned = [];
    }
  }

  // The pinned anchors this page holds: a pin or unpin reloads the strip.
  const pinKey = $derived(
    (S.messages || [])
      .filter((m) => m.channelId === channelId && m.pinned && isPanelAnchor(m))
      .map((m) => m.id)
      .join(","),
  );
  $effect(() => {
    channelId;
    pinKey;
    untrack(load);
  });
  let off;
  onMount(() => {
    off = on("panel", (e) => {
      if (e && e.channelId === channelId) load();
    });
  });
  onDestroy(() => off?.());

  const current = $derived(pinned.find((p) => p.id === chosen) || pinned[0] || null);
</script>

{#if current}
  {#key current.id}
    <PanelCard {channelId} panelId={current.id} others={pinned.map((p) => ({ id: p.id, title: p.title }))} onSwitch={(id) => (chosen = id)} />
  {/key}
{/if}
