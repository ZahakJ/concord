<script>
  // The viewer: a peek grown into a floating window. Still not a join: no
  // sound, nothing sent, the room sees the eye, and Join is the one primary
  // control. The connection is the card's, moved up a tier; there is no
  // reconnect and no black frame between them.
  import { onDestroy, onMount } from "svelte";
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import { S, nameFor, memberByFpr, voiceMembersFor, isCallLocked, getVideoStream } from "./lib/state.svelte.js";
  import { endPeek, roomSources, startPeek, setPeekTier } from "./lib/peekroom.js";
  import { tooltip } from "./lib/tooltip.js";
  import { reducedMotion } from "./lib/motion.js";

  let { onJoin } = $props();

  const peek = $derived(S.peek);
  const channelId = $derived(peek?.channelId || "");
  const channel = $derived(S.guilds.flatMap((g) => g.channels || []).find((c) => c.id === channelId));
  const members = $derived(voiceMembersFor(channelId));
  const sharer = $derived(peek?.fingerprint ? memberByFpr(peek.fingerprint) : null);
  const locked = $derived(isCallLocked(channelId));
  const live = $derived(peek?.state === "live" && !!peek?.stream);
  const joining = $derived(peek?.state === "joining" || S.joiningVoice === channelId);
  const kindWord = $derived(peek?.kind === "camera" ? "camera" : "screen");

  const why = $derived.by(() => {
    switch (peek?.state) {
      case "locked":
        return "The room was locked. Knock to join.";
      case "ended":
        return "Stream ended.";
      case "full":
        return "Too many people are watching. Join to see it.";
      case "failed":
        return "Couldn't reach the stream.";
      case "off":
      case "nothing":
        return "Sharing is for the call only now.";
    }
    return "";
  });
  const stripText = $derived(
    joining ? "Joining…" : why || (peek?.tier === "view" || !live ? "You're watching. No sound, and they can't hear you." : "Preview quality: the stream is busy."),
  );

  // Where it sits and how big it is, remembered.
  const POS_KEY = "concord.peekViewer";
  function saved() {
    try {
      const p = JSON.parse(localStorage.getItem(POS_KEY) || "null");
      if (p && [p.x, p.y, p.w].every(Number.isFinite)) return p;
    } catch {}
    return null;
  }
  const vw = () => window.innerWidth;
  const vh = () => window.innerHeight;
  // First time: against the right edge, below the header, clear of the
  // channel list it was opened from.
  let box = $state(saved() || { w: Math.min(720, vw() - 32), x: vw() - Math.min(720, vw() - 32) - 24, y: 72 });
  function clampBox(b) {
    const w = Math.max(360, Math.min(b.w, vw() - 16));
    const h = (w * 9) / 16 + 132;
    return { w, x: Math.max(8, Math.min(vw() - w - 8, b.x)), y: Math.max(8, Math.min(vh() - Math.min(h, vh() - 16) - 8, b.y)) };
  }
  // svelte-ignore state_referenced_locally
  box = clampBox(box);
  function remember() {
    try {
      localStorage.setItem(POS_KEY, JSON.stringify(box));
    } catch {}
  }
  let drag = null;
  function downHead(e) {
    if (e.button !== 0 || e.target.closest("button")) return;
    drag = { kind: "move", sx: e.clientX, sy: e.clientY, b: { ...box } };
    e.currentTarget.setPointerCapture?.(e.pointerId);
  }
  function downResize(e) {
    drag = { kind: "size", sx: e.clientX, sy: e.clientY, b: { ...box } };
    e.currentTarget.setPointerCapture?.(e.pointerId);
    e.stopPropagation();
  }
  function move(e) {
    if (!drag) return;
    const dx = e.clientX - drag.sx;
    const dy = e.clientY - drag.sy;
    box = clampBox(drag.kind === "move" ? { ...drag.b, x: drag.b.x + dx, y: drag.b.y + dy } : { ...drag.b, w: drag.b.w + dx });
  }
  function up() {
    if (drag) remember();
    drag = null;
  }

  let videoEl = $state(null);
  let ready = $state(false);
  $effect(() => {
    const el = videoEl;
    const stream = peek?.stream || null;
    if (!el || !stream || el.srcObject === stream) return;
    ready = false;
    el.srcObject = stream;
  });

  function close() {
    endPeek();
  }

  // Idle: ten minutes untouched asks; another minute ends it. Nobody's upload
  // is spent on a window nobody is looking at.
  let lastTouch = Date.now();
  let asking = $state(false);
  const touch = () => {
    lastTouch = Date.now();
    asking = false;
  };
  const idle = setInterval(() => {
    const t = Date.now() - lastTouch;
    if (t > 11 * 60_000) close();
    else if (t > 10 * 60_000) asking = true;
  }, 5000);

  // The hand-off on Join: once our own call carries the sharer's picture (or
  // after five seconds), the viewer gives way to the stage.
  let handoff = null;
  $effect(() => {
    if (!S.voice || S.voice.channelId !== channelId || handoff) return;
    const sharerPeer = peek?.target;
    const until = Date.now() + 5000;
    handoff = setInterval(() => {
      const got = sharerPeer && (S.videoTiles || []).some((t) => t.peerId === sharerPeer && getVideoStream(t.key));
      if (got || Date.now() > until) {
        clearInterval(handoff);
        endPeek();
      }
    }, 200);
  });

  function join() {
    onJoin?.(channelId);
  }

  // Esc closes; Tab stays inside, like the floating call.
  let rootEl = $state(null);
  function onKey(e) {
    touch();
    if (e.key === "Escape") {
      e.stopPropagation();
      close();
      return;
    }
    if (e.key === "Tab" && rootEl) {
      const f = [...rootEl.querySelectorAll("button:not([disabled])")];
      if (!f.length) return;
      const i = f.indexOf(document.activeElement);
      if (e.shiftKey && i <= 0) {
        e.preventDefault();
        f[f.length - 1].focus();
      } else if (!e.shiftKey && i === f.length - 1) {
        e.preventDefault();
        f[0].focus();
      }
    }
  }

  // Grows out of the card's picture: a shared-element transition, 220 ms; a
  // cross-fade when motion is reduced.
  onMount(() => {
    rootEl?.focus();
    const from = S.peekFrom;
    S.peekFrom = null;
    if (!rootEl) return;
    if (reducedMotion() || !from || !rootEl.animate) {
      rootEl.animate?.([{ opacity: 0 }, { opacity: 1 }], { duration: 160, easing: "ease-out" });
      return;
    }
    const r = rootEl.getBoundingClientRect();
    const s = from.w / r.width;
    rootEl.animate(
      [
        { transformOrigin: "0 0", transform: `translate(${from.x - r.left}px, ${from.y - r.top}px) scale(${s})`, opacity: 0.6 },
        { transformOrigin: "0 0", transform: "none", opacity: 1 },
      ],
      { duration: 220, easing: getComputedStyle(document.documentElement).getPropertyValue("--ease-out").trim() || "ease-out" },
    );
  });
  onDestroy(() => {
    clearInterval(idle);
    clearInterval(handoff);
  });

  const sources = $derived(roomSources(channelId));
  function next() {
    if (sources.length < 2) return;
    const i = Math.max(0, sources.findIndex((s) => s.peerId === peek?.target && s.kind === peek?.kind));
    const s = sources[(i + 1) % sources.length];
    startPeek(channelId, { target: s.peerId, kind: s.kind, tier: "view", mode: "view" });
  }
  $effect(() => {
    if (peek && peek.tier !== "view" && peek.nonce) setPeekTier("view");
  });
