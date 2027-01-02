<script>
  // An audio file (a song, a podcast clip, a recording someone exported): one
  // compact row with play, the file's name over a seek track, the time and the
  // speed, and a download. Voice messages the composer recorded keep their
  // own player (VoiceMessage.svelte), whose look this shares.
  //
  // Nothing is fetched until play is pressed or the track is touched. The
  // position is painted into a CSS variable and a text node from a
  // requestAnimationFrame loop that runs only while it plays.
  import Icon from "./Icon.svelte";
  import { onDestroy } from "svelte";
  import { api } from "./lib/api.js";
  import { flash } from "./lib/state.svelte.js";
  import { saveBlob } from "./lib/savefile.js";
  import { fmtBytes, midTrunc } from "./lib/attachments.js";
  import { fmtTime, nextSpeed, speedLabel, keyAction, seekFraction, clamp01, SEEK_STEP } from "./lib/mediaplayer.js";
  import { media, mediaReady } from "./lib/mediasupport.svelte.js";
  import MediaOutside from "./MediaOutside.svelte";

  let { channelId, tok } = $props();
  mediaReady();

  let row = $state(null);
  let track = $state(null);
  let timeEl = $state(null);
  let audio = null;
  let audioP = null;
  let url = "";
  let destroyed = false;
  let loading = $state(false);
  let playing = $state(false);
  let started = $state(false);
  let dur = $state(0);
  let rate = $state(1);

  function ensureAudio() {
    if (audio) return Promise.resolve(audio);
    if (audioP) return audioP;
    loading = true;
    audioP = (async () => {
      try {
        if (!(await mediaReady())) {
          if (media.inline !== false) flash("Concord isn't responding — trying to reconnect", "error");
          audioP = null;
          return null;
        }
        const dataUrl = await api.fetchFile(channelId, tok.blobId, tok.keys, tok.mime);
        const blob = await (await fetch(dataUrl)).blob();
        if (destroyed) return null;
        url = URL.createObjectURL(blob);
        const a = new Audio(url);
        a.preload = "auto";
        a.playbackRate = rate;
        a.addEventListener("loadedmetadata", () => {
          if (Number.isFinite(a.duration) && a.duration > 0) dur = a.duration;
          paint();
        });
        a.addEventListener("play", () => {
          playing = true;
          started = true;
          if (!raf) raf = requestAnimationFrame(tick);
        });
        a.addEventListener("pause", () => {
          playing = false;
          paint();
        });
        a.addEventListener("ended", () => {
          playing = false;
          a.currentTime = 0;
          paint();
        });
        audio = a;
        return a;
      } catch (err) {
        flash(err);
        audioP = null;
        return null;
      } finally {
        loading = false;
      }
    })();
    return audioP;
  }

  async function toggle() {
    const a = await ensureAudio();
    if (!a || destroyed) return;
    if (a.paused) a.play().catch(() => {});
    else a.pause();
  }
  function cycleSpeed() {
    rate = nextSpeed(rate);
    if (audio) audio.playbackRate = rate;
  }

  let raf = 0;
  let lastSec = -1;
  const total = () => (audio && Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : dur);
  function paint() {
    if (!audio || !row) return;
    const d = total();
    const t = audio.currentTime;
    row.style.setProperty("--played", d ? clamp01(t / d) : 0);
    const s = Math.floor(t);
    if (s !== lastSec) {
      lastSec = s;
      if (timeEl) timeEl.textContent = fmtTime(t);
      track?.setAttribute("aria-valuenow", String(s));
      track?.setAttribute("aria-valuetext", `${fmtTime(t)} of ${fmtTime(d)}`);
    }
  }
  function tick() {
    paint();
    raf = playing ? requestAnimationFrame(tick) : 0;
  }

  let scrubbing = false;
  function seekAt(x) {
    if (!audio || !track) return;
    const r = track.getBoundingClientRect();
    audio.currentTime = seekFraction(x, r.left, r.width) * (total() || 0);
    paint();
  }
  async function onDown(e) {
    track.setPointerCapture?.(e.pointerId);
    scrubbing = true;
    const a = await ensureAudio();
    if (!a) {
      scrubbing = false;
      return;
    }
    if (!total()) await new Promise((r) => a.addEventListener("loadedmetadata", r, { once: true }));
    if (scrubbing) seekAt(e.clientX);
  }
  function onMove(e) {
    if (scrubbing) seekAt(e.clientX);
  }
  function onUp(e) {
    scrubbing = false;
    track.releasePointerCapture?.(e.pointerId);
  }
  function onKey(e) {
    const a = keyAction(e);
    if (a !== "back" && a !== "forward" && a !== "start" && a !== "end" && !(a === "toggle" && e.target === track)) return;
    e.preventDefault();
    e.stopPropagation();
    if (a === "toggle") return toggle();
    if (!audio) return;
    const d = { back: -SEEK_STEP, forward: SEEK_STEP, start: -Infinity, end: Infinity }[a];
    audio.currentTime = Math.max(0, Math.min(total() || 0, audio.currentTime + d));
    paint();
  }

  let saving = $state(false);
  async function download() {
    if (saving) return;
    saving = true;
    try {
      const blob = url ? await (await fetch(url)).blob() : await (await fetch(await api.fetchFile(channelId, tok.blobId, tok.keys, tok.mime))).blob();
      if (!(await saveBlob(tok.name, blob))) flash("Couldn't save that file");
    } catch (err) {
      flash(err);
    } finally {
      saving = false;
    }
  }

  onDestroy(() => {
    destroyed = true;
    cancelAnimationFrame(raf);
    audio?.pause();
    audio = null;
    if (url) URL.revokeObjectURL(url);
  });
