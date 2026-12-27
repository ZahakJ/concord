<script>
  // One post. Its words are data: the message renderer escapes them before it
  // adds anything, and its pictures come from the core, never from the text.
  import { tick } from "svelte";
  import Icon from "../Icon.svelte";
  import SocialPicture from "./SocialPicture.svelte";
  import SocialUnheard from "./SocialUnheard.svelte";
  import { openContextMenu } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { renderMarkdown } from "../lib/markdown.js";
  import { highlightCode } from "../lib/highlight.js";
  import { relTime, absTime } from "../lib/forum.js";
  import { humanError } from "../lib/errors.js";
  import { pushLayer } from "../lib/navstack.svelte.js";
  import { pictures } from "../lib/socialpics.js";
  import { MAX_TEXT, bytesOf, nameOf, postText, postTime } from "../lib/social.js";

  // onchanged is told what the person must know of a change, "" if nothing.
  let { post, person, now, onperson, onchanged, onpicture } = $props();

  const own = $derived(!post.author);
  const name = $derived(nameOf(person));
  const html = $derived(post.text ? renderMarkdown(postText(post.text)) : "");

  let mode = $state(""); // "" | edit | erase
  let draft = $state("");
  let busy = $state(false);
  let failed = $state("");
  let more = $state(null); // the options button
  // leave gives up or ends the edit or the erase, and puts the focus back.
  async function leave() {
    mode = "";
    await tick();
    more?.focus();
  }
  let asking = $state(false); // the edit is held: this device may be out of date
  // Escape and the system back give up the edit or the erase, not the screen.
  $effect(() => {
    if (mode) return pushLayer("social-post", leave);
  });

  function menu(e) {
    openContextMenu(
      e,
      [
        { label: "Edit", icon: "edit", onClick: () => ((draft = post.text), (failed = ""), (asking = false), (mode = "edit")) },
        { label: "Erase", icon: "trash", danger: true, onClick: () => ((failed = ""), (mode = "erase")) },
      ],
      { anchorEl: e.currentTarget },
    );
  }

  const tooLong = $derived(bytesOf(draft) > MAX_TEXT);

  async function save(e, unheard = false) {
    e?.preventDefault();
    if (busy || tooLong) return;
    busy = true;
    failed = "";
    try {
      asking = false;
      const res = await api.socialEdit(post.id, draft, unheard);
      leave();
      await onchanged(res?.unsent ? "Edited here. No store has the edit yet, so your contacts still see the post as it was." : "");
    } catch (err) {
      if (err?.code === "social-unheard") asking = true;
      else failed = `Not saved: ${humanError(err)}`;
    } finally {
      busy = false;
    }
  }

  async function erase() {
    busy = true;
    failed = "";
    try {
      const res = await api.socialErase(post.id);
      pictures.forget(`/${post.id}/`);
      await onchanged(res?.unsent ? "Erased here. Your store has not been told yet, so your contacts may still see it." : "");
    } catch (err) {
      failed = `Not erased: ${humanError(err)}`;
    } finally {
      busy = false;
    }
  }

  // A spoiler opens on click or Enter, as in a message.
  function reveal(e) {
    const spoiler = e.target.closest?.(".spoiler");
    if (!spoiler || spoiler.classList.contains("revealed")) return;
    e.preventDefault();
    spoiler.classList.add("revealed");
  }
  const revealKey = (e) => (e.key === "Enter" || e.key === " ") && reveal(e);

  const focus = (node) => {
    node.focus();
    // The buttons under what was just opened come into view with it.
    node.closest("form, .confirm")?.scrollIntoView?.({ block: "nearest" });
  };
</script>

