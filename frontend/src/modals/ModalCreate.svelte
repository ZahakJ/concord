<script>
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import GuildHead from "./GuildHead.svelte";
  import { S } from "../lib/state.svelte.js";
  import { untrack } from "svelte";
  import { GUILD_NAME_MAX } from "../lib/limits.js";
  import { pickImageFile } from "../lib/pickimage.js";
  import {
    GUILD_TEMPLATES,
    EMPTY_TEMPLATE,
    templateSummary,
  } from "../lib/guildtemplates.js";
  let {
    onSubmit,
    onClose,
    title = "Create a guild",
    hint = "A guild is your own end-to-end encrypted place: its people and its channels.",
    placeholder = "Guild name",
    // The same dialog renames a guild; its button and starting text follow.
    confirmLabel = "",
    initial = "",
  } = $props();
  let name = $state(untrack(() => initial));

  // This dialog is reused for categories and renames (App.svelte passes a
  // custom title) — everything below the name field only makes sense for a new
  // guild, and a rename dialog offering a channel template would be absurd.
  const isGuild = title === "Create a guild";
  // The primary names what it makes: "Create guild", "Create category".
  const verb = $derived(confirmLabel || title.replace(/^Create an? /, "Create "));

  let icon = $state("");
  let description = $state("");
  let template = $state(EMPTY_TEMPLATE);
  let iconError = $state("");

  // The description is optional and most guilds never have one: a link until
  // it is asked for, not a box that dominates the form.
  let descOpen = $state(false);

  function submit() {
    if (!name.trim()) return;
    // The category/rename callers still take a bare string: one dialog, two
    // contracts, and the object shape is the one the guild path wants.
    if (!isGuild) return onSubmit(name);
    onSubmit({ name: name.trim(), icon, description: description.trim(), template });
  }
</script>

