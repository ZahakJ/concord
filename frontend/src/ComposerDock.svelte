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
  // the search strip; attach is also told whether the panel is at rest.
  // onKbHidden: the keyboard went down by itself.
  let { mode = "none", anchor = null, attach, express, onKbHidden } = $props();

  const root = typeof document !== "undefined" ? document.documentElement : null;
  const store = typeof localStorage !== "undefined" ? localStorage : null;

  // ---- the viewport and the keyboard ----
  let vw = $state(typeof window !== "undefined" ? window.innerWidth : 411);
  let vh = $state(typeof window !== "undefined" ? window.innerHeight : 914);
  let lastKb = $state(readKb(store));
  const H = $derived(panelHeight({ vw, vh, lastKb }));
  const tablet = $derived(Math.min(vw, vh) >= 600);

  const readVar = (name) => parseFloat(root?.style.getPropertyValue(name) || "") || 0;
  let kb = $state(readVar("--kb"));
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
        shown = m;
        leaving = false;
        if (isSearch(m)) {
          cancelAnimationFrame(tween);
          writeDock(searchTarget());
        } else if (!isPanel(was) && kb <= KB_MIN && dockH === 0) {
          // From nothing: the padding and the panel rise together.
          entering = true;
          animateDock(insetB(), H, 240, () => (entering = false));
        } else {
          // From the keyboard, or another panel: in place, at once. The
          // keyboard (if any) slides away over it.
          cancelAnimationFrame(tween);
          entering = false;
          writeDock(H);
        }
        return;
      }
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
  $effect(() => {
    const h = H;
    untrack(() => {
      if (isPanel(shown) && !isSearch(shown) && isPanel(mode) && !entering && !leaving && !settleSince) writeDock(h);
    });
  });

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
  const resting = $derived(isPanel(shown) && shown === mode && !entering && !leaving && !holding);
  // Full panel: fixed at H and slid by the difference while --dock-h moves,
  // so its top edge is always the composer's bottom edge. Search strip: as
  // tall as --dock-h, the keyboard covering its lower part.
  const panelStyle = $derived(
    [
      search ? `height:${dockH}px` : `height:${H}px;transform:translateY(${Math.max(0, H - dockH)}px)`,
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
    data-testid="composer-dock"
  >
    <!-- The bodies cross-fade on a kind change; the height does not move. -->
    {#key isAttach(shown) ? "attach" : "express"}
      <div class="dock-body">
        {#if isAttach(shown)}
          {@render attach?.(shown, resting)}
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
    /* The panel pays the gesture bar inside itself: nothing sits under it. */
    padding-bottom: var(--safe-bottom);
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
