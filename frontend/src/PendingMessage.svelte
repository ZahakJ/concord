<script>
  import { cursive } from "./lib/bidi.js";
  // One message on its way out: dimmed, with a clock where the timestamp will
  // be, and in the exact place the real row is about to appear.
  //
  // Its own component, the way ArchiveMessage is. Message.svelte is 2,900 lines
  // of reactions, hover toolbar, context menu, embeds, seals and reveals, all
  // of which need an id and a stored `sent` — a pending row has neither. The
  // things it must get right are the gutter width, the body colour and the
  // grouping, and those are cheap to state exactly once.
  import Icon from "./Icon.svelte";
  import Avatar from "./Avatar.svelte";
  import { S, memberByFpr } from "./lib/state.svelte.js";
  import { renderMarkdown, emojiOnly } from "./lib/markdown.js";
  import { previewText } from "./lib/attachments.js";
  import { stripEphemeral } from "./lib/ephemeral.svelte.js";
  import { stripTimestamp } from "./lib/timestamp.js";
  import { stripLinkEmbed } from "./lib/linkembed.js";
  import { retry, discard, cancel, canCancel, sendAsIs, sendRemovingText, sendWithout, progress } from "./lib/outbox.svelte.js";
  import { parseCard, restForDisplay, LINK_CARDS } from "./lib/linkcard.js";
  import { linkDomain } from "./lib/regdomain.js";
  import LinkPreview from "./LinkPreview.svelte";
  import { partState, partPct, partLabel, sendingLine, failedLine } from "./lib/album.js";
  import { AS_IS_BUTTON, REMOVE_BUTTON } from "./lib/mediastrip.js";

  let { entry, first = false } = $props();

  const me = $derived(memberByFpr(S.identity.fingerprint));
  const myName = $derived(S.displayName || me?.name || "You");
  const failed = $derived(entry.state === "failed");
  const avSize = $derived(S.isMobile ? 34 : S.prefs.density === "comfortable" ? 40 : 36);

  // A slow-mode refusal carries the MOMENT it lifts, not the number the core
  // happened to say. The number was captured once and never ticked: read at
  // t+0, t+5s, t+10s and t+15s the row said "wait 14s" every time, so ten
  // seconds later it was stating a falsehood and thirty seconds later it still
  // said wait when Retry would have worked. One second-tick, shared by every
  // row that has one, and only while one does.
  let now = $state(Date.now());
  $effect(() => {
    if (!entry.retryAt) return;
    const t = setInterval(() => (now = Date.now()), 500);
    return () => clearInterval(t);
  });
  const waitLeft = $derived(
    entry.retryAt ? Math.max(0, Math.ceil((entry.retryAt - now) / 1000)) : 0,
  );

  // The same two strips the feed applies before rendering a body, so the
  // pending row shows the message and not the tokens that ride in front of it.
  //
  // A link card. While the row waits for one (entry.held) the card's place is
  // held under the words, with the real domain, which is known before anything
  // is fetched. Once the card came, the row draws it as the feed will: its
  // picture is this device's own sealed blob, so drawing it contacts nobody.
  // Either way the URL is dropped or printed short exactly as the feed prints
  // it, so the row does not change shape when the real one replaces it.
  const card = $derived(LINK_CARDS && entry.kind === "text" && !failed ? parseCard(entry.body || "") : null);
  const cardUrl = $derived(card?.url || (entry.held ? entry.cardUrl : ""));
  const bodyText = $derived(
    entry.kind === "text"
      ? stripLinkEmbed(stripTimestamp(stripEphemeral(card ? card.rest : entry.body || "")))
      : "",
  );
  const linkOnly = $derived(!!cardUrl && (card ? !bodyText.trim() : bodyText.trim() === cardUrl));
  const shown = $derived(linkOnly ? "" : cardUrl ? restForDisplay(bodyText, cardUrl) : bodyText);
  // Deliberately no mention table and no link previews: a row that is not a
  // message yet must not ping anybody or fetch anything on its behalf.
  const html = $derived(shown ? renderMarkdown(shown, [], null, null, { cardUrl: cardUrl || "", lineDir: !entry.dir }) : "");
  // The feed draws an emoji-only message jumbo; so does this row, or the
  // emoji would jump in size the moment the message is stored.
  const jumbo = $derived(!!bodyText && emojiOnly(bodyText));
  // Where each attachment has got to.
  const going = $derived(progress[entry.id]);
  // An album's pictures and other files, each with its place in the album.
  const indexed = $derived(entry.kind === "album" ? (entry.atts || []).map((a, i) => ({ a, i })) : []);
  const pics = $derived(indexed.filter(({ a }) => a.isImage));
  const others = $derived(indexed.filter(({ a }) => !a.isImage));
