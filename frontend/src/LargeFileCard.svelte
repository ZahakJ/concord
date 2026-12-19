<script>
  // A large file (v2 token, internal/filecrypt): the card a message shows
  // for it, on both ends. Its states and words are lib/largefile.js
  // cardView's; this file draws them and wires the buttons to the core.
  //
  // Nothing moves without a tap: a download starts from "Download" (or
  // resumes from "Resume"), and on a billed connection the first one in a
  // session asks first. A download waiting for the sender to come back
  // restarts by itself when they do.
  import { onDestroy } from "svelte";
  import Icon from "./Icon.svelte";
  import { api, fileReadURL } from "./lib/api.js";
  import { flash, S, memberByFpr, nameFor } from "./lib/state.svelte.js";
  import { cardView, fetchCall, fmtSize, needsMeteredAsk, saveName } from "./lib/largefile.js";
  import { saveFromURL } from "./lib/savefile.js";
  import { T, useTransfers, nudge } from "./lib/transfers.svelte.js";

  let { channelId, tok, sender = "", own = false } = $props();

  const stop = useTransfers();
  onDestroy(stop);

  let st = $state(null);
  let err = $state("");
  let asking = $state(""); // "metered" | "drop" — an inline question on the card
  let busy = $state(false);
  let shownPct = $state(0);

  const senderRow = $derived(sender ? memberByFpr(sender) : undefined);
  const senderName = $derived(senderRow ? nameFor(sender) : "");
  const senderOnline = $derived(!!senderRow?.online);
  const live = $derived(T.byId[`down:${tok.blobId}`]);
  const up = $derived(T.byId[`up:${tok.blobId}`]);

  async function refresh() {
    try {
      const s = await api.largeFileStatus(tok.raw);
      st = s;
      if (s?.error) err = s.error;
    } catch (e) {
      err = String(e?.message || e);
    }
  }
  refresh();

  // The strip's entry is the live truth while it exists; when it goes, the
  // core says how it ended.
  let wasLive = false;
  $effect(() => {
    if (live) {
      wasLive = true;
      return;
    }
    if (wasLive) {
      wasLive = false;
      refresh();
    }
  });

  const status = $derived(
    live ? { ...(st || {}), held: true, downloading: true, have: live.have, chunks: live.chunks } : st,
  );
  const who = (fp) => (fp && memberByFpr(fp) ? nameFor(fp) : "");
  // Sent files: a member pulling it now, or one who has all of it.
  const upload = $derived.by(() => {
    if (!own) return null;
    const done = st?.deliveredTo || [];
    if (up && !(up.pct >= 100 && done.length)) return { pct: up.pct || 0, rate: up.rate || 0, to: who(up.to?.[0]) };
    if (done.length) return { pct: 100, to: done.length > 1 ? `${who(done[0]) || "a member"} and ${done.length - 1} more` : who(done[0]) };
    return null;
  });
  // An upload that just ended: read the core again for who has it now.
  let wasUp = false;
  $effect(() => {
    if (up) wasUp = true;
    else if (wasUp) {
      wasUp = false;
      refresh();
    }
  });
  const view = $derived(
    cardView({ size: tok.size, name: tok.name, senderName, own, st: status, rate: live?.rate || 0, err, senderOnline, upload, shownPct }),
  );
  $effect(() => {
    if (view.pct > shownPct && view.phase !== "idle") shownPct = view.pct;
  });

  // Back online: a download that was waiting for the sender goes again.
  let wasOnline = null;
  $effect(() => {
    const on = senderOnline;
    if (wasOnline === false && on && view.phase === "waiting") start(true);
    wasOnline = on;
  });

  const ext = $derived.by(() => {
    const m = /\.([a-z0-9]{1,4})$/i.exec(tok.name || "");
    return m ? m[1].toUpperCase() : "";
  });
  const kind = $derived(
    tok.mime?.startsWith("video/") ? "video" : tok.mime?.startsWith("audio/") ? "audio" : tok.mime?.startsWith("image/") ? "image" : "file",
  );

  const meteredAsked = (globalThis.__concordMeteredAsked ??= new Set());
  // The desktop window saves through its own dialog; asked once.
  const nativeSave = () => (globalThis.__concordNativeSave ??= api.canSaveLargeFile().catch(() => false));

  // auto: no metered question (it was answered, or this is the card going
  // on by itself). tapped: the person's own tap, the only call the core lets
  // past the space kept for large files.
  async function start(auto = false, tapped = !auto) {
    if (busy) return;
    if (!auto && !asking) {
      let metered = false;
      try {
        metered = await api.connectionMetered();
      } catch {
        metered = false;
      }
      if (needsMeteredAsk({ metered, size: tok.size, asked: meteredAsked })) {
        asking = "metered";
        return;
      }
    }
    asking = "";
    busy = true;
    err = "";
    try {
      await api[fetchCall(!tapped)](channelId, tok.raw);
      st = { ...(st || {}), downloading: true };
      nudge();
    } catch (e) {
      err = String(e?.message || e);
    } finally {
      busy = false;
    }
  }

  function allowMetered() {
    meteredAsked.add("session");
    asking = "";
    start(true, true);
  }

  async function pause() {
    try {
      await api.pauseLargeFile(tok.raw);
    } catch (e) {
      flash(e);
    }
    nudge();
    await refresh();
  }

  async function remove() {
    asking = "";
    try {
      await api.removeLargeFile(tok.raw);
    } catch (e) {
      flash(e);
    }
    err = "";
    shownPct = 0;
    nudge();
    await refresh();
  }

  async function save() {
    if (busy) return;
    busy = true;
    const name = saveName(tok.name);
    try {
      let where = "";
      if (await nativeSave()) {
        const path = await api.saveLargeFile(channelId, tok.raw, name);
        where = path ? "file" : "";
      } else {
        const ticket = await api.fileReadTicket(channelId, tok.raw);
        where = await saveFromURL(fileReadURL(ticket), name, tok.mime || "application/octet-stream");
      }
      if (!where) return;
      flash(where === "gallery" ? "Saved to your gallery" : "Saved", "success");
      // A big file saved out of Concord need not stay in it too: offered,
      // with removing as the default, for files this device received.
      if (!own && tok.size > 256 * 1024 * 1024) asking = "drop";
    } catch (e) {
      flash(e);
    } finally {
      busy = false;
    }
  }

  const act = { download: () => start(), resume: () => start(), pause, cancel: remove, remove, save };
  const label = {
    download: "Download",
    resume: "Resume",
    pause: "Pause",
    cancel: "Cancel",
    remove: "Remove",
    save: "Save",
  };
  const icon = { download: "download", resume: "play", pause: "pause", cancel: "close", remove: "trash", save: "download" };
  const primary = $derived(view.actions[0]);
  const moving = $derived(["downloading", "connecting", "sending", "preparing"].includes(view.phase));
  const ringPct = $derived(view.phase === "idle" || view.phase === "newer" ? 0 : view.pct);
