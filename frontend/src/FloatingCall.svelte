<script>
  // The "your call is still running over there" indicator, in two shapes.
  //
  // On a desktop it is a compact draggable window pinned over the chat, because
  // there is spare screen to park it on and a mouse to park it with.
  //
  // On a phone it is a full-width bar docked under the top bar — the strip every
  // native OS shows during a call, where the whole thing is "tap to go back".
  // The draggable window was actively hostile there: the app is one pane at a
  // time, so this IS the call UI most of the time, yet its return gesture was a
  // double-click (a gesture phones don't have, on a header that starts a drag on
  // every touch), and it could be parked over the top bar's buttons or dragged
  // until its own Mute/Leave row was below the bottom of the screen.
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import {
    S,
    memberByFpr,
    nameFor,
    callHealth,
    voiceMembersFor,
    callMeetingGuild,
    copyMeetingGuestLink,
    openMeetingDetails,
    openContextMenu,
  } from "./lib/state.svelte.js";
  import { splitStatus } from "./lib/presence.js";
  import { haptic } from "./lib/touch.js";
  import { pointOf, viewport, rectOf } from "./lib/place.js";
  import { callClock } from "./lib/calltimer.svelte.js";
  import { canShareScreen } from "./lib/devices.js";
  import { bindStream } from "./lib/bindstream.js";
  import { watchedShare } from "./lib/callwatch.svelte.js";

  // The same state machine the stage and the sidebar bar read: a green dot and
  // a running clock are a CLAIM about the call, and this widget made it in two
  // places while saying nothing about whether it held.
  const health = $derived(callHealth());

  let {
    label = "",
    away = true,
    onLeave,
    onToggleMute,
    onToggleDeafen,
    onToggleShare,
    onToggleCamera,
    onReturn,
  } = $props();

  const clock = $derived(callClock());

  // In a meeting's call, the guest link and the meeting's dialog are one menu
  // away here too: the dialog that first showed them is long closed.
  const meetingG = $derived(callMeetingGuild());
  function meetingMenu(e) {
    if (!meetingG) return;
    openContextMenu(
      e,
      [
        { label: "Copy guest link", icon: "link", onClick: () => copyMeetingGuestLink(meetingG.id) },
        { label: "Meeting details", icon: "calendar", onClick: () => openMeetingDetails(meetingG.id) },
      ],
      { title: "Meeting" },
    );
  }

  // Same test the CSS phone query makes, so the two never disagree about which
  // shape is on screen.
  const phone = $derived(S.isMobile);

  // Desktop dock position, clamped to the viewport, draggable — and REMEMBERED.
  // It used to be plain component state seeded at top-right, so every drag was
  // undone by the next look at the voice channel (which unmounted the dock) and
  // by every reload. Where you put a thing that floats over your work is a
  // preference, and it is per-device, so it lives in localStorage rather than
  // in the account.
  const POS_KEY = "concord.dockPos";
  function savedPos() {
    try {
      const p = JSON.parse(localStorage.getItem(POS_KEY) || "null");
      if (p && Number.isFinite(p.x) && Number.isFinite(p.y)) return p;
    } catch {
      /* absent or corrupt — fall through to the default corner */
    }
    return null;
  }
  // Layout pixels, like every other length written into style.left/top —
  // lib/place.js explains why the viewport has to be asked for rather than
  // read off window.innerWidth once the UI scale leaves 100%.
  let pos = $state(savedPos() || { x: Math.max(12, viewport().w - 300), y: 70, corner: true });
  let dockEl = $state(null);
  let drag = null;
  let dragging = $state(false); // lifts the dock visually while it moves

  // Clamp against the dock's REAL height, not a guessed margin: the old
  // constant let the bottom of the widget — the row holding Mute and Leave —
  // hang below the viewport, and the only recovery was dragging it back by a
  // header you could no longer see the point of.
  //
  // The box it may sit in is the conversation, not the window: parked over
  // the inspector it hid the member list, and parked over the composer it
  // hid what you were typing — the two things you are doing while the call
  // runs elsewhere. Each edge only narrows when the dock still fits.
  function area(w, h) {
    const vp = viewport();
    const a = { l: 8, r: vp.w - 8, t: 8, b: vp.h - 12 };
    const main = document.querySelector("main.chat");
    if (main) {
      const m = rectOf(main);
      if (m.w >= w + 16) {
        a.l = Math.max(a.l, m.x + 8);
        a.r = Math.min(a.r, m.x + m.w - 8);
      }
    }
    // An overlay inspector lies over the conversation rather than beside it.
    const insp = document.querySelector(".insp-slot.overlay");
    if (insp) {
      const i = rectOf(insp);
      if (i.w && i.x - 8 - a.l >= w) a.r = Math.min(a.r, i.x - 8);
    }
    const comp = document.querySelector("main.chat .composer-wrap");
    if (comp) {
      const c = rectOf(comp);
      if (c.h && c.y - 8 - a.t >= h) a.b = Math.min(a.b, c.y - 8);
    }
    return a;
  }
  // Where the conversation's text stops: the right edge of the longest line
  // of any message on screen (the text itself, not its box, which runs to the
  // full reading measure), or null with nothing on screen to read.
  function textRight() {
    let right = null;
    const range = document.createRange();
    for (const b of document.querySelectorAll("main.chat .feed .msg .body")) {
      range.selectNodeContents(b);
      const r = rectOf(range.getBoundingClientRect());
      if (r.w) right = Math.max(right ?? 0, r.x + r.w);
    }
    return right;
  }
  function clamp(x, y, corner = false) {
    const w = dockEl?.offsetWidth || 280;
    const h = dockEl?.offsetHeight || 180;
    const a = area(w, h);
    // Never placed by hand: it belongs in the conversation's top-right corner,
    // wherever that is now (the inspector opening moves the corner) — unless
    // that corner is over the text you are reading and moving right by a
    // sliver clears it. It may then lap the inspector's edge by up to 24px
    // (the padding before the member names), never further: names under it
    // would be the same problem moved. A dock you placed by hand stays where
    // you put it.
    let hi = a.r - w;
    if (corner) {
      const tr = textRight();
      if (tr !== null && a.r - w < tr + 8 && tr + 8 + w <= a.r + 24) hi = tr + 8;
      x = hi;
    }
    return {
      x: Math.max(a.l, Math.min(hi, x)),
      y: Math.max(a.t, Math.min(a.b - h, y)),
      ...(corner ? { corner: true } : {}),
    };
  }
  // A pointer reports visual pixels; the dock lives in layout ones, so a drag
  // taken raw moved the dock further than the hand and walked it past its own
  // clamp. One conversion, at the door.
  const at = (e) => pointOf(e);
  function onDown(e) {
    const p = at(e);
    drag = { dx: p.x - pos.x, dy: p.y - pos.y, x: p.x, y: p.y };
    dragging = true;
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    // A touch drag the browser decides is a scroll ends in pointercancel, never
    // pointerup: without this the dock stayed "held" and every later touch
    // anywhere on screen teleported it.
    window.addEventListener("pointercancel", onUp);
  }
  function onMove(e) {
    if (drag) {
      const p = at(e);
      pos = clamp(p.x - drag.dx, p.y - drag.dy);
    }
  }
  function onUp(e) {
    // A press that didn't move is a click on the header, and a click on the
    // header means "take me back to the call" — the old double-click was both
    // undiscoverable and, on a trackpad, easy to miss.
    if (drag && e?.type === "pointerup" && Math.hypot(at(e).x - drag.x, at(e).y - drag.y) < 5) {
      onReturn?.();
    }
    if (drag) remember();
    drag = null;
    dragging = false;
    window.removeEventListener("pointermove", onMove);
    window.removeEventListener("pointerup", onUp);
    window.removeEventListener("pointercancel", onUp);
  }
  function remember() {
    try {
      localStorage.setItem(POS_KEY, JSON.stringify(pos));
    } catch {
      /* private mode or a full quota — the dock still works, it just forgets */
    }
  }
  // Keep the dock on-screen when the window is resized smaller (or rotated).
  function onResize() {
    pos = clamp(pos.x, pos.y, pos.corner);
  }
  // Clamp the REMEMBERED position against this window on the way in: a dock
  // parked at the right edge of a 2560px monitor is off-screen on a laptop.
  // Only written when it actually moves — `clamp` mints a fresh object every
  // call, and assigning one unconditionally in an effect that reads `pos` is an
  // effect that re-runs itself forever.
  $effect(() => {
    if (phone || !dockEl || shelved) return;
    void share; // the preview changes the dock's size; re-clamp so it stays on screen
    void shareMode;
    // What the box depends on: the inspector and the sidebar opening or
    // closing, and the conversation changing under it.
    void S.prefs.memberPanel;
    void S.prefs.sidebarHidden;
    void S.activeChannelId;
    const fit = () => {
      const c = clamp(pos.x, pos.y, pos.corner);
      if (c.x !== pos.x || c.y !== pos.y) pos = c;
    };
    fit();
    // The panes settle a frame later than the state that moved them.
    const t = setTimeout(fit, 260);
    const main = document.querySelector("main.chat");
    const ro = main && typeof ResizeObserver !== "undefined" ? new ResizeObserver(fit) : null;
    if (ro) ro.observe(main);
    return () => {
      clearTimeout(t);
      ro?.disconnect();
    };
  });

  // The mobile drawers carry their own call bar and this would float over the
  // channel rows they slide in, so it steps aside (hidden, not unmounted —
  // remounting would throw away wherever the user parked it). The same applies
  // when the call's own channel is on screen: the panel there has every control
  // this does, but unmounting is what lost the parked position.
  const shelved = $derived(!away || (S.isMobile && (S.drawerOpen || S.membersOpen)));

  const roster = $derived(["self", ...S.voiceParticipants]);
  // Who has their microphone or their ears off, by peer: the same gossip the
  // sidebar's faces read.
  const quiet = $derived.by(() => {
    const out = {};
    for (const vm of S.voice ? voiceMembersFor(S.voice.channelId) : []) {
      out[vm.self ? "self" : vm.peerId] = vm.deafened ? "deafened" : vm.muted ? "muted" : "";
    }
    out.self = S.deafened ? "deafened" : S.muted ? "muted" : "";
    return out;
  });
  const share = $derived(watchedShare());
  // How much of a share the floating call shows. It used to be the whole
  // width of the window (on a phone, the whole width of the screen and a
  // third of its height) the moment anyone shared, with no way to put it
  // away, right over the conversation you had left the call to read. Now a
  // share arrives as a thumbnail; a tap makes it large, and Hide folds it to
  // a chip that brings it back; a tap on the large picture shrinks it again.
  // The header still returns to the call. Every new share starts as a
  // thumbnail again.
  let shareMode = $state("thumb"); // "thumb" | "large" | "hidden"
  let shareSeen = "";
  $effect(() => {
    const k = share?.key || "";
    if (k !== shareSeen) {
      shareSeen = k;
      shareMode = "thumb";
    }
  });
  function setShareMode(m, e) {
    e?.stopPropagation();
    haptic("light");
    shareMode = m;
  }
  const shareTitle = $derived.by(() => {
    if (!share) return "";
    if (share.self) return "Your screen";
    const fpr = S.voicePeerFpr[share.peerId];
    return `${fpr ? nameFor(fpr) : "Someone"}'s screen`;
  });
  function part(pid) {
    if (pid === "self") {
      const st = splitStatus(S.identity.status);
      return {
        name: S.displayName || "You",
        emoji: S.identity.emoji,
        color: S.identity.color,
        image: S.identity.avatar,
        mood: st.emoji,
        moodTitle: st.text,
        speaking: S.voiceSpeaking.includes("self"),
      };
    }
    const fpr = S.voicePeerFpr[pid];
    const m = fpr ? memberByFpr(fpr) : null;
    const st = splitStatus(m?.status);
    return {
      // Never the raw peer id: until the fingerprint lands there is no name to
      // show, and a hex string in a name's place reads as a crash rather than
      // as somebody arriving. Same rule as VoicePanel's participant().
      name: m?.name || (fpr ? fpr.slice(0, 9) : "Joining…"),
      emoji: m?.emoji || "",
      color: m?.color || "",
      image: m?.avatar || "",
      mood: st.emoji,
      moodTitle: st.text,
      speaking: S.voiceSpeaking.includes(pid),
    };
  }

  // Where the phone bar sits: directly under the mobile top bar, measured rather
  // than assumed. The bar is 52px plus var(--safe-top), and that inset
  // is 24-48px on an edge-to-edge Android and 47-59px on iOS — the old constant
  // 70px default parked this widget squarely on top of it, covering the Members
  // and ⋯ buttons.
  let topOffset = $state(0);
  function measureTop() {
    const bar = document.querySelector(".mtopbar");
    topOffset = bar ? Math.round(bar.getBoundingClientRect().bottom) : 52;
  }
  $effect(() => {
    if (!phone) return;
    measureTop();
    // The drawer closing, a keyboard opening and an orientation change all move
    // it; re-measuring is cheap next to getting it wrong.
    const t = setTimeout(measureTop, 250);
    return () => clearTimeout(t);
  });

  const tap =
    (fn, style = "light") =>
    (e) => {
      e?.stopPropagation();
      haptic(style);
      fn?.();
    };

