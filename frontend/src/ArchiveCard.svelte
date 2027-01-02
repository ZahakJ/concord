<script>
  // The card of an old name (docs/MIGRATION-DISCORD.md 2.18): someone who
  // wrote here before the move, or writes in the old guild through the
  // mirror, and is not a member. Three lines and at most one action:
  //
  //   [portrait] Malikovnikov's Rule
  //   Wrote here before the move. Not a member.
  //   12,345 messages · 2021 to 2026
  //
  // A name drawn as a member opens that member's own profile card instead
  // (PersonaSection). What a link is doing in any other state (asked,
  // not yet confirmed, its member gone) is said here only to the two people
  // it concerns, the member and the owner.
  //
  // What a viewer may do depends on who they are (cardState): a seated
  // member may say "This was me"; the asker sees the line to post and may
  // withdraw; the linked member may take themselves off; the owner links
  // himself, confirms, unlinks. The core refuses all of it to anyone else,
  // so this file only decides what is offered.
  import { untrack } from "svelte";
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import BotBadge from "./BotBadge.svelte";
  import { S, activeGuild, faceFor, flash, loadChronStats, openProfilePopover, refreshChronLinks, refreshGuilds, selectGuild, tintFor } from "./lib/state.svelte.js";
  import { acct } from "./lib/pagestore.js";
  import { noteDraft } from "./lib/drafts.svelte.js";
  import { api } from "./lib/api.js";
  import { cardState, claimOffer, linkedElsewhere, linkSelf } from "./lib/chronlink.js";
  import { cardLines, privateLine } from "./lib/oldname.js";
  import { historyLine } from "./lib/people.js";
  import { message as inviteMessage, refusedCode, whyNot } from "./lib/handinvite.js";

  let {
    authorIx = -1,
    name = "",
    avatar = "",
    bot = false,
    // mirrored: an old name the mirror knows; with no archive author behind
    // it (authorIx < 0) it writes in the old guild, and gone says it left.
    mirrored = false,
    gone = false,
    onClose = null,
    onClaim = null,
    framed = true,
  } = $props();
  let el = $state(null);
  // A card opened from a row lives in the feed. It holds the feed still while
  // it is open (MessageList stops re-pinning to the newest message), then
  // brings the whole card into view once the row has grown.
  $effect.pre(() => {
    if (!framed) return;
    untrack(() => S.archiveCardHold++);
    return () => untrack(() => (S.archiveCardHold = Math.max(0, S.archiveCardHold - 1)));
  });
  $effect(() => {
    if (!framed || !el) return;
    // And again whenever the card itself changes size (a request turns into
    // a line to post, a line into a link), so no state of it ends up half off
    // screen.
    const show = () => el?.scrollIntoView?.({ block: "nearest" });
    let raf = requestAnimationFrame(() => (raf = requestAnimationFrame(show)));
    const ro = typeof ResizeObserver === "function" ? new ResizeObserver(() => requestAnimationFrame(show)) : null;
    ro?.observe(el);
    return () => {
      cancelAnimationFrame(raf);
      ro?.disconnect();
    };
  });
  $effect(() => {
    if (authorIx >= 0) untrack(() => loadChronStats());
  });

  const g = $derived(activeGuild());
  const viewer = $derived(S.identity?.fingerprint || "");
  const isOwner = $derived(!!g?.isOwner);
  const ownerName = $derived(g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "the owner");
  // The mirror has ended: nothing checks a post in the old guild any more,
  // so the card does not ask for one.
  const mirrorOver = $derived(S.bridge?.policy?.state === "off");
  const seated = $derived(!!g);
  const cs = $derived(
    cardState({ authorIx, links: S.chronLinks, mine: S.chronMine, viewer, seated: seated && authorIx >= 0, closed: !!S.chronClosed?.[authorIx] }),
  );
  const member = $derived(cs.link ? faceFor(cs.link.member) : null);
  const lines = $derived(
    cardLines({
      archived: authorIx >= 0,
      gone,
      stat: authorIx >= 0 && S.chronStats?.complete && S.chronStats.archive === S.chronicle?.id ? S.chronStats.authors?.[authorIx] : null,
    }),
  );
  // The link's state, said to its member and the owner only.
  const mine = $derived(privateLine({ link: cs.link, viewer, isOwner, memberName: member?.name || "", ownerName }));
  // Members' pending requests on this name, for the owner. His own is
  // confirmed from the card itself.
  const asks = $derived(isOwner ? (S.chronQueue || []).filter((q) => q.author === authorIx && !q.mine) : []);
  let busy = $state(false);

  // The owner's own old name is one tap. A member asks with "This was me".
  const offer = $derived(
    bot ? "" : claimOffer({ isOwner, canClaim: !!cs.canClaim, ownerLinked: isOwner && linkedElsewhere(S.chronLinks, authorIx, viewer) }),
  );

  async function claimSelf(pending = "") {
    if (busy) return;
    busy = true;
    try {
      await linkSelf(api, { guild: S.activeGuildId, chronicle: S.chronicle?.id || "", author: authorIx, me: viewer, pending });
      await refreshChronLinks();
      flash(`Your old messages as ${name} are yours`, "success");
    } catch (err) {
      flash(err);
      await refreshChronLinks().catch(() => {});
    } finally {
      busy = false;
    }
  }

  // The owner's personal invite for this name (PERSONAL-INVITES 13), from
  // the card itself: minted, and the message naming the person copied in
  // one tap, ready to paste into a chat he knows is theirs. The same link
  // People mints; anything past the first link is managed there.
  const canInvite = $derived(isOwner && !bot && authorIx >= 0 && cs.state === "unclaimed" && !cs.closed);
  // Why the core would refuse the invite, asked before it is offered, so the
  // button is drawn off with the reason under it rather than failing.
  let inviteWhyNot = $state("");
  $effect(() => {
    if (!canInvite) {
      inviteWhyNot = "";
      return;
    }
    const gid = S.activeGuildId;
    const ix = authorIx;
    void S.chronLinks; // asked again when the links are read again (a Locate refreshes them)
    let live = true;
    let timer = 0;
    // While the core reads the export by itself, ask again now and then:
    // Invite opens when the read is done, with nothing to press.
    const ask = () =>
      api
        .invitesWhyNot(gid, ix)
        .then((c) => {
          if (!live) return;
          inviteWhyNot = c || "";
          if (inviteWhyNot === "searching") timer = setTimeout(ask, 3000);
        })
        .catch(() => {});
    ask();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  });
  let inviting = $state(false);
  async function invite() {
    if (inviting) return;
    inviting = true;
    try {
      const gid = S.activeGuildId;
      const [l] = await api.invitesMintFor(gid, authorIx);
      const guildName = (S.guilds || []).find((x) => x.id === gid)?.name || "the guild";
      try {
        await navigator.clipboard.writeText(inviteMessage(l, guildName));
        flash(`Invite for ${l.name || name} copied. Send it to them yourself.`, "success");
      } catch {
        flash("The invite is made, but copying was refused. Copy it from Manage.", "info");
      }
    } catch (err) {
      // The two refusals the owner can act on point at Manage, where the
      // name's sheet has New link and says what is missing.
      const msg = String(err?.message || err || "");
      const go = { label: "Manage", run: manage };
      if (/already has an invite/.test(msg)) flash(`${name} already has an invite out. Manage has New link.`, "info", go);
      else if (/cannot be invited/.test(msg)) {
        inviteWhyNot = refusedCode(msg) || "unknown";
        flash(whyNot(inviteWhyNot, name), "info", go);
      }
      else flash(err);
    } finally {
      inviting = false;
    }
  }

  function claim() {
    if (onClaim) return onClaim();
    // The claim sheet takes over from here: the card in the row closes, so
    // the same card is never drawn twice, once in the feed and once on top.
    onClose?.();
    S.modal = { kind: "chronLink", guildId: S.activeGuildId, author: authorIx, name, avatar, step: "claim" };
  }

  async function copyCode() {
    try {
      await navigator.clipboard?.writeText(`CONCORD-LINK ${cs.pending.code}`);
      flash("Copied the line to post", "success");
    } catch {
      flash("Could not copy; select the line instead", "info");
    }
  }

  function withdraw(claimId, leaving) {
    S.modal = {
      kind: "confirm",
      title: leaving ? "Take yourself off these messages?" : "Withdraw your request?",
      body: leaving
        ? `Your name and picture come off ${name}'s messages. They stay in the guild under the old name. ${ownerName} cannot undo this; to be linked again you would have to ask again.`
        : `${ownerName} will no longer see this request, and its line stops working for good. You can ask again later.`,
      confirmLabel: leaving ? "Take me off" : "Withdraw",
      onConfirm: async () => {
        S.modal = null;
        busy = true;
        try {
          await api.chronicleLinkWithdraw(S.activeGuildId, claimId);
          await refreshChronLinks();
          flash(leaving ? `You are off ${name}'s messages` : "Request withdrawn", "success");
        } catch (err) {
          flash(err);
        } finally {
          busy = false;
        }
      },
    };
  }

  function unlink() {
    S.modal = {
      kind: "confirm",
      title: `Unlink ${name}?`,
      body: `${name}'s messages go back to the old name and picture, and ${member?.name || "the member"} is no longer shown on them. Their profile is not touched.`,
      confirmLabel: "Unlink",
      onConfirm: async () => {
        S.modal = null;
        busy = true;
        try {
          await api.chronicleLinkRemove(S.activeGuildId, authorIx);
          await refreshChronLinks();
          flash(`${name} is unlinked`, "success");
        } catch (err) {
          flash(err);
        } finally {
          busy = false;
        }
      },
    };
  }

  // The owner's acts on a name are on its sheet in People.
  function manage() {
    onClose?.();
    S.modal = { kind: "people", guildId: S.activeGuildId, author: authorIx };
  }

  // "Send to Avicenna": the code, in a direct message to the owner, which
  // is where the owner's sheet looks for it (walkthrough 077).
  let sendingCode = $state(false);
  async function sendCode() {
    if (!cs.pending?.code || !g?.ownerFingerprint || sendingCode) return;
    sendingCode = true;
    // Read before the DM opens: it changes the active guild, and with it
    // who "the owner" is.
    const to = g.ownerFingerprint;
    const name = ownerName;
    const code = cs.pending.code;
    try {
      S.modal = null;
      // The direct message opens with the code already written, for her
      // to send: what goes to the owner is hers to see go.
      const dm = await api.startDM(to);
      const chan = dm?.channels?.[0]?.id;
      if (chan) {
        acct.setItem(`concord.draft.${chan}`, `CONCORD-LINK ${code}`);
        noteDraft(chan, `CONCORD-LINK ${code}`);
      }
      await refreshGuilds();
      await selectGuild(dm.id);
      flash(`Your code is written in your message to ${name}. Send it when ready.`, "info");
    } catch (e) {
      flash(e);
    } finally {
      sendingCode = false;
    }
  }

  // History: the log's lines for this name, in sentences. Read when the
  // card opens, so "History" is offered only when there is some: a bare
  // word with nothing behind it read as a stray label (walkthrough 075).
  let logLines = $state([]);
  let history = $state(null);
  $effect(() => {
    const ix = authorIx;
    const gid = S.activeGuildId;
    void cs.state;
    if (ix < 0 || !gid) return;
    let live = true;
    api
      .chronicleNameHistory(gid, ix)
      .then((h) => live && (logLines = h || []))
      .catch(() => {});
    return () => (live = false);
  });
  function toggleHistory() {
    history = history ? null : logLines;
  }

  function openMember(e) {
    if (cs.link) openProfilePopover(cs.link.member, e.currentTarget);
  }
