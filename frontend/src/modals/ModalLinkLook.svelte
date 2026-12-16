<script>
  // Use this name and picture (docs/MIGRATION-DISCORD.md 2.9). A preview of
  // the member's profile card as it will look, with two ticks, and Apply.
  // Apply is an ordinary profile change (or a nickname in this guild only),
  // never a tie to the archive: unlinking does not undo it. There is no
  // Undo; instead Apply first shows the profile before and after and asks.
  // The picture it replaces stays in the member's past pictures (Settings,
  // Your profile), on this device only. The core rebuilds what it applies
  // from the link itself; this sheet only says what to take.
  import Modal from "./Modal.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import { S, activeGuild, faceFor, flash, memberByFpr, refreshChronLinks, tintFor } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";

  let { onClose } = $props();
  const start = S.modal || {};
  const author = start.author ?? -1;
  const g = $derived(activeGuild());
  const ownerName = $derived(g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "the owner");
  const me = $derived(memberByFpr(S.identity?.fingerprint) || null);

  let pv = $state(null);
  let err = $state("");
  let takeName = $state(true);
  let where = $state("profile");
  let takePicture = $state(false);
  let sending = $state(false);
  // "choose", then "confirm": the before and after, and the last word.
  let stage = $state("choose");

  $effect(() => {
    api
      .chronicleLinkLookPreview(S.activeGuildId, author)
      .then((r) => {
        pv = r;
        takePicture = !!r?.picture;
      })
      .catch((e) => (err = String(e?.message || e)));
  });

  const shownName = $derived(takeName && pv ? pv.name : me?.name || S.displayName || "You");
  const shownImage = $derived(takePicture && pv?.picture ? pv.picture : me?.avatar || "");
  const ready = $derived(!!pv && (takeName || (takePicture && !!pv.picture)));
  // Before: the profile as it is now, here (the nickname where one is set).
  const beforeName = $derived(me?.name || S.displayName || "You");
  const beforeImage = $derived(me?.avatar || "");
  const what = $derived(takeName && takePicture && pv?.picture ? "name and picture" : takeName ? "name" : "picture");

  async function apply() {
    if (!ready) return;
    sending = true;
    err = "";
    try {
      await api.chronicleLinkUseLook(S.activeGuildId, author, takeName ? where : "", takePicture && !!pv.picture, pv.pictureHash);
      await refreshChronLinks();
      onClose();
      flash(`You now use ${pv.name}'s ${what}`, "success");
    } catch (e) {
      err = String(e?.message || e);
      stage = "choose";
    } finally {
      sending = false;
    }
  }
</script>

