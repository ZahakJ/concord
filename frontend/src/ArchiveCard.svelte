<script>
  // The archive card: an archived author as the archive has them, and, since
  // docs/MIGRATION-DISCORD.md 2.6, the one place a persona's link lives.
  //
  // The face and the name at the top are ALWAYS the archive's own, whatever
  // the link says: the card is about the persona, and a reader must be able
  // to see who the export said wrote these messages. A link adds a second
  // row under it, with the member's current name and picture and the basis
  // the owner recorded — never the word "verified".
  //
  // What a viewer may do depends on who they are (cardState): a seated member
  // may claim an unclaimed persona; the claimant sees their code and may
  // withdraw; the linked member may leave the persona; the owner confirms or
  // unlinks. The core refuses all of it to anyone else, so this file only
  // decides what is offered.
  import { untrack } from "svelte";
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import Switch from "./Switch.svelte";
  import UnconfirmedMark from "./UnconfirmedMark.svelte";
  import { S, activeGuild, faceFor, flash, openProfilePopover, refreshChronLinks, tintFor } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { cardState, claimOffer, linkLine, linkSelf, lineText, nextLine, postURL } from "./lib/chronlink.js";

  let { authorIx = -1, name = "", avatar = "", roles = [], nameColor = "", onClose = null, onClaim = null, framed = true } = $props();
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
    // And again whenever the card itself changes size (a claim turns into a
    // code, a code into a link), so no state of it ends up half off screen.
    const show = () => el?.scrollIntoView?.({ block: "nearest" });
    let raf = requestAnimationFrame(() => (raf = requestAnimationFrame(show)));
    const ro = typeof ResizeObserver === "function" ? new ResizeObserver(() => requestAnimationFrame(show)) : null;
    ro?.observe(el);
    return () => {
      cancelAnimationFrame(raf);
      ro?.disconnect();
    };
  });

  const g = $derived(activeGuild());
  const viewer = $derived(S.identity?.fingerprint || "");
  const isOwner = $derived(!!g?.isOwner);
  const ownerName = $derived(g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "the owner");
  const seated = $derived(!!g);
  const cs = $derived(
    cardState({ authorIx, links: S.chronLinks, mine: S.chronMine, viewer, seated: seated && authorIx >= 0 }),
  );
  const member = $derived(cs.link ? faceFor(cs.link.member) : null);
  const line = $derived(cs.link ? linkLine(cs.link, member?.name || "a member", ownerName) : []);
  const seePost = $derived(cs.link ? postURL(cs.link.post) : "");
  // Members' pending claims on this persona, for the owner. His own is
  // confirmed from the card itself.
  const asks = $derived(isOwner ? (S.chronQueue || []).filter((q) => q.author === authorIx && !q.mine) : []);
  const hex = (c) => (/^#[0-9a-f]{6}$/i.test(c || "") ? c : "");
  let busy = $state(false);

  // 2.5: the owner's own persona is one tap. A member's way in is the
  // personal invite; the code flow is for one who joined without it.
  const offer = $derived(claimOffer({ isOwner, canClaim: !!cs.canClaim }));
    async function claimSelf(pending = "") {
    if (busy) return;
    busy = true;
    try {
      await linkSelf(api, { guild: S.activeGuildId, chronicle: S.chronicle?.id || "", author: authorIx, me: viewer, pending });
      await refreshChronLinks();
      flash(`You are linked to ${name}`, "success");
    } catch (err) {
      flash(err);
      await refreshChronLinks().catch(() => {});
    } finally {
      busy = false;
    }
  }

  function claim() {
    if (onClaim) return onClaim();
    S.modal = { kind: "chronLink", guildId: S.activeGuildId, author: authorIx, name, avatar, step: "claim" };
  }

  async function copyCode() {
    try {
      await navigator.clipboard?.writeText(`CONCORD-LINK ${cs.pending.code}`);
      flash("Copied the line to post in Discord", "success");
    } catch {
      flash("Could not copy; select the line instead", "info");
    }
  }

  function withdraw(claimId, leaving) {
    S.modal = {
      kind: "confirm",
      title: leaving ? "Leave this persona?" : "Withdraw your request?",
      body: leaving
        ? `Your link to ${name} ends now, for everyone, and cannot be restored. The messages stay in the archive under ${name}. You can ask again later with a new request.`
        : `${ownerName} will no longer see this request, and its code stops working for good. You can ask again later with a new request.`,
      confirmLabel: leaving ? "Leave persona" : "Withdraw",
      onConfirm: async () => {
        S.modal = null;
        busy = true;
        try {
          await api.chronicleLinkWithdraw(S.activeGuildId, claimId);
          await refreshChronLinks();
          flash(leaving ? `You left ${name}` : "Request withdrawn", "success");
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
      body: `${member?.name || "The member"} stops being shown as ${name}. Their profile is not touched. A new link needs a new request from them.`,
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

  function confirmAsk(q) {
    S.modal = { kind: "migration", guildId: S.activeGuildId, confirm: { member: q.member, claimId: q.claimId } };
  }

  // 2.10: the member's own choice. Off by default; the owner's switch can
  // keep the archive's names for everyone, and then it cannot be turned on.
  const lookChosen = $derived(!!cs.link?.lookChosen);
  const lookOff = $derived(!!cs.link?.lookOff);
  async function toggleLook() {
    if (busy || (lookOff && !lookChosen)) return;
    busy = true;
    try {
      await api.chronicleLinkSetLook(S.activeGuildId, authorIx, !lookChosen);
      await refreshChronLinks();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  // DISCORD-BRIDGE 8.5: whether what this Discord account posts through the
  // mirror is shown as linked to the member. Theirs alone to choose.
  const liveChosen = $derived(!!cs.link?.liveChosen);
  const bridgeOn = $derived(!!S.bridge?.policy && S.bridge.policy.state !== "off");
  async function toggleLive() {
    if (busy) return;
    busy = true;
    try {
      await api.chronicleLinkSetLive(S.activeGuildId, authorIx, !liveChosen);
      await refreshChronLinks();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  // 2.9: the one Undo, while it is good, for this persona.
  const canUndo = $derived(!!S.chronUndo && S.chronUndo.guild === S.activeGuildId && S.chronUndo.author === authorIx);
  function useLook() {
    S.modal = { kind: "chronLook", guildId: S.activeGuildId, author: authorIx };
  }
  async function undoLook() {
    busy = true;
    try {
      await api.chronicleLinkUndoLook();
      await refreshChronLinks();
      flash("Put back your name and picture", "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  function openProfile(e) {
    if (cs.link) openProfilePopover(cs.link.member, e.currentTarget);
  }
</script>

<div class="arc-card" class:framed bind:this={el} role="dialog" aria-label="{name} in the imported archive" tabindex="-1"
  onkeydown={(e) => e.key === "Escape" && onClose?.()}>
  <div class="head">
    <Avatar name={name || "?"} image={avatar || ""} color={tintFor(name || "?")} size={52} />
    <div class="who">
      <strong class="pname" style:color={hex(nameColor) || null}>{name || "unknown"}</strong>
      <span class="kicker"><Icon name="clock" size={11} /> Imported archive</span>
    </div>
    {#if onClose}
      <button type="button" class="arc-card-x iconbtn" aria-label="Close" onclick={() => onClose?.()}><Icon name="close" size={14} /></button>
    {/if}
  </div>

  {#if cs.state === "linked" || cs.state === "linkedMe"}
    <div class="linked" data-testid="arc-link">
      <div class="lk-row">
        <span class="lk-ic" aria-hidden="true"><Icon name="link" size={13} /></span>
        <button type="button" class="lk-member" onclick={openProfile} aria-label="Open {member?.name}'s profile">
          <Avatar name={member?.name || "?"} image={member?.image || ""} color={member?.color} size={28} />
          <span class="lk-name">{member?.name}{cs.state === "linkedMe" ? " (you)" : ""}</span>
        </button>
        {#if cs.link.unconfirmed}<UnconfirmedMark persona={name} />{/if}
      </div>
      <p class="lk-line" data-testid="arc-link-line">
        {#each line as p, i (i)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}
      </p>
      {#if cs.state === "linkedMe"}
        <!-- The member's own choices (2.10, 2.9). Neither is ever made for them. -->
        <button type="button" class="lk-toggle" role="switch" aria-checked={lookChosen} data-testid="arc-look"
          disabled={busy || (lookOff && !lookChosen)} onclick={toggleLook}>
          <span class="lk-tw">
            <span class="lk-tt">Show my current look on my old messages</span>
            <span class="lk-ts">
              {#if lookOff}
                {ownerName} keeps the archive's names on archived messages.
              {:else}
                Your name and picture on these rows, with “imported as {name}” beside them.
              {/if}
            </span>
          </span>
          <Switch on={lookChosen && !lookOff} />
        </button>
        {#if bridgeOn || liveChosen}
          <button type="button" class="lk-toggle" role="switch" aria-checked={liveChosen} data-testid="arc-live"
            disabled={busy} onclick={toggleLive}>
            <span class="lk-tw">
              <span class="lk-tt">Show what I post on Discord now as mine</span>
              <span class="lk-ts">Messages this account writes on Discord, mirrored here, carry the link to you.</span>
            </span>
            <Switch on={liveChosen} />
          </button>
        {/if}
      {/if}
      <div class="acts">
        <button type="button" class="quiet sm" onclick={openProfile}><Icon name="user" size={12} /> Open profile</button>
        {#if seePost}
          <a class="quiet-link sm" href={seePost} target="_blank" rel="noopener noreferrer"><Icon name="globe" size={12} /> See the post</a>
        {/if}
        {#if cs.state === "linkedMe"}
          <button type="button" class="quiet sm" disabled={busy} onclick={useLook} data-testid="arc-use-look"><Icon name="user" size={12} /> Use this name and picture</button>
          {#if canUndo}
            <button type="button" class="quiet sm" disabled={busy} onclick={undoLook} data-testid="arc-undo-look">Undo</button>
          {/if}
          <button type="button" class="ghost danger sm" disabled={busy} onclick={() => withdraw(cs.link.evidence, true)}>Leave this persona</button>
        {/if}
        {#if isOwner}
          <button type="button" class="ghost danger sm" disabled={busy} onclick={unlink}>Unlink</button>
        {/if}
      </div>
    </div>
  {:else if cs.state === "pending" && isOwner}
    <!-- His own claim from before the one tap: confirmed as his own, no code. -->
    <p class="sub">You asked to be linked to {name}.</p>
    <div class="acts">
      <button type="button" class="primary sm" disabled={busy} onclick={() => claimSelf(cs.pending.claimId)} data-testid="arc-self">This is me</button>
      <button type="button" class="ghost danger sm" disabled={busy} onclick={() => withdraw(cs.pending.claimId, false)}>Withdraw</button>
    </div>
    <p class="hint" data-testid="arc-next">{nextLine({ offer: "self" })}</p>
  {:else if cs.state === "pending"}
    <div class="pending" data-testid="arc-pending">
      <p class="lead">You asked to be linked. Waiting for <strong>{ownerName}</strong>.</p>
      <div class="code-tile">
        <code class="code" data-testid="arc-code">CONCORD-LINK {cs.pending.code}</code>
        <button type="button" class="iconbtn" aria-label="Copy the line" onclick={copyCode}><Icon name="copy" size={14} /></button>
      </div>
      <p class="hint">
        Post this line in the old Discord server, or send it to {ownerName} in a direct message,
        <strong>from the account that wrote these messages</strong>.
      </p>
      <div class="acts">
        <button type="button" class="quiet sm" onclick={copyCode}><Icon name="copy" size={12} /> Copy</button>
        <button type="button" class="ghost danger sm" disabled={busy} onclick={() => withdraw(cs.pending.claimId, false)}>Withdraw</button>
      </div>
    </div>
  {:else}
    <p class="sub">From the imported archive. Not a member here.</p>
    {#if cs.note === "expired"}
      <p class="note warn" data-testid="arc-expired"><Icon name="info" size={12} /> Not answered in 90 days. Ask again.</p>
    {:else if cs.note === "declined"}
      <p class="note warn"><Icon name="info" size={12} /> Not confirmed by {ownerName}</p>
    {:else if cs.note === "unlinked"}
      <!-- The owner's unlink lasts until he restores it (2.8). Leaving makes
           it final, whatever any later edition carries. -->
      <p class="note" data-testid="arc-unlinked"><Icon name="info" size={12} /> Unlinked by {ownerName}</p>
      <p class="hint">{ownerName} can restore this link. Leave the persona to end it for good.</p>
    {/if}
    {#if offer === "self"}
      <div class="acts">
        <button type="button" class="primary sm" disabled={busy} onclick={() => claimSelf()} data-testid="arc-self">This is me</button>
      </div>
      <p class="hint" data-testid="arc-next">{nextLine({ offer })}</p>
    {:else if offer === "code"}
      <p class="hint" data-testid="arc-invite-way">
        If this was you, a personal invite from {ownerName} is the usual way in: it links these messages to you as you join.
      </p>
      <button type="button" class="link joined" onclick={claim} data-testid="arc-claim">Joined without an invite?</button>
    {/if}
    {#if cs.note === "unlinked"}
      <div class="acts">
        <button type="button" class="ghost danger sm" disabled={busy} onclick={() => withdraw(cs.noteClaim, true)}>Leave this persona</button>
      </div>
    {/if}
  {/if}

  {#if asks.length}
    <div class="asks" data-testid="arc-asks">
      <div class="label">{asks.length === 1 ? "Link request" : `${asks.length} link requests`}</div>
      {#each asks as q (q.member + q.claimId)}
        {@const f = faceFor(q.member, q.memberName)}
        <div class="ask">
          <Avatar name={f.name} image={f.image} color={f.color} size={24} />
          <span class="ask-name">{q.mine ? "You" : f.name}</span>
          <button type="button" class="quiet sm" onclick={() => confirmAsk(q)}>Confirm…</button>
        </div>
      {/each}
    </div>
  {/if}

  {#if roles.length}
    <div class="label">Roles in the source</div>
    <div class="arc-roles">
      {#each roles as r, i (i)}
        <span class="arc-role"><span class="arc-dot" style:background={hex(r.color) || "var(--text-faint)"}></span>{r.name}</span>
      {/each}
    </div>
  {/if}
</div>

<style>
  .arc-card {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    min-width: 0;
  }
  .arc-card.framed {
    position: relative;
    z-index: 5;
    margin: var(--sp-1) 0;
    width: min(360px, 100%);
    padding: var(--sp-3);
    border-radius: var(--radius-lg, 14px);
    background: var(--bg-2);
    border: 1px solid var(--border);
    box-shadow: 0 12px 32px rgba(0, 0, 0, 0.28);
  }
  .head {
    display: flex;
    gap: var(--sp-3);
    align-items: center;
  }
  .who {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
    flex: 1;
  }
  .pname {
    font-size: var(--fs-title, 17px);
    line-height: 1.2;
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
  .arc-card-x {
    align-self: flex-start;
  }
  .sub {
    margin: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .note {
    margin: 0;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .note.warn {
    color: var(--warn-text);
  }
  .label {
    margin-top: var(--sp-1);
    font-size: var(--fs-micro, 11px);
    font-weight: 600;
    color: var(--text-muted);
  }
  .acts {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-2);
    align-items: center;
  }
  .sm {
    padding: 5px 12px;
    font-size: var(--fs-small);
    display: inline-flex;
    align-items: center;
    gap: 5px;
  }
  .quiet-link {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border-radius: var(--radius-pill);
    background: var(--bg-3);
    color: var(--text);
    text-decoration: none;
  }
  .quiet-link:hover {
    filter: brightness(1.08);
  }
  /* The linked block: the member, then the sentence that says on what basis. */
  .linked {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-3) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--accent-soft);
    border: 1px solid color-mix(in srgb, var(--accent) 22%, var(--border));
  }
  .lk-row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .lk-ic {
    display: grid;
    place-items: center;
    width: 22px;
    height: 22px;
    border-radius: 50%;
    background: var(--accent);
    color: var(--accent-fg);
    flex-shrink: 0;
  }
  .lk-member {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-2);
    background: none;
    border: 0;
    padding: 0;
    color: var(--text);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
    min-width: 0;
  }
  .lk-member:hover .lk-name {
    text-decoration: underline;
  }
  .lk-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .lk-line {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .lk-line strong {
    color: var(--text);
  }
  .lk-toggle {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--bg-2);
    border: 1px solid var(--border);
    color: var(--text);
    font: inherit;
    text-align: left;
    cursor: pointer;
  }
  .lk-toggle:hover:not(:disabled) {
    border-color: var(--border-strong);
  }
  .lk-toggle:disabled {
    cursor: default;
    opacity: 0.75;
  }
  .lk-toggle:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .lk-tw {
    display: flex;
    flex-direction: column;
    gap: 2px;
    flex: 1;
    min-width: 0;
  }
  .lk-tt {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .lk-ts {
    font-size: var(--fs-small);
    line-height: 1.4;
    color: var(--text-muted);
  }
  /* The claimant's waiting state: the code is the thing they came for. */
  .pending {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .lead {
    margin: 0;
    font-size: var(--fs-ui);
  }
  .code-tile {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-2) var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--bg-3);
    border: 1px dashed color-mix(in srgb, var(--accent) 45%, var(--border));
  }
  .code {
    flex: 1;
    min-width: 0;
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: var(--fs-ui);
    letter-spacing: 0.04em;
    overflow-wrap: anywhere;
    user-select: all;
    color: var(--text);
  }
  .hint {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-faint);
  }
  /* The code flow, quiet: a member's way in is the personal invite. */
  .joined {
    align-self: flex-start;
    font-size: var(--fs-small);
    color: var(--text-muted);
    text-decoration: underline;
    text-underline-offset: 3px;
    text-decoration-color: var(--border);
  }
  .hint strong {
    color: var(--text-muted);
  }
  .asks {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding-top: var(--sp-2);
    border-top: 1px solid var(--hairline, var(--border));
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
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .arc-roles {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
  }
  .arc-role {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 2px 8px;
    border-radius: var(--radius-pill);
    background: var(--bg-3);
    font-size: var(--fs-small);
  }
  .arc-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
  }
</style>
