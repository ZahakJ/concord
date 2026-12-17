<script>
  // The move record (docs/DISCORD-BRIDGE.md 14.2): for the owner and members
  // with Manage guild, what the mirror brought over and who is who, while it
  // runs and after it ends. Read-only; the core counts it on this device
  // (MoveRecord). A name in the history opens its card; the owner's acts on
  // names stay on People.
  import { S } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { datesLine, spanLine, renameSteps, moreUnclaimed, count, day } from "../lib/moverecord.js";

  let { guild } = $props();

  let rec = $state(null);
  let err = $state("");
  $effect(() => {
    const id = guild?.id;
    if (!id) return;
    let live = true;
    rec = null;
    err = "";
    api
      .moveRecord(id)
      .then((r) => live && (rec = r))
      .catch((e) => live && (err = humanError(e)));
    return () => (live = false);
  });

  const channelName = (id) => guild?.channels?.find((c) => c.id === id)?.name || "removed channel";
  const openCard = (n) => {
    if (n.author < 0) return;
    S.modal = { kind: "chronLink", guildId: guild.id, author: n.author, name: n.name };
  };
  const more = $derived(rec ? moreUnclaimed(rec) : 0);
</script>

<section class="record" data-move-record aria-labelledby="move-record-title">
  <h3 id="move-record-title">Move record</h3>
  {#if err}
    <p class="note">Couldn't count it: {err}</p>
  {:else if !rec}
    <p class="note">Counting…</p>
  {:else if !rec.mirror}
    <p class="note">This guild has not mirrored Discord.</p>
  {:else}
    <p class="lede">{datesLine(rec)}</p>

    {#if rec.channels.length}
      <h4>Brought over</h4>
      <ul class="lines">
        {#each rec.channels as c (c.channel)}
          <li class="ch">
            <span class="name"><span class="hash" aria-hidden="true">#</span>{channelName(c.channel)}</span>
            <span class="num">{count(c.messages, "message")}</span>
            <span class="span">{spanLine(c)}</span>
          </li>
        {/each}
      </ul>
      <p class="note">Counted on this device.</p>
    {/if}

    <h4>Who is who</h4>
    {#if rec.claims.length}
      <ul class="lines">
        {#each rec.claims as c (c.author)}
          <li>
            <button class="nm" onclick={() => openCard(c)}>{c.name}</button> is <b>{c.memberName || "a member"}</b>{#if c.linked}<span class="when">{" · "}{day(c.linked)}</span>{/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="note">No name is linked to a member yet.</p>
    {/if}
    {#if rec.unclaimed}
      <p class="prose" data-unclaimed>
        <span class="lead">{count(rec.unclaimed, "name")} not linked to a member</span>{#if rec.unclaimedTop.length}:
          {#each rec.unclaimedTop as n, i (i)}{#if n.author >= 0}<button class="nm" onclick={() => openCard(n)}>{n.name}</button>{:else}<span class="nm plain" title="Not in the table yet">{n.name}</span>{/if}{#if n.messages}<span class="when">{` (${n.messages.toLocaleString("en-US")})`}</span>{/if}{i < rec.unclaimedTop.length - 1 ? ", " : ""}{/each}{#if more}, and {more.toLocaleString("en-US")} more{/if}.
        {/if}
      </p>
      {#if guild?.isOwner}
        <button class="link" onclick={() => (S.modal = { kind: "people" })}>Every name, in People</button>
      {/if}
    {/if}

    {#if rec.renames.length}
      <h4>Name changes</h4>
      <ul class="lines">
        {#each rec.renames as r, i (i)}
          <li data-rename>
            {#each renameSteps(r) as s, j (j)}{#if !s.first}<span class="arrow">{", then "}</span>{/if}<span class="nm plain">{s.name}</span>{#if s.at}<span class="when">{` ${day(s.at)}`}</span>{/if}{#if s.afterLink}<span class="when">{", after "}<b>{r.memberName}</b>{" was linked"}</span>{/if}{/each}
            {#if r.member && !renameSteps(r).some((s) => s.afterLink)}<span class="when">{" · linked to "}<b>{r.memberName}</b></span>{/if}
          </li>
        {/each}
      </ul>
      {#if rec.renames.some((r) => r.names.some((n) => n.at))}<p class="note">Dates are when this device saw the change.</p>{/if}
    {/if}
  {/if}
</section>

<style>
  .record {
    margin-top: var(--sp-5, 24px);
    padding-block: var(--sp-3);
    border-top: 1px solid var(--hairline);
  }
  h3 {
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
    margin: 0 0 2px;
  }
  h4 {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
    margin: var(--sp-4) 0 var(--sp-1);
  }
  .lede {
    margin: 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .note {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .lines {
    list-style: none;
    margin: 0;
    padding: 0;
    font-size: var(--fs-compact);
    line-height: 1.6;
  }
  .lines li {
    padding-block: 2px;
  }
  /* A channel: its name, its count and its span, aligned as a table without
     drawing one. */
  .ch {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto minmax(0, 14em);
    gap: var(--sp-3);
    align-items: baseline;
  }
  .name {
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .hash {
    margin-inline-end: 6px;
    color: var(--text-faint);
    font-weight: 400;
  }
  .num {
    font-variant-numeric: tabular-nums;
    text-align: end;
  }
  .span,
  .when {
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .span {
    font-size: var(--fs-small);
  }
  .prose {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-compact);
    line-height: 1.6;
    color: var(--text);
  }
  .prose .lead {
    color: var(--text-muted);
  }
  /* A name: plain words that open the name's card. No chip. */
  .nm {
    all: unset;
    font-weight: 500;
    color: var(--text);
    cursor: pointer;
    text-decoration: underline;
    text-decoration-color: var(--hairline-strong, var(--text-faint));
    text-underline-offset: 3px;
  }
  .nm:hover {
    text-decoration-color: currentColor;
  }
  .nm:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 2px;
  }
  .nm.plain {
    cursor: default;
    text-decoration: none;
  }
  .arrow {
    color: var(--text-faint);
  }
  button.link {
    margin-top: var(--sp-1);
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  :global(:root[data-phone]) .ch {
    grid-template-columns: minmax(0, 1fr) auto;
  }
  :global(:root[data-phone]) .ch .span {
    grid-column: 1 / -1;
  }
</style>