<Modal title="Use this name and picture" {onClose}>
  {#if !pv && !err}
    <p class="empty">Reading the link…</p>
  {:else if pv && stage === "confirm"}
    <!-- The last word: the profile before and after, side by side. Nothing
         is written until "Use them". -->
    <div class="sheet" data-testid="look-confirm">
      <p class="ask">Change your {what} to {pv.name}’s?</p>
      <div class="ba">
        <figure class="side" data-testid="look-before">
          <Avatar name={beforeName || "?"} image={beforeImage} color={me?.color || tintFor(beforeName || "?")} size={56} />
          <strong>{beforeName}</strong>
          <figcaption>Now</figcaption>
        </figure>
        <span class="arrow" aria-hidden="true"><Icon name="chevron" size={16} /></span>
        <figure class="side" data-testid="look-after">
          <Avatar name={shownName || "?"} image={shownImage} color={me?.color || tintFor(shownName || "?")} size={56} />
          <strong>{shownName}</strong>
          <figcaption>
            {#if takeName && where === "guild"}In {g?.name || "this guild"}{:else}Everywhere{/if}
          </figcaption>
        </figure>
      </div>
      <p class="hint">
        {#if takePicture && pv.picture}Your current picture stays in Settings, Your profile, under past pictures, on this device only.{/if}
        There is no undo; you can change your profile again at any time.
      </p>
      {#if err}<p class="err" role="alert">{err}</p>{/if}
      <div class="actions">
        <button type="button" class="ghost" onclick={() => (stage = "choose")} disabled={sending}>Back</button>
        <button type="button" class="primary" disabled={sending} onclick={apply} data-testid="look-confirm-apply">
          {sending ? "Applying…" : `Use ${what === "name and picture" ? "them" : "it"}`}
        </button>
      </div>
    </div>
  {:else if pv}
    <div class="sheet" data-testid="look-sheet">
      <!-- The profile card as it will look. -->
      <div class="preview" data-testid="look-preview">
        <Avatar name={shownName || "?"} image={shownImage} color={me?.color || tintFor(shownName || "?")} size={72} />
        <div class="pw">
          <strong data-testid="look-preview-name">{shownName}</strong>
          <span class="kicker">
            {#if takeName && where === "guild"}Name only in {g?.name || "this guild"}{takePicture && pv.picture ? ", picture everywhere" : ""}{:else}Your profile, everywhere{/if}
          </span>
        </div>
      </div>

      <label class="tick">
        <input type="checkbox" bind:checked={takeName} data-testid="look-take-name" />
        <span class="tw">
          <span class="tt">Name: <strong>{pv.name}</strong></span>
          {#if takeName}
            <span class="where" role="radiogroup" aria-label="Where the name goes">
              <label><input type="radio" name="where" value="profile" bind:group={where} /> My profile, everywhere</label>
              <label><input type="radio" name="where" value="guild" bind:group={where} data-testid="look-where-guild" /> Only in {g?.name || "this guild"}</label>
            </span>
          {/if}
        </span>
      </label>

      <label class="tick" class:off={!pv.picture}>
        <input type="checkbox" bind:checked={takePicture} disabled={!pv.picture} data-testid="look-take-picture" />
        <span class="tw">
          <span class="tt">Picture</span>
          {#if !pv.picture}
            <span class="hint">The archive has no picture for {pv.name}. You can upload one in your profile as anyone does.</span>
          {:else}
            <span class="hint">
              {pv.source === "owner"
                ? `The full-size picture ${ownerName} attached from the export.`
                : "The archive's small portrait; it may look soft at this size."}
              This changes your picture in every guild and conversation.
            </span>
          {/if}
        </span>
      </label>

      <p class="note">
        <Icon name="info" size={12} />
        <span>An ordinary profile change. It does not follow the archive or the link, and unlinking does not undo it.
          Your banner, bio, colours and frame stay as they are.</span>
      </p>
      {#if err}<p class="err" role="alert">{err}</p>{/if}
      <div class="actions">
        <button type="button" class="ghost cancel" onclick={onClose}>Cancel</button>
        <button type="button" class="primary" disabled={!ready} onclick={() => (stage = "confirm")} data-testid="look-apply">Apply…</button>
      </div>
    </div>
  {:else}
    <p class="err" role="alert">{err}</p>
  {/if}
</Modal>

<style>
  .sheet {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .preview {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-3);
    border-radius: var(--radius-lg, 14px);
    background: var(--bg-2);
    border: 1px solid var(--border);
  }
  .pw {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }
  .pw strong {
    font-size: var(--fs-title, 17px);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .kicker {
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .tick {
    display: flex;
    gap: var(--sp-2);
    align-items: flex-start;
    cursor: pointer;
  }
  .tick.off {
    cursor: default;
  }
  .tick input[type="checkbox"] {
    margin-top: 3px;
    accent-color: var(--accent);
  }
  .tw {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    min-width: 0;
  }
  .tt {
    font-size: var(--fs-ui);
  }
  .where {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .where label {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    cursor: pointer;
  }
  .where input {
    accent-color: var(--accent);
  }
  .hint {
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-faint);
  }
  .note {
    margin: 0;
    display: flex;
    gap: var(--sp-2);
    align-items: flex-start;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .note :global(svg) {
    flex-shrink: 0;
    margin-top: 3px;
  }
  .empty {
    color: var(--text-muted);
  }
  .ask {
    margin: 0;
    font-size: var(--fs-ui);
  }
  .ba {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-4, 20px);
    padding: var(--sp-2) 0;
  }
  .side {
    margin: 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-1);
    min-width: 0;
    max-width: 40%;
  }
  .side strong {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .side figcaption {
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .arrow {
    color: var(--text-faint);
  }
  .err {
    margin: 0;
    font-size: var(--fs-small);
    color: var(--danger-text);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
  }
</style>
