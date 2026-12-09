<script>
  // The transfers strip: every large file moving to or from this device, in
  // one slim row above the composer. Downloads can be paused from here;
  // each file's own card (LargeFileCard) has the rest.
  import { onDestroy } from "svelte";
  import Icon from "./Icon.svelte";
  import { api } from "./lib/api.js";
  import { flash, memberByFpr, nameFor } from "./lib/state.svelte.js";
  import { fmtRate } from "./lib/largefile.js";
  import { T, useTransfers, nudge } from "./lib/transfers.svelte.js";

  const stop = useTransfers();
  onDestroy(stop);

  const MAX = 3;
  const items = $derived(T.list.slice(0, MAX));
  const more = $derived(Math.max(0, T.list.length - MAX));

  const pctOf = (t) => (t.dir === "up" ? t.pct || 0 : t.chunks ? Math.min(99, Math.round((100 * (t.have || 0)) / t.chunks)) : 0);
  const peer = (t) => {
    const fp = t.to?.[0];
    return fp && memberByFpr(fp) ? nameFor(fp) : "";
  };

  async function pause(t) {
    try {
      await api.pauseLargeFile(t.token);
    } catch (e) {
      flash(e);
    }
    nudge();
  }
</script>

{#if items.length}
  <div class="strip" role="status" aria-label="Transfers">
    {#each items as t (`${t.dir}:${t.fileId}`)}
      {@const pct = pctOf(t)}
      <div class="pill" data-dir={t.dir} style={`--p:${pct}`}>
        <span class="dir" aria-hidden="true"><Icon name={t.dir === "up" ? "arrowup" : "download"} size={12} /></span>
        <span class="nm"><bdi>{t.name || "file"}</bdi></span>
        <span class="num">{pct}%{#if t.rate > 0}<span class="rate"> · {fmtRate(t.rate)}</span>{/if}</span>
        {#if t.dir === "up" && peer(t)}<span class="to">to {peer(t)}</span>{/if}
        {#if t.dir === "down"}
          <button class="pz" onclick={() => pause(t)} aria-label={`Pause ${t.name || "download"}`} title="Pause"><Icon name="pause" size={12} /></button>
        {/if}
        <span class="fill" aria-hidden="true"></span>
      </div>
    {/each}
    {#if more}<span class="more">+{more} more</span>{/if}
  </div>
{/if}

<style>
  .strip {
    display: flex;
    gap: var(--sp-2);
    padding: 6px var(--sp-3, 12px) 0;
    overflow-x: auto;
    scrollbar-width: none;
  }
  .pill {
    --tint: var(--aurora-2);
    position: relative;
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    max-width: 280px;
    height: 28px;
    padding: 0 6px 0 8px;
    border-radius: 999px;
    border: 1px solid color-mix(in srgb, var(--tint) 30%, var(--border));
    background: var(--bg-2);
    font-size: var(--fs-small);
    overflow: hidden;
    isolation: isolate;
  }
  .pill[data-dir="up"] {
    --tint: var(--aurora-1);
  }
  .fill {
    position: absolute;
    inset: 0 auto 0 0;
    width: calc(var(--p) * 1%);
    background: color-mix(in srgb, var(--tint) 16%, transparent);
    z-index: -1;
    transition: width 0.6s cubic-bezier(0.2, 0.7, 0.2, 1);
  }
  .dir {
    display: grid;
    place-items: center;
    width: 18px;
    height: 18px;
    border-radius: 50%;
    background: var(--tint);
    color: white;
  }
  .nm {
    min-width: 0;
    max-width: 130px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 600;
  }
  .num,
  .to {
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .pz {
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    border-radius: 50%;
    color: var(--text-muted);
  }
  @media (pointer: fine) {
    .pz:hover {
      background: var(--bg-3);
      color: var(--text);
    }
  }
  .more {
    align-self: center;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  :global(:root[data-motion="reduced"]) .fill {
    transition: none;
  }
</style>