</script>

<!-- One picture on its way: the picture itself, and over it how far it has
     got. The ring fills as its bytes go; before the first is counted, and
     while the core cleans and seals it, the ring turns. -->
{#snippet pic(a, i)}
  {@const st = partState(entry, i, going)}
  {@const pct = partPct(entry, i, going)}
  <span class="ptile {st}" class:held={st === "failed"} role="img" aria-label={partLabel(entry, i, going)}>
    <img src={a.dataUrl || a.preview} alt="" class:blur={a.spoiler} />
    {#if st === "waiting" || st === "sending"}
      <span class="pover">
        {#if st === "waiting"}
          <Icon name="clock" size={18} />
        {:else}
          <svg class="pring" class:turn={pct <= 0 || pct >= 100} viewBox="0 0 36 36" style={`--p:${pct > 0 && pct < 100 ? pct : 25}`} aria-hidden="true">
            <circle class="trk" cx="18" cy="18" r="16" />
            <circle class="arc" cx="18" cy="18" r="16" pathLength="100" />
          </svg>
        {/if}
      </span>
    {:else if st !== "unsent"}
      <span class="pmark"><Icon name={st === "sent" ? "check" : "alert"} size={12} /></span>
    {/if}
  </span>
{/snippet}

{#snippet file(a, i)}
  {@const st = partState(entry, i, going)}
  {@const pct = partPct(entry, i, going)}
  <span class="pfile prow" class:held={st === "failed"}>
    <Icon name="attach" size={14} />
    <span class="pname">{a.name || "file"}</span>
    <span class="pprog">
      {#if st === "sending" && pct > 0 && pct < 100}{a.large ? "Preparing" : "Sending"} {pct}%
      {:else}{{ waiting: "Waiting", sending: "Sending…", sent: "Sent", failed: "Not sent", unsent: "Not sent" }[st]}{/if}
    </span>
  </span>
{/snippet}

<div class="pmsg" class:compact={!first} class:failed role="article" aria-busy={!failed} style:--av="{avSize}px">
  {#if first}
    <span class="pav" aria-hidden="true">
      <Avatar
        name={myName}
        emoji={me?.emoji}
        color={me?.color}
        image={me?.avatar}
        size={avSize}
      />
    </span>
  {:else}
    <span class="pgutter" aria-hidden="true">
      <Icon name="clock" size={11} />
    </span>
  {/if}

  <div class="pmain">
    {#if first}
      <div class="phdr">
        <strong>{myName}</strong>
        <span class="pstate">
          {#if failed}Not sent{:else}<Icon name="clock" size={10} /> {sendingLine(entry, going)}{/if}
        </span>
      </div>
    {/if}
    {#if entry.kind === "album"}
      <!-- An album on its way: every attachment in one row, the pictures as a
           grid and the files under them, the caption last, as the feed will
           draw it. A large file says how far its upload has come. -->
      {#if pics.length}
        <div class="pgrid" data-n={Math.min(pics.length, 5)}>
          {#each pics as { a, i } (i)}
            {@render pic(a, i)}
          {/each}
        </div>
      {/if}
      {#each others as { a, i } (i)}
        {@render file(a, i)}
      {/each}
      {#if entry.caption}<div class="pbody">{previewText(entry.caption)}</div>{/if}
    {:else if entry.kind === "att"}
      <div class="patt">
        {#if entry.att?.isImage}
          {@render pic(entry.att, 0)}
        {:else if entry.att}
          {@render file(entry.att, 0)}
        {/if}
      </div>
      {#if entry.caption}<div class="pbody">{previewText(entry.caption)}</div>{/if}
    {:else if html}
      <!-- eslint-disable-next-line svelte/no-at-html-tags -->
      <div class="pbody" data-cursive={cursive(shown)} class:jumbo>{@html html}</div>
    {:else if !linkOnly}
      <div class="pbody muted">{previewText(entry.body || "")}</div>
    {/if}
    {#if card}
      <LinkPreview {card} channelId={entry.channelId} />
    {:else if cardUrl}
      <div class="pcard" aria-label="Preparing a preview of {linkDomain(cardUrl)}">
        <span class="pcard-line"></span>
        <span class="pcard-line short"></span>
        <span class="pcard-dom" dir="ltr">{linkDomain(cardUrl)}</span>
      </div>
    {/if}
    {#if failed}
      <div class="pfail" role="status" class:waiting={waitLeft > 0}>
        <Icon name={entry.retryAt ? "clock" : "alert"} size={12} />
        <span>
          {#if waitLeft > 0}
            Slow mode — you can send this in {waitLeft}s
          {:else if entry.retryAt}
            Slow mode has passed
          {:else}
            <!-- A row under another has no header to say it, so the line does. -->
            {#if !first}<strong class="pnot">Not sent.</strong>{/if}
            {failedLine(entry)}
            {entry.error || "Couldn't send"}
          {/if}
        </span>
        {#if entry.textTracks}
          <button type="button" class="pbtn" onclick={() => sendRemovingText(entry.id)}>{REMOVE_BUTTON}</button>
        {/if}
        {#if entry.asIs}
          <button type="button" class="pbtn" onclick={() => sendAsIs(entry.id)}>{AS_IS_BUTTON}</button>
        {:else}
          <button type="button" class="pbtn" disabled={waitLeft > 0} onclick={() => retry(entry.id)}>
            {entry.filesGone ? "Send the words only" : "Retry"}
          </button>
        {/if}
        {#if entry.kind === "album" && entry.failedParts?.length && entry.failedParts.length < entry.atts.length}
          <!-- The rest of the album need not wait on the files that failed. -->
          <button type="button" class="pbtn" onclick={() => sendWithout(entry.id)}>Send without {entry.failedParts.length > 1 ? "them" : "it"}</button>
        {/if}
        <button type="button" class="pbtn quiet" onclick={() => discard(entry.id)}>Discard</button>
      </div>
    {:else if !first}
      <span class="psending" aria-hidden="true">{sendingLine(entry, going)}</span>
    {/if}
    {#if canCancel(entry)}
      <button type="button" class="pbtn quiet" onclick={() => cancel(entry.id)}>Cancel</button>
    {/if}
  </div>
</div>

<style>
  /* The card's place while it is fetched: two shimmering lines for the title
     and site, and the real domain. */
  .pcard {
    display: flex;
    flex-direction: column;
    gap: 6px;
    margin-top: 6px;
    max-width: min(420px, 100%);
    padding: var(--sp-3);
    border-radius: var(--radius-md);
    border: 1px solid var(--border);
    background: var(--bg-1);
  }
  .pcard-line {
    height: 10px;
    width: 78%;
    border-radius: 5px;
    background: linear-gradient(90deg, var(--bg-2), var(--bg-3, var(--bg-2)) 50%, var(--bg-2));
    background-size: 200% 100%;
    animation: pcard-shimmer 1.2s linear infinite;
  }
  .pcard-line.short {
    width: 46%;
  }
  .pcard-dom {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text);
    overflow-wrap: anywhere;
  }
  @keyframes pcard-shimmer {
    to {
      background-position: -200% 0;
    }
  }
  :global(:root[data-motion="reduced"]) .pcard-line {
    animation: none;
  }
  /* Geometry copied from .msg deliberately, not shared: the gutter is 38px
     because that is the avatar's width, and a pending row that does not line up
     with the row it is about to become makes the feed step sideways on
     promotion. */
  .pmsg {
    display: flex;
    gap: var(--sp-3);
    position: relative;
    padding: var(--msg-pad-y, 2px) 0;
    border-radius: var(--radius-sm);
    /* The whole point: it is here, and it is not landed yet. */
    opacity: 0.6;
    /* It eases into its place: a 3px rise and a fade, no size change — the
       emoji in it are the size they will settle at from the first frame. */
    animation: pmsg-in var(--dur-standard) var(--ease-out);
  }
  @keyframes pmsg-in {
    from {
      opacity: 0;
      translate: 0 3px;
    }
  }
  /* Groups are made in the markup (see Message.svelte): the first row of a
     run carries the group's space, the rest sit flush. */
  .pmsg:not(.compact) {
    margin-top: var(--msg-gap, 16px);
  }
  .pmsg.failed {
    opacity: 1;
    box-shadow: inset 2px 0 0 var(--danger-soft);
  }
  :global(:root[data-density="compact"]) .pav,
  :global(:root[data-density="compact"]) .pgutter {
    display: none;
  }
  .pav {
    flex: none;
    align-self: flex-start;
  }
  .pgutter {
    width: var(--av);
    flex: none;
    display: flex;
    justify-content: flex-end;
    padding-top: var(--sp-1);
    color: var(--text-faint);
  }
  .pmain {
    min-width: 0;
    flex: 1;
  }
  .phdr {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }
  .pstate,
  .psending {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    color: var(--text-faint);
    font-size: var(--fs-tiny);
  }
  .phdr strong {
    font-weight: 600;
  }
  /* The feed's reading size, named, as Message.svelte's body names it: the
     row inherited the document's size instead, so a jumbo emoji measured 48px
     here and 46.5px in the stored row that replaces it. */
  .pbody {
    font-size: var(--fs-body);
    line-height: 1.5;
    word-break: break-word;
    white-space: pre-wrap;
  }
  /* Message.svelte's sizes, so promotion to a stored row changes nothing. */
  .pbody :global(img.emoji) {
    margin: 0 0.5px;
  }
  .pbody.jumbo :global(img.emoji) {
    width: 3em;
    height: 3em;
    vertical-align: bottom;
    margin: 0 1.5px;
  }
  .pbody.jumbo :global(img.cemoji) {
    height: 2.6em;
  }
  /* One picture keeps its own shape. The least it may be holds its state and
     its place while the picture itself is not drawn yet. */
  .patt .ptile {
    display: inline-block;
    min-width: 96px;
    min-height: 96px;
    border-radius: var(--radius-sm);
  }
  .patt .ptile img {
    max-width: 220px;
    max-height: 160px;
  }
  .ptile {
    position: relative;
    overflow: hidden;
    background: var(--bg-2);
  }
  .ptile img {
    display: block;
  }
  .ptile img.blur {
    filter: blur(10px);
  }
  /* Black and white on every theme, as on a photograph. */
  .pover {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    background: rgba(0, 0, 0, 0.45);
    color: #fff;
  }
  .pring {
    width: 34px;
    height: 34px;
    transform: rotate(-90deg);
  }
  .pring circle {
    fill: none;
    stroke-width: 3;
  }
  .pring .trk {
    stroke: rgba(255, 255, 255, 0.3);
  }
  .pring .arc {
    stroke: #fff;
    stroke-linecap: round;
    stroke-dasharray: calc(var(--p) * 1px) 100px;
    transition: stroke-dasharray var(--dur-standard) linear;
  }
  .pring.turn {
    animation: pring-turn 0.9s linear infinite;
  }
  @keyframes pring-turn {
    from {
      transform: rotate(-90deg);
    }
    to {
      transform: rotate(270deg);
    }
  }
  :global(:root[data-motion="reduced"]) .pring.turn {
    animation-duration: 2.4s;
  }
  .pmark {
    position: absolute;
    right: 6px;
    bottom: 6px;
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    border-radius: 50%;
    background: rgba(0, 0, 0, 0.6);
    color: #fff;
  }
  .ptile.failed .pmark {
    background: var(--danger);
    color: var(--danger-fg);
  }
  /* The feed's album grid (Message.svelte .att-grid), smaller: two
     columns, square tiles, one gap. */
  .pgrid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 3px;
    max-width: min(320px, 100%);
    border-radius: var(--radius-md);
    overflow: hidden;
  }
  .pgrid[data-n="1"] {
    grid-template-columns: minmax(0, 1fr);
    max-width: 220px;
  }
  .pgrid .ptile {
    aspect-ratio: 4 / 3;
  }
  .pgrid .ptile img {
    width: 100%;
    height: 100%;
    object-fit: cover;
  }
  .pgrid[data-n="3"] .ptile:first-child {
    grid-column: span 2;
    aspect-ratio: 2 / 1;
  }
  .ptile.held,
  .prow.held {
    outline: 2px solid var(--danger-soft);
    outline-offset: -2px;
  }
  .prow {
    display: flex;
    max-width: min(320px, 100%);
    margin-top: var(--sp-1);
    padding: 6px 10px;
    border-radius: var(--radius-sm);
    background: var(--bg-1);
    border: 1px solid var(--border);
  }
  .pname {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pprog {
    margin-left: auto;
    flex: none;
    color: var(--text-faint);
    font-size: var(--fs-tiny);
  }
  .pgrid + .pbody,
  .prow + .pbody {
    margin-top: var(--sp-1);
  }
  .pfile {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--text-muted);
    font-size: var(--fs-compact);
  }
  /* Waiting is not failing. The row keeps its place and its Retry, in the
     app's "hold on" colour rather than its "something broke" one. */
  .pfail.waiting {
    color: var(--warn-text);
  }
  .pbtn:disabled {
    opacity: 0.45;
    cursor: default;
  }
  .pfail {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin-top: var(--sp-1);
    color: var(--danger-text);
    font-size: var(--fs-small);
  }
  /* On a phone a long reason squeezed the sign beside it to a speck. */
  .pfail > :global(svg) {
    flex: none;
  }
  /* Text buttons in the sentence, the way an inline action reads. */
  .pbtn {
    flex: none;
    white-space: nowrap;
    padding: 0 2px;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--accent-hover);
    font-size: var(--fs-small);
    font-weight: 500;
  }
  .pbtn:hover {
    text-decoration: underline;
  }
  .pbtn.quiet {
    color: var(--text-muted);
  }
</style>
