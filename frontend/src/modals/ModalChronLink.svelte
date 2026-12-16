<script>
  // Link my Discord history (docs/MIGRATION-DISCORD.md 2.2): the archive's
  // authors with a search field, each leading to the archive card; and the
  // claim sheet, which the card's "This was me" opens too. One sheet, two
  // ways in.
  //
  // S.modal: { kind: "chronLink", guildId, author?, step? }. With an author
  // the dialog opens on that persona's card, or on its claim sheet when step
  // is "claim".
  import Modal from "./Modal.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import ArchiveCard from "../ArchiveCard.svelte";
  import { S, activeGuild, faceFor, flash, refreshChronLinks, tintFor } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { linkSelf, nextLine } from "../lib/chronlink.js";

  let { onClose } = $props();

  const g = $derived(activeGuild());
  const ownerName = $derived(g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "the owner");
  const start = S.modal || {};
  let step = $state(start.author >= 0 ? (start.step === "claim" ? "claim" : "card") : "list");
  let query = $state("");
  let authors = $state([]);
  let loading = $state(true);
  // The ChronicleAuthorView on screen. A card that opened this dialog hands
  // over the persona's name and face, which are the archive's own.
  let picked = $state(start.author >= 0 && start.name ? { index: start.author, name: start.name, avatar: start.avatar || "" } : null);
  let sending = $state(false);
  let err = $state("");

  let timer;
  async function load(q) {
    try {
      const list = await api.chronicleAuthors(S.activeGuildId, q, 200);
      authors = list || [];
    } catch (e) {
      flash(e);
    } finally {
      loading = false;
    }
  }
  $effect(() => {
    const q = query;
    clearTimeout(timer);
    timer = setTimeout(() => load(q), q ? 160 : 0);
    return () => clearTimeout(timer);
  });

  // Opened on one persona: find it by index (the list is by name, so look the
  // name up when the index is not on the first page).
  $effect(() => {
    if (picked || !(start.author >= 0)) return;
    const hit = authors.find((a) => a.index === start.author);
    if (hit) picked = hit;
    else if (!loading && start.name && !query) {
      api.chronicleAuthors(S.activeGuildId, start.name, 50).then((l) => {
        picked = (l || []).find((a) => a.index === start.author) || { index: start.author, name: start.name || "", avatar: "" };
      });
    }
  });

  const mineByAuthor = $derived(Object.fromEntries((S.chronMine || []).filter((c) => c.state === "pending").map((c) => [c.author, c])));

  // The newest of the viewer's claims on each author (the core lists newest first).
  const lastByAuthor = $derived.by(() => {
    const m = {};
    for (const c of S.chronMine || []) if (!(c.author in m)) m[c.author] = c;
    return m;
  });

  function rowState(a) {
    const l = S.chronLinks?.[a.index];
    if (l) return l.member === S.identity?.fingerprint ? { label: "Linked to you", tone: "accent" } : { label: `Linked to ${faceFor(l.member).name}`, tone: "muted" };
    if (mineByAuthor[a.index]) return { label: "Requested", tone: "warn" };
    if (lastByAuthor[a.index]?.state === "expired") return { label: "Not answered in 90 days. Ask again.", tone: "muted" };
    return null;
  }

  function open(a) {
    picked = a;
    step = "card";
  }

  const isOwner = $derived(!!g?.isOwner);
  // While a bridge mirrors Discord here, the claim can cover what this
  // account posts from now on; ticked, and the member's to untick.
  const bridgeOn = $derived(!!S.bridge?.policy && S.bridge.policy.state !== "off");
  let live = $state(true);

  // The owner's own persona (2.5): one tap, no code and no post.
  async function askSelf() {
    if (!picked || sending) return;
    sending = true;
    err = "";
    try {
      const pending = mineByAuthor[picked.index]?.claimId || "";
      await linkSelf(api, { guild: S.activeGuildId, chronicle: S.chronicle?.id || "", author: picked.index, me: S.identity?.fingerprint || "", pending });
      await refreshChronLinks();
      step = "card";
      flash(`You are linked to ${picked.name}`, "success");
    } catch (e) {
      err = e?.message || String(e);
    } finally {
      sending = false;
    }
  }

  async function ask() {
    if (!picked || sending) return;
    if (isOwner) return askSelf();
    sending = true;
    err = "";
    try {
      // No Discord name: the mirror, or the owner, checks the account that
      // posts the code (2.14). The core still takes an empty one.
      const res = await api.chronicleLinkClaim(S.activeGuildId, S.chronicle?.id || "", picked.index, "");
      // The live box (DISCORD-BRIDGE 8.5, 15.3): held on this device and
      // signed once the link exists.
      if (bridgeOn && res?.claimId) await api.chronicleLinkLiveIntent(S.activeGuildId, res.claimId, live).catch(() => {});
      await refreshChronLinks();
      step = "card";
      flash("Request sent. Post the line it shows in Discord.", "success");
    } catch (e) {
      err = e?.message || String(e);
    } finally {
      sending = false;
    }
  }

  const title = $derived(step === "claim" ? (isOwner ? "This is me" : "Joined without an invite") : step === "card" ? "Archived author" : "Link my Discord history");
