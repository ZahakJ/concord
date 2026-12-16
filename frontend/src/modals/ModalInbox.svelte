<script>
  // The activity inbox: everything that concerns you, in one list.
  //
  // Three kinds of thing land here — someone named you, someone replied to
  // something you wrote, and someone said one of your own alert words — and the
  // row says which in words, because they are different claims about intent.
  // ONE list, grouped by guild (or direct conversation): the guild's icon and
  // name head the group, its messages follow as rows, and clicking one lands on
  // the message.
  //
  // "Since you were away" is part of that list and not a block over it. A
  // guild you were away from says so on its header ("Away 9h · 6 new ·
  // 1 mention"), what was aimed at you there is the group's rows, and the
  // channels with something new and nothing aimed at you are chips under them.
  // Nothing is shown twice. Going somewhere from an away group ticks that item
  // and keeps it; the summary goes once everything on it has been visited, or
  // when it is cleared.
  //
  // The whole list is a query over messages already on this device. Nothing was
  // recorded when they arrived, nothing is transmitted to build it, and the only
  // thing written down is one "I have looked at this" timestamp, here. It runs
  // again whenever a message arrives or a read mark moves (refreshInbox), so
  // there is nothing to refresh by hand.
  import Modal from "./Modal.svelte";
  import Segmented from "../Segmented.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import GuildMark from "../GuildMark.svelte";
  import EmptyState from "../EmptyState.svelte";
  import {
    S,
    markInboxRead,
    jumpToInboxEntry,
    faceFor,
    clockOpts,
    selectGuild,
    clearCatchUp,
    openCatchUpChannel,
    openCatchUpEntry,
    channelTypeIcon,
    appLocale,
  } from "../lib/state.svelte.js";
  import { groupInbox, chipChannels, shortAway, humanAway } from "../lib/digest.js";
  import { tileColor } from "../lib/guildaccent.js";
  import { plural } from "../lib/plural.js";
  import { tooltip } from "../lib/tooltip.js";
  import { shortWhen } from "../lib/timestamp.js";
  import { govSentenceText } from "../lib/govlog.js";
  import { api } from "../lib/api.js";
  import { PERM, has } from "../lib/perms.js";

  let { onClose } = $props();

  let filter = $state("all");

  // Everything an organizer can act on already exists as a signed op — the
  // moderation log holds it. It was reachable only by remembering to open that
  // log, so "somebody was kicked", "a role changed", "a channel was deleted"
  // never reached the one place the app promises will tell you what concerns
  // you. Events made the cut and governance did not.
  //
  // Offered only to somebody who could have done it themselves: to everybody
  // else it is a list of decisions they cannot question and cannot undo, and
  // the log is already gated the same way.
  const canModerate = (g) =>
    !!g &&
    g.kind !== "dm" &&
    (g.isOwner ||
      has(g.myPerms || 0, PERM.MANAGE_MEMBERS) ||
      has(g.myPerms || 0, PERM.MANAGE_ROLES) ||
      has(g.myPerms || 0, PERM.MANAGE_CHANNELS) ||
      has(g.myPerms || 0, PERM.MUTE_MEMBERS));
  const modGuilds = $derived(S.guilds.filter(canModerate));

  // Each filter's own empty state: it names what would land here.
  const EMPTY = {
    all: { icon: "bell", headline: "Nothing is waiting for you", sub: "" },
    mention: { icon: "bell", headline: "No mentions", sub: "When someone writes your name with an @, it lands here." },
    reply: { icon: "reply", headline: "No replies", sub: "Replies to something you wrote land here." },
    keyword: { icon: "search", headline: "No alert words", sub: "Messages that say one of your alert words land here." },
    event: { icon: "calendar", headline: "No events", sub: "Invitations and reminders for events land here." },
  };
  // Six words do not fit a phone's width, and a row that scrolls sideways cut
  // the fifth to "E…". A phone gets the short form of each, in a control that
  // spans the sheet; the full name stays its accessible name.
  const FILTERS = $derived([
    { id: "all", label: "Everything", short: "All" },
    { id: "mention", label: "Mentions", short: "Mentions" },
    { id: "reply", label: "Replies", short: "Replies" },
    { id: "keyword", label: "Alert words", short: "Words" },
    { id: "event", label: "Events", short: "Events" },
    ...(modGuilds.length ? [{ id: "moderation", label: "Moderation", short: "Mod" }] : []),
  ]);

  // The governance pass is its own query over its own store, so it runs only
  // when the filter asks for it — and bounded on both axes, because it is one
  // round trip per guild.
  const MOD_GUILDS = 8;
  const MOD_PER_GUILD = 25;
  let modEntries = $state([]);
  let modLoading = $state(false);
  $effect(() => {
    if (filter !== "moderation") return;
    const guilds = modGuilds.slice(0, MOD_GUILDS);
    let live = true;
    modLoading = true;
    Promise.all(
      guilds.map(async (g) => {
        try {
          const page = await api.governanceLog(g.id, 0, MOD_PER_GUILD);
          return (page?.entries || []).map((e) => ({ ...e, guildId: g.id, guildName: g.name }));
        } catch {
          // One guild that will not answer must not empty the whole filter.
          return [];
        }
      }),
    ).then((pages) => {
      if (!live) return;
      modEntries = pages
        .flat()
        .sort((a, b) => (b.at || 0) - (a.at || 0))
        .slice(0, 50);
      modLoading = false;
    });
    return () => {
      live = false;
    };
  });

  const entries = $derived(
    filter === "moderation"
      ? []
      : filter === "all"
        ? S.inbox.entries
        : S.inbox.entries.filter((e) => e.reason === filter),
  );

  // The away summaries belong to the unfiltered list: it is the overview, and
  // a filter is a request for one kind of thing.
  const catchUps = $derived(filter === "all" ? S.catchUps : []);

  // One group per guild or direct conversation, each entry in exactly one
  // (lib/digest.js groupInbox). A run-per-channel header used to keep the list
  // strictly newest-first at the price of naming the same guild on every other
  // line; the group is the unit people look for ("what happened in the
  // Foundry"), and the groups themselves are still newest-first.
  const groups = $derived(
    groupInbox(entries, catchUps).map((g) => {
      const guild = S.guilds.find((x) => x.id === g.guildId) || null;
      const first = g.entries[0];
      const dm = first ? !!first.isDm : guild?.kind === "dm" || guild?.kind === "group";
      const c = g.catchUp;
      const listed = new Set(g.entries.map((e) => e.messageId));
      return {
        ...g,
        guild,
        dm,
        name: dm ? dmTitle(guild, first) : guild?.name || first?.guildName || c?.guildName || "A conversation",
        seen: new Set(c?.seen || []),
        chips: c ? chipChannels(c.digest, listed) : [],
        unread: g.entries.filter((e) => e.unread).length,
      };
    }),
  );

  // A DM's header has to name the person. The backend calls every DM guild
  // "Direct message" — that is the stored name, and it is the same for all of
  // them — so the resolved name comes from S.guilds (the sidebar shows it).
  function dmTitle(guild, e) {
    return dmName(guild?.name) || dmName(e?.guildName) || e?.senderName || e?.sender?.slice(0, 12) || "Direct message";
  }

  // The stored defaults are not names of anybody.
  function dmName(n) {
    return n && n !== "Direct message" && n !== "Group message" && n !== "New conversation" ? n : "";
  }

  // What the sender did, as the words between their name and the channel. A
  // glyph in front of the name had to be learned; a verb does not.
  function did(e) {
    const place = !e.isDm && e.channelName;
    if (e.reason === "reply") return place ? "replied to you in" : "replied to you";
    if (e.reason === "keyword") {
      const said = e.term ? `said “${e.term}”` : "said one of your alert words";
      return place ? `${said} in` : said;
    }
    if (e.reason === "event") return place ? "posted an event in" : "posted an event";
    const whom = e.term ? `@${e.term}` : "you";
    return place ? `mentioned ${whom} in` : `mentioned ${whom}`;
  }

  // An event's snippet comes from the core as "Event: <title>" ("📅 <title>"
  // in entries stored by older builds); the row already says it is an event.
  const snippetOf = (e) => (e.snippet || "").replace(/^(?:Event: |📅 )/u, "");

  const fmtTime = (ms) => shortWhen(ms, clockOpts());
  const count = (n) => (n > 99 ? `${(99).toLocaleString(appLocale())}+` : n.toLocaleString(appLocale()));

  // A row in a guild with an away summary is one of the things the summary
  // lists, so landing on it is a visit; anywhere else it is a plain jump.
  function openRow(g, e) {
    if (g.catchUp) openCatchUpEntry(g.guildId, e);
    else jumpToInboxEntry(e);
  }

  // Everything read and nothing left from an absence: the list is history.
  const caughtUp = $derived(filter === "all" && !S.inbox.unread && !catchUps.length && entries.length > 0);

  // Moderation, grouped the same way: a group per guild, newest first.
  const modGroups = $derived.by(() => {
    const by = new Map();
    for (const e of modEntries) {
      let g = by.get(e.guildId);
      if (!g) by.set(e.guildId, (g = { key: e.guildId, guild: S.guilds.find((x) => x.id === e.guildId) || null, name: e.guildName || "A guild", entries: [] }));
      g.entries.push(e);
    }
    return [...by.values()];
  });

  // A governance row lands where it happened: the guild, and its own log, which
  // is where the signature and the verdict are.
  function openModEntry(e) {
    if (e.guildId) selectGuild(e.guildId);
    S.modal = { kind: "modLog" };
  }