</script>

{#if media.inline === false}
  <MediaOutside {channelId} {tok} />
{:else}
  <div class="ap" class:playing class:started bind:this={row} data-testid="audio-player">
    <button class="ap-play" onclick={toggle} aria-label={playing ? `Pause ${tok.name}` : `Play ${tok.name}`} data-testid="audio-play">
      {#if loading}
        <span class="ap-spin" aria-hidden="true"></span>
      {:else}
        <Icon name={playing ? "pause" : "play"} size={16} />
      {/if}
    </button>
    <div class="ap-mid">
      <span class="ap-name" title={tok.name}><bdi>{midTrunc(tok.name, 40)}</bdi></span>
      <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
      <div
        class="ap-track"
        bind:this={track}
        role="slider"
        tabindex="0"
        aria-label="Seek {tok.name}"
        aria-valuemin="0"
        aria-valuemax={Math.floor(dur)}
        aria-valuenow="0"
        aria-valuetext="0:00"
        onpointerdown={onDown}
        onpointermove={onMove}
        onpointerup={onUp}
        onpointercancel={onUp}
        onkeydown={onKey}
      >
        <span class="ap-rail"><span class="ap-fill"></span></span>
        <span class="ap-knob"></span>
      </div>
    </div>
    <span class="ap-time">
      {#if started}<span bind:this={timeEl}>0:00</span><span class="ap-of">{` / ${fmtTime(dur)}`}</span>{:else}{dur ? fmtTime(dur) : fmtBytes(tok.size)}{/if}
    </span>
    <button class="ap-btn ap-speed" onclick={cycleSpeed} aria-label="Playback speed {speedLabel(rate)}" data-testid="audio-speed">{speedLabel(rate)}</button>
    <button class="ap-btn" onclick={download} aria-label="Download {tok.name}">
      {#if saving}<span class="ap-spin dark" aria-hidden="true"></span>{:else}<Icon name="download" size={16} />{/if}
    </button>
  </div>
{/if}

<style>
  /* VoiceMessage's card: the same surface, border, radius and round accent
     play button, so a voice note and a song sit together as one family. */
  .ap {
    --played: 0;
    display: flex;
    align-items: center;
    gap: 10px;
    margin-top: var(--sp-1);
    width: min(460px, 100%);
    padding: var(--sp-2) var(--sp-2) var(--sp-2) var(--sp-3);
    background: var(--bg-1);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }
  .ap-play {
    flex-shrink: 0;
    width: 34px;
    height: 34px;
    display: grid;
    place-items: center;
    padding: 0;
    border-radius: 50%;
    background: var(--accent);
    color: var(--accent-fg);
    transition:
      transform var(--dur-quick) ease,
      background var(--dur-quick) ease;
  }
  @media (pointer: fine) {
    .ap-play:hover {
      background: var(--accent-hover);
      transform: scale(1.06);
    }
  }
  .ap-play:active {
    transform: scale(0.94);
  }
  .ap-mid {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }
  .ap-name {
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .ap-track {
    position: relative;
    height: 14px;
    display: flex;
    align-items: center;
    cursor: pointer;
    touch-action: none;
    outline: none;
  }
  .ap-rail {
    position: relative;
    flex: 1;
    height: 4px;
    border-radius: 2px;
    overflow: hidden;
    background: color-mix(in srgb, var(--text-faint) 45%, transparent);
  }
  .ap-fill {
    position: absolute;
    inset: 0;
    background: var(--accent);
    transform-origin: left center;
    transform: scaleX(var(--played));
  }
  .ap-knob {
    position: absolute;
    left: calc(var(--played) * 100%);
    top: 50%;
    width: 11px;
    height: 11px;
    margin: -5.5px 0 0 -5.5px;
    border-radius: 50%;
    background: var(--accent);
    box-shadow: 0 0 0 2px var(--bg-1);
    transform: scale(0);
    transition: transform var(--dur-quick) ease;
  }
  .ap.started .ap-knob,
  .ap-track:focus-visible .ap-knob {
    transform: scale(1);
  }
  .ap-track:focus-visible .ap-rail {
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent) 55%, transparent);
  }
  .ap-time {
    flex-shrink: 0;
    font-size: var(--fs-tiny);
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
    white-space: nowrap;
  }
  .ap-of {
    opacity: 0.7;
  }
  .ap-btn {
    flex-shrink: 0;
    min-width: 30px;
    height: 30px;
    display: grid;
    place-items: center;
    padding: 0 6px;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
  }
  @media (pointer: fine) {
    .ap-btn:hover {
      background: var(--bg-3);
      color: var(--text);
    }
  }
  .ap-btn:focus-visible,
  .ap-play:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .ap-speed {
    font-size: var(--fs-tiny);
    font-weight: 700;
    font-variant-numeric: tabular-nums;
  }
  .ap-spin {
    width: 16px;
    height: 16px;
    border: 2px solid rgba(255, 255, 255, 0.4);
    border-top-color: #fff;
    border-radius: 50%;
    animation: ap-rot 0.8s linear infinite;
  }
  .ap-spin.dark {
    border-color: color-mix(in srgb, var(--text-muted) 35%, transparent);
    border-top-color: var(--text-muted);
  }
  @keyframes ap-rot {
    to {
      transform: rotate(360deg);
    }
  }
  /* A phone: finger-sized targets, and the total time goes (elapsed is what
     a glance needs; the total is on the row before it plays). */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .ap-play {
      width: var(--tap-min);
      height: var(--tap-min);
    }
    .ap-btn {
      min-width: 36px;
      height: 36px;
    }
    .ap-track {
      height: 22px;
    }
    .ap-of {
      display: none;
    }
  }
  :global(:root[data-motion="reduced"]) .ap-play,
  :global(:root[data-motion="reduced"]) .ap-knob {
    transition: none;
  }
  :global(:root[data-motion="reduced"]) .ap-play:hover {
    transform: none;
  }
  :global(:root[data-motion="reduced"]) .ap-spin {
    animation: none;
  }
</style>