</script>

<Modal {title} {onClose}>
  {#if step === "list"}
    <p class="lead">
      {#if isOwner}
        Find the name you wrote under in {g?.name || "this guild"}'s archive. Linking shows the
        archive's messages as yours. Your profile does not change.
      {:else}
        A personal invite from {ownerName} is the usual way in: it links your old messages as you join.
        Joined without one? Find the name you wrote under, and {ownerName} confirms it. Your profile does not change.
      {/if}
    </p>
    <label class="search">
      <Icon name="search" size={14} />
      <input type="search" placeholder="Search the archive's authors" bind:value={query} aria-label="Search the archive's authors" />
    </label>
    <div class="list">
      {#each authors as a (a.index)}
        {@const st = rowState(a)}
        <button type="button" class="row" onclick={() => open(a)}>
          <Avatar name={a.name || "?"} image={a.avatar || ""} color={tintFor(a.name || "?")} size={32} />
          <span class="nm">{a.name}</span>
          {#if st}<span class="pill {st.tone}">{st.label}</span>{/if}
          <Icon name="chevron" size={12} />
        </button>
      {:else}
        <p class="empty">{loading ? "Reading the archive…" : query ? `No author called “${query}”.` : "This archive names no authors."}</p>
      {/each}
    </div>
  {:else if step === "card" && picked}
    {#if !(start.author >= 0)}
      <button type="button" class="back link" onclick={() => (step = "list")}><Icon name="back" size={12} /> All authors</button>
    {/if}
    <ArchiveCard authorIx={picked.index} name={picked.name} avatar={picked.avatar} framed={false} onClaim={() => (step = "claim")} />
  {:else if step === "claim" && picked && isOwner}
    <div class="sheet">
      <div class="persona">
        <Avatar name={picked.name || "?"} image={picked.avatar || ""} color={tintFor(picked.name || "?")} size={56} />
        <div class="pw">
          <strong>{picked.name}</strong>
          <span class="kicker"><Icon name="clock" size={11} /> As the archive has them</span>
        </div>
      </div>
      <p class="consent" data-testid="claim-consent">
        You made the export, so no code is needed. Members will see that you linked
        <strong>{picked.name}</strong> to yourself.
      </p>
      <p class="hint" data-testid="claim-next">{nextLine({ offer: "self" })}</p>
      {#if err}<p class="err" role="alert">{err}</p>{/if}
      <div class="actions">
        <button type="button" class="ghost" onclick={() => (start.step === "claim" ? onClose() : (step = "card"))}>Cancel</button>
        <button type="button" class="primary" disabled={sending} onclick={askSelf} data-testid="claim-self">
          {sending ? "Linking…" : "This is me"}
        </button>
      </div>
    </div>
  {:else if step === "claim" && picked}
    <div class="sheet">
      <div class="persona">
        <Avatar name={picked.name || "?"} image={picked.avatar || ""} color={tintFor(picked.name || "?")} size={56} />
        <div class="pw">
          <strong>{picked.name}</strong>
          <span class="kicker"><Icon name="clock" size={11} /> As the archive has them</span>
        </div>
      </div>
      <p class="consent" data-testid="claim-consent">
        You are asking <strong>{ownerName}</strong> to link you to the messages
        <strong>{picked.name}</strong> wrote in {g?.name || "this guild"} on Discord.
        Members will see the link and that {ownerName} confirmed it.
        Your profile does not change. You can withdraw at any time.
      </p>
      <p class="published" data-testid="claim-published">
        <Icon name="info" size={12} />
        <span>If you are linked, every member of {g?.name || "this guild"} can see the Discord username and user id
          the export recorded for {picked.name}.
          {ownerName} may also attach the full-size picture the export holds for {picked.name}, which you could then
          choose to use as your own; your profile never changes unless you do.</span>
      </p>
      {#if bridgeOn}
        <label class="live-tick" data-testid="claim-live">
          <input type="checkbox" bind:checked={live} />
          <span>Also show what this account posts on Discord from now on as linked to me</span>
        </label>
      {/if}
      <p class="hint" data-testid="claim-next">{nextLine({ offer: "code", owner: ownerName, guild: g?.name || "", bridgeOn })}</p>
      {#if err}<p class="err" role="alert">{err}</p>{/if}
      <div class="actions">
        <button type="button" class="ghost" onclick={() => (start.step === "claim" ? onClose() : (step = "card"))}>Cancel</button>
        <button type="button" class="primary" disabled={sending} onclick={ask} data-testid="claim-ask">
          {sending ? "Asking…" : "Ask to be linked"}
        </button>
      </div>
    </div>
  {:else}
    <p class="empty">Reading the archive…</p>
  {/if}
</Modal>

<style>
  .live-tick {
    display: flex;
    gap: var(--sp-2);
    align-items: flex-start;
    margin: var(--sp-2) 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .lead {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-ui);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .search {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--field);
    color: var(--text-faint);
  }
  .search input {
    flex: 1;
    border: 0;
    background: transparent;
    padding: 9px 0;
    min-width: 0;
  }
  .search input:focus {
    outline: none;
  }
  .search:focus-within {
    box-shadow: var(--field-ring);
  }
  .list {
    display: flex;
    flex-direction: column;
    margin-top: var(--sp-2);
    max-height: min(52vh, 440px);
    overflow-y: auto;
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: 8px var(--sp-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text);
    text-align: left;
    cursor: pointer;
  }
  .row:hover,
  .row:focus-visible {
    background: var(--bg-2);
  }
  .row :global(svg:last-child) {
    color: var(--text-faint);
  }
  .nm {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 500;
  }
  .pill {
    flex-shrink: 0;
    padding: 2px 8px;
    border-radius: var(--radius-pill);
    font-size: var(--fs-micro, 11px);
    font-weight: 600;
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .pill.accent {
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .pill.warn {
    background: var(--warn-soft);
    color: var(--warn-text);
  }
  .empty {
    padding: var(--sp-4) var(--sp-2);
    text-align: center;
    color: var(--text-faint);
    font-size: var(--fs-small);
  }
  .back {
    align-self: flex-start;
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    margin-bottom: var(--sp-2);
    font-size: var(--fs-small);
  }
  .sheet {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .persona {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-3);
    border-radius: var(--radius-md);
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
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .published {
    margin: 0;
    display: flex;
    gap: var(--sp-2);
    align-items: flex-start;
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--warn-soft);
    color: var(--text);
    font-size: var(--fs-small);
    line-height: 1.5;
  }
  .published :global(svg) {
    flex-shrink: 0;
    margin-top: 3px;
    color: var(--warn-text);
  }
  .consent {
    margin: var(--sp-1) 0;
    font-size: var(--fs-ui);
    line-height: 1.55;
  }
  .hint {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-faint);
  }
  .err {
    color: var(--danger-text);
  }
  .err {
    margin: 0;
    font-size: var(--fs-small);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-2);
  }
</style>
