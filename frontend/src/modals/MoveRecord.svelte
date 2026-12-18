<script>
  // The move record (docs/DISCORD-BRIDGE.md 14.2): for the owner and members
  // with Manage guild, what the mirror brought over and who is who, while it
  // runs and after it ends. Read-only; the core counts it on this device
  // (MoveRecord) and hands over the old names' pictures from the archive and
  // the mirror. Roles are the member's here: an old name draws none
  // (MIGRATION-DISCORD 2.18). A name in the history opens its card;
  // the owner's acts on names stay on People.
  //
  // Drawn as the People page draws names: portraits, plain rows on the
  // ground, roles as a coloured dot and the name. No pills, no boxes.
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import { S, faceFor, memberByFpr, nameColorFor, tintFor } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { barRows } from "../lib/widgets.js";
  import { spanLine, renameSteps, moreUnclaimed, count, day, timeline, placeTimeline, broughtLine, memberRoles, foldRenames } from "../lib/moverecord.js";

  // lead: the record is the page's first thing (after the end), with no
  // rule above it.
  let { guild, lead = false } = $props();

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
    S.modal = { kind: "chronLink", guildId: guild.id, author: n.author, name: n.name, avatar: n.avatar || "" };
  };
  const more = $derived(rec ? moreUnclaimed(rec) : 0);
  // The strip, its labels laid out on its measured width.
  let stripW = $state(0);
  const line = $derived(rec ? placeTimeline(timeline(rec), stripW) : null);
  // A channel's share: what the archive put in front of it and what the
  // mirror copied. Each channel's bar against the largest (widgets.js, as a
  // panel's bars); with one channel a bar measures nothing, so none.
  const n = (c) => (c.messages || 0) + (c.archived || 0);
  const bars = $derived((rec?.channels || []).length > 1);
  const top = $derived(Math.max(0, ...(rec?.channels || []).map(n)));
  const frac = (v) => barRows([{ l: "", v: v || 0 }], top, 0.01).rows[0]?.f || 0;
  const brought = $derived(rec ? broughtLine(rec.channels) : "");
  const rolesOf = (fpr) => memberRoles(memberByFpr(fpr)?.roleIds, S.roles).slice(0, 3);
  const folded = $derived(rec ? foldRenames(rec) : { faces: [], renames: [] });
</script>

