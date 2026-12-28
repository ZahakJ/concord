<script>
  // An inline video attachment, in Concord's own player.
  //
  // The browser's controls look like the browser, not like the app, and they
  // differ on every engine Concord ships in. This draws its own: a poster, a
  // big play button, and once playing a bar with the seek track (played and
  // buffered), time, volume, speed, picture-in-picture and full screen, which
  // fades while the video plays and the pointer rests. Space or k plays and
  // pauses, the arrows seek and change the volume, m mutes, f goes full
  // screen; every control has a label and the seek track is a slider.
  //
  // Cheap by construction: playback position is painted straight into a CSS
  // variable and a text node from a requestAnimationFrame loop that runs only
  // while the video plays. No Svelte state changes per frame.
  //
  // Fetching: a video that came with a poster (internal/app/poster.go) shows
  // the poster and its length and fetches nothing until it is played. One
  // without a poster is fetched when it scrolls into view, as before, and
  // shows its own first frame.
  import { onMount, onDestroy } from "svelte";
  import { api } from "./lib/api.js";
  import { S, memberByFpr, nameFor } from "./lib/state.svelte.js";
  import { fmtBytes, unavailableNote, worthRetrying, loadAttachment } from "./lib/attachments.js";
  import { noteDuration } from "./lib/gallery.js";
  import { media, mediaReady } from "./lib/mediasupport.svelte.js";
  import { fmtTime, nextSpeed, speedLabel, keyAction, bufferedEnd, seekFraction, clamp01, SEEK_STEP, VOLUME_STEP, IDLE_MS } from "./lib/mediaplayer.js";
  import MediaOutside from "./MediaOutside.svelte";
  import { syncLayer } from "./lib/navstack.svelte.js";

  // `sender` is the fingerprint of whoever posted the clip — see
  // Attachment.svelte for why a failed fetch has to be able to name them.
  let { channelId, tok, sender = "" } = $props();
  mediaReady(); // asked once per page; the player or the card follows the answer

  let wrap = $state(null);
  let video = $state(null);
  let seekEl = $state(null);
  let volEl = $state(null);
  let timeEl = $state(null);
  let hoverEl = $state(null);

  let src = $state(""); // object URL of the decrypted clip, once loaded
  let posterSrc = $state("");
  let loading = $state(false);
  let waiting = $state(false); // stalled for data mid-play
  let failed = $state(false);
  let errMsg = $state("");
  let started = $state(false); // played at least once
  let playing = $state(false);
  let muted = $state(false);
  let volume = $state(1);
  let rate = $state(1);
  let fs = $state(false);
  let pip = $state(false);
  let idle = $state(false);
  let wantPlay = false; // pressed play before the clip was here

  const poster = $derived(tok.poster || null);
  let realRatio = $state(0);
  const ratio = $derived(
    realRatio || (poster?.w && poster?.h ? poster.w / poster.h : tok.w && tok.h ? tok.w / tok.h : 16 / 9),
  );
  // Known before anything is fetched when the sender measured it.
  let duration = $state(tok.poster?.durMs ? tok.poster.durMs / 1000 : 0);
  if (duration) noteDuration(tok.blobId, duration);

  const canPip = typeof document !== "undefined" && !!document.pictureInPictureEnabled;

  // ---- fetching ----

  async function loadPoster() {
    if (!poster || posterSrc) return;
    try {
      posterSrc = await loadAttachment(channelId, poster);
    } catch {
      // No poster to be had: the frame stays dark until the clip is played,
      // and the clip itself is not fetched behind the reader's back.
    }
  }

  async function load() {
    if (loading || src) return;
    loading = true;
    failed = false;
    try {
      // No element may get a source before the engine is known to survive it
      // (lib/mediasupport.svelte.js); when it would not, the card replaces the
      // frame and nothing is fetched.
      if (!(await mediaReady())) {
        if (media.inline === false) return;
        throw new Error("Concord isn't responding — trying to reconnect");
      }
      const dataUrl = await api.fetchFile(channelId, tok.blobId, tok.keys, tok.mime);
      // An object URL rather than the data URL: seeking a multi-megabyte
      // base64 string re-parses it, and the string is a third larger.
      const blob = await (await fetch(dataUrl)).blob();
      if (destroyed) return;
      src = URL.createObjectURL(blob);
    } catch (err) {
      errMsg = String(err?.message || err);
      failed = true;
      wantPlay = false;
      // Deliberately no toast: the frame itself now carries the reason, and a
      // channel of clips whose only holder went offline would otherwise stack
      // up one error toast per clip for something nobody asked to do.
    } finally {
      loading = false;
    }
  }

  // ---- playback ----

  async function play() {
    if (!src) {
      wantPlay = true;
      await load();
      return; // onCanPlay starts it
    }
    video?.play().catch(() => {});
  }
  function toggle() {
    if (!video || video.paused) play();
    else video.pause();
  }
  const total = () => (video && Number.isFinite(video.duration) && video.duration > 0 ? video.duration : duration);
  function seekBy(d) {
    if (!video) return;
    video.currentTime = Math.max(0, Math.min(total() || 0, video.currentTime + d));
    paint();
    poke();
  }
  function setVolume(v) {
    if (!video) return;
    video.volume = clamp01(v);
    video.muted = video.volume === 0;
    poke();
  }
  function toggleMute() {
    if (!video) return;
    if (video.muted && video.volume === 0) video.volume = 0.5;
    video.muted = !video.muted;
    poke();
  }
  function cycleSpeed() {
    rate = nextSpeed(rate);
    if (video) video.playbackRate = rate;
    poke();
  }
  async function toggleFullscreen() {
    try {
      // fs follows the request's own promise as well as fullscreenchange,
      // which a webview may deliver late: the Back layer below must be in
      // place the moment the picture is full screen.
      if (document.fullscreenElement) {
        await document.exitFullscreen();
        onFsChange();
      } else if (wrap?.requestFullscreen) {
        await wrap.requestFullscreen();
        onFsChange();
      }
      // iOS: only the video itself can go full screen, in the system player.
      else video?.webkitEnterFullscreen?.();
    } catch {
      /* refused (no user gesture, or not allowed in this frame) */
    }
    poke();
  }
  async function togglePip() {
    try {
      if (document.pictureInPictureElement) await document.exitPictureInPicture();
      else await video?.requestPictureInPicture();
    } catch {
      /* refused */
    }
  }

  // ---- painting (no per-frame Svelte state) ----

  let raf = 0;
  let lastSec = -1;
  function paint() {
    if (!video || !wrap) return;
    const d = total();
    const t = video.currentTime;
    wrap.style.setProperty("--played", d ? clamp01(t / d) : 0);
    const sec = Math.floor(t);
    if (sec !== lastSec) {
      lastSec = sec;
      if (timeEl) timeEl.textContent = fmtTime(t);
      seekEl?.setAttribute("aria-valuenow", String(sec));
      seekEl?.setAttribute("aria-valuetext", `${fmtTime(t)} of ${fmtTime(d)}`);
    }
  }
  function paintBuffered() {
    if (!video || !wrap) return;
    const d = total();
    wrap.style.setProperty("--buffered", d ? clamp01(bufferedEnd(video.buffered, video.currentTime) / d) : 0);
  }
  function tick() {
    paint();
    raf = playing ? requestAnimationFrame(tick) : 0;
  }

  // ---- element events ----

  function onMeta() {
    const v = video;
    if (v.videoWidth && v.videoHeight) realRatio = v.videoWidth / v.videoHeight;
    if (Number.isFinite(v.duration) && v.duration > 0) {
      duration = v.duration;
      // The gallery's video tile shows the clip's length once it is known here.
      noteDuration(tok.blobId, v.duration);
    }
    v.playbackRate = rate;
    paint();
    paintBuffered();
  }
  function onCanPlay() {
    waiting = false;
    if (wantPlay) {
      wantPlay = false;
      video.play().catch(() => {});
    }
  }
  function onPlay() {
    playing = true;
    started = true;
    if (!raf) raf = requestAnimationFrame(tick);
    poke();
  }
  function onPause() {
    playing = false;
    idle = false;
    paint();
  }
  function onEnded() {
    playing = false;
    idle = false;
  }
  function onVolume() {
    muted = video.muted || video.volume === 0;
    volume = video.volume;
  }

  // ---- idle fade ----

  let idleTimer = 0;
  // poke: something happened; show the controls and start the idle clock.
  function poke() {
    idle = false;
    clearTimeout(idleTimer);
    idleTimer = setTimeout(() => {
      // A control the keyboard is on keeps the bar up; one a click left
      // focused does not.
      if (playing && !scrubbing && !wrap?.querySelector(".vp-bar :focus-visible, .vp-bar:hover")) idle = true;
    }, IDLE_MS);
  }

  // ---- seek and volume tracks ----

  let scrubbing = false;
  let wasPlaying = false;
  function seekAt(clientX) {
    if (!video || !seekEl) return;
    const r = seekEl.getBoundingClientRect();
    video.currentTime = seekFraction(clientX, r.left, r.width) * (total() || 0);
    paint();
  }
  function onSeekDown(e) {
    if (!video) return;
    seekEl.setPointerCapture?.(e.pointerId);
    scrubbing = true;
    wasPlaying = !video.paused;
    video.pause();
    seekAt(e.clientX);
  }
  function onSeekMove(e) {
    const r = seekEl.getBoundingClientRect();
    const f = seekFraction(e.clientX, r.left, r.width);
    wrap.style.setProperty("--hover", f);
    if (hoverEl) hoverEl.textContent = fmtTime(f * (total() || 0));
    if (scrubbing) seekAt(e.clientX);
  }
  function onSeekUp(e) {
    if (!scrubbing) return;
    scrubbing = false;
    seekEl.releasePointerCapture?.(e.pointerId);
    if (wasPlaying) video.play().catch(() => {});
    poke();
  }
  let volDrag = false;
  function volAt(clientX) {
    const r = volEl.getBoundingClientRect();
    setVolume(seekFraction(clientX, r.left, r.width));
  }
  function onVolDown(e) {
    volEl.setPointerCapture?.(e.pointerId);
    volDrag = true;
    volAt(e.clientX);
  }
  function onVolMove(e) {
    if (volDrag) volAt(e.clientX);
  }
  function onVolUp(e) {
    volDrag = false;
    volEl.releasePointerCapture?.(e.pointerId);
  }

  // ---- keyboard ----

  function onKey(e) {
    let a = keyAction(e);
    if (!a) return;
    const onButton = e.target instanceof HTMLButtonElement;
    // A focused button answers Space itself; doing it here too would press twice.
    if (onButton && a === "toggle" && e.key !== "k" && e.key !== "K") return;
    if (e.target === volEl) {
      if (a === "forward") a = "louder";
      if (a === "back") a = "quieter";
    }
    e.preventDefault();
    e.stopPropagation(); // the app's type-to-focus must not take "m" or "f"
    if (a === "toggle") toggle();
    else if (!video) {
      if (a === "fullscreen") toggleFullscreen();
      return;
    } else if (a === "back") seekBy(-SEEK_STEP);
    else if (a === "forward") seekBy(SEEK_STEP);
    else if (a === "start") seekBy(-Infinity);
    else if (a === "end") seekBy(Infinity);
    else if (a === "louder") setVolume((video.muted ? 0 : video.volume) + VOLUME_STEP);
    else if (a === "quieter") setVolume(video.volume - VOLUME_STEP);
    else if (a === "mute") toggleMute();
    else if (a === "fullscreen") toggleFullscreen();
  }

  // A tap on a playing video's picture shows the controls on touch, where
  // there is no hover; a click pauses on a mouse.
  //
  // Any touch resets the idle clock as it lands (onDownCapture), so a finger
  // on a control as the bar starts to fade still reaches the control; whether
  // the bar was showing is read from that moment, not after the reset.
  let downIdle = false;
  function onDownCapture() {
    downIdle = idle;
    poke();
  }
  function onSurface(e) {
    if (e.pointerType === "touch" && downIdle) {
      poke();
      return;
    }
    toggle();
  }

  // Built here rather than in the markup: Svelte trims the whitespace around a
  // block boundary, so an inline `{#if}` around the separator glued the size to
  // the name ("clip.mp4· 11 KB").
  const label = $derived(tok.size ? `${tok.name} · ${fmtBytes(tok.size)}` : tok.name);

  const senderRow = $derived(sender ? memberByFpr(sender) : undefined);
  const note = $derived(
    unavailableNote(errMsg, {
      name: senderRow ? nameFor(sender) : "",
      self: !!sender && sender === S.identity?.fingerprint,
    }),
  );

  // Same roster-driven retry as an image: the clip was never broken, only
  // unreachable, so somebody becoming reachable is the event that fixes it.
  let seenOnline = null;
  let lastTry = 0;
  $effect(() => {
    const now = new Set(
      (S.members || []).filter((m) => m.online).map((m) => m.fingerprint),
    );
    const prev = seenOnline;
    seenOnline = now;
    if (!failed || loading) return;
    if (!worthRetrying(prev, now, Date.now() - lastTry)) return;
    lastTry = Date.now();
    load();
  });

  function onFsChange() {
    fs = !!document.fullscreenElement && document.fullscreenElement === wrap;
  }
  // Full screen is a layer: Back leaves it first. Without this, Back on a
  // phone walked out of the conversation and left the picture full screen
  // inside the pane it had just made inert, over everything, taking no taps,
  // until the app was killed (video-exit-clickable spec).
  syncLayer("video-fullscreen", () => fs, () => document.exitFullscreen?.().catch(() => {}));
  function onPipChange() {
    pip = !!document.pictureInPictureElement && document.pictureInPictureElement === video;
  }

  let destroyed = false;
  onMount(() => {
    document.addEventListener("fullscreenchange", onFsChange);
    if (!("IntersectionObserver" in window)) {
      if (poster) loadPoster();
      else load(); // no observer support → just load it
      return () => document.removeEventListener("fullscreenchange", onFsChange);
    }
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          io.disconnect();
          // A poster stands in until the clip is played; without one, the
          // clip's own first frame is the poster.
          if (poster) loadPoster();
          else load();
        }
      },
      { rootMargin: "200px" }, // start a touch before it's fully on screen
    );
    if (wrap) io.observe(wrap);
    return () => {
      io.disconnect();
      document.removeEventListener("fullscreenchange", onFsChange);
    };
  });
  onDestroy(() => {
    destroyed = true;
    if (wrap && document.fullscreenElement === wrap) document.exitFullscreen?.().catch(() => {});
    cancelAnimationFrame(raf);
    clearTimeout(idleTimer);
    video?.pause();
    if (src) URL.revokeObjectURL(src);
  });
