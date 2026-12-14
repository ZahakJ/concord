<script>
  // The hover card: a window in the door of a voice room. It shows who is in
  // the room at once, from what the page already knows, and the shared
  // screen or camera as soon as the peek connects (lib/peekroom.js). It is
  // never a join: the watcher sends nothing and hears nothing, and the room
  // sees an eye for as long as it lasts.
  //
  // mode "card" floats beside the channel list; "sheet" is the body of the
  // phone's bottom sheet, full width.
  import { onDestroy, onMount } from "svelte";
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import { S, nameFor, memberByFpr, voiceMembersFor, isCallLocked } from "./lib/state.svelte.js";
  import { roomSources, roomEyes, startPeek, retryPeek, canPeek } from "./lib/peekroom.js";
  import { popoverFocus } from "./lib/popoverfocus.js";
  import { tooltip } from "./lib/tooltip.js";
  import { reducedMotion } from "./lib/motion.js";

  let {
    channelId,
    mode = "card",
    full = false,
    top = 0,
    left = 0,
    focusOnOpen = false,
    onWatch,
    onJoin,
    onClose,
    onPointer,
  } = $props();

  const channel = $derived(S.guilds.flatMap((g) => g.channels || []).find((c) => c.id === channelId));
  const members = $derived(voiceMembersFor(channelId));
  const sources = $derived(roomSources(channelId));
  const peek = $derived(S.peek?.channelId === channelId ? S.peek : null);
  const locked = $derived(isCallLocked(channelId));
  const src = $derived(peek?.target ? sources.find((s) => s.peerId === peek.target && s.kind === peek.kind) : null);
  const sharerFpr = $derived(peek?.fingerprint || sources[0]?.fingerprint || "");
  const sharer = $derived(sharerFpr ? memberByFpr(sharerFpr) : null);
  const others = $derived(roomEyes(channelId).filter((f) => f !== S.identity?.fingerprint).length);
  const hasRTC = typeof RTCPeerConnection === "function";

  // What the card says, from the peek's state and the room's.
  const state = $derived.by(() => {
    if (locked) return "locked";
    if (!hasRTC) return "roster";
    if (!sources.length && !peek?.stream) return "none";
    if (!peek) return "connecting";
    return peek.state === "none" ? "none" : peek.state;
  });
  const showPicture = $derived(state !== "none" && state !== "roster");
  const live = $derived(state === "live" && !!peek?.stream);

  const kindWord = (k) => (k === "camera" ? "Camera" : "Screen");
  const altText = $derived.by(() => {
    const who = nameFor(sharerFpr);
    switch (state) {
      case "live":
        return `Live preview of ${who}'s ${kindWord(peek?.kind).toLowerCase()}`;
      case "ended":
        return "Stream ended";
      case "locked":
        return "Locked";
      case "failed":
        return "Couldn't reach the stream";
      default:
        return "Connecting";
    }
  });
  const message = $derived.by(() => {
    switch (state) {
      case "none":
        return "Nobody is sharing right now";
      case "roster":
        return "Previews need calls, which this window can't make";
      case "locked":
        return "Locked. Knock to join";
      case "full":
        return `${Math.max(others, 4)} people are already watching. Join to see it`;
      case "failed":
        return "Couldn't reach the stream";
      case "ended":
        return "Stream ended";
      case "off":
      case "nothing":
        return "Sharing is for the call only";
      case "busy":
        return "The stream is busy. Try again in a moment";
    }
    return "";
  });
  const canWatch = $derived(state === "connecting" || state === "live");

  // The first three peeks a person ever does say out loud that the room can
  // see them; after that the eye alone, with the sentence as its tooltip.
  const SEEN_KEY = "concord.peek.told";
  let told = 0;
  try {
    told = Number(localStorage.getItem(SEEN_KEY)) || 0;
  } catch {}
  const sayIt = told < 3;
  let counted = false;
  $effect(() => {
    if (live && !counted) {
      counted = true;
      try {
        localStorage.setItem(SEEN_KEY, String(told + 1));
      } catch {}
    }
  });

  // Video: muted, no audio sink, and nothing to play but the one track.
  let videoEl = $state(null);
  let ready = $state(false);
  $effect(() => {
    const el = videoEl;
    const stream = peek?.stream || null;
    if (!el) return;
    if (el.srcObject !== stream) {
      ready = false;
      el.srcObject = stream;
    }
  });
  function onFrame() {
    ready = true;
  }

  // "Stream ended": the card closes itself after two seconds; the viewer stays.
  let endTimer = null;
  $effect(() => {
    clearTimeout(endTimer);
    if (state === "ended" && mode === "card") endTimer = setTimeout(() => onClose?.("ended"), 2000);
  });
  onDestroy(() => clearTimeout(endTimer));

  // A polite live region, once each.
  let announce = $state("");
  let announced = false;
  $effect(() => {
    if (live && !announced) {
      announced = true;
      announce = `Watching ${channel?.name || "the room"}. They can see you're watching.`;
    }
  });

  function choose(s) {
    if (!s || (peek?.target === s.peerId && peek?.kind === s.kind)) return;
    startPeek(channelId, { target: s.peerId, kind: s.kind, tier: peek?.tier || "thumb", mode: peek?.mode || "hover" });
  }
  function step(d) {
    if (sources.length < 2) return;
    const i = Math.max(0, sources.findIndex((s) => s.peerId === peek?.target && s.kind === peek?.kind));
    choose(sources[(i + d + sources.length) % sources.length]);
  }
  function onKey(e) {
    if (e.key === "Escape") {
      e.stopPropagation();
      onClose?.("escape");
    } else if (e.key === "ArrowRight") step(1);
    else if (e.key === "ArrowLeft") step(-1);
  }

  const shown = $derived(members.slice(0, 8));
  const more = $derived(Math.max(0, members.length - 8));
  const speaking = (vm) => vm.speaking;

  let picEl = $state(null);
  function watch() {
    onWatch?.(picEl?.getBoundingClientRect() || null);
  }

  const motion = reducedMotion() ? "reduced" : "full";
  // On a phone the connection starts once the sheet has finished opening, and
  // on a metered connection only when asked.
  const metered =
    typeof navigator !== "undefined" &&
    (!!navigator.connection?.saveData || navigator.connection?.type === "cellular");
  // svelte-ignore state_referenced_locally
  let paused = $state(mode === "sheet" && metered);
  function preview() {
    paused = false;
    if (canPeek(channelId) && sources.length) startPeek(channelId, { mode: "sheet" });
  }
  let openTimer = null;
  onMount(() => {
    if (mode === "sheet" && !paused && !peek) openTimer = setTimeout(preview, 260);
  });
  onDestroy(() => clearTimeout(openTimer));
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="peek-card"
  class:sheet={mode === "sheet"}
  class:full
  data-motion={motion}
  role="dialog"
  tabindex="-1"
  aria-label={`Preview of ${channel?.name || "voice channel"}`}
  style:top={mode === "card" ? `${top}px` : null}
  style:left={mode === "card" ? `${left}px` : null}
  use:popoverFocus={focusOnOpen}
  onkeydown={onKey}
  onpointermove={(e) => onPointer?.(e)}
  onpointerenter={(e) => onPointer?.(e)}
