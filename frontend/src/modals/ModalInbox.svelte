<script>
  // The activity inbox: everything that concerns you, in one list.
  //
  // Three kinds of thing land here — someone named you, someone replied to
  // something you wrote, and someone said one of your own alert words — and the
  // row says which, because they are different claims about intent. Grouped by
  // conversation, newest first, and clicking one lands on the message.
  //
  // The whole list is a query over messages already on this device. Nothing was
  // recorded when they arrived, nothing is transmitted to build it, and the only
  // thing written down is one "I have looked at this" timestamp, here.
  import Modal from "./Modal.svelte";
  import Segmented from "../Segmented.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import EmptyState from "../EmptyState.svelte";
  import InboxCatchUp from "./InboxCatchUp.svelte";
  import {
    S,
    refreshInbox,
    markInboxRead,
    jumpToInboxEntry,
    faceFor,
    clockOpts,
    selectGuild,
  } from "../lib/state.svelte.js";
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
  const FILTERS = $derived([
    { id: "all", label: "Everything" },
    { id: "mention", label: "Mentions" },
    { id: "reply", label: "Replies" },
    { id: "keyword", label: "Alert words" },
    { id: "event", label: "Events" },
    ...(modGuilds.length ? [{ id: "moderation", label: "Moderation" }] : []),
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

  const REASON = {
    mention: { icon: "megaphone", label: "Mentioned you" },
    reply: { icon: "reply", label: "Replied to you" },
    keyword: { icon: "bell", label: "Your alert word" },
    event: { icon: "calendar", label: "New event" },
  };

  const entries = $derived(
    filter === "moderation"
      ? []
      : filter === "all"
        ? S.inbox.entries
        : S.inbox.entries.filter((e) => e.reason === filter),
  );

  // One header per RUN of the same conversation, not per conversation. The
  // difference matters: collecting every entry of a channel into one group
  // would lift a Tuesday message above a Wednesday one from somewhere else, and
  // the whole list claims to be newest-first. A run breaks when the channel
  // changes, so the order is untouched and the header only repeats when the
  // conversation genuinely came back round.
  const groups = $derived.by(() => {
    const out = [];
    for (const e of entries) {
      const last = out[out.length - 1];
      if (last && last.channelId === e.channelId) {
        last.entries.push(e);
        continue;
      }
      out.push({ key: e.messageId, channelId: e.channelId, title: placeOf(e), entries: [e] });
    }
    return out;
  });

  // A DM's header has to name the person. The backend calls every DM guild
  // "Direct message" — that is the stored name, and it is the same for all of
  // them — so three different conversations printed three identical headers and
  // the grouping looked broken when it was not. The resolved name is already in
  // S.guilds (the sidebar shows it), so take it from there.
  function placeOf(e) {
    if (e.isDm) {
      const g = S.guilds.find((x) => x.id === e.guildId);
      const who = dmName(g?.name) || dmName(e.guildName) || e.senderName || e.sender.slice(0, 12);
      return who ? `Direct message · ${who}` : "Direct message";
    }
    if (e.channelName && e.guildName) return `#${e.channelName} · ${e.guildName}`;
    return e.channelName ? `#${e.channelName}` : e.guildName || "A conversation";
  }

  // The stored defaults are not names of anybody.
  function dmName(n) {
    return n && n !== "Direct message" && n !== "Group message" && n !== "New conversation" ? n : "";
  }

  const fmtTime = (ms) => shortWhen(ms, clockOpts());

  // "Since you were away" heads the unfiltered list: it is the overview, and a
  // filter is a request for one kind of thing.
  const away = $derived(filter === "all" && S.catchUps.length > 0);

  // A governance row lands where it happened: the guild, and its own log, which
  // is where the signature and the verdict are.
  function openModEntry(e) {
    if (e.guildId) selectGuild(e.guildId);
    S.modal = { kind: "modLog" };
  }
</script>

<Modal title="Inbox" {onClose} size="l">
  <!-- The filters scroll sideways on a phone instead of wrapping, so the
       row is one height whatever is chosen. -->
  <div class="head">
    <Segmented
      label="Filter the inbox"
      value={filter}
      onChange={(v) => (filter = v)}
      options={FILTERS.map((f) => ({ value: f.id, label: f.label }))}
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
      <div class="groups scroll-fade">
        <section>
          <h3 class="place">Moderation</h3>
          {#each modEntries as e, i (e.guildId + ":" + i)}
            {@const face = faceFor(e.signer, e.signerName)}
            <button class="entry" onclick={() => openModEntry(e)}>
              <Avatar name={face.name} emoji={face.emoji} color={face.color} image={face.image} size={30} />
              <span class="col">
                <span class="top">
                  <strong>{face.name}</strong>
                  <span class="why moderation" use:tooltip={"From the guild's signed moderation log"}>
                    <Icon name="lock" size={10} />
                    {e.guildName || "Moderation"}
                  </span>
                  <span class="when">{fmtTime(e.at)}</span>
                </span>
                <span class="text">{govSentenceText(e)}</span>
              </span>
            </button>
          {/each}
        </section>
      </div>
    {/if}
  {:else if away && !S.inbox.entries.length}
    <div class="groups scroll-fade"><InboxCatchUp /></div>
  {:else if S.inbox.loading && !S.inbox.entries.length}
    <p class="note">Looking through what you missed…</p>
  {:else if !S.inbox.entries.length}
    <EmptyState
      icon="bell"
      headline="Nothing is waiting for you"
      sub="When someone names you, replies to something you wrote, or says one of your alert words, it lands here — across every guild and DM."
      {actions}
    />
  {:else if !entries.length}
    <EmptyState compact icon={EMPTY[filter]?.icon || "bell"} headline={EMPTY[filter]?.headline || "Nothing here"} sub={EMPTY[filter]?.sub || ""} />
  {:else}
    <div class="groups scroll-fade">
      {#if away}<InboxCatchUp />{/if}
      {#each groups as g (g.key)}
        <section>
          <h3 class="place">{g.title}</h3>
          {#each g.entries as e (e.messageId)}
            {@const face = faceFor(e.sender, e.senderName)}
            {@const r = REASON[e.reason] || REASON.mention}
            <button class="entry" class:unread={e.unread} onclick={() => jumpToInboxEntry(e)}>
              <!-- faceFor, not memberByFpr: this dialog is cross-guild by
                   definition and the roster it was reaching for is the one guild
                   you happen to be standing in, so half the people in it drew as
                   grey initials with their real avatar on screen behind the
                   dialog. -->
              <Avatar
                name={face.name}
                emoji={face.emoji}
                color={face.color}
                image={face.image}
                size={30}
              />
              <span class="col">
                <span class="top">
                  {#if e.unread}<span class="dot" aria-hidden="true"></span>{/if}
                  <strong>{face.name}</strong>
                  <span class="why {e.reason}" use:tooltip={r.label}>
                    <Icon name={r.icon} size={10} />
                    {e.reason === "keyword" && e.term ? e.term : r.label}
                  </span>
                  <span class="when">{fmtTime(e.at)}</span>
                </span>
                <!-- An event's snippet comes from the core as "Event: <title>"
                     ("📅 <title>" in entries stored by older builds); the
                     interface says it with its own calendar glyph. -->
                {#if e.snippet?.startsWith("Event: ") || e.snippet?.startsWith("📅 ")}
                  <span class="text"><Icon name="calendar" size={11} /> {e.snippet.replace(/^(?:Event: |📅 )/u, "")}</span>
                {:else}
                  <span class="text">{e.snippet}</span>
                {/if}
              </span>
            </button>
          {/each}
        </section>
      {/each}
    </div>
    <div class="foot">
      <span>{plural(entries.length, "item")}{S.inbox.unread ? ` · ${S.inbox.unread} unread` : ""}</span>
      <!-- Both actions live down here. They used to share the top row with the
           four filter chips, in a dialog narrow enough that the chips wrapped
           to a second line and "Alert words" was orphaned on it. Present
           whether or not there is anything to clear, and disabled when there is
           not: an action that appears and disappears as the count crosses zero
           moves the control beside it under the cursor. -->
      <button class="quiet act" disabled={!S.inbox.unread} onclick={markInboxRead}>
        <Icon name="check" size={13} />
        Mark all read
      </button>
      <!-- "Check again" reads like polling a server, in an app whose whole
           pitch is that there is not one. This list is a query over messages
           already on this device. -->
      <button
        class="quiet act"
        disabled={S.inbox.loading}
        onclick={() => refreshInbox({ soon: true })}
      >
        {S.inbox.loading ? "Refreshing…" : "Refresh"}
      </button>
    </div>
  {/if}
  </div>
</Modal>

{#snippet actions()}
  <button class="primary" onclick={() => (S.modal = { kind: "notifications" })}>Set up alert words</button>
{/snippet}

<style>
  /* The head is the four filters and nothing else, so they fit on one line at
     the dialog's real width. Anything that ACTS rather than filters lives in
     the footer with the count — that is where a reader looks when they have
     finished reading the list, which is when both of those buttons are for. */
  .head {
    min-width: 0;
    margin-bottom: var(--sp-2);
    overflow-x: auto;
    scrollbar-width: none;
    flex: none;
  }
  .head::-webkit-scrollbar {
    display: none;
  }
  /* On a phone the row is wider than the sheet ("Events" and "Moderation"
     sat past the edge with nothing to say so). It runs to the sheet's edges
     and fades out at the end, so the cut reads as "there is more this way". */
  @media (max-width: 768px) {
    .head {
      margin-inline: calc(-1 * var(--dlg-pad));
      padding-inline: var(--dlg-pad);
      -webkit-mask-image: linear-gradient(to right, #000 calc(100% - var(--sp-6)), transparent);
      mask-image: linear-gradient(to right, #000 calc(100% - var(--sp-6)), transparent);
    }
  }
  .act {
    min-width: 0;
    flex: none;
    font-size: var(--fs-compact);
    display: inline-flex;
    align-items: center;
    gap: 5px;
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
  .groups {
    max-height: calc(58 * var(--vh));
    overflow-y: auto;
  }
  /* One scroller per sheet: a list that scrolls inside a sheet that scrolls
     makes the sheet feel arbitrarily sticky under a thumb. The fade goes with
     the scroller — a mask on a list that no longer scrolls is a gradient fading
     out the last row for no reason. */
  @media (pointer: coarse), (max-width: 768px) {
    .groups {
      max-height: none;
      overflow-y: visible;
      -webkit-mask-image: none;
      mask-image: none;
    }
  }
  .place {
    position: sticky;
    top: 0;
    z-index: 1;
    margin: 0;
    padding: var(--sp-2) var(--sp-1) 5px;
    background: var(--bg-elevated);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
    unicode-bidi: plaintext;
  }
  /* ONE row, whose emphasis changes — not two components. Read rows used to
     lose the card entirely and sit naked on the dialog ground beside unread
     rows drawn as tinted plates with a rule down the side, so a list of nine
     things looked like two lists. The card, the rule and the padding are the
     row; unread turns the rule on and warms the ground. */
  /* A row, not a card: unread is a 6px accent dot before the name and the
     name in full weight; read rows are the same row in quieter ink. */
  .entry {
    display: flex;
    width: 100%;
    align-items: flex-start;
    gap: var(--sp-3);
    padding: var(--sp-2);
    min-width: 0;
    text-align: start;
    background: transparent;
    color: var(--text);
    border-radius: var(--radius-sm);
  }
  @media (pointer: fine) {
    .entry:hover {
      background: color-mix(in srgb, var(--bg-3) 60%, transparent);
    }
  }
  .entry strong {
    font-weight: 500;
  }
  .entry.unread strong {
    font-weight: 600;
  }
  .dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent);
    flex: none;
  }
  .col {
    min-width: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .top {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    font-size: var(--fs-compact);
  }
  .top strong {
    color: var(--text);
    unicode-bidi: plaintext;
  }
  .why {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 1px 7px;
    border-radius: 999px;
    font-size: var(--fs-tiny);
    background: var(--bg-3);
    color: var(--text-muted);
    /* The alert word a keyword entry names is the user's own text and can be
       any script, so the pill isolates it like every other name in the app. */
    unicode-bidi: plaintext;
  }
  /* The reason is a quiet tag in every case: what kind of thing it is, not
     a colour to decode. */
  .when {
    margin-left: auto;
    font-size: var(--fs-tiny);
    color: var(--text-faint);
    white-space: nowrap;
  }
  /* The preview is one message's worth of somebody else's text, so it is
     clamped from three directions: two lines, hidden overflow, and a break
     rule that applies to an unbroken run with no spaces in it. A raw
     attachment token used to run straight past the card's right border. */
  .text {
    font-size: var(--fs-compact);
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
  .foot {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
    font-size: var(--fs-tiny);
    color: var(--text-faint);
  }
  /* The count claims the slack so both buttons sit together at the right. */
  .foot > span {
    flex: 1;
    min-width: 0;
  }
</style>