</script>

{#snippet shareTile(kind)}
  {#if shareMode === "hidden"}
    <button class="share-chip {kind}" onclick={(e) => setShareMode("thumb", e)} aria-label="Show {shareTitle}" title="Show {shareTitle}">
      <Icon name="screen" size={14} />
      <span class="share-chip-lbl">{shareTitle}</span>
    </button>
  {:else}
    <div class="share {kind}" class:large={shareMode === "large"} data-share-box>
      <button
        class="share-pic"
        onclick={(e) => setShareMode(shareMode === "large" ? "thumb" : "large", e)}
        aria-label={shareMode === "large" ? `Shrink ${shareTitle}` : `Expand ${shareTitle}`}
        aria-expanded={shareMode === "large"}
        title={shareMode === "large" ? "Shrink" : "Expand"}
      >
        <!-- svelte-ignore a11y_media_has_caption -->
        <video use:bindStream={share.key} autoplay playsinline muted></video>
        {#if shareMode === "large"}<span class="share-tag"><Icon name="screen" size={11} /> {shareTitle}</span>{/if}
      </button>
      {#if shareMode !== "large"}
        <span class="share-name"><Icon name="screen" size={12} /> <span>{shareTitle}</span></span>
      {/if}
      <span class="share-acts">
        <button class="share-btn" onclick={(e) => setShareMode("hidden", e)} aria-label="Hide {shareTitle}" title="Hide">
          <Icon name="eyeOff" size={14} />
        </button>
      </span>
    </div>
  {/if}
{/snippet}

<svelte:window onresize={phone ? measureTop : onResize} />

{#if phone}
  <div class="phone-call" class:shelved class:trouble={!health.live} style="top:{topOffset}px">
    <div class="callbar">
    <button class="cb-open" onclick={onReturn} aria-label="Return to the call">
      <span class="live" class:held={!health.live}></span>
      <span class="cb-text">
        <span class="cb-lbl">{label || "In call"}</span>
        <span class="cb-hint">
          {health.live ? (clock ? `${clock} · tap to return` : "Tap to return") : health.label}
        </span>
      </span>
    </button>
    <button
      class="callbtn cut"
      class:on={S.muted}
      title={S.muted ? "Unmute" : "Mute"}
      aria-label={S.muted ? "Unmute" : "Mute"}
      aria-pressed={S.muted}
      onclick={tap(onToggleMute)}
    >
      <Icon name={S.muted ? "micOff" : "mic"} size={17} />
    </button>
    <button
      class="callbtn cut"
      class:on={S.deafened}
      title={S.deafened ? "Undeafen" : "Deafen"}
      aria-label={S.deafened ? "Undeafen" : "Deafen"}
      aria-pressed={S.deafened}
      onclick={tap(onToggleDeafen)}
    >
      <Icon name={S.deafened ? "deafened" : "speaker"} size={17} />
    </button>
    <!-- The phone's own hang-up glyph, the receiver turned down: on a phone a
         door read as "leave the room", not "end the call". -->
    <button class="callbtn hang" title="Hang up" aria-label="Hang up" onclick={tap(onLeave, "heavy")}>
      <span class="hang-glyph"><Icon name="phone" size={18} /></span>
    </button>
    </div>
    {#if share}{@render shareTile("bar")}{/if}
  </div>
{:else}
  <div
    class="dock"
    class:wide={share && shareMode === "large"}
    class:dragging
    class:shelved
    class:trouble={!health.live}
    bind:this={dockEl}
    style="left:{pos.x}px; top:{pos.y}px"
  >
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="head" onpointerdown={onDown} title="Drag to move · click to open">
      <span class="live" class:held={!health.live}></span>
      <span class="lbl">{health.live ? label || "In call" : health.label}</span>
      {#if clock}<span class="clock" class:held={!health.live}>{clock}</span>{/if}
      {#if meetingG}
        <button
          class="ico more"
          title="Guest link and meeting details"
          aria-label="Meeting"
          aria-haspopup="menu"
          onpointerdown={(e) => e.stopPropagation()}
          onclick={meetingMenu}
        >
          <Icon name="dots" size={14} />
        </button>
      {/if}
      <button
        class="ico expand"
        title="Return to call"
        aria-label="Return to call"
        onpointerdown={(e) => e.stopPropagation()}
        onclick={onReturn}
      >
        <Icon name="chevron" size={14} />
      </button>
    </div>

    {#if share}{@render shareTile("view")}{/if}

    <div class="faces">
      {#each roster as pid (pid)}
        {@const p = part(pid)}
        {@const q = quiet[pid]}
        <div class="face" class:speaking={p.speaking} title={q ? `${p.name} · ${q}` : p.name}>
          <Avatar
            name={p.name}
            emoji={p.emoji}
            color={p.color}
            image={p.image}
            mood={p.mood}
            moodTitle={p.moodTitle}
            size={36}
          />
          {#if q}
            <span class="face-mark" aria-label="{p.name} is {q}">
              <Icon name={q === "deafened" ? "deafened" : "micOff"} size={10} />
            </span>
          {/if}
        </div>
      {/each}
    </div>

    <!-- The two you most often reach for mid-conversation live here too. Before
         this the dock could only mute, deafen and hang up, so wandering into
         another channel to paste a link and then wanting to put your screen up
         meant navigating back to the call first. -->
    <div class="ctl">
      <button class="callbtn cut" class:on={S.muted} title={S.muted ? "Unmute" : "Mute"} aria-label={S.muted ? "Unmute" : "Mute"} aria-pressed={S.muted} onclick={onToggleMute}>
        <Icon name={S.muted ? "micOff" : "mic"} size={15} />
      </button>
      <button class="callbtn cut" class:on={S.deafened} title={S.deafened ? "Undeafen" : "Deafen"} aria-label={S.deafened ? "Undeafen" : "Deafen"} aria-pressed={S.deafened} onclick={onToggleDeafen}>
        <Icon name={S.deafened ? "deafened" : "speaker"} size={15} />
      </button>
      <button
        class="callbtn"
        class:on={S.cameraOn}
        title={S.cameraOn ? "Turn off camera" : "Turn on camera"}
        aria-label={S.cameraOn ? "Turn off camera" : "Turn on camera"}
        aria-pressed={S.cameraOn}
        onclick={onToggleCamera}
      >
        <Icon name={S.cameraOn ? "cameraOff" : "camera"} size={15} />
      </button>
      {#if canShareScreen}
        <button
          class="callbtn"
          class:on={S.sharing}
          title={S.sharing ? "Stop sharing" : "Share screen"}
          aria-label={S.sharing ? "Stop sharing" : "Share screen"}
          aria-pressed={S.sharing}
          onclick={onToggleShare}
        >
          <Icon name={S.sharing ? "screenOff" : "screen"} size={15} />
        </button>
      {/if}
      <button class="callbtn hang" title="Leave call" aria-label="Leave call" onclick={onLeave}>
        <Icon name="door" size={15} />
      </button>
    </div>
  </div>
{/if}

<style>
  /* ---- phone: a docked call strip ---- */
  .phone-call {
    position: fixed;
    left: 0;
    right: 0;
    z-index: var(--z-dock); /* above chat, but BELOW modals (100) so dialogs aren't covered */
    display: flex;
    flex-direction: column;
  }
  .callbar {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: 6px var(--sp-2);
    /* The soft tints are translucent by design, and this strip sits over the
       message list: scrolled text showed through and collided with the
       strip's own labels. The tint is laid over the app's own opaque ground. */
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border);
    box-shadow: var(--shadow-pop);
    min-height: 44px;
    user-select: none;
  }
  .cb-open {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    /* The whole strip is the way back, so it has to be the target: the old
       widget's return button was the SMALLEST thing in it. */
    min-height: var(--tap-min);
    padding: 0 var(--sp-1);
    background: transparent;
    border: none;
    text-align: left;
  }
  .cb-text {
    display: flex;
    flex-direction: column;
    min-width: 0;
    line-height: 1.25;
  }
  .cb-lbl {
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .cb-hint {
    font-size: var(--fs-tiny);
    color: color-mix(in srgb, var(--ok-text) 75%, transparent);
  }

  /* ---- desktop: the draggable dock ---- */
  .dock {
    position: fixed;
    width: 280px;
    z-index: var(--z-dock);
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-pop);
    overflow: hidden;
    user-select: none;
    /* The dock breathes softly while the call is live — a low green ambience
       that says "this is running" without demanding attention. */
    transition: transform var(--dur-standard) ease, box-shadow var(--dur-standard) ease;
    /* Appears the way a dialog does: a fade and a short rise, on the lift
       curve. Its width changes in one step when a share starts (360px):
       animating width re-laid out the window every frame. */
    animation: dock-in var(--dur-standard) var(--ease-lift);
  }
  /* A large share: a wider window, still never wider than the screen allows. */
  .dock.wide {
    width: min(440px, calc(100vw - 32px));
  }
  @keyframes dock-in {
    from {
      opacity: 0;
      translate: 0 var(--rise-y);
      scale: var(--enter-scale);
    }
  }
  /* ---- a share: thumbnail, large, or folded to a chip ---- */
  .share {
    position: relative;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2);
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated, var(--bg-1));
  }
  .share-pic {
    position: relative;
    flex: none;
    display: block;
    width: 96px;
    aspect-ratio: var(--share-ar, 16 / 9);
    max-height: 64px;
    padding: 0;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: #000;
    overflow: hidden;
    cursor: zoom-in;
    transition: box-shadow var(--dur-quick) ease;
  }
  .share-pic:focus-visible,
  .share-btn:focus-visible,
  .share-chip:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }
  @media (pointer: fine) {
    .share-pic:hover {
      box-shadow: 0 0 0 2px var(--accent-soft);
    }
  }
  .share.large {
    display: block;
    padding: 0;
  }
  .share.large .share-pic {
    width: 100%;
    max-height: none;
    border: none;
    border-radius: 0;
    cursor: zoom-out;
    animation: share-grow var(--dur-move) var(--ease-out);
  }
  @keyframes share-grow {
    from {
      opacity: 0.4;
      transform: scale(0.96);
    }
  }
  /* The phone's large view: the strip's full width, but never more than a
     quarter of the screen's height, so the conversation stays readable. */
  .share.bar.large .share-pic {
    aspect-ratio: auto;
    height: min(180px, 25 * var(--vh));
  }
  .share-name {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .share-name > span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .share-acts {
    flex: none;
    display: flex;
    gap: var(--sp-1);
  }
  .share.large .share-acts {
    position: absolute;
    top: var(--sp-2);
    right: var(--sp-2);
  }
  .share-btn {
    display: grid;
    place-items: center;
    width: 30px;
    height: 30px;
    padding: 0;
    border: 1px solid var(--border);
    border-radius: 999px;
    background: var(--bg-3);
    color: var(--text);
    transition:
      background var(--dur-quick) ease,
      transform var(--dur-quick) ease;
  }
  .share.large .share-btn {
    border-color: transparent;
    background: rgba(0, 0, 0, 0.55);
    color: #fff;
  }
  .share-btn:active {
    transform: scale(var(--press-scale));
  }
  .share-chip {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    max-width: calc(100% - 2 * var(--sp-2));
    margin: var(--sp-2);
    padding: 5px 12px 5px 10px;
    border: 1px solid color-mix(in srgb, var(--accent) 30%, var(--border));
    border-radius: 999px;
    background: var(--accent-soft);
    color: var(--accent-hover);
    font-size: var(--fs-small);
    font-weight: 600;
  }
  .share-chip.bar {
    align-self: flex-start;
    box-shadow: var(--shadow-pop);
  }
  .share-chip-lbl {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .share-chip:active {
    transform: scale(var(--press-scale));
  }
  @media (max-width: 768px) {
    .share-btn {
      width: 36px;
      height: 36px;
    }
  }
  :global(:root[data-motion="reduced"]) .share.large .share-pic {
    animation: none;
  }
  :global(:root[data-motion="reduced"]) .share-btn:active,
  :global(:root[data-motion="reduced"]) .share-chip:active {
    transform: none;
  }
  .share-pic video {
    width: 100%;
    height: 100%;
    object-fit: contain;
    display: block;
    opacity: 0;
    transition: opacity var(--dur-standard) ease;
  }
  .share-pic video:global(.ready) {
    opacity: 1;
  }
  .share-tag {
    position: absolute;
    left: var(--sp-2);
    bottom: var(--sp-2);
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    font-size: var(--fs-tiny);
    font-weight: 600;
    color: #fff;
    background: rgba(0, 0, 0, 0.55);
    border-radius: var(--radius-sm);
    pointer-events: none;
  }
  .dock.shelved,
  .phone-call.shelved {
    display: none;
  }
  /* The green ambience is the claim that this is running. It stops making it
     while the call is not carrying, and the header turns the same amber the
     sidebar bar does. */
  .dock.trouble {
    animation: none;
  }
  .dock.trouble .head {
    background: var(--warn-soft);
    color: var(--warn-text);
  }
  .phone-call.trouble .callbar {
    background: var(--bg-elevated);
    color: var(--warn-text);
  }
  .dock.trouble .lbl,
  .dock.trouble .clock,
  .phone-call.trouble .cb-lbl,
  .phone-call.trouble .cb-hint {
    color: var(--warn-text);
  }
  .phone-call.trouble .callbar {
    border-bottom-color: color-mix(in srgb, var(--warn) 35%, transparent);
  }
  /* Lifted while dragged: bigger shadow + a slight grow under the pointer. */
  .dock.dragging {
    transform: scale(1.03);
    box-shadow: var(--shadow-pop);
  }
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-2) var(--sp-2) var(--sp-3);
    border-bottom: 1px solid var(--hairline);
    cursor: move;
    /* Ours, not the scroller's: with the default the browser claimed any
       vertical touch drag and cancelled the pointer mid-move. */
    touch-action: none;
  }
  .live {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--ok);
    flex-shrink: 0;
  }
  /* Amber and still: the dot is the liveness claim, so it stops making it. */
  .live.held {
    background: var(--warn);
    animation: none;
  }
  .clock.held {
    opacity: 0.6;
    text-decoration: line-through;
    text-decoration-thickness: 1px;
  }
  .lbl {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* Elapsed time, between the room's name and the way back into it. Tabular so
     it doesn't shuffle the header every second. */
  .clock {
    flex: none;
    font-size: var(--fs-tiny);
    font-variant-numeric: tabular-nums;
    font-weight: 600;
    color: var(--ok-text);
  }
  .faces {
    display: flex;
    flex-wrap: wrap;
    justify-content: center; /* same axis as the control row below it */
    gap: var(--sp-2);
    padding: var(--sp-3);
    max-height: 148px; /* ~3 rows of the 36px faces; a big call scrolls instead of growing off-screen */
    overflow-y: auto;
    overscroll-behavior: contain; /* don't hand the leftover flick to the feed */
  }
  .face {
    position: relative;
  }
  .face-mark {
    position: absolute;
    right: -2px;
    bottom: -2px;
    display: grid;
    place-items: center;
    width: 16px;
    height: 16px;
    border-radius: 50%;
    background: var(--bg-elevated);
    color: var(--text-muted);
    box-shadow: 0 0 0 1px var(--border);
  }
  .face :global(.avatar) {
    border: 2px solid transparent;
    transition: border-color var(--dur-quick) ease;
  }
  /* Speaking: a ring, no glow (§8.12). */
  .face.speaking :global(.avatar) {
    border-color: var(--ok);
  }
  .ctl {
    display: flex;
    /* Six 34px circles fit the 280px dock on one line (264px of button+gap). */
    flex-wrap: wrap;
    justify-content: center;
    gap: var(--sp-2);
    padding: 0 var(--sp-3) var(--sp-3);
  }
  /* The dock's controls are .callbtn (app.css) at its base size — the stage
     bar's language, 34px instead of 44. What is left here is the one button
     that is not a call control: the chevron back into the call. */
  .ico.more {
    width: 28px;
    height: 28px;
    background: transparent;
    border: none;
    color: var(--text-muted);
  }
  .ico.expand {
    width: 28px;
    height: 28px;
    background: transparent;
    border: none;
    color: var(--ok-text);
    transform: rotate(180deg); /* chevron points back at the call, not away */
  }
  :global(:root[data-motion="reduced"]) .dock,
  :global(:root[data-motion="reduced"]) .live,
  :global(:root[data-motion="reduced"]) .face.speaking :global(.avatar) {
    animation: none;
  }

  .hang-glyph {
    display: grid;
    rotate: 135deg;
  }
  @media (max-width: 768px) {
    .callbtn {
      width: var(--tap-min);
      height: var(--tap-min);
    }
  }
</style>