</script>

<Modal title="Inbox" {onClose} size="l" action={S.inbox.entries.length ? markAll : undefined}>
  <div class="head">
    <Segmented
      label="Filter the inbox"
      value={filter}
      onChange={(v) => (filter = v)}
      fill={S.isMobile}
      options={FILTERS.map((f) => ({
        value: f.id,
        label: S.isMobile ? f.short : f.label,
        aria: S.isMobile && f.short !== f.label ? f.label : undefined,
      }))}
    />
  </div>
  <!-- One height for every filter: the sheet used to jump as a filter emptied
       or filled its list. -->
  <div class="body">
    {#if filter === "moderation"}
      {#if modLoading && !modEntries.length}
        <p class="note">Reading the signed record…</p>
      {:else if !modEntries.length}
        <EmptyState
          compact
          icon="shield"
          headline="No moderation yet"
          sub="Nothing has been moderated in the guilds you can act in."
        />
      {:else}
        <div class="list scroll-fade">
          {#each modGroups as g (g.key)}
            <section class="group" aria-label={g.name}>
              {@render ghead(g)}
              {#each g.entries as e, i (i)}
                {@const face = faceFor(e.signer, e.signerName)}
                <button class="row" onclick={() => openModEntry(e)}>
                  <Avatar name={face.name} emoji={face.emoji} color={face.color} image={face.image} size={32} />
                  <span class="col">
                    <span class="line">
                      <strong class="who">{face.name}</strong>
                      <span class="did" use:tooltip={"From the guild's signed moderation log"}>signed</span>
                    </span>
                    <span class="text">{govSentenceText(e)}</span>
                  </span>
                  <span class="side"><span class="when">{fmtTime(e.at)}</span></span>
                </button>
              {/each}
            </section>
          {/each}
        </div>
      {/if}
    {:else if !groups.length && S.inbox.loading && !S.inbox.entries.length}
      <p class="note">Looking through what you missed…</p>
    {:else if !groups.length && !S.inbox.entries.length}
      <EmptyState
        icon="bell"
        headline="Nothing is waiting for you"
        sub="When someone names you, replies to something you wrote, or says one of your alert words, it lands here — across every guild and DM."
        {actions}
      />
    {:else if !groups.length}
      <EmptyState compact icon={EMPTY[filter]?.icon || "bell"} headline={EMPTY[filter]?.headline || "Nothing here"} sub={EMPTY[filter]?.sub || ""} />
    {:else}
      <div class="list scroll-fade">
        {#if catchUps.length > 1}
          <div class="awaybar">
            <span>Since you were away · {plural(catchUps.length, "guild")}</span>
            <button class="textbtn" onclick={() => clearCatchUp()}>Clear all</button>
          </div>
        {/if}
        {#if caughtUp}
          <div class="caught" role="status">
            <span class="caught-mark" aria-hidden="true"><Icon name="check" size={14} /></span>
            <span class="caught-col">
              <strong>You're all caught up</strong>
              <span>Nothing new is waiting. Earlier activity is below.</span>
            </span>
          </div>
        {/if}
        {#each groups as g (g.key)}
          <section class="group" class:away={!!g.catchUp} class:quiet={caughtUp} aria-label={g.name} data-guild={g.guildId || undefined}>
            {@render ghead(g)}
            {#each g.entries as e (e.messageId)}
              {@const face = faceFor(e.sender, e.senderName)}
              {@const visited = g.seen.has(`m:${e.messageId}`)}
              <!-- faceFor, not memberByFpr: this list is cross-guild by
                   definition and the roster is the one guild you happen to be
                   standing in. -->
              <button class="row" class:unread={e.unread} class:visited onclick={() => openRow(g, e)}>
                <Avatar name={face.name} emoji={face.emoji} color={face.color} image={face.image} size={32} />
                <span class="col">
                  <span class="line">
                    <strong class="who">{face.name}</strong>
                    <span class="did">
                      {did(e)}
                      {#if !e.isDm && e.channelName}<span class="chan">#{e.channelName}</span>{/if}
                    </span>
                  </span>
                  <span class="text">{snippetOf(e)}</span>
                </span>
                <span class="side">
                  <span class="when">{fmtTime(e.at)}</span>
                  {#if visited}
                    <span class="tick" use:tooltip={"Visited"}><Icon name="check" size={11} /></span>
                    <span class="sr-only">(visited)</span>
                  {:else if e.unread}
                    <span class="dot" aria-hidden="true"></span>
                    <span class="sr-only">(unread)</span>
                  {/if}
                </span>
              </button>
            {/each}
            {#if g.chips.length}
              <ul class="chips" class:alone={!g.entries.length} aria-label="Channels with something new">
                {#if g.entries.length}<li class="chips-label" aria-hidden="true">Also new</li>{/if}
                {#each g.chips as ch (ch.id)}
                  {@const done = g.seen.has(`c:${ch.id}`)}
                  <li class="chip" class:done>
                    <button onclick={() => openCatchUpChannel(g.guildId, ch.id)} title={ch.name}>
                      <Icon name={done ? "check" : channelTypeIcon(ch.type)} size={11} />
                      <span class="cname">{ch.name}</span>
                      <span class="cnum">{count(ch.count)}</span>
                      {#if done}<span class="sr-only">(visited)</span>{/if}
                    </button>
                  </li>
                {/each}
              </ul>
            {/if}
          </section>
        {/each}
      </div>
    {/if}
  </div>
</Modal>

<!-- A group's header: whose it is, and for a guild you were away from, what
     you came back to. -->
{#snippet ghead(g)}
  {@const c = g.catchUp}
  {@const d = c?.digest}
  <header class="ghead">
    {#if g.dm}
      {@const face = g.entries[0] ? faceFor(g.entries[0].sender, g.entries[0].senderName) : { name: g.name }}
      <span class="gface"><Avatar name={face.name} emoji={face.emoji} color={face.color} image={face.image} size={36} /></span>
    {:else}
      <span class="gicon" style={g.guild?.icon ? undefined : `--guild-accent:${tileColor(g.guild || { id: g.key })}`}>
        {#if g.guild?.icon}<img src={g.guild.icon} alt="" />{:else}<GuildMark g={g.guild || { id: g.key, name: g.name }} size={16} />{/if}
      </span>
    {/if}
    <span class="gcol">
      <strong class="gname">{g.name}</strong>
      {#if d}
        <span class="gmeta" title={`You were away for ${humanAway(d.awayMs)}`}>
          Away {shortAway(d.awayMs)} · {count(d.total)} new{#if d.mentions}{" "}· <b>{plural(d.mentions, "mention")}</b>{/if}
        </span>
      {:else if g.dm}
        <span class="gmeta">Direct message</span>
      {:else if g.unread}
        <span class="gmeta">{count(g.unread)} unread</span>
      {/if}
    </span>
    {#if c}
      <button class="textbtn" aria-label={`Clear ${g.name} from the summary`} use:tooltip={"Clear the away summary"} onclick={() => clearCatchUp(g.guildId)}>
        Clear
      </button>
    {/if}
  </header>
{/snippet}

<!-- The one action on the whole list, in the title row. With a list on screen
     it is present whether or not there is anything to clear, and disabled when
     there is not: a control that appears as the count crosses zero moves what
     is beside it. An empty inbox has nothing to mark and does not offer it. -->
{#snippet markAll()}
  <button class="textbtn markall" disabled={!S.inbox.unread} onclick={markInboxRead}>
    <Icon name="check" size={13} />
    Mark all read
  </button>
{/snippet}

{#snippet actions()}
  <button class="primary" onclick={() => (S.modal = { kind: "notifications" })}>Set up alert words</button>
{/snippet}

<style>
  .head {
    min-width: 0;
    margin-bottom: var(--sp-3);
    flex: none;
  }
  .body {
    display: flex;
    flex-direction: column;
    min-height: min(420px, calc(56 * var(--vh)));
  }
  @media (max-width: 768px) {
    .body {
      min-height: calc(60 * var(--dvh));
    }
  }
  .note {
    margin: 0;
    padding: var(--sp-3) var(--sp-1);
    font-size: var(--fs-ui);
    color: var(--text-muted);
  }
  .list {
    max-height: calc(58 * var(--vh));
    overflow-y: auto;
    /* Rows bleed to the dialog's edge on hover; the list gives them the room. */
    margin-inline: calc(-1 * var(--sp-2));
    padding-bottom: var(--sp-4);
  }
  /* One scroller per sheet: a list that scrolls inside a sheet that scrolls
     makes the sheet feel arbitrarily sticky under a thumb. The fade goes with
     the scroller. */
  @media (pointer: coarse), (max-width: 768px) {
    .list {
      max-height: none;
      overflow-y: visible;
      -webkit-mask-image: none;
      mask-image: none;
    }
  }

  /* A quiet text action: the title row's "Mark all read", a group's "Clear". */
  .textbtn {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
    min-height: 0;
    padding: 5px 10px;
    border-radius: var(--radius-pill);
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-small);
    font-weight: 500;
  }
  .textbtn:disabled {
    opacity: 0.45;
  }
  @media (pointer: fine) {
    .textbtn:hover:not(:disabled) {
      background: var(--bg-3);
      color: var(--text);
    }
  }
  .markall {
    margin-inline-end: var(--sp-1);
  }
  /* In the list, the label's edge is the rows' edge (the time's), not the
     pill's. */
  .ghead .textbtn,
  .awaybar .textbtn {
    margin-inline-end: -10px;
  }

  .awaybar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    padding: 0 var(--sp-2) var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }

  /* All caught up: a statement, then the history under it in quieter ink. */
  .caught {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    margin: 0 var(--sp-2) var(--sp-3);
    padding: var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--accent-soft);
  }
  .caught-mark {
    flex: none;
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: 50%;
    background: var(--accent);
    color: var(--accent-fg);
  }
  .caught-col {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .caught-col strong {
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
  }

  .group + .group {
    margin-top: var(--sp-2);
    padding-top: var(--sp-2);
    border-top: 1px solid var(--border);
  }
  .ghead {
    position: sticky;
    top: 0;
    z-index: 1;
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-2);
    background: var(--bg-elevated);
  }
  @media (pointer: coarse), (max-width: 768px) {
    .ghead {
      position: static;
    }
  }
  /* The guild's tile, as the rail and the switcher draw it: its icon, or its
     letter on its own colour. A rounded square, where people are circles. */
  .gicon {
    flex: none;
    width: 36px;
    height: 36px;
    border-radius: 10px;
    overflow: hidden;
    display: grid;
    place-items: center;
    background: color-mix(in srgb, var(--guild-accent, var(--text-muted)) 28%, var(--bg-3));
    color: color-mix(in srgb, var(--guild-accent, var(--text-muted)) 70%, var(--text));
    font-size: var(--fs-body);
    font-weight: 600;
  }
  .gicon img {
    width: 100%;
    height: 100%;
    object-fit: cover;
  }
  .gface {
    flex: none;
    display: grid;
  }
  .gcol {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .gname {
    font-family: var(--display-font);
    font-size: var(--fs-body);
    font-weight: 600;
    letter-spacing: -0.01em;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    unicode-bidi: plaintext;
  }
  .gmeta {
    font-size: var(--fs-small);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .gmeta b {
    font-weight: 600;
    color: var(--warn-text);
  }

  /* ONE row, whose emphasis changes. Unread is the name and the snippet in
     full ink and an accent dot under the time; read is the same row in quieter
     ink; visited (from an away summary) wears a tick where the dot was. */
  .row {
    display: flex;
    width: 100%;
    align-items: flex-start;
    gap: var(--sp-3);
    /* The avatar's centre sits under the guild tile's. */
    padding: var(--sp-2);
    padding-inline-start: calc(var(--sp-2) + 2px);
    min-width: 0;
    text-align: start;
    background: transparent;
    color: var(--text);
    border-radius: var(--radius-sm);
    font-weight: 400;
  }
  @media (pointer: fine) {
    .row:hover {
      background: color-mix(in srgb, var(--bg-3) 70%, transparent);
    }
  }
  .col {
    min-width: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .line {
    display: flex;
    align-items: baseline;
    gap: 5px;
    min-width: 0;
    font-size: var(--fs-ui);
  }
  .who {
    flex: 0 1 auto;
    min-width: 0;
    font-weight: 500;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    unicode-bidi: plaintext;
  }
  .row.unread .who {
    font-weight: 650;
  }
  /* "mentioned you in #general": what happened and where, in one phrase that
     gives way before the name does. */
  .did {
    flex: 1 1 0;
    min-width: 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .chan {
    font-weight: 500;
    color: var(--text);
    unicode-bidi: plaintext;
  }
  /* The preview is one message's worth of somebody else's text, so it is
     clamped from three directions: two lines, hidden overflow, and a break
     rule that applies to an unbroken run with no spaces in it. */
  .text {
    font-size: var(--fs-ui);
    color: var(--text-muted);
    line-height: 1.45;
    min-width: 0;
    overflow-wrap: anywhere;
    overflow: hidden;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    unicode-bidi: plaintext;
  }
  .row.unread .text {
    color: var(--text);
  }
  .side {
    flex: none;
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 7px;
    padding-top: 1px;
  }
  .when {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .row.unread .when {
    color: var(--accent-hover);
    font-weight: 600;
  }
  .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--accent);
  }
  .tick {
    display: grid;
    place-items: center;
    width: 16px;
    height: 16px;
    margin-block-start: -4px;
    margin-inline-end: -4px;
    border-radius: 50%;
    background: var(--bg-3);
    color: var(--text-muted);
  }
  /* Visited: still there to go back to, no longer asking for attention. */
  .row.visited :global(.avatar),
  .row.visited .col {
    opacity: 0.62;
  }

  /* Channels with something new and nothing aimed at you: where else the
     unread is, under the rows and in line with their text. */
  .chips {
    list-style: none;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
    margin: 0;
    padding: var(--sp-1) var(--sp-2) var(--sp-2);
    padding-inline-start: calc(var(--sp-2) + 2px + 32px + var(--sp-3));
  }
  .chips.alone {
    padding-top: 0;
  }
  .chips-label {
    margin-inline-end: 2px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .chip button {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
    min-height: 0;
    padding: 5px 10px;
    border-radius: var(--radius-pill);
    background: var(--bg-3);
    color: var(--text-muted);
    font-size: var(--fs-small);
    font-weight: 500;
  }
  @media (pointer: fine) {
    .chip button:hover {
      color: var(--text);
    }
  }
  /* A finger needs more than the pointer's 26px. */
  @media (pointer: coarse), (max-width: 768px) {
    .chip button {
      min-height: 34px;
      padding-inline: var(--sp-3);
    }
    .textbtn {
      min-height: 34px;
    }
  }
  /* A count chip does not need the whole title: one long forum post's chip was
     eight times the width of "#general" beside it. */
  .cname {
    color: var(--text);
    unicode-bidi: plaintext;
    max-width: 22ch;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .cnum {
    font-weight: 700;
    color: var(--accent-hover);
    font-variant-numeric: tabular-nums;
  }
  .chip.done button {
    background: transparent;
    box-shadow: inset 0 0 0 1px var(--border);
  }
  .chip.done .cname,
  .chip.done .cnum {
    color: var(--text-muted);
    font-weight: 500;
  }

  /* Caught up: what is below is history, and reads as it. */
  .group.quiet .gname {
    color: var(--text-muted);
  }
</style>
