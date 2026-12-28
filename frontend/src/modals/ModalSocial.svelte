<script>
  // Social: the posts of the people you connected with, and yours
  // (docs/SOCIAL.md §10). The core makes the feed, in its order, with the
  // reason a contact was not read and the words of each warning; this draws
  // them. While it is on screen it refreshes once a minute, which is also
  // what keeps the core reading.
  import { onDestroy, onMount, untrack } from "svelte";
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import EmptyState from "../EmptyState.svelte";
  import SocialComposer from "./SocialComposer.svelte";
  import SocialConnect from "./SocialConnect.svelte";
  import SocialPicture from "./SocialPicture.svelte";
  import SocialPost from "./SocialPost.svelte";
  import SocialShutContact from "./SocialShutContact.svelte";
  import SocialShutNotices from "./SocialShutNotices.svelte";
  import { S } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { pushLayer } from "../lib/navstack.svelte.js";
  import { plural } from "../lib/plural.js";
  import { keysOf, nameOf, offlineNow, postKey, postsBy, shutNotices, visiblePosts, whyLine, within } from "../lib/social.js";

  let { onClose } = $props();

  let feed = $state(null);
  let stores = $state(null);
  let warnings = $state([]);
  let shut = $state([]); // who is shut out, and what of it is not settled
  let shown = $state(null); // the posts on screen since this visit began
  let refreshing = $state(false);
  let unreached = $state(false);
  let problem = $state("");
  let noNotes = $state(false);
  let said = $state(""); // what the last change left undone
  let now = $state(Date.now());
  // Views over the feed, the last on screen: {kind: "person", id},
  // {kind: "connect"}, {kind: "stores"} or {kind: "picture", post, n}.
  let trail = $state([]);
  const view = $derived(trail.at(-1) || { kind: "feed" });
  // How many posts each view draws: a page may hold 500, of 4,000 characters.
  const STEP = 30;
  let room = $state({});
  const roomKey = $derived(view.kind === "person" ? view.id : "feed");
  // Each view is a layer of its own, so Escape and the system back take one
  // step at a time and the dialog stays on the stack under them.
  const layers = [];
  function open(v) {
    trail = [...trail, v];
    layers.push(pushLayer("social-view", back));
  }
  function back() {
    trail = trail.slice(0, -1);
    layers.pop()?.();
  }
  // Social asked for again while it is up (the lit tab): back to the feed.
  let asked = S.modal;
  $effect(() => {
    if (S.modal === asked || S.modal?.kind !== "social") return;
    asked = S.modal;
    untrack(() => {
      while (trail.length) back();
    });
  });

  const people = $derived(new Map((feed?.people || []).map((p) => [p.id, p])));
  // Someone disconnected for want of room is no longer among the people: what
  // is held of the act still has their name.
  function personOf(id) {
    const e = !people.get(id) && shut.find((x) => x.id === id);
    return e ? { id, name: e.name, shut: e.out, full: e.full } : people.get(id);
  }
  const contacts = $derived((feed?.people || []).filter((p) => p.id));
  const list = $derived(visiblePosts(feed?.posts || [], shown));
  const offline = $derived(offlineNow({ unreached, people: feed?.people }));
  const firstRun = $derived(stores !== null && stores.length === 0);
  // Contacts whose last read failed. All of them away is the offline line.
  const troubled = $derived(contacts.filter((c) => c.why && c.why !== "waiting" && !(offline && c.why === "unreachable")));

  let gone = false;
  function fail(err) {
    if (gone || err?.code === "locked") return;
    if (err?.code === "social-off") {
      S.socialOn = false;
      S.modal = null;
    } else if (err?.code === "social-no-notes") noNotes = true;
    else if (err?.offline) unreached = true;
    else problem = humanError(err);
  }

  async function loadFeed() {
    try {
      const f = await within(api.socialFeed());
      if (f) feed = f;
    } catch (err) {
      fail(err);
    }
  }

  let soon; // the next try while the stores are not known
  async function loadSide() {
    try {
      const [s, w, out] = await within(Promise.all([api.socialStores(), api.socialWarnings(), api.socialShut()]));
      stores = s || [];
      warnings = w || [];
      shut = out || [];
    } catch (err) {
      fail(err);
      // Until it is known which stores there are, the screen can offer
      // neither the first store nor a post: asked again soon, not in a minute.
      if (stores !== null || gone) return;
      clearTimeout(soon);
      soon = setTimeout(refresh, 5000);
    }
  }

  // A call of this device's before it joined Notes: the way in is offered.
  const nonotes = () => (noNotes = true);
  const changed = (what) => ((said = what), reload());
  const reload = () => Promise.all([loadFeed(), loadSide()]);

  // One at a time. Asked for while one runs, another follows it: the round
  // under way may have begun before what the asker wants read.
  let again = false;
  async function refresh() {
    if (refreshing) again = true;
    if (refreshing || gone || document.hidden) return;
    again = false;
    refreshing = true;
    now = Date.now();
    try {
      const f = await within(api.socialFeedRefresh(), 90_000); // the core gives it 60 s
      unreached = false;
      noNotes = false;
      problem = "";
      if (f) {
        feed = f;
        shown ||= keysOf(f.posts);
      }
    } catch (err) {
      fail(err);
    } finally {
      refreshing = false;
    }
    await loadSide();
    if (again) refresh();
  }

  function showNew() {
    shown = keysOf(feed.posts);
    document.querySelector(".social")?.closest(".dialog")?.scrollTo({ top: 0 });
  }

  const onVisibility = () => !document.hidden && refresh();
  const onPageHide = () => api.socialScreenCloseNow().catch(() => {});

  onMount(() => {
    reload().then(refresh);
    const timer = setInterval(refresh, 60_000);
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("online", refresh);
    window.addEventListener("pagehide", onPageHide);
    return () => {
      clearInterval(timer);
      clearTimeout(soon);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("online", refresh);
      window.removeEventListener("pagehide", onPageHide);
    };
  });
  onDestroy(() => {
    gone = true;
    for (const remove of layers.splice(0)) remove();
    api.socialScreenClose().catch(() => {});
  });

  async function openNotes() {
    try {
      await api.notesDM();
      noNotes = false;
      await reload();
      await refresh();
    } catch (err) {
      fail(err);
    }
  }

  // ---- stores ----
  let address = $state("");
  let storeCode = $state("");
  let adding = $state(false);
  let storeSaid = $state("");

  async function addStore(e) {
    e.preventDefault();
    adding = true;
    storeSaid = "";
    try {
      const res = await api.socialAddStore(address.trim(), storeCode.trim());
      address = storeCode = "";
      storeSaid = res?.unsent ? "Added. Your page is not on it yet." : "Added. Your page is on it.";
      await reload();
    } catch (err) {
      if (err?.code === "social-no-notes") nonotes();
      storeSaid = humanError(err);
      await loadSide();
    } finally {
      adding = false;
    }
  }

  let cancelling = $state(""); // the store whose code is about to be dropped
  async function token(store, go) {
    try {
      await (go ? api.socialTokenGo(store) : api.socialTokenCancel(store));
      cancelling = "";
      await loadSide();
    } catch (err) {
      fail(err);
    }
  }

  const title = $derived(
    view.kind === "person"
      ? view.id
        ? nameOf(personOf(view.id))
        : "You"
      : { connect: "Connect", stores: "Stores", picture: "Picture" }[view.kind] || "Social",
  );
