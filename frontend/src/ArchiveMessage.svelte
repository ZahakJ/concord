<script>
  // One row of a guild's imported archive.
  //
  // This is deliberately NOT Message.svelte with a flag. Two rules govern
  // archived content and both of them are easier to guarantee by construction
  // than by remembering an `if` in a two-and-a-half-thousand line component:
  //
  //   1. An @name in an archived body must not resolve. The importer keeps
  //      what people wrote, and what they wrote refers to a community that is
  //      not this one — highlighting it would attach a stranger's sentence to a
  //      member of THIS guild, and (worse) offer their profile card as if the
  //      archive vouched for the match. So the mention table handed to the
  //      renderer is empty and the role/channel table is null. Nothing here can
  //      ping anybody: an archived row is not a message and never notifies.
  //   2. No link preview is fetched over an archived body. A decade of history
  //      is a decade of links, and scrolling through it must not turn into an
  //      outbound request per row to hosts the reader has never heard of. This
  //      file simply never mounts LinkPreview or YouTubeEmbed, and any
  //      sender-embedded preview rider is stripped rather than drawn (archived
  //      rows were written elsewhere; there is nobody to have vouched for one).
  //      URLs still linkify — that is text rendering, not a fetch.
  //
  // The row is also inert: no reply, no react, no edit, no pin, because none of
  // those operations exist for something that was written elsewhere and signed
  // as a block. Copy Text is the one thing that still means something.
  import Avatar from "./Avatar.svelte";
  import ArchiveCard from "./ArchiveCard.svelte";
  import BotBadge from "./BotBadge.svelte";
  import NameMark from "./NameMark.svelte";
  import Icon from "./Icon.svelte";
  import Attachment from "./Attachment.svelte";
  import FileAttachment from "./FileAttachment.svelte";
  import VideoAttachment from "./VideoAttachment.svelte";
  import AudioAttachment from "./AudioAttachment.svelte";
  import { isVoiceClip } from "./lib/voicemsg.js";
  import { renderMarkdown } from "./lib/markdown.js";
  import { highlightCode } from "./lib/highlight.js";
  import { parseAttachTokens, parseFileTokens, stripAttachTokens } from "./lib/attachments.js";
  import { splitPlaceholders, archiveToken } from "./lib/chronicle.js";
  import { stripLinkEmbed } from "./lib/linkembed.js";
  import { S, customEmojiMap, openContextMenu, flash, clockOpts, tintFor, faceFor, activeGuild, archiveFace, appLocale, openProfilePopover, memberByFpr } from "./lib/state.svelte.js";
  import { linkLine, lineText } from "./lib/chronlink.js";
  import { reactionImage } from "./lib/customemoji.js";
  import { longpress } from "./lib/touch.js";

  // `m` is a ChronicleMessageView: author and avatar already resolved from the
  // manifest's table, so this component never sees an index — and never looks a
  // name up among the live members, which is the same rule as the mention one.
  // `first` marks the first row of an author's run, which is where the name,
  // the face and the time go.
  let { m, first = true, channelId = "" } = $props();

  const cemoji = $derived(customEmojiMap());

  // Attachment tokens are REAL tokens: the importer sealed those files into
  // ordinary blobs, so they fetch and decrypt through exactly the components a
  // live message uses. The archive carries them in their own field rather than
  // inline, so the body is joined back together here.
  // A chunk carries bare concord://attach and concord://file tokens; the
  // parsers read the markdown a live message carries, so each is wrapped as
  // one. Bare, every archived picture and file parsed as nothing and the row
  // drew empty.
  const attachContent = $derived((m.attach || []).map(archiveToken).join("\n"));
  const images = $derived(parseAttachTokens(attachContent));
  const files = $derived(parseFileTokens(attachContent));

  // …and the files it could NOT carry are a line of text in the body, which is
  // lifted back out so the feed can draw a stub rather than leaving square
  // brackets mid-sentence.
  const split = $derived(splitPlaceholders(m.content || ""));
  const bodyText = $derived(stripLinkEmbed(stripAttachTokens(split.text)).trim());
  const missing = $derived(split.files);

  // The time only. A day divider sits above every run of these rows and says
  // "SATURDAY, DECEMBER 25" — the row 40px under it said "Dec 25, 2021,
  // 03:35 PM", the same date twice, in two formats and two typefaces, on every
  // one of two thousand rows. The divider carries the day; the row carries the
  // moment, exactly as a live row does.
  //
  // The full reading stays on the hover title and in the context menu's header,
  // because "when exactly" is the whole point of scrolling this far.
  const stampFull = $derived.by(() => {
    const d = new Date((Number(m.nano) || 0) / 1e6);
    if (isNaN(d)) return "";
    return d.toLocaleString(appLocale(), {
      year: "numeric",
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      ...clockOpts(),
    });
  });
  const stamp = $derived.by(() => {
    const d = new Date((Number(m.nano) || 0) / 1e6);
    if (isNaN(d)) return "";
    return d.toLocaleTimeString(appLocale(), { hour: "2-digit", minute: "2-digit", ...clockOpts() });
  });

  const plain = $derived(bodyText || missing.map((f) => f.name).join(", "));

  // When the source said it was edited, and when.
  const editedFull = $derived.by(() => {
    if (!m.edited) return "";
    const d = new Date((Number(m.edited) || 0) / 1e6);
    return isNaN(d) ? "Edited" : `Edited ${d.toLocaleString(appLocale(), { dateStyle: "medium", timeStyle: "short", ...clockOpts() })}`;
  });

  // A reply quotes what it answers, as a live reply does. The core resolved the
  // quote from the pages it opened; the original row is found by its source id
  // when it is drawn, and scrolled to.
  function jumpToReplied() {
    const el = document.querySelector(`[data-arc-id="${CSS.escape(m.replyTo || "")}"]`);
    if (!el) {
      flash("The original message is further back in the archive", "info");
      return;
    }
    el.scrollIntoView({ block: "center", behavior: "smooth" });
    el.classList.add("arc-flash");
    setTimeout(() => el.classList.remove("arc-flash"), 1600);
  }

  // The author's roles in the source, resolved by the core against this
  // guild's roles: the name takes the colour of the highest coloured one, as it
  // did there. Display only: an archived author is not a member and holds
  // nothing here. Colours are checked as #rrggbb before they reach a style.
  const hex = (c) => (/^#[0-9a-f]{6}$/i.test(c || "") ? c : "");
  const nameColor = $derived(hex(m.roleColor));
  const roles = $derived((m.roles || []).slice(0, 32));
  let card = $state(false);

  // The persona's link, read live by author index so a link confirmed or
  // withdrawn anywhere redraws the row. Once the link draws (link.look), the
  // row shows the member's live name, picture and colour (2.10).
  const link = $derived(m.authorIx >= 0 ? S.chronLinks?.[m.authorIx] || null : null);
  const linkMine = $derived(!!link && link.member === S.identity?.fingerprint);
  // The face the row draws: the archive's, or the member's current look when
  // they chose it (2.10). importedAs keeps the archive's name on the row.
  const face = $derived(archiveFace(m.authorIx ?? -1, m.author, m.avatar));
  // A persona drawn as its member (2.10) opens the member's own profile card,
  // where "Imported as …" holds the link and its controls (2.6). The archive
  // card is for a persona no member is drawn as.
  function openFace(e) {
    if (link?.look) openProfilePopover(link.member, e.currentTarget);
    else card = !card;
  }
  const linkTitle = $derived.by(() => {
    if (!link) return "";
    const g = activeGuild();
    const owner = g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "the owner";
    return lineText(linkLine(link, faceFor(link.member).name, owner));
  });

  function rowMenu(e) {
    if (!plain) return;
    openContextMenu(
      e,
      [
        {
          label: "Copy text",
          icon: "copy",
          onClick: () => {
            navigator.clipboard?.writeText(plain);
            flash("Copied text", "success");
          },
        },
      ],
      { title: `${m.author} · ${stampFull}` },
    );
  }
</script>

<div class="msg arc" class:compact={!first} data-arc-id={m.id || null} role="article" use:longpress={{ handler: rowMenu }} oncontextmenu={rowMenu}>
  {#if first}
    <span class="av-slot">
      <!-- The face comes from the manifest, never from the member list: an
           archived author is a name out of another community's history and may
           happen to collide with somebody here.
           The colour comes from the NAME. Without one every author without a
           picture drew on the same default plate, so BA, AD, GR and LI were
           four different people in four identical discs and three years of
           somebody's history read as one anonymous voice. -->
      <!-- The face opens the same card as the name: it is where a click on
           a person goes everywhere else in the app. -->
      <button type="button" class="arc-face" aria-label="{m.author || 'unknown'} in the imported archive"
        aria-expanded={card} onclick={openFace}>
        <Avatar
          name={face.name || "?"}
          image={face.image}
          color={face.color}
          size={S.isMobile ? 34 : S.prefs.density === "comfortable" ? 40 : 36}
        />
      </button>
    </span>
  {:else}
    <span class="gutter"></span>
  {/if}

  <div class="msg-main">
    {#if first}
      <div class="msg-head">
        <button type="button" class="sender arc-sender" style:color={nameColor || null}
          aria-expanded={card} onclick={openFace}>{face.name}</button>
        {#if face.importedAs}
          <!-- The archive's name, always on the row, in plain text (2.10). -->
          <span class="imported-as" data-testid="arc-imported-as">· imported as {face.importedAs}</span>
        {/if}
        {#if m.bot}<BotBadge title="A bot or webhook in the source community" />{/if}
        {#if link}
          <!-- The link mark: the persona is linked to a member. Its title is
               the link line, basis and all; the card says the rest. -->
          <button type="button" class="arc-linkmark" class:mine={linkMine} title={linkTitle}
            aria-label={linkMine ? "Linked to you. " + linkTitle : linkTitle} onclick={openFace}>
            <Icon name="link" size={11} />{#if linkMine}<span>you</span>{/if}
          </button>
          {#if link.look && memberByFpr(link.member)?.guard}<NameMark guard={memberByFpr(link.member).guard} />{/if}
        {/if}
        <!-- No per-row ARCHIVE chip. The import produces one divider that says
             the whole thing once — "imported archive · Jan 2019 – Dec 2021" —
             and the day dividers under it carry pre-2022 dates, so repeating
             the word on all 1,981 rows, between the name and the time where
             the eye lands first, told the reader nothing they had not already
             been told and pushed the time out of its column. -->
        <span class="time" title={stampFull}>{stamp}</span>
        <!-- After the time, never between name and time: a quiet word that
             says this "Ada" is a name out of an imported history, not the
             member called Ada who might be in the list beside the feed. -->
        <span class="imported" title="From an imported archive. This name is not a member here.">imported</span>
      </div>
      {#if card}
        <ArchiveCard authorIx={m.authorIx ?? -1} name={m.author} avatar={m.avatar} {roles} {nameColor} onClose={() => (card = false)} />
      {/if}
    {/if}

    {#if m.replyTo}
      <button class="arc-reply" onclick={jumpToReplied} title="Show the message this replied to">
        {#if m.replyAuthor || m.replyText}
          <span class="ar-name">{m.replyAuthor || "someone"}</span>
          <span class="ar-text">{m.replyText}</span>
        {:else}
          <span class="ar-text ar-missing">Replying to an earlier message</span>
        {/if}
      </button>
    {/if}

    {#if bodyText}
      <div class="body" use:highlightCode={bodyText}>{@html renderMarkdown(bodyText, [], cemoji, null)}</div>
    {/if}
    {#if m.edited || m.pinned}
      <div class="arc-meta">
        {#if m.pinned}<span class="arc-pin" title="Pinned in the source channel"><Icon name="pin" size={11} /> pinned</span>{/if}
        {#if m.edited}<span class="arc-edited" title={editedFull}>(edited)</span>{/if}
      </div>
    {/if}

    {#each images as tok (tok.blobId)}
      <Attachment {channelId} {tok} />
    {/each}
    {#each files as tok (tok.blobId)}
      {#if tok.mime?.startsWith("video/")}
        <VideoAttachment {channelId} {tok} />
      {:else if tok.mime?.startsWith("audio/") && !isVoiceClip(tok)}
        <AudioAttachment {channelId} {tok} />
      {:else}
        <FileAttachment {channelId} {tok} />
      {/if}
    {/each}

    {#each missing as f, i (f.name + i)}
      <!-- Not an error. The export named this file and did not bring it, or the
           import policy chose to leave it behind; either way the archive is
           telling the truth about what it holds. A grey slip, not a red one. -->
      <div class="ghost-file">
        <span class="gf-ic"><Icon name="attach" size={13} /></span>
        <span class="gf-name">{f.name}</span>
        {#if f.size}<span class="gf-size">{f.size}</span>{/if}
        <span class="gf-note">not in the archive</span>
      </div>
    {/each}

    {#if m.reactions && Object.keys(m.reactions).length}
      <!-- Counts, not buttons. Nobody can add to a reaction on a message that
           was written in another place five years ago, and a pill that looks
           pressable and isn't is worse than a number. -->
      <div class="arc-reactions">
        {#each Object.entries(m.reactions) as [emoji, count] (emoji)}
          {@const cimg = reactionImage(cemoji, emoji)}
          <span class="arc-reaction">
            {#if cimg}<img class="cemoji" src={cimg} alt={emoji} />{:else}<span>{emoji}</span>{/if}
            <span class="rcount">{count}</span>
          </span>
        {/each}
      </div>
    {/if}
  </div>
</div>

<style>
  /* The same skeleton as a live row — avatar gutter, then a column — so the
     archive reads as continuous history rather than a different app. What
     changes is the ink: everything here is one step quieter, which is what
     "these are not live messages" looks like without a banner on every row. */
  .msg {
    display: flex;
    gap: var(--sp-3);
    position: relative;
    padding: var(--msg-pad-y, 2px) 0;
    border-radius: var(--radius-sm);
  }
  /* Groups are made in the markup (see Message.svelte). */
  .msg:not(.compact) {
    margin-top: var(--msg-gap, 16px);
  }
  /* A word, not a pill: the seam above already says the whole history was
     imported, so this only has to tell "Ada" apart from a member called Ada. */
  .imported {
    font-size: var(--fs-micro);
    color: var(--text-faint);
  }
  :global(:root[data-density="compact"]) .av-slot,
  :global(:root[data-density="compact"]) .gutter {
    display: none;
  }
  .av-slot {
    flex-shrink: 0;
    opacity: 0.75;
  }
  .arc-face {
    display: block;
    background: none;
    border: 0;
    padding: 0;
    border-radius: 50%;
    cursor: pointer;
  }
  .arc-face:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  /* Keeps a grouped row's text aligned under the author's name. Empty on
     purpose: there is no hover timestamp to reveal, because the row above
     already prints an absolute one. */
  .gutter {
    width: 36px;
    flex-shrink: 0;
  }
  .msg-main {
    min-width: 0;
    flex: 1;
  }
  .msg-head {
    display: flex;
    gap: var(--sp-2);
    align-items: baseline;
    min-width: 0;
    flex-wrap: wrap;
  }
  /* Muted unless a source role colours it; the button opens the archive card. */
  .arc-sender {
    background: none;
    border: 0;
    padding: 0;
    font: inherit;
    cursor: pointer;
  }
  .arc-sender:hover {
    text-decoration: underline;
  }
  /* The link mark (MIGRATION-DISCORD 2.6): a small chain after the name,
     beside "imported". The viewer's own personas say "you". */
  .imported-as {
    font-size: var(--fs-small);
    color: var(--text-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    min-width: 0;
  }
  .arc-linkmark {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    align-self: center;
    padding: 1px 6px;
    border: 0;
    border-radius: var(--radius-pill, 999px);
    background: var(--accent-soft);
    color: var(--accent-hover);
    font-size: var(--fs-micro);
    font-weight: 600;
    line-height: 15px;
    cursor: pointer;
  }
  .arc-linkmark:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }
  .sender {
    font-weight: 600;
    color: var(--text-muted);
    font-size: var(--fs-ui);
  }
  .time {
    color: var(--text-faint);
    font-size: var(--fs-tiny);
  }
  /* Same metrics as a live body (Message.svelte), one shade quieter. */
  .body {
    margin-top: 2px;
    color: var(--text-muted);
    line-height: 1.5;
    white-space: pre-wrap;
    word-break: break-word;
    max-width: var(--measure, 92ch);
  }
  .body :global(a) {
    color: var(--accent-hover);
  }
  .body :global(code) {
    background: var(--bg-2);
    border-radius: var(--radius-sm);
    padding: 1px 4px;
    font-family: var(--mono-font);
    font-size: 0.92em;
  }
  .body :global(pre) {
    background: var(--bg-2);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: var(--sp-2);
    overflow-x: auto;
    margin: var(--sp-1) 0;
  }
  .body :global(pre code) {
    background: transparent;
    padding: 0;
  }
  .body :global(img.emoji),
  .body :global(img.cemoji) {
    width: 1.25em;
    height: 1.25em;
    vertical-align: -0.22em;
    object-fit: contain;
  }
  .body :global(blockquote) {
    border-left: 3px solid var(--border);
    margin: 2px 0;
    padding-left: var(--sp-2);
  }
  /* A file the archive names and does not hold. File-shaped, so the eye reads
     "there was something here" rather than "something went wrong". */
  .ghost-file {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    max-width: 420px;
    margin-top: var(--sp-1);
    padding: 6px var(--sp-2);
    border: 1px dashed var(--border);
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--bg-2) 60%, transparent);
    color: var(--text-faint);
    font-size: var(--fs-compact);
  }
  .gf-ic {
    display: inline-flex;
    opacity: 0.7;
    flex-shrink: 0;
  }
  .gf-name {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-muted);
  }
  .gf-size {
    flex-shrink: 0;
  }
  .gf-note {
    flex-shrink: 0;
    margin-left: auto;
    font-size: var(--fs-tiny);
    font-style: italic;
  }
  /* The quote of what a reply answers: the live reply's shape, one step
     quieter, under the name. */
  .arc-reply {
    position: relative;
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    width: fit-content;
    max-width: min(100%, 640px);
    min-width: 0;
    margin: 4px 0 4px;
    padding: 3px 10px 3px 12px;
    font: inherit;
    font-size: var(--fs-compact);
    color: var(--text-faint);
    text-align: start;
    background: color-mix(in srgb, var(--text) 4%, transparent);
    border: none;
    border-radius: var(--radius-sm);
    cursor: pointer;
  }
  .arc-reply::before {
    content: "";
    position: absolute;
    inset-block: 3px;
    inset-inline-start: 0;
    width: 3px;
    border-radius: 3px;
    background: color-mix(in srgb, var(--text-faint) 60%, transparent);
  }
  .arc-reply:hover {
    color: var(--text-muted);
  }
  .ar-name {
    flex-shrink: 0;
    font-weight: 600;
    color: var(--text-muted);
  }
  .ar-text {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ar-missing {
    font-style: italic;
  }
  .arc-meta {
    display: flex;
    gap: var(--sp-2);
    margin-top: 1px;
    font-size: var(--fs-tiny);
    color: var(--text-faint);
  }
  .arc-pin {
    display: inline-flex;
    align-items: center;
    gap: 3px;
  }
  :global(.msg.arc.arc-flash) {
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    transition: background 0.4s ease;
  }
  .arc-reactions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
    margin-top: var(--sp-1);
  }
  .arc-reaction {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 1px 7px;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--bg-2);
    color: var(--text-faint);
    font-size: var(--fs-small);
    line-height: 1.6;
  }
  .arc-reaction .cemoji {
    width: 15px;
    height: 15px;
    object-fit: contain;
  }
  .rcount {
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }
</style>