</script>

<div
  class="lf"
  data-phase={view.phase}
  data-kind={kind}
  class:moving
  title={tok.name}
  role="group"
  aria-label={`${tok.name}, ${fmtSize(tok.size)}`}
>
  <div class="tile" style={`--p:${ringPct}`}>
    <svg class="ring" viewBox="0 0 44 44" aria-hidden="true">
      <circle class="track" cx="22" cy="22" r="19.5" />
      <circle class="arc" cx="22" cy="22" r="19.5" pathLength="100" />
    </svg>
    <span class="glyph">
      {#if view.phase === "ready" || view.phase === "shared" || view.phase === "delivered"}
        <Icon name="check" size={18} />
      {:else if ext}
        <span class="ext">{ext}</span>
      {:else}
        <Icon name={kind === "video" ? "play" : kind === "image" ? "image" : "attach"} size={18} />
      {/if}
    </span>
  </div>

  <div class="body">
    <div class="name"><bdi>{tok.name}</bdi></div>
    <div class="line" aria-live="polite">
      {#if asking === "metered"}
        {fmtSize(tok.size)} on mobile data?
      {:else if asking === "drop"}
        Saved. Remove Concord's copy to free {fmtSize(tok.size)}?
      {:else}
        {view.line}
      {/if}
    </div>
    {#if moving || (view.pct > 0 && view.pct < 100)}
      <div class="bar" aria-hidden="true"><span style={`width:${view.pct}%`}></span></div>
    {/if}
  </div>

  <div class="acts">
    {#if asking === "metered"}
      <button class="btn primary" onclick={allowMetered}>Download</button>
      <button class="btn" onclick={() => (asking = "")}>Not now</button>
    {:else if asking === "drop"}
      <button class="btn primary" onclick={remove}>Remove</button>
      <button class="btn" onclick={() => (asking = "")}>Keep</button>
    {:else}
      {#each view.actions as a (a)}
        <button
          class="btn"
          class:primary={a === primary && (a === "download" || a === "resume" || a === "save")}
          class:icon-only={a !== primary || a === "cancel" || a === "pause"}
          onclick={act[a]}
          disabled={busy && (a === "download" || a === "save")}
          title={label[a]}
          aria-label={label[a]}
        >
          <Icon name={icon[a]} size={15} />
          {#if a === primary && a !== "cancel" && a !== "pause"}<span>{a === "download" && view.cta ? view.cta : label[a]}</span>{/if}
        </button>
      {/each}
    {/if}
  </div>
</div>

<style>
  .lf {
    --tint: var(--aurora-2);
    position: relative;
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    align-items: center;
    gap: var(--sp-3);
    margin-top: var(--sp-1);
    width: min(440px, 100%);
    padding: var(--sp-3);
    border-radius: calc(var(--radius-lg) + 4px);
    background:
      linear-gradient(135deg, color-mix(in srgb, var(--tint) 10%, transparent), transparent 55%),
      var(--bg-2);
    border: 1px solid color-mix(in srgb, var(--tint) 22%, var(--border));
    box-shadow: 0 1px 0 color-mix(in srgb, white 4%, transparent) inset, 0 6px 18px -12px color-mix(in srgb, var(--tint) 60%, transparent);
    color: var(--text);
    overflow: hidden;
  }
  .lf[data-kind="video"] {
    --tint: var(--aurora-3);
  }
  .lf[data-kind="audio"] {
    --tint: var(--aurora-1);
  }
  .lf[data-phase="ready"],
  .lf[data-phase="shared"],
  .lf[data-phase="delivered"] {
    --tint: var(--accent);
  }
  .lf[data-phase="waiting"],
  .lf[data-phase="unavailable"],
  .lf[data-phase="noroom"],
  .lf[data-phase="error"],
  .lf[data-phase="newer"] {
    --tint: var(--aurora-spark);
  }

  .tile {
    position: relative;
    width: 48px;
    height: 48px;
    display: grid;
    place-items: center;
  }
  .ring {
    position: absolute;
    inset: 0;
    transform: rotate(-90deg);
  }
  .ring circle {
    fill: none;
    stroke-width: 3;
  }
  .track {
    stroke: color-mix(in srgb, var(--tint) 18%, transparent);
  }
  .arc {
    stroke: var(--tint);
    stroke-linecap: round;
    stroke-dasharray: calc(var(--p) * 1px) 100px;
    opacity: min(1, var(--p));
    transition: stroke-dasharray 0.6s cubic-bezier(0.2, 0.7, 0.2, 1);
  }
  .glyph {
    width: 36px;
    height: 36px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: color-mix(in srgb, var(--tint) 16%, var(--bg-2));
    color: color-mix(in srgb, var(--tint) 78%, var(--text));
  }
  .ext {
    font-size: var(--fs-micro);
    font-weight: 800;
    letter-spacing: 0.04em;
  }

  .body {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }
  .name {
    font-size: var(--fs-ui);
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .line {
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
    line-height: 1.35;
  }
  .lf[data-phase="waiting"] .line,
  .lf[data-phase="noroom"] .line,
  .lf[data-phase="error"] .line {
    color: color-mix(in srgb, var(--aurora-spark) 55%, var(--text));
  }
  .bar {
    position: relative;
    height: 3px;
    margin-top: 3px;
    border-radius: 3px;
    background: color-mix(in srgb, var(--tint) 16%, transparent);
    overflow: hidden;
  }
  .bar span {
    position: absolute;
    inset: 0 auto 0 0;
    border-radius: inherit;
    background: linear-gradient(90deg, var(--aurora-1), var(--tint));
    transition: width 0.6s cubic-bezier(0.2, 0.7, 0.2, 1);
  }
  .moving .bar span::after {
    content: "";
    position: absolute;
    inset: 0;
    background: linear-gradient(90deg, transparent, color-mix(in srgb, white 45%, transparent), transparent);
    transform: translateX(-100%);
    animation: sheen 1.6s ease-in-out infinite;
  }
  @keyframes sheen {
    to {
      transform: translateX(100%);
    }
  }
  :global(:root[data-motion="reduced"]) .moving .bar span::after {
    animation: none;
  }
  :global(:root[data-motion="reduced"]) .arc,
  :global(:root[data-motion="reduced"]) .bar span {
    transition: none;
  }

  .acts {
    display: flex;
    align-items: center;
    gap: 6px;
  }
  .btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 32px;
    padding: 0 12px;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--bg-3);
    color: var(--text);
    font-size: var(--fs-small);
    font-weight: 600;
    white-space: nowrap;
    transition:
      background var(--dur-quick) ease,
      border-color var(--dur-quick) ease,
      transform var(--dur-quick) ease;
  }
  .btn.icon-only {
    width: 32px;
    padding: 0;
    justify-content: center;
  }
  .btn.primary {
    border-color: transparent;
    background: var(--tint);
    color: white;
    box-shadow: 0 4px 14px -6px var(--tint);
  }
  .lf[data-phase="noroom"] .btn.primary,
  .lf[data-phase="unavailable"] .btn.primary,
  .lf[data-phase="error"] .btn.primary {
    background: var(--bg-3);
    color: var(--text);
    border-color: var(--border-strong);
    box-shadow: none;
  }
  .btn:active {
    transform: scale(0.96);
  }
  .btn:disabled {
    opacity: 0.6;
  }
  @media (pointer: fine) {
    .btn:hover {
      border-color: var(--border-strong);
    }
    .btn.primary:hover {
      background: color-mix(in srgb, var(--tint) 88%, white);
    }
  }
  /* Narrow screens: the actions drop under the text, so a long status line
     is never cut to fit beside two buttons. */
  @media (max-width: 420px) {
    .lf {
      grid-template-columns: auto minmax(0, 1fr);
    }
    .acts {
      grid-column: 2;
      justify-content: flex-start;
    }
  }
</style>
