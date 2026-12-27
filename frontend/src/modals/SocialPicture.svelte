<script>
  // One picture of the Social screen, or a person's face. It is asked for
  // only when it nears the screen: a contact's is read from their store.
  import Avatar from "../Avatar.svelte";
  import { api } from "../lib/api.js";
  import { pictures } from "../lib/socialpics.js";

  let {
    author = "",
    post = "",
    n = 0,
    w = 0,
    h = 0,
    preview = true,
    alt = "",
    onopen = undefined,
    // face: draw a person's avatar, with their card picture if they have one.
    face = false,
    hasPic = false,
    // what their picture is now: another one is not the one held
    look = "",
    name = "",
    size = 36,
  } = $props();

  let url = $state("");
  let failed = $state(false);
  let tries = $state(0);
  let near = $state(false);

  function watch(node) {
    if (typeof IntersectionObserver === "undefined") {
      near = true;
      return;
    }
    const io = new IntersectionObserver(
      (seen) => {
        if (!seen.some((e) => e.isIntersecting)) return;
        near = true;
        io.disconnect();
      },
      { rootMargin: "300px" },
    );
    io.observe(node);
    return { destroy: () => io.disconnect() };
  }

  const wanted = $derived(near && (!face || hasPic));
  const key = $derived(`${author}/${post}/${n}/${preview}/${look}`);
  $effect(() => {
    if (!wanted) return;
    void tries;
    const [a, p, i, pv] = [author, post, n, preview];
    url = "";
    failed = false;
    return pictures.load(
      key,
      () => api.socialPicture(a, p, i, pv),
      (u, err) => {
        url = u;
        failed = !!err;
      },
    );
  });
</script>

{#if face}
  <span class="face" use:watch>
    <Avatar {name} image={hasPic ? url : ""} {size} />
  </span>
{:else}
  <span class="pic" use:watch style={w > 0 && h > 0 ? `aspect-ratio:${w}/${h}` : ""}>
    {#if url && onopen}
      <button type="button" class="open" onclick={onopen}><img src={url} {alt} /></button>
    {:else if url}
      <img src={url} {alt} />
    {:else if failed}
      <span class="note">
        Picture not available
        <button type="button" class="link" onclick={() => tries++}>Try again</button>
      </span>
    {:else}
      <span class="note">Loading picture…</span>
    {/if}
  </span>
{/if}

<style>
  .face {
    display: inline-flex;
    flex: none;
  }
  .pic {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 100%;
    max-height: 420px;
    min-height: 64px;
    overflow: hidden;
    border-radius: var(--radius-md);
    background: var(--bg-2);
  }
  img {
    display: block;
    width: 100%;
    height: 100%;
    max-height: 420px;
    object-fit: contain;
  }
  .open {
    display: block;
    width: 100%;
    height: 100%;
    padding: 0;
    border: 0;
    background: none;
    cursor: zoom-in;
  }
  .note {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-1);
    padding: var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
</style>
