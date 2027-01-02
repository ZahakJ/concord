<script>
  // People for a member who is not the owner (MIGRATION-DISCORD 2.18): every
  // name in the imported history, read-only, from what the guild shares with
  // every member: the names and portraits of the archive, the links the
  // owner's table draws, and how much each name wrote in the pages this device
  // holds. Nothing here asks, invites, holds or links anyone; a name opens its
  // card, where a member may say "This was me" about their own.
  //
  // The core decides what is shown (ChronicleAuthors: one row an account, the
  // register's closed names, the live links); this page draws it.
  import RailShell from "./RailShell.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import { S, appLocale, faceFor, refreshChronicle, tintFor } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { plural } from "../lib/plural.js";
  import { botsLine } from "../lib/people.js";

  let { onClose } = $props();

  const gid = S.activeGuildId;
  const locale = appLocale();
  let q = $state("");
  let rows = $state([]);
  let stats = $state({});
  let complete = $state(false);
  let loading = $state(true);
  let err = $state("");

  let timer;
  async function load(query) {
    try {
      rows = (await api.chronicleAuthors(gid, query, 200)) || [];
      err = "";
    } catch (e) {
      err = e?.message || String(e);
    } finally {
      loading = false;
    }
  }
  $effect(() => {
    const query = q;
    clearTimeout(timer);
    timer = setTimeout(() => load(query), query ? 160 : 0);
    return () => clearTimeout(timer);
  });
  $effect(() => {
    if (!S.chronicle) refreshChronicle(gid);
    api
      .chronicleAuthorStats(gid)
      .then((v) => {
        stats = v?.authors || {};
        complete = !!v?.complete;
      })
      .catch(() => {});
  });

  // Most written first, then by name: the names people remember.
  // A bot is not a person: left out, with a line saying so, as the owner's
  // People does.
  const people = $derived(rows.filter((r) => !r.bot));
  const bots = $derived(rows.length - people.length);
  const ordered = $derived(
    [...people].sort((a, b) => (stats[b.index]?.messages || 0) - (stats[a.index]?.messages || 0) || a.name.localeCompare(b.name, locale)),
  );
  const linked = $derived(rows.filter((r) => r.link).length);

  function open(r) {
    S.modal = { kind: "chronLink", guildId: gid, author: r.index, name: r.name, avatar: r.avatar || "" };
  }
</script>

<RailShell title="People" wide {onClose}>
  <p class="lead" data-testid="people-member-lead">
    Everyone who wrote in the history imported into this guild.
    {#if linked}{plural(linked, "name")} {linked === 1 ? "is" : "are"} linked to a member.{/if}
    Open a name to see its card. If one was yours, you can ask to have it linked to you there.
  </p>
  <label class="search">
    <Icon name="search" size={14} />
    <input type="search" placeholder="Search names" bind:value={q} aria-label="Search names" />
  </label>
  {#if err}<p class="err" role="alert">{err}</p>{/if}
  <ul class="names" aria-label="Names in the history">
    {#each ordered as r (r.index)}
      {@const st = stats[r.index]}
      <li>
        <button type="button" class="row" onclick={() => open(r)}>
          <Avatar name={r.name || "?"} image={r.avatar || ""} color={tintFor(r.name || "?")} size={32} />
          <span class="who">
            <span class="nm">{r.name}</span>
            {#if r.aka?.length}<span class="sub">also known as {r.aka.join(", ")}</span>{/if}
          </span>
          <span class="right">
            {#if r.link}
              <span class="lk">{faceFor(r.link.member).name}</span>
            {/if}
            {#if st?.messages}
              <span class="ct">{st.messages.toLocaleString(locale)}{complete ? "" : "+"}</span>
            {/if}
          </span>
          <Icon name="chevron" size={12} />
        </button>
      </li>
    {:else}
      <li class="empty">{loading ? "Reading the archive…" : q ? `No name like “${q}”.` : "This archive names no one."}</li>
    {/each}
  </ul>
  {#if bots}<p class="foot">{botsLine(bots, false)}</p>{/if}
  {#if !complete && Object.keys(stats).length}
    <p class="foot">Message counts are from the pages on this device.</p>
  {/if}
</RailShell>

<style>
  .lead {
    margin: 0 0 var(--sp-3);
    color: var(--text-muted);
    line-height: 1.5;
  }
  .search {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
    height: 36px;
    border-radius: var(--radius-md);
    background: var(--bg-input, var(--bg-2));
    color: var(--text-faint);
    margin-bottom: var(--sp-2);
  }
  .search input {
    flex: 1;
    min-width: 0;
    border: 0;
    background: none;
    color: var(--text);
    outline: none;
    font: inherit;
  }
  .names {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    min-height: 48px;
    padding: var(--sp-1) var(--sp-2);
    border: 0;
    border-radius: var(--radius-md);
    background: none;
    color: var(--text);
    text-align: start;
    cursor: pointer;
  }
  .row:hover,
  .row:focus-visible {
    background: var(--bg-hover);
  }
  .who {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  .nm,
  .sub {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .nm {
    font-weight: 500;
  }
  .sub {
    color: var(--text-faint);
    font-size: var(--fs-compact);
  }
  .right {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    flex-shrink: 0;
    max-width: 45%;
  }
  .lk {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--accent);
    font-size: var(--fs-compact);
  }
  .ct {
    color: var(--text-faint);
    font-size: var(--fs-compact);
    font-variant-numeric: tabular-nums;
  }
  .empty,
  .foot {
    color: var(--text-faint);
    font-size: var(--fs-compact);
    padding: var(--sp-3) var(--sp-2);
  }
  .err {
    color: var(--danger);
  }
</style>