</script>

{#snippet glyph(name)}
  <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" class="vp-ico">
    {#if name === "play"}
      <path d="M8 5.5v13a1 1 0 0 0 1.5.86l10.4-6.5a1 1 0 0 0 0-1.72L9.5 4.64A1 1 0 0 0 8 5.5Z" fill="currentColor" />
    {:else if name === "pause"}
      <rect x="6.5" y="5" width="4" height="14" rx="1.2" fill="currentColor" /><rect x="13.5" y="5" width="4" height="14" rx="1.2" fill="currentColor" />
    {:else if name === "vol"}
      <path d="M4 9.5h3l4.3-3.6a.6.6 0 0 1 1 .46v11.28a.6.6 0 0 1-1 .46L7 14.5H4a1 1 0 0 1-1-1v-3a1 1 0 0 1 1-1Z" fill="currentColor" />
      <path d="M15.5 8.8a4.5 4.5 0 0 1 0 6.4M18 6.4a8 8 0 0 1 0 11.2" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
    {:else if name === "vol-low"}
      <path d="M4 9.5h3l4.3-3.6a.6.6 0 0 1 1 .46v11.28a.6.6 0 0 1-1 .46L7 14.5H4a1 1 0 0 1-1-1v-3a1 1 0 0 1 1-1Z" fill="currentColor" />
      <path d="M15.5 8.8a4.5 4.5 0 0 1 0 6.4" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
    {:else if name === "muted"}
      <path d="M4 9.5h3l4.3-3.6a.6.6 0 0 1 1 .46v11.28a.6.6 0 0 1-1 .46L7 14.5H4a1 1 0 0 1-1-1v-3a1 1 0 0 1 1-1Z" fill="currentColor" />
      <path d="m16 9.5 5 5m0-5-5 5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
    {:else if name === "fs"}
      <path d="M4 9V5.5A1.5 1.5 0 0 1 5.5 4H9M15 4h3.5A1.5 1.5 0 0 1 20 5.5V9M20 15v3.5a1.5 1.5 0 0 1-1.5 1.5H15M9 20H5.5A1.5 1.5 0 0 1 4 18.5V15" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" />
    {:else if name === "fs-exit"}
      <path d="M9 4v3.5A1.5 1.5 0 0 1 7.5 9H4M20 9h-3.5A1.5 1.5 0 0 1 15 7.5V4M15 20v-3.5a1.5 1.5 0 0 1 1.5-1.5H20M4 15h3.5A1.5 1.5 0 0 1 9 16.5V20" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" />
    {:else if name === "pip"}
      <rect x="3" y="5" width="18" height="14" rx="2" fill="none" stroke="currentColor" stroke-width="1.8" />
      <rect x="12" y="11.5" width="6.5" height="5" rx="1" fill="currentColor" />
    {/if}
  </svg>
{/snippet}

{#if media.inline === false}
  <MediaOutside {channelId} {tok} {sender} />
{:else}
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div
    class="vp"
    class:playing
    class:started
    class:idle
    class:fs
    bind:this={wrap}
    style:--r={ratio}
    tabindex="0"
    role="group"
    aria-label="Video: {tok.name}"
    data-testid="video-player"
    onkeydown={onKey}
    onpointermove={poke}
    onpointerdowncapture={onDownCapture}
    onpointerleave={(e) => e.pointerType === "mouse" && playing && (idle = true)}
    onfocusin={poke}
  >
    {#if src}
      <!-- svelte-ignore a11y_media_has_caption -->
      <!-- playsinline: without it iOS/WKWebView yanks the clip into the system
           fullscreen player the instant it starts, throwing the reader out of
           the conversation for a two-second video — and defeating the point
           of an embedded frame. -->
      <video
        class="vp-video"
        bind:this={video}
        playsinline
        webkit-playsinline
        preload="metadata"
        poster={posterSrc || undefined}
        {src}
        onloadedmetadata={onMeta}
        oncanplay={onCanPlay}
        onplay={onPlay}
        onpause={onPause}
        onended={onEnded}
        onvolumechange={onVolume}
        onprogress={paintBuffered}
        onseeked={paintBuffered}
        onwaiting={() => (waiting = true)}
        onplaying={() => (waiting = false)}
        onenterpictureinpicture={onPipChange}
        onleavepictureinpicture={onPipChange}
        onpointerup={onSurface}
        ondblclick={toggleFullscreen}
      ></video>
    {:else if posterSrc}
      <img class="vp-poster" src={posterSrc} alt="" draggable="false" />
    {/if}

    {#if failed}
      <div class="vp-gone">
        <!-- Name the clip and its size: the token carries both, and a reader
             staring at a black rectangle should at least know what it is. -->
        <span class="vp-name">{label}</span>
        <span class="vp-note">{note}</span>
        <button class="vp-retry" onclick={load}>Retry</button>
      </div>
    {:else if !playing || loading || waiting}
      <button
        class="vp-big"
        class:busy={loading || waiting}
        onclick={toggle}
        aria-label={loading || waiting ? "Loading video" : started ? "Play" : `Play ${tok.name}`}
        data-testid="video-play"
      >
        {#if loading || waiting}
          <span class="vp-spin" aria-hidden="true"></span>
        {:else}
          {@render glyph("play")}
        {/if}
      </button>
    {/if}

    {#if !started && !failed}
      <span class="vp-chip" aria-hidden="true">
        {#if duration}{fmtTime(duration)}{:else}Video{/if}{#if tok.size}<span class="vp-dot"></span>{fmtBytes(tok.size)}{/if}
      </span>
    {/if}

    {#if started && !failed}
      <div class="vp-bar">
        <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
        <div
          class="vp-seek"
          bind:this={seekEl}
          role="slider"
          tabindex="0"
          aria-label="Seek"
          aria-valuemin="0"
          aria-valuemax={Math.floor(duration || 0)}
          aria-valuenow="0"
          aria-valuetext="0:00"
          onpointerdown={onSeekDown}
          onpointermove={onSeekMove}
          onpointerup={onSeekUp}
          onpointercancel={onSeekUp}
        >
          <span class="vp-track">
            <span class="vp-buf"></span>
            <span class="vp-fill"></span>
          </span>
          <span class="vp-knob"></span>
          <span class="vp-tip" bind:this={hoverEl} aria-hidden="true"></span>
        </div>
        <div class="vp-row">
          <button class="vp-btn" onclick={toggle} aria-label={playing ? "Pause (k)" : "Play (k)"} data-testid="video-toggle">
            {@render glyph(playing ? "pause" : "play")}
          </button>
          <div class="vp-vol">
            <button class="vp-btn" onclick={toggleMute} aria-label={muted ? "Unmute (m)" : "Mute (m)"} aria-pressed={muted}>
              {@render glyph(muted ? "muted" : volume < 0.5 ? "vol-low" : "vol")}
            </button>
            <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
            <div
              class="vp-volume"
              bind:this={volEl}
              style:--v={muted ? 0 : volume}
              role="slider"
              tabindex="0"
              aria-label="Volume"
              aria-valuemin="0"
              aria-valuemax="100"
              aria-valuenow={Math.round((muted ? 0 : volume) * 100)}
              onpointerdown={onVolDown}
              onpointermove={onVolMove}
              onpointerup={onVolUp}
              onpointercancel={onVolUp}
            >
              <span class="vp-vtrack"><span class="vp-vfill"></span></span>
            </div>
          </div>
          <span class="vp-time"><span bind:this={timeEl}>0:00</span><span class="vp-of">{` / ${fmtTime(duration)}`}</span></span>
          <span class="vp-gap"></span>
          <button class="vp-btn vp-speed" onclick={cycleSpeed} aria-label="Playback speed {speedLabel(rate)}" data-testid="video-speed">
            {speedLabel(rate)}
          </button>
          {#if canPip}
            <button class="vp-btn vp-pip" onclick={togglePip} aria-label={pip ? "Leave picture in picture" : "Picture in picture"} aria-pressed={pip}>
              {@render glyph("pip")}
            </button>
          {/if}
          <button class="vp-btn" onclick={toggleFullscreen} aria-label={fs ? "Leave full screen (f)" : "Full screen (f)"}>
            {@render glyph(fs ? "fs-exit" : "fs")}
          </button>
        </div>
      </div>
    {/if}
  </div>
{/if}

<style>
  /* The frame. Over the picture the controls are light-on-dark in either
     theme, as every player's are: they sit on video, not on the app. The
     frame's edge and its empty and failed states follow the theme. */
  .vp {
    --played: 0;
    --buffered: 0;
    --hover: 0;
    --pad: 10px;
    --btn: 36px;
    position: relative;
    container-type: inline-size;
    margin-top: var(--sp-1);
    width: min(440px, 100%, calc(400px * var(--r)));
    aspect-ratio: var(--r);
    border-radius: var(--radius-lg);
    overflow: hidden;
    background: radial-gradient(120% 90% at 30% 20%, color-mix(in srgb, var(--accent) 18%, #15171c), #0b0c0f);
    border: 1px solid var(--hairline);
    color: #fff;
    isolation: isolate;
    outline: none;
    user-select: none;
    -webkit-user-select: none;
  }
  .vp:focus-visible {
    box-shadow: 0 0 0 2px var(--accent);
  }
  .vp.fs {
    width: calc(100 * var(--vw));
    height: calc(100 * var(--vh));
    aspect-ratio: auto;
    border-radius: 0;
    border: none;
    background: #000;
  }
  .vp-video,
  .vp-poster {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    object-fit: contain;
    background: transparent;
    display: block;
  }
  .vp-poster {
    object-fit: cover;
  }
  /* A soft floor under the controls and the chip, so white reads on any frame. */
  .vp::after {
    content: "";
    position: absolute;
    inset: auto 0 0 0;
    /* The scrim the bar sits on: dark enough under the track that a white
       or yellow frame cannot swallow it, eased out so it has no edge. */
    height: 112px;
    background: linear-gradient(
      to top,
      rgba(0, 0, 0, 0.72),
      rgba(0, 0, 0, 0.5) 38%,
      rgba(0, 0, 0, 0.2) 70%,
      transparent
    );
    pointer-events: none;
    z-index: 1;
    transition: opacity 0.35s ease;
  }
  .vp.playing.idle::after {
    opacity: 0;
  }
  .vp.idle.playing {
    cursor: none;
  }

  /* ---- the big button ---- */
  .vp-big {
    position: absolute;
    z-index: 2;
    left: 50%;
    top: 50%;
    width: 64px;
    height: 64px;
    margin: -32px 0 0 -32px;
    display: grid;
    place-items: center;
    padding: 0;
    border-radius: 50%;
    color: #fff;
    background: rgba(12, 13, 16, 0.5);
    -webkit-backdrop-filter: blur(10px) saturate(1.4);
    backdrop-filter: blur(10px) saturate(1.4);
    box-shadow:
      0 0 0 1px rgba(255, 255, 255, 0.16) inset,
      0 8px 28px rgba(0, 0, 0, 0.35);
    transition:
      transform var(--dur-move) cubic-bezier(0.2, 0.9, 0.3, 1.3),
      background var(--dur-move) ease;
  }
  /* Once the bar is up, the button centres on the picture above it, so on a
     short frame (a phone's column) it never sits on the seek track. */
  .vp.started .vp-big {
    top: calc(50% - 24px);
  }
  .vp-big :global(.vp-ico) {
    width: 30px;
    height: 30px;
    margin-left: 3px; /* the triangle's optical centre */
  }
  @media (pointer: fine) {
    .vp-big:hover {
      transform: scale(1.08);
      background: color-mix(in srgb, var(--accent) 78%, transparent);
    }
  }
  .vp-big:active {
    transform: scale(0.95);
  }
  .vp-big.busy {
    background: rgba(12, 13, 16, 0.35);
  }
  .vp-spin {
    width: 26px;
    height: 26px;
    border: 3px solid rgba(255, 255, 255, 0.28);
    border-top-color: #fff;
    border-radius: 50%;
    animation: vp-rot 0.8s linear infinite;
  }
  @keyframes vp-rot {
    to {
      transform: rotate(360deg);
    }
  }

  /* ---- before it plays: length and size ---- */
  .vp-chip {
    position: absolute;
    z-index: 2;
    left: var(--pad);
    bottom: var(--pad);
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 3px 8px;
    border-radius: 999px;
    font-size: var(--fs-tiny);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    letter-spacing: 0.01em;
    background: rgba(0, 0, 0, 0.5);
    -webkit-backdrop-filter: blur(6px);
    backdrop-filter: blur(6px);
  }
  .vp-dot {
    width: 3px;
    height: 3px;
    border-radius: 50%;
    background: currentColor;
    opacity: 0.6;
  }

  /* ---- the control bar ---- */
  .vp-bar {
    position: absolute;
    z-index: 2;
    inset: auto 0 0 0;
    padding: 0 var(--pad) 6px;
    transition:
      opacity 0.35s ease,
      transform 0.35s ease;
  }
  .vp.playing.idle .vp-bar {
    opacity: 0;
    transform: translateY(6px);
    pointer-events: none;
  }
  .vp-seek {
    position: relative;
    height: 18px;
    display: flex;
    align-items: center;
    cursor: pointer;
    touch-action: none;
    outline: none;
  }
  .vp-track {
    position: relative;
    flex: 1;
    height: 5px;
    border-radius: 3px;
    background: rgba(255, 255, 255, 0.28);
    box-shadow: 0 0 0 0.5px rgba(0, 0, 0, 0.35);
    overflow: hidden;
    transition: height var(--dur-standard) ease;
  }
  .vp-buf,
  .vp-fill {
    position: absolute;
    inset: 0;
    transform-origin: left center;
  }
  .vp-buf {
    background: rgba(255, 255, 255, 0.45);
    transform: scaleX(var(--buffered));
  }
  .vp-fill {
    background: var(--accent);
    transform: scaleX(var(--played));
  }
  .vp-knob {
    position: absolute;
    left: calc(var(--played) * 100%);
    top: 50%;
    width: 13px;
    height: 13px;
    margin: -6.5px 0 0 -6.5px;
    border-radius: 50%;
    background: #fff;
    box-shadow: 0 1px 4px rgba(0, 0, 0, 0.45);
    transform: scale(0);
    transition: transform var(--dur-standard) ease;
  }
  .vp-tip {
    position: absolute;
    bottom: 20px;
    left: calc(var(--hover) * 100%);
    transform: translateX(-50%);
    padding: 2px 6px;
    border-radius: 5px;
    background: rgba(0, 0, 0, 0.78);
    font-size: var(--fs-tiny);
    font-variant-numeric: tabular-nums;
    opacity: 0;
    pointer-events: none;
    transition: opacity var(--dur-quick) ease;
  }
  @media (pointer: fine) {
    .vp-seek:hover .vp-track {
      height: 8px;
      border-radius: 4px;
    }
    .vp-seek:hover .vp-knob {
      transform: scale(1);
    }
    .vp-seek:hover .vp-tip {
      opacity: 1;
    }
  }
  .vp-seek:focus-visible .vp-knob,
  .vp-seek:active .vp-knob {
    transform: scale(1);
  }
  .vp-seek:focus-visible .vp-track {
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent) 60%, transparent);
  }

  .vp-row {
    display: flex;
    align-items: center;
    gap: 2px;
    height: var(--btn);
  }
  .vp-btn {
    flex: none;
    min-width: var(--btn);
    height: var(--btn);
    display: grid;
    place-items: center;
    padding: 0;
    border-radius: var(--radius-sm);
    color: #fff;
    background: transparent;
    opacity: 0.92;
    transition:
      background var(--dur-standard) ease,
      opacity var(--dur-standard) ease;
  }
  @media (pointer: fine) {
    .vp-btn:hover {
      background: rgba(255, 255, 255, 0.14);
      opacity: 1;
    }
  }
  .vp-btn:focus-visible,
  .vp-volume:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }
  .vp-speed {
    padding: 0 8px;
    font-size: var(--fs-tiny);
    font-weight: 700;
    font-variant-numeric: tabular-nums;
    letter-spacing: 0.02em;
  }
  .vp-time {
    margin-left: 6px;
    font-size: var(--fs-tiny);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .vp-of {
    opacity: 0.66;
  }
  .vp-gap {
    flex: 1;
  }

  /* Volume: the slider opens beside the speaker on hover or focus. */
  .vp-vol {
    display: flex;
    align-items: center;
  }
  .vp-volume {
    width: 0;
    height: var(--btn);
    display: flex;
    align-items: center;
    overflow: hidden;
    cursor: pointer;
    touch-action: none;
    opacity: 0;
    transition:
      width var(--dur-calm) ease,
      opacity var(--dur-calm) ease,
      margin var(--dur-calm) ease;
  }
  .vp-vol:hover .vp-volume,
  .vp-vol:focus-within .vp-volume {
    width: 64px;
    margin: 0 6px 0 2px;
    opacity: 1;
  }
  .vp-vtrack {
    position: relative;
    width: 100%;
    height: 4px;
    border-radius: 2px;
    background: rgba(255, 255, 255, 0.25);
  }
  .vp-vfill {
    position: absolute;
    inset: 0;
    border-radius: 2px;
    background: #fff;
    transform-origin: left center;
    transform: scaleX(var(--v));
  }

  /* ---- failed ---- */
  .vp-gone {
    position: absolute;
    inset: 0;
    z-index: 2;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--sp-1);
    padding: var(--sp-3);
    text-align: center;
  }
  .vp-name {
    font-size: var(--fs-compact);
    font-weight: 600;
    color: rgba(255, 255, 255, 0.92);
    max-width: 34ch;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .vp-note {
    font-size: var(--fs-compact);
    line-height: 1.4;
    color: rgba(255, 255, 255, 0.62);
    max-width: 34ch;
  }
  .vp-retry {
    min-height: var(--tap-min);
    padding: 8px 14px;
    background: rgba(255, 255, 255, 0.12);
    color: #fff;
    border-radius: var(--radius-sm);
    font-size: var(--fs-ui);
  }
  .vp-retry:hover,
  .vp-retry:active {
    background: rgba(255, 255, 255, 0.2);
  }

  /* ---- narrow frames (a phone's column, a portrait clip) ---- */
  @container (max-width: 300px) {
    .vp-volume,
    .vp-of,
    .vp-pip {
      display: none;
    }
    .vp-time {
      margin-left: 2px;
    }
    .vp-big {
      width: 56px;
      height: 56px;
      margin: -28px 0 0 -28px;
    }
  }
  /* Fingers: bigger targets, a thicker track, and no hover-only volume (the
     phone's own buttons are the volume). */
  @media (pointer: coarse) {
    .vp {
      --btn: 44px;
      --pad: 8px;
    }
    .vp-seek {
      height: 24px;
    }
    .vp-track {
      height: 6px;
    }
    .vp-knob {
      transform: scale(1);
    }
    .vp-volume {
      display: none;
    }
  }
  .vp.fs {
    --pad: 20px;
  }
  .vp.fs .vp-bar {
    padding-bottom: 14px;
  }

  :global(:root[data-motion="reduced"]) .vp-big,
  :global(:root[data-motion="reduced"]) .vp-bar,
  :global(:root[data-motion="reduced"]) .vp::after,
  :global(:root[data-motion="reduced"]) .vp-track,
  :global(:root[data-motion="reduced"]) .vp-knob,
  :global(:root[data-motion="reduced"]) .vp-volume {
    transition: none;
  }
  :global(:root[data-motion="reduced"]) .vp-spin {
    animation: none;
  }
  :global(:root[data-motion="reduced"]) .vp-big:hover {
    transform: none;
  }
</style>