</script>

{#snippet connectButton()}
  {#if view.kind === "feed"}
    <button type="button" class="primary connect" onclick={() => open({ kind: "connect" })}>
      <Icon name="personPlus" size={16} /> Connect
    </button>
  {/if}
{/snippet}

{#snippet storeForm()}
  <form class="store" onsubmit={addStore}>
    <label>
      Store address
      <input bind:value={address} autocomplete="off" autocapitalize="off" spellcheck="false" />
    </label>
    <label>
      Code from its operator
      <input bind:value={storeCode} autocomplete="off" autocapitalize="off" spellcheck="false" />
    </label>
    <button type="submit" class="primary" disabled={adding || !address.trim() || !storeCode.trim()}>
      {adding ? "Adding…" : "Add store"}
    </button>
    <p class="note" role="status">{storeSaid}</p>
  </form>
{/snippet}

{#snippet postList(posts)}
  {#if list.held}
    <button type="button" class="ghost held" onclick={showNew}>Show {plural(list.held, "new post")}</button>
  {/if}
  {@const most = room[roomKey] || STEP}
  {#each posts.slice(0, most) as post (postKey(post))}
    <svelte:boundary>
      <SocialPost
        {post}
        {now}
        person={people.get(post.author)}
        onperson={(id) => !(view.kind === "person" && view.id === id) && open({ kind: "person", id })}
        onchanged={changed}
        onpicture={(p, n) => open({ kind: "picture", post: p, n })}
      />
      <!-- A post that cannot be drawn costs its own place and no more. -->
      {#snippet failed()}<p class="undrawn">{String(post.text ?? "").slice(0, 2000)}</p>{/snippet}
    </svelte:boundary>
  {/each}
  {#if posts.length > most}
    <button type="button" class="ghost held" onclick={() => (room[roomKey] = most + STEP)}>Show older posts</button>
  {/if}
{/snippet}

<Modal {title} size="l" {onClose} onBack={trail.length ? back : undefined} action={connectButton}>
  <div class="social">
    {#if noNotes}
      <EmptyState compact icon="docpen" headline="Notes first" sub="Social keeps your page in step through your Notes, and this device has not joined them yet.">
        {#snippet actions()}
          <button type="button" class="primary" onclick={openNotes}>Open Notes and try again</button>
        {/snippet}
      </EmptyState>
    {:else}
      <!-- One region, always there, so a change in it is announced. -->
      <p class="state" role="status">
        {#if offline}
          Offline. Showing what is already on this device.
        {:else if !feed || !stores}
          {problem ? "" : "Loading…"}
        {:else if refreshing && !shown}
          <!-- The first one only: said every minute it is noise. -->
          Refreshing…
        {/if}
      </p>
      <p class="state said" role="status">{said}</p>
      {#if problem}
        <p class="warn" role="alert">{problem} <button type="button" class="link" onclick={refresh}>Try again</button></p>
      {/if}

      {#if view.kind === "feed" || view.kind === "stores"}
        {#if warnings.length}
          <ul class="warnings" aria-label="Warnings">
            {#each warnings as w, i (i)}
              <li>
                <span class="mark" aria-hidden="true"><Icon name="alert" size={14} /></span>
                <div>
                  <span>{w.line}</span>
                  {#if w.token}
                    <div class="row">
                      {#if cancelling === w.store}
                        <span>The code will be lost.</span>
                        <button type="button" class="link danger" onclick={() => token(w.store, false)}>Cancel the code</button>
                        <button type="button" class="link" onclick={() => (cancelling = "")}>Keep it</button>
                      {:else}
                        {#if w.token === "decide"}
                          <button type="button" class="link" onclick={() => token(w.store, true)}>Go on</button>
                        {/if}
                        <button type="button" class="link" onclick={() => (cancelling = w.store)}>Cancel the code…</button>
                      {/if}
                    </div>
                  {/if}
                  {#if w.detail && w.detail !== w.line}
                    <details>
                      <summary>More</summary>
                      <p>{w.detail}</p>
                    </details>
                  {/if}
                </div>
              </li>
            {/each}
          </ul>
        {/if}
      {/if}

      {#if view.kind === "feed"}
        <SocialShutNotices
          entries={shutNotices(shut)}
          {people}
          onchanged={reload}
          onperson={(id) => open({ kind: "person", id })}
        />
      {/if}

      {#if view.kind === "feed" && feed}
        {#if firstRun}
          <p class="lead">
            A store is a computer that stays on and keeps your page, so your contacts can read it while you are away. Its
            operator gives you its address and a code.
          </p>
          {@render storeForm()}
        {:else if stores}
          <SocialComposer onposted={() => changed("")} onnonotes={nonotes} />
        {/if}

        {#if troubled.length}
          <ul class="troubled">
            {#each troubled.slice(0, 3) as c (c.id)}
              <li><strong>{nameOf(c)}:</strong> {whyLine(c.why)}</li>
            {/each}
            {#if troubled.length > 3}
              <li>{plural(troubled.length - 3, "more contact")} could not be read.</li>
            {/if}
          </ul>
        {/if}

        {@render postList(list.posts)}

        {#if !contacts.length}
          <EmptyState compact icon="members" headline="No contacts yet" sub="Swap a code with a friend to read each other's posts.">
            {#snippet actions()}
              <button type="button" class="primary" onclick={() => open({ kind: "connect" })}>Connect</button>
            {/snippet}
          </EmptyState>
        {:else if !list.posts.length && !list.held}
          <EmptyState compact icon="bubble" headline="No posts yet" sub="What you and your contacts post shows up here." />
        {/if}
      {:else if view.kind === "person"}
        {@const person = personOf(view.id)}
        {@const theirs = postsBy(list.posts, view.id)}
        <div class="profile">
          <SocialPicture face author={view.id} hasPic={!!person?.pic} look={person?.face} name={nameOf(person)} size={56} />
          <div>
            <p class="who">{nameOf(person)}</p>
            {#if person?.note}<p class="bio">{person.note}</p>{/if}
            {#if view.id && !person?.full}
              <p class="note">
                {person?.met
                  ? "You met in person."
                  : "You have not met in person, so nothing shows who was at the other end of the code."}
              </p>
              {#if person?.why}<p class="note">{whyLine(person.why)}</p>{/if}
            {/if}
          </div>
        </div>
        {#if view.id}
          {@const entry = shut.find((e) => e.id === view.id)}
          <SocialShutNotices entries={entry?.lost ? [entry] : []} {people} onchanged={reload} />
          {#key view.id}
            <SocialShutContact id={view.id} name={nameOf(person)} shut={!!person?.shut} {entry} onchanged={reload} />
          {/key}
        {/if}
        {@render postList(theirs)}
        {#if !theirs.length}
          <p class="note">{person?.shut ? "Their posts are not read while they are shut out." : "No posts here yet."}</p>
        {/if}
      {:else if view.kind === "connect"}
        <SocialConnect {contacts} onchanged={loadFeed} onconnected={refresh} onnonotes={nonotes} hasStore={!firstRun} onperson={(id) => open({ kind: "person", id })} />
        <button type="button" class="link stores" onclick={() => open({ kind: "stores" })}>Your stores</button>
      {:else if view.kind === "stores"}
        <ul class="list">
          {#each stores || [] as s (s.id)}
            <li>
              <code title={s.path}>Store …{s.id.slice(-6)}</code>
              <span class="note">
                {s.removed ? "Removed your page" : s.needCode ? "Needs a new code" : s.admitted ? "Has your page" : "Not on it yet"}
              </span>
            </li>
          {/each}
        </ul>
        <p class="note">Add a store, or give one a new code.</p>
        {@render storeForm()}
      {:else if view.kind === "picture"}
        <SocialPicture
          author={view.post.author}
          post={view.post.id}
          n={view.n}
          w={view.post.pictures[view.n]?.w}
          h={view.post.pictures[view.n]?.h}
          preview={false}
          alt="Picture {view.n + 1} of {view.post.pictures.length}, full size"
        />
      {/if}
    {/if}
  </div>
</Modal>

<style>
  .social {
    display: flex;
    flex-direction: column;
    /* The dialog scrolls; squeezed, this would put its bottom fade over the
       middle of the feed. */
    flex: none;
    min-height: 320px;
  }
  .connect {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex: none;
  }
  .state,
  .note,
  .lead {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .state:empty {
    margin: 0;
  }
  /* It says what a change left undone, and the post changed may be far down:
     it stays under the header while the list scrolls. */
  .said:not(:empty) {
    position: sticky;
    top: 60px;
    z-index: 1;
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    border: 1px solid var(--border);
    background: var(--bg-2);
    color: var(--text);
  }
  .lead {
    font-size: var(--fs-ui);
    max-width: 56ch;
  }
  .warn {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-small);
    color: var(--danger);
  }
  .warnings,
  .troubled,
  .list {
    list-style: none;
    margin: 0 0 var(--sp-3);
    padding: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
  }
  .warnings li {
    display: flex;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--warn-soft);
  }
  .warnings li + li {
    margin-top: var(--sp-2);
  }
  .mark {
    flex: none;
    color: var(--warn);
  }
  summary {
    cursor: pointer;
    color: var(--text-muted);
    line-height: 24px;
  }
  details p {
    margin: 0;
    color: var(--text-muted);
  }
  .row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-3);
    margin-top: var(--sp-1);
  }
  .row button {
    min-height: 24px;
  }
  .link.danger {
    color: var(--danger);
  }
  .undrawn {
    margin: 0;
    padding: var(--sp-4) 0;
    border-top: 1px solid var(--border);
    unicode-bidi: plaintext;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }
  .troubled {
    color: var(--text-muted);
  }
  .held {
    align-self: center;
    margin-bottom: var(--sp-3);
  }
  .store {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-2);
    margin-bottom: var(--sp-4);
  }
  .store label {
    display: flex;
    flex-direction: column;
    align-self: stretch;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .list li {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    padding: var(--sp-2) 0;
    border-top: 1px solid var(--border);
  }
  .list .note {
    margin: 0;
  }
  .profile {
    display: flex;
    gap: var(--sp-4);
    align-items: flex-start;
    padding-bottom: var(--sp-3);
  }
  .who {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-title);
    font-weight: 650;
  }
  .bio {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-ui);
    unicode-bidi: plaintext;
    overflow-wrap: anywhere;
  }
  .stores {
    align-self: flex-start;
    margin-top: var(--sp-4);
    min-height: 32px;
  }
  @media (max-width: 768px) {
    .connect {
      margin-inline-end: var(--sp-3);
    }
  }
  @media (pointer: coarse) {
    .connect,
    .row button,
    .held,
    .stores,
    .store button {
      min-height: 44px;
    }
    summary {
      line-height: 44px;
    }
  }
</style>