</script>

<div class="arc-card" class:framed bind:this={el} role="dialog" aria-label={name || "unknown"} tabindex="-1"
  onkeydown={(e) => e.key === "Escape" && onClose?.()}>
  <div class="head">
    <Avatar name={name || "?"} image={avatar || ""} color={tintFor(name || "?")} size={44} />
    <div class="who">
      <strong class="pname">{name || "unknown"}{#if bot}<BotBadge title="A bot or webhook before the move" />{/if}</strong>
      <span class="line" data-testid="arc-card-line">{lines.line}</span>
      {#if lines.count}<span class="line faint" data-testid="arc-card-count">{lines.count}</span>{/if}
    </div>
    {#if onClose}
      <button type="button" class="arc-card-x iconbtn" aria-label="Close" onclick={() => onClose?.()}><Icon name="close" size={14} /></button>
    {/if}
  </div>

  {#if cs.link?.look && cs.state !== "linkedMe" && !isOwner}
    <!-- Reached from the list of old names: this one is a member now. -->
    <p class="say"><button type="button" class="plink" onclick={openMember}>Now <strong>{member?.name}</strong></button></p>
  {/if}

  {#if mine.length}
    <p class="say" data-testid="arc-link-line">
      {#each mine as p, i (i)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}
    </p>
  {/if}

  {#if cs.state === "linkedMe" || (cs.link && isOwner)}
    <div class="acts">
      {#if cs.link?.look}<button type="button" class="plink" onclick={openMember}>Open profile</button>{/if}
      {#if cs.state === "linkedMe"}
        <button type="button" class="plink danger" disabled={busy} onclick={() => withdraw(cs.link.evidence, true)} data-testid="arc-leave">Take me off these messages</button>
      {/if}
      {#if isOwner}
        <button type="button" class="plink danger" disabled={busy} onclick={unlink}>Unlink</button>
      {/if}
    </div>
  {:else if cs.state === "pending" && isOwner}
    <div class="acts">
      {#if !linkedElsewhere(S.chronLinks, authorIx, viewer)}
        <button type="button" class="plink strong" disabled={busy} onclick={() => claimSelf(cs.pending.claimId)} data-testid="arc-self">This is me</button>
      {/if}
      <button type="button" class="plink danger" disabled={busy} onclick={() => withdraw(cs.pending.claimId, false)}>Withdraw</button>
    </div>
  {:else if cs.state === "pending"}
    <!-- The asker. Before the link service, the old account posts a line;
         this is one of the places a member must act on Discord, so it says
         where (D8). -->
    <!-- Once the mirror has ended there is no checking a post in the old
         guild: the code goes to the owner (walkthrough 077). The status is
         its own line; the two acts are separate words, apart. -->
    <div class="pending" data-testid="arc-pending">
      <p class="say">
        {#if mirrorOver}
          Send this code to {ownerName} in a Concord direct message. With the mirror ended, {ownerName} links on your word:
        {:else}
          Send this code to {ownerName} in a Concord direct message, or post it in the old Discord guild from the account that wrote these messages:
        {/if}
      </p>
      <p class="code-line"><code class="code" data-testid="arc-code">CONCORD-LINK {cs.pending.code}</code></p>
      <p class="wait" data-testid="arc-wait">Waiting for {ownerName} to confirm.</p>
      <div class="acts spread">
        {#if g?.ownerFingerprint}
          <button type="button" class="plink strong" disabled={sendingCode} onclick={sendCode} data-testid="arc-send">
            <Icon name="send" size={12} /> Send to {ownerName}
          </button>
        {/if}
        <button type="button" class="plink" onclick={copyCode}><Icon name="copy" size={12} /> Copy code</button>
        <button type="button" class="plink danger" disabled={busy} onclick={() => withdraw(cs.pending.claimId, false)}>Withdraw the request</button>
      </div>
    </div>
  {:else}
    {#if cs.note === "expired"}
      <p class="say" data-testid="arc-expired">Not answered. Ask again.</p>
    {:else if cs.note === "declined"}
      <p class="say">{ownerName} did not link this name to you.</p>
    {:else if cs.note === "other"}
      <p class="say" data-testid="arc-other">{ownerName} linked this name to someone else.</p>
    {:else if cs.note === "unlinked"}
      <!-- The owner's unlink lasts until he restores it (2.8). Taking
           yourself off makes it final. -->
      <p class="say" data-testid="arc-unlinked">Unlinked by {ownerName}, who can restore it.</p>
    {/if}
    {#if offer === "self" || canInvite}
      <div class="acts">
        {#if offer === "self"}
          <button type="button" class="plink strong" disabled={busy} onclick={() => claimSelf()} data-testid="arc-self">This is me</button>
        {/if}
        {#if canInvite}
          <button
            type="button"
            class="plink"
            class:strong={offer !== "self" && !inviteWhyNot}
            disabled={inviting || !!inviteWhyNot}
            aria-describedby={inviteWhyNot ? `arc-invite-why-${authorIx}` : undefined}
            onclick={invite}
            data-testid="arc-invite"
          >
            <Icon name="link" size={12} /> {inviting ? "Making the link…" : "Invite"}
          </button>
        {/if}
      </div>
      {#if canInvite && inviteWhyNot}
        <p class="say" id="arc-invite-why-{authorIx}" data-testid="arc-invite-why">{whyNot(inviteWhyNot, name)}</p>
      {/if}
    {:else if offer === "code"}
      <div class="acts">
        <button type="button" class="plink strong" onclick={claim} data-testid="arc-claim">This was me</button>
      </div>
    {/if}
    {#if cs.note === "unlinked"}
      <div class="acts">
        <button type="button" class="plink danger" disabled={busy} onclick={() => withdraw(cs.noteClaim, true)}>Take me off these messages</button>
      </div>
    {/if}
  {/if}

  {#if asks.length}
    <div class="asks" data-testid="arc-asks">
      {#each asks as q (q.member + q.claimId)}
        {@const f = faceFor(q.member, q.memberName)}
        <div class="ask">
          <Avatar name={f.name} image={f.image} color={f.color} size={20} />
          <span class="ask-name"><strong>{q.mine ? "You" : f.name}</strong> asks for this name.</span>
          <button type="button" class="plink" onclick={manage}>Answer…</button>
        </div>
      {/each}
    </div>
  {/if}

  <!-- The owner's way to the name's sheet in People, and the log's lines
       for this name in sentences (slice 4). -->
  {#if authorIx >= 0 && (isOwner || logLines.length)}
    <div class="foot">
      {#if isOwner}<button type="button" class="plink" onclick={manage} data-testid="arc-manage">Manage</button>{/if}
      {#if logLines.length}
        <button type="button" class="plink" onclick={toggleHistory} aria-expanded={!!history} data-testid="arc-history">
          {history ? "Hide history" : "Show history"}
        </button>
      {/if}
    </div>
  {/if}
  {#if history?.length}
    <ol class="history">{#each history as l, i (i)}<li>{historyLine(l)}</li>{/each}</ol>
  {/if}
</div>

<style>
  /* Calm and typographic: a portrait, three lines, one action. The card is
     the only container; nothing inside it is boxed. */
  .foot {
    display: flex;
    gap: var(--sp-3);
  }
  .history {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: 2px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .arc-card {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    min-width: 0;
  }
  /* In the feed: no box, no shadow. A hairline on the leading edge ties the
     card to the row it opened from; the feed's own ground shows through. */
  .arc-card.framed {
    position: relative;
    z-index: 5;
    margin: var(--sp-1) 0 var(--sp-2);
    width: min(340px, 100%);
    padding: var(--sp-1) 0 var(--sp-1) var(--sp-3);
    border-inline-start: 1px solid var(--border-strong, var(--border));
    /* Brought into view clear of the feed's faded bottom edge and the strip
       kept for the typing line: on a phone at 360 px the card's last line
       (its one action) opened under the fade, and read as cut off. */
    scroll-margin-bottom: calc(var(--feed-pad, 16px) + var(--typing-h, 24px) + 40px);
    scroll-margin-top: 24px;
  }
  .head {
    display: flex;
    gap: var(--sp-3);
    align-items: flex-start;
  }
  .who {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
    flex: 1;
  }
  .pname {
    display: inline-flex;
    align-items: baseline;
    gap: 6px;
    font-size: var(--fs-ui);
    line-height: 1.3;
    overflow-wrap: anywhere;
  }
  .line {
    font-size: var(--fs-small);
    line-height: 1.4;
    color: var(--text-muted);
  }
  .line.faint {
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .arc-card-x {
    align-self: flex-start;
  }
  .say {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .say strong {
    color: var(--text);
    font-weight: 600;
  }
  .acts {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-3);
    align-items: center;
  }
  .sm {
    padding: 5px 12px;
    font-size: var(--fs-small);
  }
  .plink {
    padding: 0;
    border: 0;
    background: none;
    font: inherit;
    font-size: var(--fs-small);
    color: var(--text);
    cursor: pointer;
  }
  .plink:hover:not(:disabled) {
    text-decoration: underline;
  }
  .plink:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 2px;
  }
  .plink.strong {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    color: var(--accent-hover);
    font-weight: 600;
  }
  .acts.spread {
    gap: var(--sp-1) var(--sp-5);
  }
  .plink.danger {
    color: var(--danger-text);
  }
  .plink:disabled {
    opacity: 0.6;
    cursor: default;
  }
  .pending {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .code-line {
    margin: 0;
  }
  .code {
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: var(--fs-ui);
    letter-spacing: 0.04em;
    overflow-wrap: anywhere;
    user-select: all;
    color: var(--text);
  }
  .wait {
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .asks {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .ask {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .ask-name {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ask-name strong {
    color: var(--text);
    font-weight: 600;
  }
</style>
