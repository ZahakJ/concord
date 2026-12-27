<script module>
  // The post being written outlives the screen: leaving it mid-post must not
  // lose the words or let them be posted twice. The words are also kept in
  // the account's sealed page values; chosen pictures only while the page is.
  let draft = $state({ text: "", shots: [] }); // shots are data URLs
  let sending = $state(false);
  let choosing = $state(0); // choices of pictures still being read
  let outcome = $state({ error: "", note: "", ask: false });
</script>

<script>
  import { tick } from "svelte";
  import Icon from "../Icon.svelte";
  import SocialUnheard from "./SocialUnheard.svelte";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { pickedPicture, redrawPicture } from "../lib/pickimage.js";
  import { acct } from "../lib/pagestore.js";
  import { DRAFT_KEY, MAX_TEXT, bytesOf, keepDraft, pagePicture, picturesFit, sendDraft } from "../lib/social.js";

  let { onposted, onnonotes } = $props();

  if (!sending) {
    draft.text = acct.getItem(DRAFT_KEY) || "";
    outcome = { error: "", note: "", ask: false };
  }

  const left = $derived(MAX_TEXT - bytesOf(draft.text));
  const ready = $derived(!sending && !choosing && left >= 0 && (!!draft.text.trim() || draft.shots.length > 0));
  let input = $state(null);
  let box = $state(null);

  async function choose(e) {
    const files = [...(e.target.files || [])];
    e.target.value = "";
    outcome = { error: "", note: "", ask: false };
    choosing++;
    for (const file of files) {
      try {
        let url = await pickedPicture(file);
        // An animation is posted as its first picture.
        if (!pagePicture(url)) url = await redrawPicture(file, 8 << 20);
        const no = picturesFit(draft.shots, url);
        if (no) {
          outcome.error = no;
          break;
        }
        draft.shots = [...draft.shots, url];
      } catch {
        outcome.error = `${file.name || "That picture"} could not be read as a picture.`;
      }
    }
    choosing--;
  }

  async function remove(i) {
    draft.shots = draft.shots.filter((_, j) => j !== i);
    await tick();
    box?.focus();
  }

  // unheard is the person's yes to posting from a device that may not have
  // heard of a shut-out: only the question below passes it.
  async function send(e, unheard = false) {
    e?.preventDefault();
    if (!ready) return;
    sending = true;
    outcome = { error: "", note: "", ask: false };
    try {
      const post = unheard ? (text, shots) => api.socialPost(text, shots, true) : api.socialPost;
      const res = await sendDraft(draft, post, acct);
      if (res?.unsent) outcome.note = "Posted. It is saved here, and no store has it yet.";
      await onposted();
    } catch (err) {
      if (err?.code === "social-no-notes") onnonotes();
      if (err?.code === "social-unheard") outcome.ask = true;
      else outcome.error = `Not posted: ${humanError(err)} Your post is still here.`;
    } finally {
      sending = false;
    }
  }

  function onkeydown(e) {
    if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) send(e);
  }
</script>

<form class="composer" onsubmit={send} aria-label="New post">
  <textarea
    bind:this={box}
    bind:value={draft.text}
    oninput={() => keepDraft(acct, draft.text)}
    {onkeydown}
    rows="2"
    readonly={sending}
    aria-label="Write a post"
    placeholder="Write a post"
  ></textarea>
  {#if draft.shots.length}
    <ul class="shots">
      {#each draft.shots as url, i (i)}
        <li>
          <img src={url} alt="Chosen picture {i + 1}" />
          <button type="button" class="x" disabled={sending} aria-label="Remove picture {i + 1}" onclick={() => remove(i)}>
            <Icon name="close" size={12} />
          </button>
        </li>
      {/each}
    </ul>
  {/if}
  <div class="row">
    <input bind:this={input} type="file" accept="image/*" multiple hidden onchange={choose} />
    <button type="button" class="link add" disabled={sending || choosing > 0} onclick={() => input.click()}>
      <Icon name="image" size={16} /> Add pictures
    </button>
    <span class="grow"></span>
    {#if left < 400}
      <span class="count" class:over={left < 0}>{left < 0 ? `${-left} too long` : `${left} left`}</span>
    {/if}
    <!-- Said once as the limit is passed, not at every key. -->
    <span class="sr-only" role="status">{left < 0 ? "Too long to post" : ""}</span>
    <button type="submit" class="primary" disabled={!ready}>{sending ? "Posting…" : "Post"}</button>
  </div>
  {#if outcome.ask}
    <SocialUnheard verb="Post anyway" busy={!ready} onyes={() => send(null, true)} onno={() => (outcome.ask = false)} />
  {/if}
  {#if outcome.error}<p class="msg error" role="alert">{outcome.error}</p>{/if}
  <p class="msg" role="status">{outcome.note}</p>
</form>

<style>
  .composer {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding-bottom: var(--sp-3);
  }
  textarea {
    width: 100%;
    box-sizing: border-box;
    resize: vertical;
    min-height: 56px;
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .grow {
    flex: 1;
  }
  .add {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: 32px;
  }
  .count {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .count.over {
    color: var(--danger);
  }
  .shots {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-2);
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .shots li {
    position: relative;
  }
  .shots img {
    display: block;
    width: 72px;
    height: 72px;
    object-fit: cover;
    border-radius: var(--radius-md);
  }
  .x {
    position: absolute;
    top: 2px;
    right: 2px;
    display: grid;
    place-items: center;
    width: 24px;
    height: 24px;
    padding: 0;
    border: 1px solid var(--border);
    border-radius: 50%;
    background: var(--bg-1);
    color: var(--text);
    cursor: pointer;
  }
  .msg {
    margin: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .msg.error {
    color: var(--danger);
  }
  @media (pointer: coarse) {
    .add,
    .row button {
      min-height: 44px;
    }
    .x {
      min-width: 32px;
      min-height: 32px;
    }
  }
</style>