>
  {#if showPicture}
    <div class="pic" class:live={ready && live} class:dim={state === "ended" || state === "locked"} bind:this={picEl}>
      <div class="backdrop" aria-hidden="true">
        {#if sharerFpr}
          <Avatar
            name={nameFor(sharerFpr)}
            image={sharer?.avatar || ""}
            emoji={sharer?.emoji || ""}
            color={sharer?.color || ""}
            size={180}
          />
        {/if}
      </div>
      <!-- svelte-ignore a11y_media_has_caption -->
      <video
        bind:this={videoEl}
        class:ready
        muted
        autoplay
        playsinline
        disablepictureinpicture
        onloadeddata={onFrame}
        onplaying={onFrame}
        aria-hidden="true"
      ></video>
      <button
        class="pic-hit"
        aria-label={canWatch ? `${altText}. Open in a window` : altText}
        disabled={!canWatch}
        onclick={watch}
      ></button>
      {#if paused}
        <button class="tap-preview" onclick={preview}><Icon name="play" size={14} /> Tap to preview</button>
      {:else if state === "connecting"}
        <span class="progress" aria-hidden="true"></span>
      {/if}
      {#if state === "locked"}
        <span class="center-glyph" aria-hidden="true"><Icon name="lock" size={22} /></span>
      {/if}
      {#if live || state === "connecting"}
        <span class="eye-tag" class:short={!sayIt} use:tooltip={sayIt ? "" : "They can see you're watching"}>
          <Icon name="eye" size={12} />{#if sayIt}<span>They can see you're watching</span>{/if}
        </span>
      {/if}
      {#if sharerFpr && state !== "locked"}
        <span class="who-tag">
          <Avatar
            name={nameFor(sharerFpr)}
            image={sharer?.avatar || ""}
            emoji={sharer?.emoji || ""}
            color={sharer?.color || ""}
            size={16}
          />
          <span class="who-name">{nameFor(sharerFpr)}</span>
          <span class="who-kind">· {kindWord(peek?.kind || sources[0]?.kind)}</span>
        </span>
      {/if}
      {#if others > 0 && live}
        <span class="count-tag">{others} watching</span>
      {/if}
      {#if message && state !== "connecting"}
        <span class="pic-msg" role="status">{message}</span>
      {/if}
    </div>
    {#if sources.length > 1}
      <div class="dots" role="group" aria-label="Streams in this room">
        {#each sources as s, i (s.peerId + s.kind)}
          <button
            class="dot"
            class:on={peek?.target === s.peerId && peek?.kind === s.kind}
            aria-label={`${nameFor(s.fingerprint)}'s ${kindWord(s.kind).toLowerCase()}`}
            aria-pressed={peek?.target === s.peerId && peek?.kind === s.kind}
            onclick={() => choose(s)}
            data-i={i}
          ></button>
        {/each}
      </div>
    {/if}
  {/if}

  <div class="body">
    <div class="room-line">
      <Icon name="speaker" size={13} />
      <span class="room-name">{channel?.name || ""}</span>
      <span class="room-count">{members.length} in call</span>
    </div>
    {#if !showPicture && message}
      <p class="quiet-msg" role="status">{message}</p>
    {/if}
    <ul class="faces" aria-label="In the call">
      {#each shown as vm (vm.peerId)}
        {@const m = memberByFpr(vm.fingerprint)}
        <li class="face" use:tooltip={nameFor(vm.fingerprint)}>
          <span class="ring" class:speaking={speaking(vm)}>
            <Avatar name={nameFor(vm.fingerprint)} image={m?.avatar || ""} emoji={m?.emoji || ""} color={m?.color || ""} size={28} />
          </span>
          {#if vm.deafened}
            <span class="face-mark" aria-label="Deafened"><Icon name="deafened" size={10} /></span>
          {:else if vm.muted}
            <span class="face-mark" aria-label="Muted"><Icon name="micOff" size={10} /></span>
          {/if}
          <span class="sr">{nameFor(vm.fingerprint)}{vm.speaking ? ", speaking" : ""}</span>
        </li>
      {/each}
      {#if more}
        <li class="face more">+{more}</li>
      {/if}
    </ul>

    <div class="actions">
      {#if canWatch && mode !== "sheet"}
        <button class="btn-watch" onclick={watch}><Icon name="eye" size={14} /> Watch</button>
      {:else if canWatch}
        <button class="btn-watch wide" onclick={watch}><Icon name="eye" size={15} /> Watch</button>
      {/if}
      {#if state === "failed"}
        <button class="btn-watch" onclick={() => retryPeek()}>Try again</button>
      {/if}
      <button class="btn-join" class:wide={mode === "sheet"} onclick={() => onJoin?.(channelId)}>
        {#if locked}
          <Icon name="door" size={14} /> Knock
        {:else}
          <Icon name="phone" size={14} /> Join · mic on
        {/if}
      </button>
    </div>
    {#if showPicture && state !== "locked"}
      <p class="fine">Watching doesn't join the call. You can't hear or be heard.</p>
    {/if}
  </div>
  <span class="sr" aria-live="polite">{announce}</span>
</div>

<style>
  .peek-card {
    position: fixed;
    z-index: var(--z-layer);
    width: 320px;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-pop);
    overflow: hidden;
    animation: card-in 140ms var(--ease-out) both;
  }
  .peek-card[data-motion="reduced"] {
    animation-name: card-fade;
  }
  @keyframes card-in {
    from {
      opacity: 0;
      translate: -6px 0;
    }
  }
  @keyframes card-fade {
    from {
      opacity: 0;
    }
  }
  .peek-card.sheet {
    position: static;
    width: 100%;
    border: none;
    border-radius: 0;
    box-shadow: none;
    background: transparent;
    animation: none;
  }
  .tap-preview {
    position: absolute;
    left: 50%;
    top: 50%;
    translate: -50% -50%;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: var(--tap-min, 44px);
    padding: 0 16px;
    border-radius: 999px;
    border: 1px solid rgba(255, 255, 255, 0.5);
    background: rgba(0, 0, 0, 0.62);
    color: #fff;
    font-weight: 600;
  }
  /* Watch on a phone, turned sideways: the picture fills the screen. */
  @media (orientation: landscape) {
    .peek-card.sheet.full .pic {
      position: fixed;
      inset: 0;
      z-index: calc(var(--z-layer) + 400);
      aspect-ratio: auto;
      border-radius: 0;
    }
  }
  .pic {
    position: relative;
    aspect-ratio: 16 / 9;
    background: #000;
    overflow: hidden;
    border-radius: calc(var(--radius-lg) - 1px) calc(var(--radius-lg) - 1px) 0 0;
  }
  .sheet .pic {
    border-radius: var(--radius-lg);
  }
  .backdrop {
    position: absolute;
    inset: -20%;
    display: grid;
    place-items: center;
    filter: blur(28px) saturate(1.3);
    opacity: 0.85;
    transform: scale(1.6);
    transition: opacity var(--dur-standard) ease;
  }
  .pic.live .backdrop {
    opacity: 0;
  }
  video {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    object-fit: contain;
    opacity: 0;
    scale: 1.02;
    transition:
      opacity var(--dur-standard) ease,
      scale var(--dur-standard) var(--ease-out),
      filter var(--dur-calm) ease;
  }
  .pic.live video {
    opacity: 1;
    scale: 1;
  }
  [data-motion="reduced"] video,
  [data-motion="reduced"] .backdrop {
    transition: none;
    scale: 1;
  }
  .pic.dim video {
    filter: brightness(0.45) saturate(0.6);
    opacity: 1;
  }
  .pic-hit {
    position: absolute;
    inset: 0;
    background: transparent;
    border: none;
    padding: 0;
    cursor: zoom-in;
  }
  .pic-hit:disabled {
    cursor: default;
  }
  .pic-hit:focus-visible {
    outline: 2px solid var(--focus-ring, var(--accent));
    outline-offset: -3px;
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
    animation: indeterminate 1.1s var(--ease-calm) infinite;
  }
  @keyframes indeterminate {
    from {
      left: -35%;
    }
    to {
      left: 100%;
    }
  }
  [data-motion="reduced"] .progress::after {
    animation: none;
    left: 0;
    width: 100%;
    opacity: 0.5;
  }
  .center-glyph {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    color: #fff;
    pointer-events: none;
  }
  /* Everything written on the picture sits on its own scrim. */
  .eye-tag,
  .who-tag,
  .count-tag,
  .pic-msg {
    position: absolute;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    font-size: var(--fs-tiny);
    font-weight: 600;
    color: #fff;
    background: rgba(0, 0, 0, 0.62);
    border-radius: var(--radius-sm);
    pointer-events: none;
    max-width: calc(100% - 16px);
  }
  .eye-tag {
    top: 8px;
    right: 8px;
    pointer-events: auto;
  }
  .eye-tag.short {
    padding: var(--sp-1);
  }
  .who-tag {
    left: 8px;
    bottom: 8px;
    max-width: 62%;
  }
  .who-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .who-kind {
    opacity: 0.8;
    font-weight: 500;
    flex-shrink: 0;
  }
  .count-tag {
    right: 8px;
    bottom: 8px;
  }
  .pic-msg {
    left: 50%;
    top: 50%;
    translate: -50% -50%;
    text-align: center;
    white-space: normal;
    padding: 6px 12px;
    font-size: var(--fs-small);
  }
  .center-glyph + .pic-msg,
  .pic:has(.center-glyph) .pic-msg {
    top: 68%;
  }
  .dots {
    display: flex;
    justify-content: center;
    gap: 6px;
    padding: var(--sp-2) 0 0;
  }
  .dot {
    width: 7px;
    height: 7px;
    padding: 0;
    border-radius: 50%;
    border: none;
    background: var(--text-faint);
    color: var(--bg-elevated);
    opacity: 0.5;
    cursor: pointer;
    position: relative;
  }
  .dot::after {
    content: "";
    position: absolute;
    inset: -8px;
  }
  .dot.on {
    background: var(--accent);
    color: var(--accent-fg);
    opacity: 1;
  }
  .body {
    padding: 10px 12px 12px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }
  .sheet .body {
    padding: var(--sp-3) 0 0;
  }
  .room-line {
    display: flex;
    align-items: center;
    gap: 6px;
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  /* The sheet's own title already names the room. */
  .sheet .room-name,
  .sheet .room-line > :global(svg) {
    display: none;
  }
  .room-name {
    color: var(--text);
    font-weight: 700;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .room-count {
    margin-left: auto;
    font-size: var(--fs-tiny);
    flex-shrink: 0;
  }
  .quiet-msg {
    margin: 0;
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  .faces {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    gap: var(--sp-1);
    flex-wrap: wrap;
  }
  .face {
    position: relative;
    line-height: 0;
  }
  .face.more {
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    border-radius: 50%;
    background: var(--bg-2);
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    font-weight: 700;
    line-height: 1;
  }
  /* The same ring and the same reduced-motion fallback as the sidebar's. */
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
  .actions {
    display: flex;
    gap: var(--sp-2);
  }
  .sheet .actions {
    flex-direction: column;
  }
  .actions button {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    min-height: 34px;
    padding: 0 14px;
    border-radius: var(--radius-md);
    font-weight: 600;
    font-size: var(--fs-compact);
    cursor: pointer;
  }
  .actions button.wide {
    width: 100%;
    min-height: var(--tap-min, 44px);
  }
  .btn-watch {
    background: transparent;
    color: var(--text);
    border: 1px solid var(--border);
  }
  .btn-watch:hover {
    background: var(--bg-2);
  }
  /* The join colour the channel list uses: the only primary control here. */
  .btn-join {
    margin-left: auto;
    background: var(--accent);
    color: var(--accent-fg);
    border: 1px solid transparent;
  }
  .sheet .btn-join {
    margin-left: 0;
  }
  .btn-join:hover {
    background: var(--accent-hover, var(--accent));
  }
  .actions button:focus-visible {
    outline: 2px solid var(--focus-ring, var(--accent));
    outline-offset: 2px;
  }
  .fine {
    margin: 0;
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    line-height: 1.35;
  }
  .sr {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
</style>