{#snippet roleList(roles)}
  {#if roles?.length}
    <span class="roles">
      {#each roles.slice(0, 3) as r, i (i)}<span class="role"><span class="rdot" style:--role={r.color || null} aria-hidden="true"></span>{r.name}</span>{/each}
    </span>
  {/if}
{/snippet}

<section class="record" class:lead data-move-record aria-labelledby="move-record-title">
  <div class="title">
    <!-- Leading the page (after the end) the page's own title says it. -->
    <h3 id="move-record-title" class:sr-only={lead}>Move record</h3>
    {#if rec?.space}<span class="from">{lead ? "From" : "from"} {rec.space}</span>{/if}
  </div>
  {#if err}
    <p class="note">Couldn't count it: {err}</p>
  {:else if !rec}
    <p class="note">Counting…</p>
  {:else if !rec.mirror}
    <p class="note">This guild has not mirrored Discord.</p>
  {:else}
    {#if line?.one}
      <p class="oneday" data-timeline>{line.one}</p>
    {:else if line}
      <div class="tl" data-timeline role="list" aria-label="When the mirror ran" bind:clientWidth={stripW}>
        <div class="track" aria-hidden="true"><span class="ran" style:width="{line.ran * 100}%"></span></div>
        {#each line.pts as p (p.key)}
          <span class="pdot {p.key}" class:open={p.open} style:left="{p.x * 100}%" aria-hidden="true"></span>
          <div
            class="lab {p.align || 'mid'}"
            style:left={p.align ? null : `${p.left}px`}
            style:width={p.align ? null : `${p.width}px`}
            role="listitem"
          >
            <span class="pw">{p.word}</span>
            <span class="pd">{p.date}</span>
          </div>
        {/each}
      </div>
    {/if}

    {#if rec.channels.length}
      <div class="head"><h4>Brought over</h4><span class="sum" data-brought>{brought}</span></div>
      <div class="chans" class:bars role="list">
        {#each rec.channels as c (c.channel)}
          <div class="ch" role="listitem" aria-label={`#${channelName(c.channel)}: ${broughtLine([c])}`}>
            <span class="name"><span class="hash" aria-hidden="true">#</span>{channelName(c.channel)}</span>
            {#if bars}
              <svg class="bt" aria-hidden="true" preserveAspectRatio="none">
                {#if n(c)}<rect class="bf" x="0" y="0" height="100%" width="{(frac(n(c)) * 100).toFixed(3)}%" rx="2" />{/if}
              </svg>
            {/if}
            <span class="num">{n(c).toLocaleString("en-US")}</span>
            <span class="span">{spanLine({ ...c, messages: n(c) })}</span>
          </div>
        {/each}
      </div>
    {/if}

    <div class="head"><h4>Who is who</h4>{#if rec.claims.length}<span class="sum">{count(rec.claims.length, "name")} linked</span>{/if}</div>
    {#if rec.claims.length}
      <ul class="rows">
        {#each rec.claims as c (c.author)}
          {@const f = faceFor(c.member, c.memberName)}
          <li class="claim" data-claim>
            <button class="side old" onclick={() => openCard(c)} title="Open {c.name}'s card">
              <Avatar name={c.name} image={c.avatar || ""} color={tintFor(c.name)} size={32} />
              <span class="who">
                <span class="nm">{c.name}</span>
                <span class="sub">before the move</span>
              </span>
            </button>
            <span class="to" aria-label="is"><Icon name="chevron" size={12} /></span>
            <span class="side">
              <Avatar name={f.name} image={f.image} emoji={f.emoji} color={f.color} size={32} />
              <span class="who">
                <span class="nm" style:color={nameColorFor(c.member) || null}>{c.memberName || f.name}</span>
                {@render roleList(rolesOf(c.member))}
              </span>
            </span>
            {#if c.linked}<span class="when">{day(c.linked)}</span>{/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="note">No name is linked to a member yet.</p>
    {/if}

    {#if rec.unclaimed}
      <div class="head"><h4>Not linked</h4><span class="sum">{count(rec.unclaimed, "name")}</span></div>
      <ul class="faces" data-unclaimed>
        {#each folded.faces as n, i (i)}
          <li>
            <button class="face" disabled={n.author < 0} onclick={() => openCard(n)} title={n.author < 0 ? "Not in the table yet" : `Open ${n.name}'s card`}>
              <span class="grey"><Avatar name={n.name} image={n.avatar || ""} color={tintFor(n.name)} size={24} /></span>
              <span class="fn">{n.name}{#if n.now}<span class="fc">{`, later ${n.now}`}</span>{/if}</span>
              <span class="fc fcount">{n.messages ? `${count(n.messages, "message")} mirrored` : ""}</span>
            </button>
          </li>
        {/each}
      </ul>
      {#if more || guild?.isOwner}
        <p class="note">
          {#if more}And {more.toLocaleString("en-US")} more.{" "}{/if}{#if guild?.isOwner}<button class="link" onclick={() => (S.modal = { kind: "people" })}>See every name in People</button>{/if}
        </p>
      {/if}
    {/if}

    {#if folded.renames.length}
      <div class="head"><h4>Name changes</h4></div>
      <ul class="rows">
        {#each folded.renames as r, i (i)}
          {@const last = r.names[r.names.length - 1]}
          <li class="rename" data-rename>
            <Avatar name={last.name} image={r.avatar || ""} color={tintFor(last.name)} size={24} />
            <span class="seq">
              {#each renameSteps(r) as s, j (j)}{#if !s.first}<span class="to-inline" aria-label="then"><Icon name="chevron" size={10} /></span>{/if}<span class="nm" class:was={s.first}>{s.name}</span>{#if s.at}<span class="when">{` ${day(s.at)}`}</span>{/if}{#if s.afterLink}<span class="when">{", after the link"}</span>{/if}{/each}
            </span>
            {#if r.member}
              {@const f = faceFor(r.member, r.memberName)}
              <span class="linked"><Avatar name={f.name} image={f.image} emoji={f.emoji} color={f.color} size={20} /><span style:color={nameColorFor(r.member) || null}>{r.memberName || f.name}</span></span>
            {/if}
          </li>
        {/each}
      </ul>
      {#if folded.renames.some((r) => r.names.some((n) => n.at))}<p class="note">Dates are when this device saw the change.</p>{/if}
    {/if}
  {/if}
</section>

<style>
  .record {
    margin-top: var(--sp-5, 24px);
    padding-block: var(--sp-4) var(--sp-3);
    border-top: 1px solid var(--hairline);
  }
  .record.lead {
    margin-top: 0;
    padding-top: 0;
    border-top: 0;
  }
  .title {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }
  h3 {
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
    margin: 0;
  }
  .from {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .oneday {
    margin: var(--sp-3) 0 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    margin: var(--sp-5, 24px) 0 var(--sp-2);
  }
  h4 {
    margin: 0;
    flex: none;
    white-space: nowrap;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .sum {
    font-size: var(--fs-small);
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .note {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    color: var(--text-faint);
  }

  /* The timeline: one hairline, the part that ran in the chart hue, a dot
     at each event with its word and date under it. */
  .tl {
    position: relative;
    height: 58px;
    margin: var(--sp-4) 6px 0;
  }
  .track {
    position: absolute;
    inset-inline: 0;
    top: 5px;
    height: 2px;
    background: var(--hairline);
    border-radius: 1px;
  }
  .ran {
    display: block;
    height: 100%;
    background: var(--chart-1);
    border-radius: 1px;
  }
  .pdot {
    position: absolute;
    top: 0;
    width: 12px;
    height: 12px;
    border-radius: 50%;
    transform: translateX(-50%);
    background: var(--chart-1);
    box-shadow: 0 0 0 3px var(--bg-1, var(--bg));
  }
  .pdot.paused {
    background: var(--warn);
  }
  .pdot.ended {
    background: var(--text-muted);
  }
  .pdot.open {
    background: var(--bg-1, var(--bg));
    box-shadow:
      inset 0 0 0 2px var(--chart-1),
      0 0 0 3px var(--bg-1, var(--bg));
  }
  /* A label hangs under its dot: the ends from the strip's ends, a pause
     centred where the layout (placeTimeline) found it room. */
  .lab {
    position: absolute;
    top: 18px;
    display: flex;
    flex-direction: column;
    white-space: nowrap;
  }
  .lab.start {
    left: -6px;
    align-items: flex-start;
  }
  .lab.end {
    right: -6px;
    align-items: flex-end;
  }
  .lab.mid {
    align-items: center;
  }
  .pw {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text);
  }
  .pd {
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }

  /* Brought over: a panel's bars (WidgetTile): label, a thin bar on the
     ground, the number as text. No track, no box. */
  .chans {
    display: flex;
    flex-direction: column;
  }
  .ch {
    display: grid;
    grid-template-columns: minmax(0, 10em) auto auto;
    justify-content: start;
    align-items: center;
    gap: var(--sp-3);
    min-height: 28px;
    font-size: var(--fs-compact);
    font-variant-numeric: tabular-nums;
  }
  .name {
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .hash {
    margin-inline-end: 5px;
    color: var(--text-faint);
    font-weight: 400;
  }
  .bars .ch {
    grid-template-columns: minmax(0, 10em) minmax(0, 1fr) auto auto;
    justify-content: stretch;
  }
  .bt {
    width: 100%;
    height: 8px;
    overflow: visible;
  }
  .bf {
    fill: var(--chart-1);
  }
  .num {
    text-align: end;
    color: var(--text);
  }
  .span,
  .when {
    color: var(--text-muted);
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  /* Who is who: the old name and its picture, then the member. */
  .rows {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .claim {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr) auto;
    align-items: center;
    gap: var(--sp-3);
    min-height: 52px;
    padding-inline: var(--sp-2);
    border-radius: var(--radius-sm);
  }
  .claim:hover {
    background: var(--hover, color-mix(in srgb, var(--text) 5%, transparent));
  }
  .side {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-width: 0;
  }
  button.side,
  button.face {
    all: unset;
    box-sizing: border-box;
    cursor: pointer;
    display: flex;
    align-items: center;
    min-width: 0;
  }
  button.side {
    gap: var(--sp-3);
  }
  button.side:focus-visible,
  button.face:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 4px;
  }
  .who {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
  }
  .nm {
    font-weight: 500;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .old .nm {
    color: var(--text-muted);
  }
  .sub {
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .to,
  .to-inline {
    color: var(--text-faint);
    display: inline-flex;
  }
  .to-inline {
    margin-inline: 6px;
    vertical-align: -1px;
  }
  /* A role: a dot in its colour and its name, as the member list draws it. */
  .roles {
    display: flex;
    flex-wrap: wrap;
    gap: 2px var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
    min-width: 0;
  }
  .role {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    white-space: nowrap;
  }
  .rdot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--role, var(--text-faint));
    flex: none;
  }

  /* Not linked: the names greyed, as quiet ink draws a name nobody holds. */
  /* Not linked: a list, one name to a line, the count in its own column,
     like Who is who above it. Wrapped discs left stray fragments. */
  .faces {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  button.face {
    width: 100%;
    gap: var(--sp-3);
    padding: 3px 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .fn {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .fcount {
    flex: none;
    text-align: end;
  }
  button.face:disabled {
    cursor: default;
  }
  button.face:not(:disabled):hover .fn {
    color: var(--text);
  }
  .grey {
    display: inline-flex;
    filter: grayscale(1);
    opacity: 0.6;
  }
  .fc {
    color: var(--text-faint);
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
  }
  button.link {
    font-size: var(--fs-compact);
    font-weight: 600;
  }

  /* Name changes: the names in order, the latest in full ink. */
  .rename {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 36px;
    padding-inline: var(--sp-2);
    font-size: var(--fs-compact);
  }
  .seq {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .seq .nm.was {
    color: var(--text-muted);
    font-weight: 400;
  }
  .linked {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: var(--fs-small);
    font-weight: 500;
    flex: none;
  }

  :global(:root[data-phone]) .bars .ch {
    grid-template-columns: minmax(0, 7em) minmax(0, 1fr) auto;
  }
  :global(:root[data-phone]) .bars .ch .span {
    display: none;
  }
  :global(:root[data-phone]) .claim {
    grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
  }
  :global(:root[data-phone]) .claim .when {
    display: none;
  }
</style>
