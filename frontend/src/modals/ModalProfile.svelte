<script>
  import RailShell from "./RailShell.svelte";
  import { emojiName } from "../lib/emoji.js";
  import Icon from "../Icon.svelte";
  import Select from "../Select.svelte";
  import Avatar from "../Avatar.svelte";
  import Banner from "../Banner.svelte";
  import BannerStudio from "../BannerStudio.svelte";
  import GameShelf from "../GameShelf.svelte";
  import OptionRows from "../lib/kit/OptionRows.svelte";
  import { api } from "../lib/api.js";
  import { haptic } from "../lib/touch.js";
  import { S, flash } from "../lib/state.svelte.js";
  import { onDestroy, untrack } from "svelte";
  import { bioRoom, hasVisible, profileDraft } from "../lib/profilefields.js";
  import { rangefill } from "../lib/rangefill.js";
  import { pointOf } from "../lib/place.js";
  import { coverMap, mergeCovers } from "../lib/coverbackfill.js";
  import { profileNote } from "../lib/nameguard.js";
  let { identity, onSubmit, onClose } = $props();
  let name = $state(identity.displayName || "");
  let status = $state(identity.status || "");
  let emoji = $state(identity.emoji || "");
  let color = $state(identity.color || "#14a394");
  let avatar = $state(identity.avatar || "");
  // Past pictures (app/pichistory.go): this device's own, never sent
  // anywhere. Picking one puts it in the editor; Save makes it the picture
  // again, and the one it replaces takes its place in the list.
  let past = $state([]);
  api.pastPictures().then((l) => (past = l || [])).catch(() => {});
  async function forgetPast(p) {
    try {
      await api.forgetPastPicture(p.id);
      past = past.filter((x) => x.id !== p.id);
    } catch (err) {
      flash(err);
    }
  }
  let presence = $state(identity.presence || "online");
  let bio = $state(identity.bio || "");
  // Birthday is "MM-DD" — month and day only. There is no year control here
  // and never will be: Concord doesn't ask, so it can't store or leak it.
  const bday0 = /^(\d{2})-(\d{2})$/.exec(identity.birthday || "");
  let bMonth = $state(bday0 ? bday0[1] : "");
  let bDay = $state(bday0 ? bday0[2] : "");
  const MONTHS = ["January", "February", "March", "April", "May", "June", "July",
    "August", "September", "October", "November", "December"];
  // Real month lengths (Feb 29 exists — leap-day birthdays are real people).
  const MONTH_DAYS = [31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
  const dayOptions = $derived(
    Array.from({ length: bMonth ? MONTH_DAYS[+bMonth - 1] : 31 }, (_, i) => String(i + 1).padStart(2, "0")),
  );
  // Switching from a longer month can strand an impossible day (Mar 31 → Feb);
  // drop it rather than silently saving a date that never comes around.
  $effect(() => {
    if (bDay && bMonth && +bDay > MONTH_DAYS[+bMonth - 1]) bDay = "";
  });
  const birthday = $derived(bMonth && bDay ? `${bMonth}-${bDay}` : "");
  let color2 = $state(identity.color2 || "");
  let games = $state(identity.games || []);
  // Covers found by the box-art backfill while this sheet is open (lib/
  // coverbackfill.js) land on S.identity; take them here too, or the next add
  // or remove would save this copy and drop them again.
  $effect(() => {
    const found = coverMap(S.identity.games);
    const next = untrack(() => mergeCovers(games, found));
    if (next) games = next;
  });

  // This is the string another person reads aloud, or compares against a second
  // screen, to establish that you are you. Grouped in fours so an eye can hold
  // a place in it, and tappable, because selecting a run of monospace inside a
  // scrolling sheet with a fingertip is close to impossible.
  //
  // Strip the whitespace BEFORE regrouping. Fingerprints already arrive
  // space-grouped, so chunking the raw string counted those spaces as
  // characters and produced ragged runs — "YXNO  YAD U MX G3" — in the one
  // string in the app whose whole job is to be read out loud and matched
  // character for character. ProfilePopover fixed this; this copy did not.
  const fprGroups = $derived(
    (identity.fingerprint || "")
      .replace(/\s+/g, "")
      .replace(/(.{4})/g, "$1 ")
      .trim(),
  );
  let fprCopied = $state(false);
  async function copyFingerprint() {
    try {
      await navigator.clipboard?.writeText(identity.fingerprint);
      haptic("light");
      fprCopied = true;
      setTimeout(() => (fprCopied = false), 1400);
    } catch {
      /* clipboard denied — the text is still on screen to read out */
    }
  }

  // Games save immediately (like in the profile card) — independent of the
  // Save button, which commits the rest of the profile.
  async function saveGames(next) {
    games = next;
    try {
      await api.setGames(next);
    } catch {}
  }
  // The banner's gradient dials (BannerStudio owns the UI for these).
  //
  // They are all that is left of `style`. Its ring and decoration fields, the
  // `frame` and the card `effect` belonged to cosmetics this build does not
  // have; saving here writes them empty, so what an older build shows of you
  // matches what this one does. The fields stay on the wire (an older peer
  // reads an empty one as "none"), and a profile that still carries them from
  // an older build is never drawn with them.
  const st0 = identity.style || {};
  let angle = $state(Number.isFinite(st0.angle) ? st0.angle : 120);
  let fill = $state(st0.fill || "gradient");
  let bannerStudio = $state(false);
  const styleObj = $derived({ angle, fill });
  let fileInput;

  const EMOJIS = ["😀", "😎", "🦊", "🐸", "👾", "🧙", "🚀", "🌸", "⚡", "🔥", "🌙", "🎮"];
  const PRESENCES = [
    { id: "online", label: "Online", dot: "var(--presence-on)" },
    { id: "idle", label: "Idle", dot: "#f0b232" },
    { id: "dnd", label: "Do Not Disturb", dot: "#f04747" },
    { id: "invisible", label: "Invisible", dot: "var(--text-faint)" },
  ];

  // ---- crop editor ----
  // When a picture is chosen or pasted, we open a small editor (drag to
  // reposition, slider to zoom) and only bake it to a 256×256 JPEG on Apply.
  const VIEW = 200;
  const OUT = 256;
  let rawImg = $state(null); // HTMLImageElement being cropped
  let zoom = $state(1);
  let dragX = $state(0);
  let dragY = $state(0);
  let cropCanvas = $state(null);

  // A file the browser cannot draw (a text file named .png, a truncated
  // download, a format it does not decode) used to do nothing at all: no
  // cropper, no word. People clicked again and again.
  const unreadable = () => flash("That file isn't an image Concord can read — try a PNG, JPEG, GIF or WebP.", "error");
  function loadForCrop(file) {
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

  // Draw the current crop into a canvas of the given size, returning the
  // clamped drag (so callers converge on valid offsets).
  function drawCrop(canvas, size) {
    if (!rawImg || !canvas) return;
    const iw = rawImg.naturalWidth;
    const ih = rawImg.naturalHeight;
    const base = size / Math.min(iw, ih);
    const eff = base * zoom;
    const dw = iw * eff;
    const dh = ih * eff;
    const slackX = Math.max(0, (dw - size) / 2);
    const slackY = Math.max(0, (dh - size) / 2);
    const scale = size / VIEW;
    const cx = Math.max(-slackX, Math.min(slackX, dragX * scale));
    const cy = Math.max(-slackY, Math.min(slackY, dragY * scale));
    const ctx = canvas.getContext("2d");
    ctx.clearRect(0, 0, size, size);
    ctx.drawImage(rawImg, size / 2 - dw / 2 + cx, size / 2 - dh / 2 + cy, dw, dh);
  }

  // Live preview redraw.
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
    // The drag is measured in the preview's own units, which are layout
    // pixels; a raw pointer delta is visual and pans faster than the hand.
    const p = pointOf(e);
    dragX += p.x - lastX;
    dragY += p.y - lastY;
    lastX = p.x;
    lastY = p.y;
  }
  function onUp() {
    dragging = false;
  }

  function applyCrop() {
    const c = document.createElement("canvas");
    c.width = c.height = OUT;
    drawCrop(c, OUT);
    avatar = c.toDataURL("image/jpeg", 0.85);
    rawImg = null;
  }

  // ---- banner (wide header image) ----
  let banner = $state(identity.banner || "");
  let bannerInput;
  // Whether a paste should target the banner (pointer over it) vs the avatar.
  let pasteTarget = $state("avatar");

  // Downscale a chosen banner to a reasonable width so the profile broadcast
  // stays small, then store it as a JPEG data URI.
  function loadBanner(file) {
    if (!file || !file.type.startsWith("image/")) return;
    const img = new Image();
    const url = URL.createObjectURL(file);
    img.onload = () => {
      URL.revokeObjectURL(url);
      const maxW = 640;
      const scale = Math.min(1, maxW / img.naturalWidth);
      const c = document.createElement("canvas");
      c.width = Math.round(img.naturalWidth * scale);
      c.height = Math.round(img.naturalHeight * scale);
      c.getContext("2d").drawImage(img, 0, 0, c.width, c.height);
      banner = c.toDataURL("image/jpeg", 0.82);
    };
    img.onerror = () => {
      URL.revokeObjectURL(url);
      unreadable();
    };
    img.src = url;
  }

  function onPaste(e) {
    const item = [...(e.clipboardData?.items || [])].find((i) => i.type.startsWith("image/"));
    if (!item) return;
    e.preventDefault();
    if (pasteTarget === "banner") loadBanner(item.getAsFile());
    else loadForCrop(item.getAsFile());
  }

  // ---- unsaved edits ----
  // Every other Settings pane applies as you go; this one has a Save button,
  // and switching to Appearance and back used to drop the edits without a
  // word. They are kept as a draft until saved or discarded (lib/profilefields).
  const snap = () => ({
    name, status, emoji, color, avatar, presence, bio, bMonth, bDay, color2, banner, angle, fill,
  });
  function apply(v) {
    ({ name, status, emoji, color, avatar, presence, bio, bMonth, bDay, color2, banner, angle, fill } = v);
  }
  let saved = $state(snap());
  const dirty = $derived(JSON.stringify(snap()) !== JSON.stringify(saved));
  let fromDraft = $state(false);
  if (profileDraft.value) {
    apply(profileDraft.value);
    fromDraft = true;
  }
  // "Use my old picture" (MIGRATION-DISCORD 2.18) opens this editor with the
  // old name's picture in place; Save is the confirmation, as for any
  // picture. The core read and cleaned it (ChronicleLinkLookPreview).
  const prefill = untrack(() => (S.modal?.kind === "profile" && typeof S.modal.avatar === "string" ? S.modal.avatar : ""));
  if (prefill.startsWith("data:image/")) avatar = prefill;
  let discarding = false;
  onDestroy(() => {
    profileDraft.value = dirty && !discarding ? snap() : null;
  });
  function discardDraft() {
    apply(saved);
    fromDraft = false;
    profileDraft.value = null;
  }
  function cancel() {
    discarding = true;
    onClose();
  }

  const room = $derived(bioRoom(bio));
  const nameOk = $derived(hasVisible(name));
  // A profile name is never refused; where another name already holds it,
  // the field says that members there will see the mark after it
  // (MIGRATION-DISCORD 2.16).
  let nameNote = $state("");
  let noteAsk = 0;
  $effect(() => {
    const n = name.trim();
    const ask = ++noteAsk;
    if (!n || n === (identity.displayName || "").trim()) {
      nameNote = "";
      return;
    }
    const t = setTimeout(async () => {
      try {
        const c = await api.profileNameClash(n);
        if (ask === noteAsk) nameNote = profileNote(c);
      } catch {
        if (ask === noteAsk) nameNote = "";
      }
    }, 220);
    return () => clearTimeout(t);
  });
  let saving = $state(false);

  async function save() {
    if (!nameOk || room.over || saving) return;
    saving = true;
    try {
      await commit();
      saved = snap();
      fromDraft = false;
      profileDraft.value = null;
    } catch (err) {
      flash(err);
    } finally {
      saving = false;
    }
  }

  async function commit() {
    // The shell's onSubmit handler forwards only the twelve classic fields
    // (the API is positional), so birthday is committed here, and only when it
    // actually changed, to spare a double broadcast. The shell's follow-up
    // save uses the old arity, which the backend reads as "leave birthday
    // alone", so it can't wipe what we just wrote.
    if (birthday !== (identity.birthday || "")) {
      try {
        await api.setProfile(
          name.trim(), status.trim(), emoji, color, avatar, banner, presence,
          bio.trim(), color2, "", "", JSON.stringify(styleObj),
          birthday,
        );
      } catch {}
    }
    await onSubmit({
      name: name.trim(),
      status: status.trim(),
      emoji,
      color,
      avatar,
      banner,
      presence,
      bio: bio.trim(),
      color2,
      frame: "",
      effect: "",
      style: styleObj,
    });
  }
</script>

<svelte:window onpaste={onPaste} />

<RailShell title="Your profile" here="profile" {onClose}>
  <!-- ===== LIVE PREVIEW: exactly what other people see. ===== -->
  <div class="studio">
    <!-- A tall banner the avatar straddles, so the card is
         mostly art instead of mostly empty background. Hover the banner and it
         blurs behind an "Edit banner" call to action — the banner IS the
         button. -->
    <div class="pv-stage">
      <div class="pv-card">
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
      <Banner
        {banner}
        {color}
        {color2}
        style={{ angle, fill }}
        class="pv-banner banner"
        onclick={() => (bannerStudio = true)}
        title="Edit banner"
      >
        <span class="banner-edit"><Icon name="edit" size={14} /> Edit banner</span>
      </Banner>
      <div class="pv-head">
        <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
        <div
          class="pv-av"
          role="button"
          tabindex="0"
          title="Change picture"
          onpointerenter={() => (pasteTarget = "avatar")}
          onclick={() => fileInput?.click()}
        >
          <Avatar name={name || "You"} {emoji} {color} image={avatar} size={72} />
          <span class="av-edit"><Icon name="edit" size={13} /></span>
        </div>
        <div class="pv-id">
          <div class="pv-name">{name || "Your name"}</div>
          {#if status}<div class="pv-status tiny muted">{status}</div>{/if}
        </div>
        </div>
      </div>
    </div>
  </div>

  <!-- Hidden picker: clicking the avatar (or "Change picture") opens it, and a
       chosen file drops into the crop editor below. -->
  <input
    type="file"
    accept="image/*"
    bind:this={fileInput}
    style="display:none"
    onchange={(e) => {
      loadForCrop(e.target.files?.[0]);
      e.target.value = "";
    }}
  />

  {#if rawImg}
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="cropper">
      <p class="tiny muted paste-hint">Drag to reposition · slider to zoom</p>
      <div
        class="crop-view"
        onpointerdown={onDown}
        onpointermove={onMove}
        onpointerup={onUp}
        onpointercancel={onUp}
      >
        <canvas bind:this={cropCanvas} width={VIEW} height={VIEW}></canvas>
        <span class="crop-ring"></span>
      </div>
      <label class="zoom">
        <Icon name="search" size={14} />
        <input type="range" min="1" max="4" step="0.01" bind:value={zoom} use:rangefill={zoom} />
      </label>
      <div class="crop-actions">
        <!-- Not "Cancel": the pane's own Cancel (discard every edit) sits just
             below, and two Cancels a few rows apart meant different things. -->
        <button type="button" class="ghost" onclick={() => (rawImg = null)}>Discard picture</button>
        <button type="button" onclick={applyCrop}>Use picture</button>
      </div>
    </div>
  {/if}

  {#if past.length}
    <div class="past" data-testid="past-pictures">
      <span class="muted past-lab">Past pictures <span class="tiny">· on this device only</span></span>
      <div class="past-row">
        {#each past as p (p.id)}
          <span class="past-item">
            <button type="button" class="past-pick" class:on={avatar === p.image} title="Use this picture again"
              aria-label="Use this past picture again" onclick={() => (avatar = p.image)} data-testid="past-picture">
              <Avatar name={name || "You"} image={p.image} {color} size={40} />
            </button>
            <button type="button" class="past-x" title="Forget this picture" aria-label="Forget this past picture"
              onclick={() => forgetPast(p)}><Icon name="close" size={10} /></button>
          </span>
        {/each}
      </div>
    </div>
  {/if}

  <label class="field">
    <!-- Save greys out without a name; the hint says why, and says the limit
         the field otherwise enforces by silently dropping the 33rd character.
         It shares the label's line, so the field below it keeps the same air
         as every other field whether or not there is anything to say. -->
    <span class="lab-row">
      <span class="muted">Display name</span>
      <span id="name-hint" class="hint" class:bad={!nameOk}>
        <!-- The count appears near the limit (80%), not as a permanent "4/32". -->
        {#if !nameOk}A name needs at least one visible character.{:else if [...name].length >= 26}{[...name].length}/32{/if}
      </span>
    </span>
    <input
      dir="auto"
      bind:value={name}
      maxlength="32"
      placeholder="Your name"
      aria-invalid={!nameOk ? "true" : undefined}
      aria-describedby="name-hint"
    />
    {#if nameNote}<span class="name-note" role="status" data-testid="profile-name-note">{nameNote}</span>{/if}
  </label>
  <div class="field">
    <span class="muted">Availability</span>
    <OptionRows
      label="Availability"
      value={presence}
      options={PRESENCES.map((pr) => ({ value: pr.id, label: pr.label, dot: pr.dot }))}
      onChange={(v) => (presence = v)}
    />
  </div>
  <label class="field">
    <span class="muted">Status</span>
    <input dir="auto" bind:value={status} maxlength="64" placeholder="e.g. building something epic" />
  </label>
  <label class="field">
    <span class="muted">About me</span>
    <textarea
      dir="auto"
      bind:value={bio}
      rows="3"
      placeholder="A short bio — shown on your profile card"
      aria-invalid={room.over ? "true" : undefined}
      aria-describedby="bio-hint"
    ></textarea>
    <!-- Counted the way the core counts it — bytes, which is what the profile
         broadcast carries — so a non-Latin bio is told its real room instead
         of being cut to half behind a "Profile updated". -->
    <span id="bio-hint" class="hint" class:bad={room.over}>
      {#if room.over}
        {-room.left} over the limit — letters outside the Latin alphabet and emoji take more room. Shorten it to save.
      {:else if room.left < 120}
        {room.left} left
      {/if}
    </span>
  </label>
  <div class="field">
    <span class="muted">Birthday (optional)</span>
    <div class="bday-row">
      <Select
        label="Birthday month"
        placeholder="Month"
        value={bMonth}
        onPick={(v) => (bMonth = v)}
        options={[
          { value: "", label: "Month" },
          ...MONTHS.map((m, i) => ({ value: String(i + 1).padStart(2, "0"), label: m })),
        ]}
      />
      <Select
        label="Birthday day"
        placeholder="Day"
        disabled={!bMonth}
        value={bDay}
        onPick={(v) => (bDay = v)}
        options={[{ value: "", label: "Day" }, ...dayOptions.map((d) => ({ value: d, label: String(+d) }))]}
      />
      {#if bMonth || bDay}
        <button
          type="button"
          class="ghost small-btn"
          onclick={() => {
            bMonth = "";
            bDay = "";
          }}>Clear</button
        >
      {/if}
    </div>
    <p class="tiny muted">No year, ever. Your guilds see it on the day.</p>
  </div>
  <div class="field">
    <span class="muted">Shown when you have no picture</span>
    <div class="emoji-row">
      <button class="emoji" class:sel={emoji === ""} onclick={() => (emoji = "")} title="Use initials">Aa</button>
      {#each EMOJIS as e (e)}
        <button
          class="emoji"
          class:sel={emoji === e}
          aria-label={emojiName(e) || "Emoji"}
          onclick={() => (emoji = e)}>{e}</button>
      {/each}
    </div>
  </div>
  <div class="field">
    <span class="muted">Profile theme</span>
    <!-- Two colors form the card's gradient; the strip previews it live. -->
    <div
      class="theme-preview"
      style={`background:linear-gradient(120deg, ${color}, ${color2 || color})`}
    ></div>
    <div class="theme-row">
      <label class="theme-color">
        <input type="color" bind:value={color} onchange={(e) => (color = e.target.value)} />
        <span class="muted tiny">Primary</span>
      </label>
      <label class="theme-color">
        <!-- `change` as well as `input`: WebKitGTK hands the colour well to
             GTK's own chooser, which commits on dismissal and does not stream
             `input` events the way Chromium's inline picker does. Without it
             the desktop build was the one place a picked secondary colour
             never arrived. -->
        <input
          type="color"
          value={color2 || color}
          oninput={(e) => (color2 = e.target.value)}
          onchange={(e) => (color2 = e.target.value)}
        />
        <span class="muted tiny">Secondary</span>
      </label>
      {#if color2}
        <button type="button" class="ghost small-btn" onclick={() => (color2 = "")}>
          Single color
        </button>
      {/if}
    </div>
  </div>

  <div class="field">
    <!-- GameShelf renders its own "Game collection · N" header, so no field
         label here (that was a duplicate). -->
    <GameShelf games={games} editable onchange={saveGames} />
  </div>

  <div class="field verify-info">
    <span class="muted">Your fingerprint (others verify you with it)</span>
    <button class="fpr mono" onclick={copyFingerprint} title="Copy fingerprint">
      {fprGroups}
      <span class="fpr-hint">{fprCopied ? "Copied" : S.isMobile ? "Tap to copy" : "Click to copy"}</span>
    </button>
  </div>

  <div class="actions">
    {#if fromDraft && dirty}
      <span class="draft-note">
        Unsaved changes from before.
        <button type="button" class="link" onclick={discardDraft}>Discard them</button>
      </span>
    {/if}
    <button class="ghost" onclick={cancel}>Cancel</button>
    <button class="primary" onclick={save} disabled={!nameOk || room.over || saving || !dirty}>
      {saving ? "Saving…" : "Save"}
    </button>
  </div>

  {#if bannerStudio}
    <BannerStudio
      {banner}
      {color}
      {color2}
      {angle}
      onApply={(r) => {
        banner = r.banner;
        angle = r.angle;
        bannerStudio = false;
      }}
      onClose={() => (bannerStudio = false)}
    />
  {/if}
</RailShell>

<style>
  .lab-row {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }
  .name-note {
    font-size: var(--fs-small, 13px);
    line-height: 1.4;
    color: var(--text-muted);
  }
  .hint {
    margin-inline-start: auto;
    font-size: var(--fs-small);
    color: var(--text-faint);
    text-align: end;
  }
  .hint.bad {
    color: var(--danger-text);
  }
  .draft-note {
    margin-inline-end: auto;
    align-self: center;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .linkish {
    background: none;
    border: none;
    padding: 0;
    color: var(--accent-hover);
    text-decoration: underline;
    font-size: inherit;
    cursor: pointer;
  }
  .small-btn {
    font-size: 12px;
    padding: 4px 10px;
    align-self: flex-start;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    text-align: left;
    font-size: 12px;
  }
  .bday-row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  /* The two pickers share the row evenly; without this the month name sets
     the width and "Day" is left a stub. */
  .bday-row > :global(.menu-root),
  .bday-row > :global(.pick.off) {
    flex: 1;
    min-width: 0;
  }
  .theme-preview {
    height: 34px;
    border-radius: var(--radius-sm);
    margin-bottom: 6px;
  }
  .theme-row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .theme-color {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 2px;
  }
  /* ---- live preview ---- */
  .studio {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .pv-stage {
    position: relative;
  }
  .pv-card {
    position: relative;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    overflow: hidden;
    background: var(--bg-1);
    padding-bottom: var(--sp-3);
  }
  .pv-head,
  .pv-id {
    position: relative;
    z-index: 1;
  }
  .pv-card :global(.pv-banner) {
    height: 120px;
    cursor: pointer;
  }
  /* The avatar straddles the banner's bottom edge and the name sits beside it,
     so the space under the banner is used instead of left blank. */
  .pv-head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: 0 14px;
    margin-top: -34px;
  }
  .pv-id {
    padding-top: 30px; /* clears the half of the avatar that hangs down */
    min-width: 0;
  }
  .banner-edit {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    font-size: var(--fs-compact);
    font-weight: 600;
    color: #fff;
    background: rgba(0, 0, 0, 0.42);
    backdrop-filter: blur(3px);
    opacity: 0;
    transition: opacity var(--dur-standard) ease;
  }
  .pv-card :global(.pv-banner:hover .banner-edit),
  .pv-card :global(.pv-banner:focus-visible .banner-edit) {
    opacity: 1;
  }
  /* Off a mouse the banner carried NO affordance at all — it is tappable, but
     the only sign of that was a hover scrim. The avatar beside it wears a
     permanent badge, so the banner read as decoration next to something
     obviously editable. Shrink the scrim to a corner pill that is always
     visible, matching the avatar's badge without veiling the artwork. */
  @media (pointer: coarse), (max-width: 768px) {
    .banner-edit {
      inset: auto 8px 8px auto;
      opacity: 1;
      padding: 6px 10px;
      border-radius: 999px;
      background: rgba(0, 0, 0, 0.55);
      backdrop-filter: none;
    }
  }
  .pv-av {
    width: fit-content;
    padding: 3px;
    background: var(--bg-1);
    color: var(--text);
    border-radius: 50%;
    position: relative;
    z-index: 1;
    cursor: pointer;
  }
  /* Camera/edit badge on the avatar — mirrors the banner's "Edit" affordance. */
  .av-edit {
    position: absolute;
    right: 2px;
    bottom: 2px;
    width: 22px;
    height: 22px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: var(--accent);
    color: var(--accent-fg);
    border: 2px solid var(--bg-1);
    opacity: 0.9;
    transition:
      opacity var(--dur-standard) ease,
      transform var(--dur-standard) ease;
  }
  .pv-av:hover .av-edit,
  .pv-av:focus-visible .av-edit {
    opacity: 1;
    transform: scale(1.1);
  }
  .pv-name {
    font-weight: 700;
    font-size: var(--fs-body);
  }
  .pv-status {
    margin-top: 1px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pv-note {
    text-align: center;
    margin: 0;
  }
  .emoji-row {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
  }
  /* No box round each face: the grid is the faces, and the chosen one sits
     on a disc of the accent. */
  .emoji {
    background: transparent;
    border: 0;
    padding: var(--sp-1) var(--sp-2);
    min-width: 36px;
    min-height: 36px;
    font-size: 18px;
    border-radius: 999px;
    color: var(--text-muted);
    transition: transform var(--dur-standard) var(--ease-spring);
  }
  /* The sheet's touch floor made these 44 tall but left them ~32 wide, so
     thirteen targets sat with their centres 36px apart on the one axis that
     has neighbours — picking 🦊 and getting 🐸. The row already wraps, so the
     width costs a line, not a layout. */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .emoji-row {
      gap: var(--sp-2);
    }
    .emoji {
      min-width: var(--tap-min);
      display: grid;
      place-items: center;
    }
  }
  .emoji:hover {
    transform: scale(1.12);
  }
  .emoji.sel {
    background: var(--accent-soft);
    color: var(--text);
    animation: sel-pop 0.25s var(--ease-spring);
  }
  @keyframes sel-pop {
    40% {
      transform: scale(1.18);
    }
  }
  :global(:root[data-motion="reduced"]) .emoji {
    transition: none;
    animation: none;
  }
  :global(:root[data-motion="reduced"]) .emoji.sel {
    animation: none;
  }
  textarea {
    resize: vertical;
    font-family: inherit;
    font-size: var(--fs-ui);
    padding: 8px 10px;
  }
  /* Past pictures: a quiet row of faces, no frame around it. */
  .past {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    margin: var(--sp-2) 0;
  }
  .past-lab {
    font-size: var(--fs-small);
  }
  .past-row {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
  .past-item {
    position: relative;
  }
  .past-pick {
    padding: 0;
    border: 0;
    background: none;
    border-radius: 50%;
    cursor: pointer;
    outline-offset: 2px;
  }
  .past-pick.on {
    outline: 2px solid var(--accent);
  }
  .past-pick:focus-visible {
    outline: 2px solid var(--accent);
  }
  .past-x {
    position: absolute;
    top: -4px;
    right: -4px;
    display: inline-flex;
    opacity: 0.55;
    width: 18px;
    height: 18px;
    padding: 0;
    align-items: center;
    justify-content: center;
    border-radius: 50%;
    border: 1px solid var(--border);
    background: var(--bg-1);
    color: var(--text-muted);
    cursor: pointer;
  }
  .past-item:hover .past-x,
  .past-x:focus-visible {
    opacity: 1;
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
    width: 200px;
    height: 200px;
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
    border-radius: 50%;
    box-shadow: 0 0 0 2000px rgba(0, 0, 0, 0.45);
    pointer-events: none;
  }
  .zoom {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    color: var(--text-muted);
  }
  .zoom input[type="range"] {
    flex: 1;
  }
  .crop-actions {
    display: flex;
    gap: var(--sp-2);
    align-self: flex-end;
  }
  .tiny {
    font-size: var(--fs-micro);
    margin: 0;
  }
  .paste-hint {
    align-self: flex-start;
  }
  /* 11px monospace, broken at arbitrary points by word-break, was the worst
     possible treatment for the one string in the app that is read character by
     character. Grouping is done in the markup; this keeps the groups intact
     (break BETWEEN them, never inside) and gives the glyphs room to breathe. */
  .fpr {
    display: block;
    width: 100%;
    text-align: left;
    font-size: var(--fs-ui);
    line-height: 1.6;
    word-break: normal;
    overflow-wrap: break-word;
    background: transparent;
    border: 0;
    color: var(--text);
    padding: 2px 0;
    border-radius: var(--radius-sm);
  }
  .fpr:hover .fpr-hint,
  .fpr:active .fpr-hint {
    color: var(--accent-hover);
  }
  .fpr-hint {
    display: block;
    margin-top: var(--sp-1);
    font-family: var(--ui-font);
    font-size: var(--fs-small);
    letter-spacing: normal;
    color: var(--text-faint);
  }
</style>