</script>

<svelte:window onpointermove={move} onpointerup={up} onpointercancel={up} />

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="peek-viewer"
  bind:this={rootEl}
  role="dialog"
  aria-label={`Watching ${channel?.name || "a voice channel"}`}
  tabindex="-1"
  style:left={`${box.x}px`}
  style:top={`${box.y}px`}
  style:width={`${box.w}px`}
  onkeydown={onKey}
  onpointerdown={touch}
>
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="head" onpointerdown={downHead}>
    <span class="eye"><Icon name="eye" size={14} /></span>
    <span class="title">{channel?.name || ""}</span>
    <span class="watching">Watching</span>
    <span class="no-sound" role="img" aria-label="No sound. Join to hear" use:tooltip={"Join to hear"}>
      <Icon name="deafened" size={14} />
    </span>
    {#if sources.length > 1}
      <button class="icon-btn" aria-label="Next stream" use:tooltip={"Next stream"} onclick={next}><Icon name="chevron" size={14} /></button>
    {/if}
    <button class="icon-btn" aria-label="Stop watching" use:tooltip={"Stop watching (Esc)"} onclick={close}><Icon name="close" size={14} /></button>
  </div>

  <div class="pic" class:dim={!!why || joining} class:ready={ready && (live || why || joining)}>
    <div class="backdrop" aria-hidden="true">
      {#if peek?.fingerprint}
        <Avatar name={nameFor(peek.fingerprint)} image={sharer?.avatar || ""} emoji={sharer?.emoji || ""} color={sharer?.color || ""} size={220} />
      {/if}
    </div>
    <!-- svelte-ignore a11y_media_has_caption -->
    <video
      bind:this={videoEl}
      muted
      autoplay
      playsinline
      disablepictureinpicture
      onloadeddata={() => (ready = true)}
      onplaying={() => (ready = true)}
      aria-label={live ? `Live view of ${nameFor(peek?.fingerprint)}'s ${kindWord}` : why || "Connecting"}
    ></video>
    {#if !live && !why && !joining}
      <span class="progress" aria-hidden="true"></span>
    {/if}
    {#if peek?.fingerprint}
      <span class="who-tag">
        <Avatar name={nameFor(peek.fingerprint)} image={sharer?.avatar || ""} emoji={sharer?.emoji || ""} color={sharer?.color || ""} size={16} />
        {nameFor(peek.fingerprint)} · {kindWord === "camera" ? "Camera" : "Screen"}
      </span>
    {/if}
    {#if asking}
      <div class="ask" role="alertdialog" aria-label="Still watching?">
        <p>Still watching?</p>
        <button class="btn-watch" onclick={touch}>Keep watching</button>
      </div>
    {/if}
  </div>

  <div class="strip" class:warn={!!why}>
    <span class="strip-text" role="status">{stripText}</span>
    <button class="btn-join" onclick={join} disabled={joining}>
      {#if locked}
        <Icon name="door" size={14} /> Knock
      {:else}
        <Icon name="phone" size={14} /> {joining ? "Joining…" : "Join · mic on"}
      {/if}
    </button>
  </div>

  <ul class="faces" aria-label="In the call">
    {#each members.slice(0, 12) as vm (vm.peerId)}
      {@const m = memberByFpr(vm.fingerprint)}
      <li class="face" use:tooltip={nameFor(vm.fingerprint)}>
        <span class="ring" class:speaking={vm.speaking}>
          <Avatar name={nameFor(vm.fingerprint)} image={m?.avatar || ""} emoji={m?.emoji || ""} color={m?.color || ""} size={26} />
        </span>
        {#if vm.deafened}
          <span class="face-mark" aria-label="Deafened"><Icon name="deafened" size={10} /></span>
        {:else if vm.muted}
          <span class="face-mark" aria-label="Muted"><Icon name="micOff" size={10} /></span>
        {/if}
      </li>
    {/each}
    {#if members.length > 12}<li class="more">+{members.length - 12}</li>{/if}
  </ul>
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <span class="resize" aria-hidden="true" onpointerdown={downResize}><Icon name="resize" size={12} /></span>
</div>

<style>
  .peek-viewer {
    position: fixed;
    z-index: var(--z-dock);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-pop);
    overflow: hidden;
    display: flex;
    flex-direction: column;
    outline: none;
  }
  .peek-viewer:focus-visible {
    outline: 2px solid var(--focus-ring, var(--accent));
  }
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-2) var(--sp-2) var(--sp-3);
    cursor: grab;
    user-select: none;
    border-bottom: 1px solid var(--border);
  }
  .head:active {
    cursor: grabbing;
  }
  .eye {
    display: inline-grid;
    place-items: center;
    color: var(--accent-hover, var(--accent));
  }
  .title {
    font-weight: 700;
    font-size: var(--fs-compact);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .watching {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    font-weight: 600;
  }
  .no-sound {
    margin-left: auto;
    display: inline-grid;
    place-items: center;
    color: var(--text-muted);
    padding: var(--sp-1);
  }
  .icon-btn {
    display: inline-grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: var(--radius-md);
    border: none;
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
  }
  .icon-btn:hover {
    background: var(--bg-2);
    color: var(--text);
  }
  .pic {
    position: relative;
    aspect-ratio: 16 / 9;
    background: #000;
    overflow: hidden;
  }
  .backdrop {
    position: absolute;
    inset: -20%;
    display: grid;
    place-items: center;
    filter: blur(36px) saturate(1.3);
    transform: scale(1.6);
    opacity: 0.85;
    transition: opacity var(--dur-standard) ease;
  }
  .pic.ready .backdrop {
    opacity: 0;
  }
  video {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    object-fit: contain;
    opacity: 0;
    transition:
      opacity var(--dur-standard) ease,
      filter var(--dur-calm) ease;
  }
  .pic.ready video {
    opacity: 1;
  }
  .pic.dim video {
    filter: brightness(0.45) saturate(0.6);
  }
  .progress {
    position: absolute;
    left: 0;
    right: 0;
    bottom: 0;
    height: 2px;
    overflow: hidden;
    background: color-mix(in srgb, var(--accent) 18%, transparent);
  }
  .progress::after {
    content: "";
    position: absolute;
    top: 0;
    bottom: 0;
    width: 35%;
    background: var(--accent);
    animation: indeterminate 1.1s ease-in-out infinite;
  }
  @keyframes indeterminate {
    from {
      left: -35%;
    }
    to {
      left: 100%;
    }
  }
  :global(:root[data-motion="reduced"]) .progress::after {
    animation: none;
    left: 0;
    width: 100%;
    opacity: 0.5;
  }
  .who-tag {
    position: absolute;
    left: 10px;
    bottom: 10px;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 3px 8px;
    font-size: var(--fs-tiny);
    font-weight: 600;
    color: #fff;
    background: rgba(0, 0, 0, 0.62);
    border-radius: var(--radius-sm);
  }
  .ask {
    position: absolute;
    inset: 0;
    display: grid;
    place-content: center;
    gap: 10px;
    text-align: center;
    background: rgba(0, 0, 0, 0.6);
    color: #fff;
  }
  .ask p {
    margin: 0;
    font-weight: 700;
  }
  .strip {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: 10px 12px;
    border-top: 1px solid var(--border);
    background: var(--bg-1);
  }
  .strip.warn .strip-text {
    color: var(--warn-text, var(--text));
  }
  .strip-text {
    flex: 1;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .btn-join,
  .btn-watch {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: 34px;
    padding: 0 14px;
    border-radius: var(--radius-md);
    font-weight: 600;
    font-size: var(--fs-compact);
    cursor: pointer;
    flex-shrink: 0;
  }
  .btn-join {
    background: var(--accent);
    color: var(--accent-fg);
    border: 1px solid transparent;
  }
  .btn-join:hover {
    background: var(--accent-hover, var(--accent));
  }
  .btn-join:disabled {
    opacity: 0.7;
    cursor: default;
  }
  .btn-watch {
    background: transparent;
    color: #fff;
    border: 1px solid rgba(255, 255, 255, 0.5);
  }
  .faces {
    list-style: none;
    margin: 0;
    padding: var(--sp-2) var(--sp-3) var(--sp-3);
    display: flex;
    gap: var(--sp-1);
    flex-wrap: wrap;
  }
  .face {
    position: relative;
    line-height: 0;
  }
  .more {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    align-self: center;
  }
  .ring {
    display: inline-grid;
    place-items: center;
    border-radius: 50%;
    border: 2px solid transparent;
  }
  .ring.speaking {
    border-color: var(--speak-pick, var(--ok));
    animation: speak-ring 1.1s ease-in-out infinite;
  }
  :global(:root[data-speak-style="solid"]) .ring.speaking {
    animation: none;
  }
  @keyframes speak-ring {
    0%,
    100% {
      box-shadow: 0 0 0 0 color-mix(in srgb, var(--speak-pick, var(--ok)) 40%, transparent);
    }
    50% {
      box-shadow: 0 0 0 3px color-mix(in srgb, var(--speak-pick, var(--ok)) 22%, transparent);
    }
  }
  :global(:root[data-motion="reduced"]) .ring.speaking {
    animation: none;
  }
  .face-mark {
    position: absolute;
    right: -2px;
    bottom: -2px;
    display: grid;
    place-items: center;
    width: 14px;
    height: 14px;
    border-radius: 50%;
    background: var(--bg-elevated);
    color: var(--danger-text, var(--text-muted));
  }
  .resize {
    position: absolute;
    right: 2px;
    bottom: 2px;
    width: 18px;
    height: 18px;
    display: grid;
    place-items: center;
    color: var(--text-faint);
    cursor: nwse-resize;
  }
</style>
