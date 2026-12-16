<script>
  // "Since you were away": the top of the Inbox, one block per guild you were
  // away from long enough. What was aimed at you there comes first, because for
  // most people that is the whole reason to look; then the channels with
  // something new, busiest first.
  //
  // It lives in the Inbox, not in the feed, because it is about the guild and
  // not about whichever channel you happen to open first. An item you go to
  // stays, ticked, so you can come back for the rest; a guild's block goes once
  // everything on it has been visited, or when you clear it.
  //
  // Everything on it was computed on this device from what it already had.
  import Icon from "../Icon.svelte";
  import {
    S,
    clearCatchUp,
    openCatchUpChannel,
    openCatchUpEntry,
    channelTypeIcon,
    appLocale,
  } from "../lib/state.svelte.js";
  import { humanAway } from "../lib/digest.js";
  import { plural } from "../lib/plural.js";
  import { tooltip } from "../lib/tooltip.js";

  const REASON = { mention: "megaphone", reply: "reply", keyword: "bell" };
  const count = (n) => (n > 99 ? `${(99).toLocaleString(appLocale())}+` : n.toLocaleString(appLocale()));
</script>

<section class="away" aria-label="Since you were away">
  <div class="away-head">
    <h3>Since you were away</h3>
    {#if S.catchUps.length > 1}
      <button class="clear-all" onclick={() => clearCatchUp()}>Clear all</button>
    {/if}
  </div>

  {#each S.catchUps as c (c.guildId)}
    {@const d = c.digest}
    {@const seen = new Set(c.seen)}
    <div class="guild" role="group" aria-label={c.guildName}>
      <div class="ghead">
        <strong class="gname">{c.guildName}</strong>
        <span class="sub">
          {humanAway(d.awayMs)} · {plural(d.total, "new message")}{#if d.mentions}{" "}· {plural(d.mentions, "mention")}{/if}
        </span>
        <button
          class="x"
          aria-label={`Clear ${c.guildName} from the summary`}
          use:tooltip={"Clear"}
          onclick={() => clearCatchUp(c.guildId)}
        >
          <Icon name="close" size={10} />
        </button>
      </div>

      {#if d.highlights.length}
        <ul class="hits">
          {#each d.highlights as e (e.messageId)}
            {@const done = seen.has(`m:${e.messageId}`)}
            <li class:done>
              <button onclick={() => openCatchUpEntry(c.guildId, e)}>
                <span class="badge {e.reason}">
                  <Icon name={done ? "check" : REASON[e.reason] || "bell"} size={10} />
                </span>
                <strong>{e.senderName || "Someone"}</strong>
                <span class="say">{e.snippet}</span>
                <span class="where">#{e.channelName}</span>
                {#if done}<span class="sr-only">(visited)</span>{/if}
              </button>
            </li>
          {/each}
        </ul>
        {#if d.moreHighlights}
          <p class="more">{plural(d.moreHighlights, "more item")} in the list below</p>
        {/if}
      {/if}

      {#if d.channels.length}
        <ul class="chans">
          {#each d.channels as ch (ch.id)}
            {@const done = seen.has(`c:${ch.id}`)}
            <li class:done>
              <button onclick={() => openCatchUpChannel(c.guildId, ch.id)} title={ch.name}>
                <Icon name={done ? "check" : channelTypeIcon(ch.type)} size={11} />
                <span class="cname">{ch.name}</span>
                <span class="cnum" class:mention={ch.mentions > 0}>{count(ch.count)}</span>
                {#if done}<span class="sr-only">(visited)</span>{/if}
              </button>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/each}
</section>

<style>
  .away {
    margin-bottom: var(--sp-3);
  }
  .away-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-1) 5px;
  }
  /* The same ink as the Inbox's own place headers, so the section reads as
     part of the list rather than a banner over it. */
  h3 {
    flex: 1;
    margin: 0;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .clear-all {
    min-width: 0;
    padding: 2px var(--sp-2);
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-tiny);
  }
  .clear-all:hover {
    color: var(--text);
  }
  .guild {
    padding: var(--sp-2) var(--sp-3) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-1);
  }
  .guild + .guild {
    margin-top: var(--sp-2);
  }
  .ghead {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: var(--sp-2);
    padding: 2px 0;
  }
  .gname {
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
    unicode-bidi: plaintext;
  }
  .sub {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-tiny);
    color: var(--text-muted);
  }
  .x {
    align-self: center;
    flex: none;
    display: grid;
    place-items: center;
    width: 24px;
    height: 24px;
    min-width: 0;
    padding: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-faint);
  }
  /* A finger needs more than the pointer's 24px. */
  @media (max-width: 768px) {
    .x {
      width: 36px;
      height: 36px;
    }
  }
  .x:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  ul {
    list-style: none;
    margin: var(--sp-2) 0 0;
    padding: 0;
  }
  .hits button {
    display: flex;
    align-items: baseline;
    gap: 7px;
    width: 100%;
    min-width: 0;
    padding: 5px 6px;
    background: transparent;
    border-radius: var(--radius-sm);
    text-align: left;
    font-size: var(--fs-compact);
  }
  .hits button:hover {
    background: var(--bg-3);
  }
  .badge {
    align-self: center;
    display: grid;
    place-items: center;
    width: 18px;
    height: 18px;
    flex: none;
    border-radius: 50%;
    background: var(--warn-soft);
    color: var(--warn-text);
  }
  /* An alert word is a different event from a mention, and wears the accent
     that says so everywhere else in the app. */
  .badge.keyword {
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .hits strong {
    flex: none;
    color: var(--text);
    unicode-bidi: plaintext;
  }
  .say {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-muted);
    unicode-bidi: plaintext;
  }
  .where {
    flex: none;
    font-size: var(--fs-tiny);
    color: var(--text-faint);
    unicode-bidi: plaintext;
  }
  .more {
    margin: 6px 0 0;
    padding: 0 6px;
    color: var(--text-faint);
    font-size: var(--fs-tiny);
  }
  .chans {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }
  .chans button {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
    padding: 4px 9px;
    border-radius: 999px;
    background: var(--bg-3);
    color: var(--text-muted);
    font-size: var(--fs-tiny);
  }
  .chans button:hover {
    color: var(--text);
  }
  /* A count chip does not need the whole title: one long forum post's chip was
     eight times the width of "#general" beside it, and the row wrapped into
     ragged lines. */
  .cname {
    unicode-bidi: plaintext;
    max-width: 22ch;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .cnum {
    font-weight: 700;
    color: var(--text);
  }
  .cnum.mention {
    color: var(--danger-text);
  }
  /* Visited: still there to go back to, but no longer asking for attention.
     The glyph turns into a tick and the ink drops a step. The mention red goes
     too, because it was saying "unvisited and for you". */
  .done button {
    opacity: 0.6;
  }
  .done button:hover {
    opacity: 1;
  }
  .hits .done .badge {
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .done .cnum,
  .done .cnum.mention {
    color: var(--text-muted);
    font-weight: 600;
  }
</style>
