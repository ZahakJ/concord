<script>
  // The one line a reply quotes: who said it (face and name), what they said
  // (one line, muted), and the picture when that is what they sent. Shared by
  // the quote above a reply in the feed and the composer's "Replying to" bar,
  // so what you pick and what gets sent read the same.
  //
  // `ref` is the quoted message, or null when it is not loaded. `kind` says
  // what can be shown of it: "ok", "deleted", "hidden" or "missing", and for
  // the last three `note` is the sentence that stands in for the snippet.
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import { plainSnippet } from "./lib/snippet.js";
  import { parseAttachTokens, cachedPicture, onAttachmentCached } from "./lib/attachments.js";
  import { S, memberByFpr, nameFor, nameColorFor, tintFor } from "./lib/state.svelte.js";
  import { authorName, isMirrored } from "./lib/mirror.js";

  let { ref = null, kind = "ok", note = "", face = 16 } = $props();

  const shown = $derived(kind === "ok" && !!ref);
  // A mirrored row is quoted under its Discord author, never the bridge.
  const mirrored = $derived(isMirrored(ref));
  const who = $derived(ref ? authorName(ref, nameFor) : "");
  const mem = $derived(ref && !mirrored ? memberByFpr(ref.sender) : null);
  // One letter on a face this small: two crowd a 16px disc into a smudge.
  const initial = $derived(Array.from(who.trim())[0] || "?");
  // Their colour only where the feed paints names in colour (the same pref the
  // author line follows), so the quote never outshouts the byline under it.
  const ink = $derived(ref && !mirrored && S.prefs?.roleNameColors ? nameColorFor(ref.sender) : "");

  // The first picture, unless it is a spoiler or a link card's thumbnail.
  // Only what this device has already decrypted is drawn: the quote never
  // fetches, so scrolling past a hundred replies costs nothing.
  const pic = $derived(
    shown ? parseAttachTokens(String(ref.content ?? "")).find((t) => !t.spoiler && !t.card) || null : null,
  );
  let thumb = $state("");
  $effect(() => {
    // The quoted message's own token, and the preview its own rider names.
    const p = pic;
    thumb = cachedPicture(p);
    if (!p || thumb) return;
    return onAttachmentCached((b) => {
      if (b === p.blobId || b === p.preview?.blobId) thumb = cachedPicture(p);
    });
  });

  // The words. A picture with no caption says so in a word rather than in
  // the 🖼 placeholder the plain snippet uses.
  const text = $derived.by(() => {
    if (!shown) return "";
    const s = plainSnippet(ref.content, 120);
    if (pic) return s.replace(/^🖼\s*/, "").replace(/^image$/, "");
    return s || "(empty message)";
  });
</script>

<span class="ql">
  {#if ref}
    <span class="ql-face"
      ><Avatar
        name={initial}
        emoji={mem?.emoji || ""}
        color={mirrored ? tintFor(who) : mem?.color || ""}
        image={mirrored ? ref.mirror.avatar || "" : mem?.avatar || ""}
        size={face}
      /></span
    >
    <bdi class="ql-name" style={ink ? `color:${ink}` : ""}>{who}</bdi>
  {:else}
    <span class="ql-ghost" aria-hidden="true"><Icon name="reply" size={12} /></span>
  {/if}
  {#if !shown}
    <em class="ql-snip ql-note">{note}</em>
  {:else}
    {#if pic}
      {#if thumb}
        <img class="ql-thumb" src={thumb} alt="" />
      {:else}
        <span class="ql-pic" aria-hidden="true"><Icon name="image" size={13} /></span>
      {/if}
    {/if}
    {#if text}
      <span class="ql-snip" dir="auto">{text}</span>
    {:else if pic}
      <em class="ql-snip ql-note">Image</em>
    {/if}
  {/if}
</span>

<style>
  .ql {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    line-height: 18px;
  }
  .ql-face {
    display: inline-flex;
    flex-shrink: 0;
  }
  /* The name gives way only after the snippet has: it is the part that says
     whose words these are. Capped, so a forty-letter name leaves room. */
  .ql-name {
    flex: 0 0 auto;
    max-width: min(16em, 55%);
    min-width: 3ch;
    font-weight: 600;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ql-snip {
    flex: 0 1 auto;
    min-width: 0;
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    transition: color var(--dur-quick) ease;
  }
  /* The snippet clips at its box, and an italic last letter leans past the
     box's end; the padding gives the lean room. */
  .ql-note {
    color: var(--text-faint);
    font-style: italic;
    padding-inline-end: 0.2em;
  }
  .ql-ghost,
  .ql-pic {
    display: inline-flex;
    flex-shrink: 0;
    color: var(--text-faint);
  }
  .ql-thumb {
    flex-shrink: 0;
    width: 22px;
    height: 22px;
    margin-block: -2px;
    object-fit: cover;
    border-radius: 4px;
    box-shadow: 0 0 0 1px var(--hairline);
  }
</style>
