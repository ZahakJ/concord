<script>
  // A group DM's photo: pick a picture, crop it square, and every member's
  // device shows it in place of the member collage. Any member may change it,
  // as any member may rename the group. The core holds it to the avatar's
  // rules (a png/jpeg/gif/webp data URI of at most 64 KB), so it is baked here
  // to a 256×256 square: a PNG when that fits, which keeps a logo's
  // transparency, otherwise a JPEG stepped down until it does.
  import Modal from "./Modal.svelte";
  import GroupAvatar from "../GroupAvatar.svelte";
  import Icon from "../Icon.svelte";
  import { api } from "../lib/api.js";
  import { S, refreshGuilds, flash } from "../lib/state.svelte.js";
  import { rangefill } from "../lib/rangefill.js";
  import { pointOf } from "../lib/place.js";

  let { guildId, onClose } = $props();

  const g = $derived(S.guilds.find((x) => x.id === guildId));
  const current = $derived(g?.icon || "");

  const VIEW = 240;
  const OUT = 256;
  const MAX_CHARS = 64 * 1024; // the core's maxAvatarBytes

  let rawImg = $state(null);
  let zoom = $state(1);
  let dragX = $state(0);
  let dragY = $state(0);
  let cropCanvas = $state(null);
  let fileInput = $state(null);
  let busy = $state(false);
  let dropping = $state(false);

  const unreadable = () => flash("That file isn't an image Concord can read — try a PNG, JPEG, GIF or WebP.", "error");

  function load(file) {
    if (!file) return;
    if (!file.type.startsWith("image/")) return unreadable();
    const img = new Image();
    const url = URL.createObjectURL(file);
    img.onload = () => {
      URL.revokeObjectURL(url);
      rawImg = img;
      zoom = 1;
      dragX = 0;
      dragY = 0;
    };
    img.onerror = () => {
      URL.revokeObjectURL(url);
      unreadable();
    };
    img.src = url;
  }

  // Draw the crop into a canvas of the given size. The drag is kept in preview
  // units and clamped, so the picture always covers the square.
  function drawCrop(canvas, size, fill = "") {
    if (!rawImg || !canvas) return;
    const iw = rawImg.naturalWidth;
    const ih = rawImg.naturalHeight;
    const eff = (size / Math.min(iw, ih)) * zoom;
    const dw = iw * eff;
    const dh = ih * eff;
    const slackX = Math.max(0, (dw - size) / 2);
    const slackY = Math.max(0, (dh - size) / 2);
    const scale = size / VIEW;
    const cx = Math.max(-slackX, Math.min(slackX, dragX * scale));
    const cy = Math.max(-slackY, Math.min(slackY, dragY * scale));
    const ctx = canvas.getContext("2d");
    ctx.clearRect(0, 0, size, size);
    if (fill) {
      ctx.fillStyle = fill;
      ctx.fillRect(0, 0, size, size);
    }
    ctx.imageSmoothingQuality = "high";
    ctx.drawImage(rawImg, size / 2 - dw / 2 + cx, size / 2 - dh / 2 + cy, dw, dh);
  }

  $effect(() => {
    zoom;
    dragX;
    dragY;
    rawImg;
    drawCrop(cropCanvas, VIEW);
  });

  let dragging = false;
  let lastX = 0;
  let lastY = 0;
  function onDown(e) {
    dragging = true;
    const p = pointOf(e);
    lastX = p.x;
    lastY = p.y;
    e.currentTarget.setPointerCapture?.(e.pointerId);
  }
  function onMove(e) {
    if (!dragging) return;
    const p = pointOf(e);
    dragX += p.x - lastX;
    dragY += p.y - lastY;
    lastX = p.x;
    lastY = p.y;
  }
  function onUp() {
    dragging = false;
  }
  function onWheel(e) {
    e.preventDefault();
    zoom = Math.min(4, Math.max(1, zoom - e.deltaY * 0.002));
  }

  function bake() {
    const c = document.createElement("canvas");
    c.width = c.height = OUT;
    drawCrop(c, OUT);
    const png = c.toDataURL("image/png");
    if (png.length <= MAX_CHARS) return png;
    // JPEG has no alpha: lay the crop on white so a transparent logo does not
    // turn black.
    drawCrop(c, OUT, "#fff");
    for (const q of [0.88, 0.8, 0.7, 0.6, 0.5]) {
      const jpg = c.toDataURL("image/jpeg", q);
      if (jpg.length <= MAX_CHARS) return jpg;
    }
    return "";
  }

  async function apply(uri) {
    if (busy) return;
    busy = true;
    try {
      await api.setDMIcon(guildId, uri);
      await refreshGuilds();
      onClose();
    } catch (err) {
      flash(err);
      busy = false;
    }
  }

  function save() {
    const uri = bake();
    if (!uri) return flash("That picture is too detailed to fit — try another one.", "error");
    apply(uri);
  }

  function onDrop(e) {
    e.preventDefault();
    dropping = false;
    load(e.dataTransfer?.files?.[0]);
  }
  function onPaste(e) {
    const item = [...(e.clipboardData?.items || [])].find((i) => i.type.startsWith("image/"));
    if (item) load(item.getAsFile());
  }
