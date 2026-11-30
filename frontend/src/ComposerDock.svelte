<script>
  // ComposerDock — the phone's panel in the keyboard's place.
  //
  // "+" and the emoji button open a panel exactly as tall as the keyboard was,
  // under the composer, the way a keyboard sits there. One CSS variable does
  // the work: --dock-h, which MobileShell pads its bottom with alongside the
  // keyboard (max of the two). Going from the keyboard to a panel sets
  // --dock-h first and lets the keyboard slide away over a panel already in
  // place; going back, the panel stays until the keyboard has arrived. Either
  // way the composer does not move. The rules are in lib/dock.js; this file
  // holds the DOM half: the variable, the keyboard watch, and the motion.
  import { untrack, onDestroy } from "svelte";
  import {
    isPanel,
    isSearch,
    isAttach,
    expressTab,
    panelHeight,
    readKb,
    noteKb,
    orientationOf,
    kbSettled,
    stripHeight,
    KB_MIN,
    SETTLE_MS,
  } from "./lib/dock.js";
  import { reducedMotion } from "./lib/motion.js";

  // mode: the dock state from lib/dock.js. anchor: the composer's element,
  // whose column a tablet's panel lines up with. attach / express: snippets
  // that draw the two panels, given the state being shown and whether it is
  // the search strip; attach is also told whether the panel is at rest, and
  // given the grip that grows it. tall: the Attach panel is grown (the photos
  // get more room); onTall: the grip asks for it to change.
  // onKbHidden: the keyboard went down by itself.
  // cover(tall?): takes the photo picker off the panel before it moves
  // (resolves once it is off); given the height it is going to, the picker
  // is told so while hidden, and lays itself out for it meanwhile.
  let { mode = "none", anchor = null, attach, express, onKbHidden, tall = false, onTall, cover } = $props();

  const root = typeof document !== "undefined" ? document.documentElement : null;
  const store = typeof localStorage !== "undefined" ? localStorage : null;

  // ---- the viewport and the keyboard ----
  let vw = $state(typeof window !== "undefined" ? window.innerWidth : 411);
  let vh = $state(typeof window !== "undefined" ? window.innerHeight : 914);
  let lastKb = $state(readKb(store));
  const H = $derived(panelHeight({ vw, vh, lastKb }));
  const tablet = $derived(Math.min(vw, vh) >= 600);
  // The Attach panel grown: about 60% of the screen, leaving the composer,
  // its chips and a strip of the conversation above it. Only where that is
  // worth a gesture (a phone in portrait).
  const tallH = $derived(Math.round(Math.min(0.6 * vh, vh - 300)));
  const canGrow = $derived(!tablet && vh >= 600 && tallH - H >= 64);
  // The panel's height in state m.
  const targetOf = (m) => (isAttach(m) && tall && canGrow ? tallH : H);

  const readVar = (name) => parseFloat(root?.style.getPropertyValue(name) || "") || 0;
  let kb = $state(readVar("--kb"));
  // The gesture bar the panel pays under itself, as it is with no keyboard:
  // --sa-bottom drops to 0 while a keyboard is up, and the panel's photo area
  // must not change size as one comes or goes (the picker would have to be
  // laid out again, and blink).
  let payB = $state(kb > KB_MIN ? 0 : readVar("--sa-bottom"));
  // Every push of the keyboard's height, for the settle rule; a few seconds'
  // worth is plenty.
  const samples = [];
  let noteTimer = 0;
  function onKb(next) {
    const prev = kb;
    kb = next;
    const t = performance.now();
    samples.push({ t, kb: next });
    if (samples.length > 24) samples.shift();
    // Remember a keyboard once it has stopped moving, per orientation.
    clearTimeout(noteTimer);
    if (next > KB_MIN) {
      noteTimer = setTimeout(() => {
        if (kb === next && noteKb(store, next, orientationOf(vw, vh))) lastKb = readKb(store);
      }, 250);
    }
    if (prev > KB_MIN && next <= KB_MIN) onKbHidden?.();
    checkSettle();
  }
  $effect(() => {
    if (!root || typeof MutationObserver === "undefined") return;
    // The native bridge writes --kb straight onto <html>'s style (MainActivity
    // and App.svelte's pull alike), so the attribute is the one place both
    // land. Our own --dock-h writes come through here too and are ignored.
    const mo = new MutationObserver(() => {
      const v = readVar("--kb");
      if (v !== kb) onKb(v);
      if (v <= KB_MIN) {
        const b = readVar("--sa-bottom");
        if (b !== payB) payB = b;
      }
    });
    mo.observe(root, { attributes: true, attributeFilter: ["style"] });
    const onResize = () => {
      vw = window.innerWidth;
      vh = window.innerHeight;
    };
    window.addEventListener("resize", onResize);
    return () => {
      mo.disconnect();
      window.removeEventListener("resize", onResize);
    };
  });

  // ---- --dock-h, and what is drawn ----
  //
  // `shown` is the panel state being drawn. It lags `mode` on the way back to
  // the keyboard (the panel stays until the keyboard is up) and on the way to
  // nothing (it slides down first).
  let shown = $state("none");
  let dockH = $state(0); // px, what --dock-h says
  let entering = $state(false);
  let leaving = $state(false);
  let holding = $state(false); // the panel waits for the keyboard (settle rule)
  let growing = $state(false); // easing to a new height (the grip, Send)
  // Back to the photos from another panel: no cross-fade, since the picker
  // is drawn at once over the panel and the rest should not lag behind it.
  let swapIn = $state(false);
  let dragging = $state(false); // the grip under a finger
  let tween = 0;
  // The gesture-bar inset the composer's page stops paying while the dock is
  // up (MobileShell zeroes --inset-b under data-dock): the dock pays it
  // inside itself instead. A slide from nothing starts from that height, so
  // the composer does not first drop by it.
  const insetB = () => readVar("--sa-bottom");

  function writeDock(px) {
    dockH = Math.max(0, Math.round(px));
    if (!root) return;
    if (dockH > 0) {
      root.style.setProperty("--dock-h", `${dockH}px`);
      root.dataset.dock = "open";
    } else {
      root.style.removeProperty("--dock-h");
      delete root.dataset.dock;
    }
  }
  const easeOut = (t) => 1 - Math.pow(1 - t, 3);
  function animateDock(from, to, ms, done) {
    cancelAnimationFrame(tween);
    if (reducedMotion() || ms <= 0) {
      writeDock(to);
      done?.();
      return;
    }
    const t0 = performance.now();
    const step = (now) => {
      const k = Math.min(1, (now - t0) / ms);
      writeDock(from + (to - from) * easeOut(k));
      if (k < 1) tween = requestAnimationFrame(step);
      else done?.();
    };
    writeDock(from);
    tween = requestAnimationFrame(step);
  }

  // The search strip sits on the keyboard: its height plus the keyboard's.
  // While the keyboard is still on its way up the full panel height holds,
  // so the composer only ever rises.
  const cramped = $derived(vh - kb - stripHeight(expressTab(shown)) < 340);
  const stripH = $derived(stripHeight(expressTab(shown), cramped));
  function searchTarget() {
    return kb > KB_MIN ? kb + stripH : Math.max(H, kb + stripH);
  }

  let settleSince = 0;
  let settleTimer = 0;
  function checkSettle() {
    if (!settleSince) {
      if (isSearch(shown) && isSearch(mode)) writeDock(searchTarget());
      return;
    }
    if (!kbSettled(samples, settleSince, performance.now())) return;
    settleSince = 0;
    holding = false;
    clearTimeout(settleTimer);
    // The keyboard is up. If it came up shorter than the panel, ease the
    // padding down to it; if taller, max() has already followed it.
    animateDock(dockH, kb > dockH ? 0 : kb, kb >= dockH ? 0 : 120, () => {
      writeDock(0);
      shown = "none";
    });
  }

  $effect(() => {
    const m = mode;
    untrack(() => {
      clearTimeout(settleTimer);
      settleSince = 0;
      holding = false;
      if (isPanel(m)) {
        const was = shown;
        swapIn = isPanel(was) && isAttach(m) && !isAttach(was);
        shown = m;
        leaving = false;
        if (isSearch(m)) {
          cancelAnimationFrame(tween);
          writeDock(searchTarget());
        } else if (!isPanel(was) && kb <= KB_MIN && dockH === 0) {
          // From nothing: the padding and the panel rise together.
          entering = true;
          animateDock(insetB(), targetOf(m), 240, () => (entering = false));
        } else if (isPanel(was) && Math.abs(dockH - targetOf(m)) > 1 && !entering) {
          // From a grown Attach panel to another: the height eases back.
          entering = false;
          growing = true;
          animateDock(dockH, targetOf(m), 200, () => (growing = false));
        } else {
          // From the keyboard, or another panel: in place, at once. The
          // keyboard (if any) slides away over it.
          cancelAnimationFrame(tween);
          entering = false;
          growing = false;
          writeDock(targetOf(m));
        }
        return;
      }
      growing = false;
      dragging = false;
      if (!isPanel(shown)) return;
      if (m === "keyboard") {
        // Hold the panel until the keyboard has arrived.
        settleSince = performance.now();
        holding = true;
        settleTimer = setTimeout(checkSettle, SETTLE_MS + 10);
        checkSettle();
        return;
      }
      // To nothing: slide down, then let go.
      leaving = true;
      animateDock(dockH, kb > KB_MIN ? 0 : insetB(), kb > KB_MIN ? 0 : 200, () => {
        writeDock(0);
        shown = "none";
        leaving = false;
      });
    });
  });

  // Rotation, or a newly learnt keyboard height: the open panel re-reads H.
  // Growing or letting down the Attach panel (the grip, Send, the picker's
  // Done): the height eases to the new one, the picker covered meanwhile.
  $effect(() => {
    H;
    tall;
    canGrow;
    tallH;
    untrack(() => {
      if (!isPanel(shown) || isSearch(shown) || !isPanel(mode) || entering || leaving || settleSince || dragging) return;
      const to = targetOf(mode);
      if (Math.abs(dockH - to) <= 1) return;
      if (!isAttach(shown)) {
        writeDock(to);
        return;
      }
      growing = true;
      const from = dockH;
      Promise.resolve(cover?.(isAttach(mode) && tall && canGrow)).then(() => {
        if (!growing || dockH !== from) return;
        animateDock(from, targetOf(mode), 220, () => (growing = false));
      });
    });
  });

  // ---- the grip ----
  // A drag on the Attach panel's grip follows the finger between the two
  // heights and settles on the nearer one (or the one a flick points to); a
  // tap toggles. The picker is covered before the panel moves (the page
  // cannot move it with the panel), so the drag starts once that is done.
  let grab = null;
  function gripStart(e, cover) {
    if (!canGrow || !isAttach(shown) || shown !== mode || entering || leaving) return;
    e.preventDefault();
    const y0 = e.clientY;
    grab = { y0, h0: dockH, last: [{ t: performance.now(), y: y0 }], moved: false, ready: false, y: y0, id: e.pointerId };
    const g = grab;
    cancelAnimationFrame(tween);
    dragging = true;
    Promise.resolve(cover?.()).then(() => {
      if (grab !== g) return;
      g.ready = true;
      follow(g);
    });
    const move = (ev) => {
      if (ev.pointerId !== g.id) return;
      g.y = ev.clientY;
      if (Math.abs(g.y - g.y0) > 6) g.moved = true;
      g.last.push({ t: performance.now(), y: g.y });
      if (g.last.length > 6) g.last.shift();
      if (g.ready) follow(g);
    };
    const up = (ev) => {
      if (ev.pointerId !== g.id) return;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", up);
      if (grab !== g) return;
      grab = null;
      let want;
      if (!g.moved) want = !tall;
      else {
        const a = g.last[0];
        const b = g.last[g.last.length - 1];
        const v = (b.y - a.y) / Math.max(1, b.t - a.t); // px/ms, + is down
        want = Math.abs(v) > 0.4 ? v < 0 : dockH > (H + tallH) / 2;
      }
      dragging = false;
      if (want !== tall) onTall?.(want);
      else {
        growing = true;
        animateDock(dockH, targetOf(mode), 180, () => (growing = false));
      }
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", up);
  }
  function follow(g) {
    const h = g.h0 - (g.y - g.y0);
    // Past either end the panel gives a little, then stops.
    const lo = H - 12;
    const hi = tallH + 12;
    writeDock(Math.max(lo, Math.min(hi, h)));
  }
  const grip = $derived({ can: canGrow, tall: tall && canGrow, start: gripStart, toggle: () => onTall?.(!tall) });

  onDestroy(() => {
    cancelAnimationFrame(tween);
    clearTimeout(settleTimer);
    clearTimeout(noteTimer);
    writeDock(0);
  });

  // ---- placement ----
  // A tablet's panel is as wide as the composer's column; a phone's is the
  // screen's.
  let box = $state(null);
  $effect(() => {
    if (!tablet || !anchor || typeof ResizeObserver === "undefined") {
      box = null;
      return;
    }
    const measure = () => {
      const r = anchor.getBoundingClientRect();
      box = { left: Math.round(r.left), width: Math.round(r.width) };
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(anchor);
    return () => ro.disconnect();
  });

  // ---- the live region ----
  // One polite line when a panel opens or changes kind; closing says nothing.
  let said = $state("");
  let saidKind = "";
  $effect(() => {
    const m = mode;
    untrack(() => {
      const kind = isPanel(m) ? (isAttach(m) ? "attach" : expressTab(m)) : "";
      if (kind && kind !== saidKind) said = kind === "attach" ? "Photos panel open" : kind === "gif" ? "GIF panel open" : "Emoji panel open";
      saidKind = kind;
    });
  });

  // A press inside the panel does not take focus from the composer's field
  // (its own search field excepted): the caret stays visible, and a field
  // under inputmode="none" losing focus would gain nothing. Scrolling is a
  // touch-action matter and is unaffected; the click still fires.
  function keepCaret(e) {
    if (!e.target.closest?.("input, textarea, select")) e.preventDefault();
  }

  const search = $derived(isSearch(shown));
  // At rest: drawn where it will stay, nothing of ours moving it. The Attach
  // panel shows Android's photo picker only then (lib/embedpicker.js).
  const resting = $derived(isPanel(shown) && shown === mode && !entering && !leaving && !holding && !growing && !dragging);
  // Full panel: fixed at H and slid by the difference while --dock-h moves,
  // so its top edge is always the composer's bottom edge. Search strip: as
  // tall as --dock-h, the keyboard covering its lower part.
  // The box is never shorter than what the composer pays for (a grown panel
  // easing down shrinks with it; one sliding in or out is slid instead).
  // Growing or shrinking in place (the grip), the box is what the composer
  // pays for, so the row stays on the bottom edge while the top follows.
  const boxH = $derived(growing || dragging ? dockH : Math.max(targetOf(shown), dockH));
  const panelStyle = $derived(
    [
      search ? `height:${dockH}px` : `height:${boxH}px;transform:translateY(${Math.max(0, boxH - dockH)}px)`,
      box ? `left:${box.left}px;width:${box.width}px;right:auto` : "",
    ].join(";"),
  );
</script>

<span class="dock-live" aria-live="polite">{said}</span>

{#if isPanel(shown)}
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div
    id="composer-dock"
    class="dock"
    onpointerdown={keepCaret}
    class:search
    class:entering
    class:leaving
    class:tablet={!!box}
    style={panelStyle}
    style:--strip-h="{stripH}px"
    style:--kb-under="{search ? kb : 0}px"
    style:--dock-pay="{payB}px"
    data-testid="composer-dock"
  >
    <!-- The bodies cross-fade on a kind change; the height does not move. -->
    {#key isAttach(shown) ? "attach" : "express"}
      <div class="dock-body" class:instant={swapIn}>
        {#if isAttach(shown)}
          {@render attach?.(shown, resting, grip)}
        {:else}
          {@render express?.(shown, { strip: search, cramped })}
        {/if}
      </div>
    {/key}
  </div>
{/if}

<style>
  .dock-live {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
  /* Part of the composer, the way a keyboard is: the composer's own ground,
     one hairline on top, and no corners, handle, scrim or shadow. Under the
     composer and under the keyboard in z-order, above the conversation. */
  .dock {
    position: fixed;
    left: 0;
    right: 0;
    bottom: 0;
    z-index: var(--z-dock);
    display: flex;
    flex-direction: column;
    background: var(--bg-2);
    border-top: 1px solid var(--hairline);
    box-sizing: border-box;
    /* The panel pays the gesture bar inside itself: nothing sits under it.
       The bar as it is with no keyboard (--dock-pay), so the panel's insides
       keep their size while a keyboard comes or goes over it. */
    padding-bottom: max(env(safe-area-inset-bottom), var(--dock-pay, 0px));
    overflow: hidden;
    contain: layout paint;
    will-change: transform;
  }
  .dock.search {
    /* The keyboard covers the strip's lower part; nothing to pay under it. */
    padding-bottom: var(--kb-under);
    transition: height var(--dur-standard) var(--ease-out);
  }
  .dock.tablet {
    border-left: 1px solid var(--hairline);
    border-right: 1px solid var(--hairline);
  }
  .dock-body {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    animation: dock-xfade var(--dur-quick) var(--ease-out);
  }
  .dock-body.instant {
    animation: none;
  }
  @keyframes dock-xfade {
    from {
      opacity: 0;
    }
  }
  :global(:root[data-motion="reduced"]) .dock-body {
    animation-duration: 80ms;
  }
  :global(:root[data-motion="reduced"]) .dock.search {
    transition: none;
  }
</style>