<Modal {title} {onClose} size={isGuild ? "lg" : ""}>
  {#if isGuild}
    <!-- The face beside the name: a live preview of the rail tile, and the
         icon control. The name is said once, in the field that sets it. -->
    <GuildHead
      g={{ id: "", name, icon }}
      color="var(--accent)"
      pickLabel={icon ? "Change guild icon" : "Choose a guild icon"}
      onPick={() => pickImageFile((v) => ((icon = v), (iconError = "")), (m) => (iconError = m))}
    >
      <label class="fld">
        <span class="lbl">{placeholder}</span>
        <!-- No autofocus on a phone: the keyboard opening mid slide-up makes
             the sheet jump. The field is one tap away. -->
        <input
          bind:value={name}
          autofocus={!S.isMobile}
          maxlength={GUILD_NAME_MAX}
          placeholder="Lantern Makers"
          onkeydown={(e) => e.key === "Enter" && name.trim() && submit()}
        />
      </label>
    </GuildHead>
    {#if icon || iconError || !descOpen}
      <div class="under">
        {#if !descOpen}
          <button type="button" class="link" onclick={() => (descOpen = true)}>
            <Icon name="plus" size={12} /> Add description
          </button>
        {/if}
        {#if icon}
          <button type="button" class="link" onclick={() => (icon = "")}>Remove icon</button>
        {/if}
        {#if iconError}
          <span class="err" role="status">{iconError}</span>
        {/if}
      </div>
    {/if}
    {#if descOpen}
      <label class="fld">
        <span class="lbl">Description <span class="opt">optional</span></span>
        <!-- svelte-ignore a11y_autofocus -->
        <textarea bind:value={description} maxlength="200" rows="2" autofocus placeholder="What's this guild for?"></textarea>
      </label>
    {/if}

    <div class="fld">
      <span class="lbl">Start with</span>
      <!-- Compact tiles: an icon, the name, and the rooms it makes on one
           line. Every tile is the same height, so the grid is a grid. -->
      <div class="tpl-grid" role="radiogroup" aria-label="Starter layout">
        {#each GUILD_TEMPLATES as t (t.id)}
          {@const sum = templateSummary(t)}
          <button
            type="button"
            class="tpl"
            class:sel={template === t.id}
            role="radio"
            aria-checked={template === t.id}
            title={sum}
            onclick={() => (template = t.id)}
          >
            <span class="tpl-ic" aria-hidden="true"><Icon name={t.icon} size={16} /></span>
            <span class="tpl-txt">
              <strong>{t.name}</strong>
              <span class="tpl-sum">{sum}</span>
            </span>
            <span class="tpl-mark" aria-hidden="true"><Icon name="check" size={11} /></span>
          </button>
        {/each}
      </div>
      <p class="muted tiny">Anything a template makes can be renamed or deleted later.</p>
    </div>
  {:else}
    <p class="muted">{hint}</p>
    <label class="fld">
      <span class="lbl">{placeholder}</span>
      <input
        bind:value={name}
        autofocus={!S.isMobile}
        maxlength={GUILD_NAME_MAX}
        onkeydown={(e) => e.key === "Enter" && name.trim() && submit()}
      />
    </label>
  {/if}

  <div class="actions">
    <button class="ghost cancel" onclick={onClose}>Cancel</button>
    <button class="primary" onclick={submit} disabled={!name.trim() || (!!initial && name.trim() === initial)}>{verb}</button>
  </div>
</Modal>

<style>
  p {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.5;
  }
  .tiny {
    font-size: var(--fs-small);
  }
  .under {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2) var(--sp-4);
    margin-top: calc(-1 * var(--sp-1));
  }
  .under .link {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-compact);
  }
  .err {
    font-size: var(--fs-small);
    color: var(--danger-text);
  }
  .fld {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .lbl {
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text);
  }
  .opt {
    font-weight: 500;
    color: var(--text-faint);
  }
  textarea {
    resize: vertical;
    min-height: 48px;
  }
  .tpl-grid {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: var(--sp-2);
  }
  @media (max-width: 560px) {
    .tpl-grid {
      grid-template-columns: 1fr;
    }
  }
  .tpl {
    position: relative;
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-width: 0;
    padding: var(--sp-3);
    text-align: left;
    background: var(--bg-2);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    color: var(--text);
    transition: border-color var(--dur-quick) ease;
  }
  @media (pointer: fine) {
    .tpl:hover {
      border-color: var(--border-strong);
    }
  }
  /* Selected: a 2px ring in the accent and the tick, as an inset shadow so
     the tile does not grow and the grid does not twitch. */
  .tpl.sel {
    border-color: transparent;
    box-shadow: inset 0 0 0 2px var(--accent-hover);
  }
  .tpl-ic {
    flex: none;
    width: 34px;
    height: 34px;
    display: grid;
    place-items: center;
    border-radius: 10px;
    color: var(--text-muted);
    background: var(--bg-3);
    transition:
      background var(--dur-quick) ease,
      color var(--dur-quick) ease;
  }
  .tpl.sel .tpl-ic {
    color: var(--accent-fg);
    background: var(--accent);
  }
  .tpl-txt {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding-right: var(--sp-4);
  }
  .tpl-txt strong {
    font-size: var(--fs-ui);
    font-weight: 650;
  }
  .tpl-sum {
    font-size: var(--fs-small);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .tpl-mark {
    position: absolute;
    top: 8px;
    right: 8px;
    width: 18px;
    height: 18px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: var(--accent);
    color: var(--accent-fg);
    transform: scale(0);
    transition: transform var(--dur-quick) var(--ease-spring);
  }
  .tpl.sel .tpl-mark {
    transform: scale(1);
  }
  :global(:root[data-motion="reduced"]) .tpl,
  :global(:root[data-motion="reduced"]) .tpl-ic,
  :global(:root[data-motion="reduced"]) .tpl-mark {
    transition: none;
  }
</style>