</script>

<svelte:window onpaste={onPaste} />

<Modal title="Group photo" {onClose}>
  <input
    type="file"
    accept="image/*"
    bind:this={fileInput}
    hidden
    onchange={(e) => {
      load(e.target.files?.[0]);
      e.target.value = "";
    }}
  />

  {#if rawImg}
    <div class="cropper">
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <div
        class="crop-view"
        style="width:{VIEW}px;height:{VIEW}px"
        onpointerdown={onDown}
        onpointermove={onMove}
        onpointerup={onUp}
        onpointercancel={onUp}
        onwheel={onWheel}
        data-testid="group-photo-crop"
      >
        <canvas bind:this={cropCanvas} width={VIEW} height={VIEW}></canvas>
        <span class="crop-ring"></span>
      </div>
      <p class="hint">Drag to move · slide to zoom</p>
      <label class="zoom">
        <Icon name="search" size={14} />
        <input type="range" min="1" max="4" step="0.01" bind:value={zoom} use:rangefill={zoom} aria-label="Zoom" />
      </label>
    </div>
    <div class="actions">
      <button class="ghost" onclick={() => (rawImg = null)} disabled={busy}>Back</button>
      <button class="primary" onclick={save} disabled={busy}>Save photo</button>
    </div>
  {:else}
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div
      class="stage"
      class:dropping
      ondragover={(e) => {
        e.preventDefault();
        dropping = true;
      }}
      ondragleave={() => (dropping = false)}
      ondrop={onDrop}
    >
      <button class="face" onclick={() => fileInput?.click()} aria-label="Choose a photo" disabled={busy}>
        <GroupAvatar faces={g?.dmFaces || []} image={current} size={112} />
        <span class="badge"><Icon name="image" size={16} /></span>
      </button>
      <div class="name">{g?.name || "Group"}</div>
      <p class="muted">
        {current
          ? "Everyone in the group sees this photo."
          : "Give the group a face of its own. Everyone in it will see the photo."}
      </p>
    </div>
    <div class="actions">
      {#if current}
        <button class="ghost danger" onclick={() => apply("")} disabled={busy}>Remove photo</button>
      {/if}
      <span class="grow"></span>
      <button class="ghost" onclick={onClose}>Cancel</button>
      <button class="primary" onclick={() => fileInput?.click()} disabled={busy}>
        {current ? "Change photo" : "Choose photo"}
      </button>
    </div>
  {/if}
</Modal>

<style>
  .stage {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-4) var(--sp-3) var(--sp-3);
    border: 1px dashed transparent;
    border-radius: var(--radius-md);
    transition: border-color var(--dur-quick) ease, background var(--dur-quick) ease;
  }
  .stage.dropping {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 8%, transparent);
  }
  .face {
    position: relative;
    padding: 0;
    border: 0;
    background: none;
    border-radius: var(--avatar-radius, 50%);
    cursor: pointer;
    box-shadow: 0 6px 24px color-mix(in srgb, #000 22%, transparent);
    transition: transform var(--dur-quick) ease;
  }
  .face:hover {
    transform: scale(1.03);
  }
  .face:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 3px;
  }
  .badge {
    position: absolute;
    right: -2px;
    bottom: -2px;
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    border-radius: 50%;
    background: var(--accent);
    color: var(--accent-fg);
    box-shadow: 0 0 0 3px var(--bg-2, var(--bg-1));
  }
  .name {
    margin-top: var(--sp-1);
    font-weight: 600;
    font-size: var(--fs-title, 1.05rem);
    text-align: center;
    overflow-wrap: anywhere;
  }
  .muted {
    margin: 0;
    max-width: 32ch;
    text-align: center;
    font-size: var(--fs-ui);
    color: var(--text-muted);
  }
  .cropper {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 10px;
    padding: var(--sp-3);
    background: var(--bg-0);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }
  .crop-view {
    position: relative;
    max-width: 100%;
    border-radius: var(--radius-sm);
    overflow: hidden;
    cursor: grab;
    touch-action: none;
    background: var(--bg-1);
  }
  .crop-view:active {
    cursor: grabbing;
  }
  .crop-view canvas {
    display: block;
  }
  .crop-ring {
    position: absolute;
    inset: 0;
    border-radius: var(--avatar-radius, 50%);
    box-shadow:
      0 0 0 2000px rgba(0, 0, 0, 0.5),
      inset 0 0 0 2px rgba(255, 255, 255, 0.85);
    pointer-events: none;
  }
  .hint {
    margin: 0;
    font-size: var(--fs-micro);
    color: var(--text-muted);
  }
  .zoom {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    max-width: 260px;
    color: var(--text-muted);
  }
  .zoom input[type="range"] {
    flex: 1;
  }
  .actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }
  .grow {
    flex: 1;
  }
  .danger {
    color: var(--danger);
  }
</style>
