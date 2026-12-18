<script>
  // The sound studio: a shelf of sounds, and a set of sliders for making more.
  //
  // Every sound in here is a recipe — a couple of dozen numbers — never a file.
  // Which is why the shelf can be shared by pressing a button: sending one to a
  // channel sends the sound itself, and keeping one costs nothing because the
  // message already carried it.
  import { onDestroy } from "svelte";
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import Menu from "../Menu.svelte";
  import EmptyState from "../EmptyState.svelte";
  import { S, flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { haptic } from "../lib/touch.js";
  import { tooltip } from "../lib/tooltip.js";
  import { plural } from "../lib/plural.js";
  import { playRecipe, soundboardEnabled, setSoundboardEnabled } from "../lib/sounds.js";
  import {
    SFX_FIELDS,
    SFX_WAVES,
    SFX_GLYPHS,
    MAX_NAME_BYTES,
    MAX_TOTAL_MS,
    FLAG_EXP,
    FLAG_SWELL,
    STARTER_SHELF,
    encodeRecipe,
    encodeSound,
    recipeTotalMs,
    recipeGlyph,
    soundLength,
    fmtMs,
  } from "../lib/sfxrecipe.js";
  import { shelfSounds, keepSound, dropSound, shelfFull, MAX_SHELF } from "../lib/soundshelf.svelte.js";
  import { rangefill } from "../lib/rangefill.js";
  import Switch from "../Switch.svelte";
  import Tabs from "../Tabs.svelte";

  // onPick is set when the studio is opened from a voice room: there the
  // outcome is a sound to press, not a message to send.
  let { onClose, onPick = null } = $props();

  let tab = $state("shelf"); // shelf | make
  let boardOn = $state(soundboardEnabled());
  let busy = $state(false);

  // The sound on the bench. Seeded from the first starter preset so the sliders
  // open on something that makes a noise rather than on silence.
  let draft = $state({ ...STARTER_SHELF[0], name: "My sound" });

  const sounds = $derived(shelfSounds());
  const draftPayload = $derived(encodeRecipe(draft));
  const totalMs = $derived(recipeTotalMs(draft));
  const ok = $derived(!!draftPayload);

  // The sliders, in the order they make sense to turn: what it is, then how
  // long, then how much of it.
  const DIALS = ["f0", "f1", "dur", "attack", "gain", "noise", "noiseHz", "noiseQ", "reps", "gap", "step", "detune", "room"];

  function preview(recipe) {
    // force: the studio's preview is a deliberate request for a sound, so it
    // is not swallowed by the mute or by the anti-overlap gate.
    playRecipe(recipe, { force: true });
  }

  // ---- hearing the shelf ------------------------------------------------------
  //
  // Choosing between a dozen sounds meant clicking each one, and a click on a
  // shelf card is also how you audition it — so browsing was a dozen deliberate
  // presses. Hovering plays it instead, after a beat.
  //
  // The beat matters: the grid is four across, and a pointer crossing it on the
  // way to the send button would otherwise fire four sounds. 320ms of dwell is
  // "I stopped on this one" rather than "I passed over it". Fine pointers only —
  // a finger cannot hover, and on a phone the tap is already the audition.
  const HOVER_MS = 320;
  const canHover =
    typeof window !== "undefined" && !!window.matchMedia?.("(hover: hover) and (pointer: fine)")?.matches;
  let hoverTimer;
  let hovered = $state("");
  function hearOnHover(s) {
    if (!canHover) return;
    hovered = s.payload;
    clearTimeout(hoverTimer);
    hoverTimer = setTimeout(() => {
      if (hovered === s.payload) preview(s.recipe);
    }, HOVER_MS);
  }
  function stopHover(s) {
    if (hovered === s.payload) hovered = "";
    clearTimeout(hoverTimer);
  }
  onDestroy(() => clearTimeout(hoverTimer));

  function loadOntoBench(recipe) {
    draft = { ...recipe };
    tab = "make";
  }

  function keep() {
    if (!ok) return;
    if (shelfFull()) return flash(`Your shelf holds ${MAX_SHELF} sounds — remove one first`);
    keepSound(draftPayload);
    haptic("light");
    flash(`"${draft.name}" is on your shelf`, "success");
    tab = "shelf";
  }

  async function sendToChannel(payload) {
    if (busy) return;
    const chId = S.activeChannelId;
    if (!chId) return flash("Open a channel first");
    busy = true;
    try {
      await api.sendMessage(chId, encodeSound(payload), "");
      onClose();
    } catch (err) {
      flash(err);
      busy = false;
    }
  }

  function pick(payload, recipe) {
    if (onPick) {
      onPick(payload, recipe);
      onClose();
      return;
    }
    sendToChannel(payload);
  }

  function toggleBoard() {
    boardOn = !boardOn;
    setSoundboardEnabled(boardOn);
  }
</script>

<Modal title="Sounds" {onClose} wide>
  <div class="tabs">
    <Tabs
      label="Sounds"
      value={tab}
      onChange={(id) => (tab = id)}
      tabs={[
        { id: "shelf", label: "Shelf" },
        { id: "make", label: "Make one" },
      ]}
    />
  </div>

  {#if tab === "shelf"}
    {#if sounds.length}
      <p class="cap">
        {plural(sounds.length, "sound")} on this device.
        {onPick ? "Pick one to play it for the room." : "Send one and anybody who hears it can keep it."}
      </p>
      <div class="grid">
        {#each sounds as s (s.payload)}
          <div class="card">
            <button
              type="button"
              class="face"
              class:hearing={hovered === s.payload}
              onclick={() => preview(s.recipe)}
              onpointerenter={(e) => e.pointerType === "mouse" && hearOnHover(s)}
              onpointerleave={() => stopHover(s)}
              onfocus={() => hearOnHover(s)}
              onblur={() => stopHover(s)}
              aria-label={`Hear "${s.recipe.name}"`}
              use:tooltip
            >
              <span class="glyph" aria-hidden="true">{recipeGlyph(s.recipe)}</span>
              <span class="cname">{s.recipe.name}</span>
              <span class="clen">{soundLength(s.recipe)}</span>
            </button>
            <!-- One action in words, the rest in ⋯ — the pattern of a message
                 row. Three bare glyphs on each of twelve cards was thirty-six
                 icons in one dialog. The face itself still plays a preview. -->
            <div class="cacts">
              <button
                type="button"
                class="send"
                onclick={() => pick(s.payload, s.recipe)}
                disabled={busy}
                aria-label={onPick ? `Play "${s.recipe.name}" for the room` : `Send "${s.recipe.name}" to this channel`}
              >
                {onPick ? "Play" : "Send"}
              </button>
              <Menu label="More for {s.recipe.name}" icon="dots" align="right" compact>
                <button class="menu-item" onclick={() => loadOntoBench(s.recipe)}>
                  <Icon name="edit" size={13} /> Open in the editor
                </button>
                <button class="menu-item danger" onclick={() => dropSound(s.payload)}>
                  <Icon name="trash" size={13} /> Remove from the shelf
                </button>
              </Menu>
            </div>
          </div>
        {/each}
      </div>
    {:else}
      <EmptyState icon="speaker" headline="No sounds yet" sub="Sounds here are recipes — a few dozen bytes of oscillator settings, never a file. Build one and it travels by being heard.">
        {#snippet actions()}
          <button class="primary" onclick={() => (tab = "make")}>
            <Icon name="plus" size={13} /> Make one
          </button>
        {/snippet}
      </EmptyState>
    {/if}

    <button type="button" class="mute" role="switch" aria-checked={boardOn} onclick={toggleBoard}>
      <span>
        Hear sound effects
        <span class="sub">Off silences the soundboard and every sound chip, and leaves mentions and ringtones alone.</span>
      </span>
      <Switch on={boardOn} />
    </button>
  {:else}
    <div class="bench">
      <div class="row name-row">
        <label class="field grow">
          <span class="lbl">Name</span>
          <input bind:value={draft.name} maxlength={MAX_NAME_BYTES} placeholder="Airhorn of my own" />
        </label>
        <div class="field">
          <span class="lbl">Face</span>
          <div class="glyphs" role="radiogroup" aria-label="Face">
            {#each SFX_GLYPHS as g, i (g)}
              <button
                type="button"
                class="gpick"
                class:on={draft.glyph === i}
                role="radio"
                aria-checked={draft.glyph === i}
                aria-label={`Face ${i + 1}`}
                onclick={() => (draft.glyph = i)}
              >{g}</button>
            {/each}
          </div>
        </div>
      </div>

      <div class="field">
        <span class="lbl">Waveform</span>
        <div class="seg" role="radiogroup" aria-label="Waveform">
          {#each SFX_WAVES as w, i (w)}
            <button
              type="button"
              class="seg-btn"
              class:on={draft.wave === i}
              role="radio"
              aria-checked={draft.wave === i}
              onclick={() => (draft.wave = i)}
            >{w[0].toUpperCase() + w.slice(1)}</button>
          {/each}
        </div>
      </div>

      <!-- One row per parameter, generated from the same table the decoder
           validates against — so the editor physically cannot build a sound
           that would be refused on arrival. -->
      <div class="dials">
        {#each DIALS as k (k)}
          <label class="dial">
            <span class="dlbl">{SFX_FIELDS[k].label}</span>
            <input
              type="range"
              min={SFX_FIELDS[k].min}
              max={SFX_FIELDS[k].max}
              step={SFX_FIELDS[k].step || 1}
              bind:value={draft[k]}
              use:rangefill={draft[k]}
            />
            <span class="dval">{draft[k]}{SFX_FIELDS[k].unit ? ` ${SFX_FIELDS[k].unit}` : ""}</span>
          </label>
        {/each}
      </div>

      <div class="flags">
        <button
          type="button"
          class="flag"
          class:on={(draft.flags & FLAG_EXP) !== 0}
          aria-pressed={(draft.flags & FLAG_EXP) !== 0}
          onclick={() => (draft.flags ^= FLAG_EXP)}
        >Curved pitch sweep</button>
        <button
          type="button"
          class="flag"
          class:on={(draft.flags & FLAG_SWELL) !== 0}
          aria-pressed={(draft.flags & FLAG_SWELL) !== 0}
          onclick={() => (draft.flags ^= FLAG_SWELL)}
        >Build across the hits</button>
      </div>

      <p class="cap" class:bad={!ok} aria-live="polite">
        {#if totalMs > MAX_TOTAL_MS}
          {fmtMs(totalMs)} is too long — a sound has to fit in {fmtMs(MAX_TOTAL_MS)} including its repeats.
        {:else if !ok}
          Not a sound this app will play. Adjust something.
        {:else}
          {fmtMs(totalMs)}, {new TextEncoder().encode(draftPayload).length} bytes on the wire.
        {/if}
      </p>
    </div>

    <div class="actions">
      <button class="ghost" onclick={() => preview(draft)} disabled={!ok}>
        <Icon name="play" size={13} /> Hear it
      </button>
      <button class="ghost" onclick={keep} disabled={!ok}>Keep on my shelf</button>
      <button class="primary" onclick={() => pick(draftPayload, draft)} disabled={!ok || busy}>
        {onPick ? "Play for the room" : "Send to this channel"}
      </button>
    </div>
  {/if}
</Modal>

<style>
  .tabs {
    margin-bottom: var(--sp-3);
  }

  .cap {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .cap.bad {
    color: var(--warn-text);
  }

  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(132px, 1fr));
    gap: var(--sp-2);
  }
  .card {
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-1);
    overflow: hidden;
  }
  .face {
    display: grid;
    justify-items: center;
    gap: var(--sp-1);
    width: 100%;
    padding: var(--sp-3) var(--sp-2);
    border: none;
    background: transparent;
    color: var(--text);
    cursor: pointer;
  }
  .face:hover {
    background: var(--bg-3);
  }
  /* Dwelling on a card: the glyph swells over exactly the wait before it plays,
     so the sound never arrives out of nowhere — the card says it is coming. */
  .face.hearing .glyph {
    animation: hear-swell 320ms var(--ease-out) both;
  }
  @keyframes hear-swell {
    from {
      transform: scale(1);
    }
    to {
      transform: scale(1.16);
    }
  }
  :global(:root[data-motion="reduced"]) .face.hearing .glyph {
    animation: none;
  }
  .glyph {
    font-size: var(--fs-display);
    line-height: 1;
  }
  .cname {
    font-size: var(--fs-compact);
    font-weight: 600;
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .clen {
    font-size: var(--fs-tiny);
    color: var(--text-faint);
  }
  /* Shown on a card's hover or focus with a pointer, always on touch, where
     nothing hovers. */
  .cacts {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 0 var(--sp-1) var(--sp-1);
  }
  @media (pointer: fine) {
    .cacts {
      opacity: 0;
      transition: opacity var(--dur-quick) ease;
    }
    .card:hover .cacts,
    .card:focus-within .cacts {
      opacity: 1;
    }
  }
  .send {
    flex: 1;
    min-height: var(--tap-min);
    border: none;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    color: var(--text);
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  .send:disabled {
    opacity: 0.45;
  }

  .mute {
    display: flex;
    align-items: flex-start;
    gap: var(--sp-2);
    width: 100%;
    margin-top: var(--sp-4);
    padding: var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-1);
    color: var(--text);
    font-size: var(--fs-ui);
    text-align: left;
    cursor: pointer;
  }
  .mute .sub {
    display: block;
    margin-top: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }

  .bench {
    display: grid;
    gap: var(--sp-3);
  }
  .row {
    display: flex;
    gap: var(--sp-3);
    flex-wrap: wrap;
  }
  .field {
    display: grid;
    gap: var(--sp-1);
  }
  .grow {
    flex: 1;
    min-width: 180px;
  }
  .lbl {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .glyphs {
    display: flex;
    flex-wrap: wrap;
    gap: 2px;
    max-width: 340px;
  }
  .gpick {
    width: 27px;
    height: 27px;
    padding: 0;
    border: 1px solid transparent;
    border-radius: var(--radius-sm);
    background: transparent;
    cursor: pointer;
    line-height: 1;
  }
  .gpick.on {
    border-color: var(--accent);
    background: var(--accent-soft);
    color: var(--text);
  }

  /* Words, the chosen one inked and underlined: Segmented's look. */
  .seg {
    display: flex;
    gap: var(--sp-4);
  }
  .seg-btn {
    padding: var(--sp-2) 2px;
    border: none;
    border-radius: 0;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    font-weight: 500;
    cursor: pointer;
  }
  .seg-btn.on {
    color: var(--text);
    font-weight: 600;
    box-shadow: inset 0 -2px 0 var(--accent-hover);
  }

  .dials {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(230px, 1fr));
    gap: var(--sp-1) var(--sp-4);
  }
  .dial input[type="range"] {
    min-width: 0;
  }
  .dial {
    display: grid;
    grid-template-columns: 5.4rem 1fr 4.4rem;
    align-items: center;
    gap: var(--sp-2);
  }
  .dlbl {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .dval {
    font-size: var(--fs-tiny);
    color: var(--text-faint);
    text-align: right;
    font-variant-numeric: tabular-nums;
  }

  .flags {
    display: flex;
    gap: var(--sp-2);
    flex-wrap: wrap;
  }
  .flag {
    padding: var(--sp-1) var(--sp-3);
    min-height: var(--tap-min);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    background: var(--bg-2);
    color: var(--text-muted);
    font-size: var(--fs-compact);
    cursor: pointer;
  }
  .flag.on {
    border-color: var(--accent);
    background: var(--accent-soft);
    color: var(--text);
  }

  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-4);
    flex-wrap: wrap;
  }
</style>