<article class="post" aria-label={own ? "Your post" : `Post by ${name}`}>
  <header>
    <SocialPicture face author={post.author} hasPic={!!person?.pic} look={person?.face} {name} size={36} />
    <div class="who">
      <!-- A contact may call themselves "You": the mark is not a name. -->
      <button type="button" class="name" onclick={() => onperson(post.author)}>{own ? person?.name || "You" : name}</button>
      {#if own}<span class="own">Your post</span>{/if}
      {#if postTime(post.at)}
        <time datetime={postTime(post.at)} title={absTime(post.at * 1e9)}>
          {relTime(post.at * 1e9, now)}
        </time>
      {/if}
    </div>
    {#if own}
      <button bind:this={more} type="button" class="iconbtn more" aria-label="Post options" aria-haspopup="menu" onclick={menu}>
        <Icon name="dots" size={18} />
      </button>
    {/if}
  </header>

  {#if mode === "edit"}
    <form class="edit" onsubmit={save}>
      <textarea bind:value={draft} rows="3" aria-label="Post text" use:focus></textarea>
      {#if asking}
        <SocialUnheard verb="Save anyway" {busy} onyes={() => save(null, true)} onno={() => (asking = false)} />
      {/if}
      <div class="row">
        {#if tooLong}<span class="warn" role="status">Too long</span>{/if}
        <button type="button" class="link" onclick={leave}>Cancel</button>
        <button type="submit" class="primary" disabled={busy || tooLong}>{busy ? "Saving…" : "Save"}</button>
      </div>
    </form>
  {:else if html}
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <!-- svelte-ignore a11y_click_events_have_key_events -->
    <div class="md text" use:highlightCode={post.text} onclick={reveal} onkeydown={revealKey}>{@html html}</div>
  {/if}

  {#if post.pictures.length}
    <div class="shots" class:many={post.pictures.length > 1}>
      {#each post.pictures as p, i (i)}
        <SocialPicture
          author={post.author}
          post={post.id}
          n={i}
          w={p.w}
          h={p.h}
          alt="Picture {i + 1} of {post.pictures.length} from {own ? 'you' : name}"
          onopen={() => onpicture(post, i)}
        />
      {/each}
    </div>
  {/if}

  {#if mode === "erase"}
    <div class="confirm" role="group" aria-label="Erase this post?">
      <p>Erase this post? Someone who already read it may keep a copy.</p>
      <div class="row">
        <button type="button" class="link" onclick={leave} use:focus>Keep it</button>
        <button type="button" class="ghost danger" disabled={busy} onclick={erase}>{busy ? "Erasing…" : "Erase"}</button>
      </div>
    </div>
  {/if}
  {#if failed}<p class="warn" role="alert">{failed}</p>{/if}
</article>

<style>
  .post {
    padding: var(--sp-4) 0;
    border-top: 1px solid var(--border);
  }
  header {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .who {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0 var(--sp-2);
  }
  .name {
    min-height: 24px;
    max-width: 100%;
    padding: 0;
    border: 0;
    background: none;
    color: var(--text);
    font: inherit;
    font-size: var(--fs-ui);
    font-weight: 650;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    cursor: pointer;
  }
  .name:hover {
    text-decoration: underline;
  }
  .own {
    padding: 0 6px;
    border-radius: var(--radius-sm);
    background: var(--accent-soft);
    font-size: var(--fs-small);
    color: var(--text);
  }
  time {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .more {
    flex: none;
  }
  .text {
    margin-top: var(--sp-2);
    unicode-bidi: plaintext;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    line-height: 1.5;
    user-select: text;
  }
  .shots {
    display: grid;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }
  .shots.many {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .edit {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    margin-top: var(--sp-2);
  }
  .edit textarea {
    width: 100%;
    box-sizing: border-box;
    resize: vertical;
  }
  .row {
    display: flex;
    justify-content: flex-end;
    align-items: center;
    gap: var(--sp-3);
  }
  .confirm {
    margin-top: var(--sp-3);
  }
  .confirm p {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .warn {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    color: var(--danger);
  }
  @media (pointer: coarse) {
    .name,
    .row button,
    .more {
      min-height: 44px;
    }
    .more {
      min-width: 44px;
    }
  }
</style>
