<script>
  // WindowList — a list that renders only the rows near the viewport
  // (docs/SETTINGS-DESIGN.md §Kit). Rows have known heights (`height(item)`,
  // e.g. 48 for a compact row, 36 for a section header), so the offsets are
  // exact and nothing jumps. The scroller is the nearest scrolling ancestor
  // (the settings pane or the phone page), not the list itself, so the page's
  // sticky bar and title keep working.
  //
  //   items       the flat list (rows and headers alike)
  //   key         item => unique key
  //   height      item => px
  //   row         snippet(item, index)
  //   overscan    px rendered beyond the viewport on each side
  //   label, role passed to the container
  let { items, key, height, row, overscan = 600, label = undefined, role = "list" } = $props();

  let box = $state(null);
  let top = $state(0); // the viewport's top, in list coordinates
  let view = $state(800);

  const offsets = $derived.by(() => {
    const o = new Array(items.length + 1);
    o[0] = 0;
    for (let i = 0; i < items.length; i++) o[i + 1] = o[i] + height(items[i]);
    return o;
  });
  const total = $derived(offsets[items.length]);

  // first index whose bottom is below y
  function find(y) {
    let lo = 0,
      hi = items.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (offsets[mid + 1] <= y) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }
  const first = $derived(find(Math.max(0, top - overscan)));
  const last = $derived(Math.min(items.length, find(top + view + overscan) + 1));

  function scrollerOf(el) {
    for (let n = el.parentElement; n; n = n.parentElement) {
      const o = getComputedStyle(n).overflowY;
      if (o === "auto" || o === "scroll") return n;
    }
    return null;
  }

  $effect(() => {
    if (!box) return;
    const sc = scrollerOf(box);
    const measure = () => {
      const r = box.getBoundingClientRect();
      const s = sc ? sc.getBoundingClientRect() : { top: 0, height: window.innerHeight };
      top = s.top - r.top;
      view = s.height;
    };
    measure();
    const target = sc || window;
    target.addEventListener("scroll", measure, { passive: true });
    window.addEventListener("resize", measure);
    const ro = new ResizeObserver(measure);
    if (sc) ro.observe(sc);
    return () => {
      target.removeEventListener("scroll", measure);
      window.removeEventListener("resize", measure);
      ro.disconnect();
    };
  });
</script>

<div class="k-win" bind:this={box} {role} aria-label={label} style:block-size="{total}px">
  <div class="k-win-in" style:transform="translateY({offsets[first]}px)">
    {#each items.slice(first, last) as item, j (key(item))}
      {@render row(item, first + j)}
    {/each}
  </div>
</div>

<style>
  .k-win {
    position: relative;
    flex: none;
  }
  .k-win-in {
    display: flex;
    flex-direction: column;
    will-change: transform;
  }
</style>
