<script>
  // One line on a member's profile card (docs/MIGRATION-DISCORD.md 2.18):
  // "Also wrote as Malikovnikov's Rule", in small type, with no rule, icon or
  // heading. It is a disclosure; opened, it says how much that name wrote,
  // who linked it and how, and holds the controls: for the member, Use my
  // old picture and Take me off these messages; for the owner, Unlink. The
  // core refuses each of them to anyone else, so this file only decides what
  // is offered. The caller shows a link here only where the rows draw it,
  // or to its member and the owner (oldname.js alsoWrote).
  import { untrack } from "svelte";
  import { S, activeGuild, faceFor, flash, loadChronStats, refreshChronLinks, closeProfilePopover } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { acct } from "./lib/pagestore.js";
  import { postURL, liveNoticeShown, liveNoticeDismiss, LIVE_NOTICE_KEY } from "./lib/chronlink.js";
  import { countLine, linkedLine, privateLine } from "./lib/oldname.js";

  let { link } = $props();

  const g = $derived(activeGuild());
  const me = $derived(S.identity?.fingerprint || "");
  const mine = $derived(!!link && link.member === me);
  const isOwner = $derived(!!g?.isOwner);
  const ownerName = $derived(g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "the owner");
  const memberName = $derived(link ? faceFor(link.member).name : "");
  // A drawn link reads the same to everyone; any other state of it is said
  // to its member and the owner alone (and only they are shown it at all).
  const line = $derived(
    !link ? [] : link.look ? linkedLine(link, mine ? "you" : memberName || "a member", ownerName) : privateLine({ link, viewer: me, isOwner, memberName, ownerName }),
  );
  const seePost = $derived(link?.look ? postURL(link.post) : "");
  const stat = $derived(
    link && S.chronStats?.complete && S.chronStats.archive === S.chronicle?.id ? countLine(S.chronStats.authors?.[link.author]) : "",
  );
  let open = $state(false);
  let busy = $state(false);
  $effect(() => {
    if (open) untrack(() => loadChronStats());
  });
  // Once, for a member linked before links drew the live profile: one line
  // saying what changed, until dismissed (chronlink.js liveNoticeSeed).
  const notice = $derived(!!link && mine && !!link.look && liveNoticeShown(S.chronLiveNotice, S.activeGuildId, link.author));

  function dismissNotice(guild = S.activeGuildId, author = link?.author) {
    const next = liveNoticeDismiss(acct.getItem(LIVE_NOTICE_KEY), guild, author);
    if (next) acct.setItem(LIVE_NOTICE_KEY, next);
    S.chronLiveNotice = acct.getItem(LIVE_NOTICE_KEY) || "";
  }

  // Use my old picture: the ordinary profile editor with the old name's
  // picture filled in. The core reads it (the owner's full-size attachment,
  // else the archive's portrait), checks and cleans it; Save is the
  // confirmation, and the picture it replaces goes to past pictures as any
  // replaced picture does.
  async function useOldPicture() {
    if (busy) return;
    busy = true;
    try {
      const pv = await api.chronicleLinkLookPreview(S.activeGuildId, link.author);
      if (!pv?.picture) {
        flash("This old name has no picture to use", "info");
        return;
      }
      closeProfilePopover();
      S.modal = { kind: "profile", avatar: pv.picture };
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  function leave() {
    const name = link.name;
    const claimId = link.evidence;
    const guild = S.activeGuildId;
    const author = link.author;
    closeProfilePopover();
    S.modal = {
      kind: "confirm",
      title: "Take yourself off these messages?",
      body: `Your name and picture come off ${name}'s messages. They stay in the guild under the old name. ${ownerName} cannot undo this; to be linked again you would have to ask again.`,
      confirmLabel: "Take me off",
      onConfirm: async () => {
        S.modal = null;
        try {
          await api.chronicleLinkWithdraw(S.activeGuildId, claimId);
          dismissNotice(guild, author);
          await refreshChronLinks();
          flash(`You are off ${name}'s messages`, "success");
        } catch (err) {
          flash(err);
        }
      },
    };
  }

  // Let everyone check this link (MIGRATION-DISCORD 2.18): a link made
  // before persona ids rests on a consent that names the old name and
  // picture only. Signing again binds it to this name alone; the owner's
  // device adds it without asking him, and this device then withdraws the
  // older consent.
  async function recheck() {
    busy = true;
    try {
      await api.chronicleLinkReconsent(S.activeGuildId, link.author);
      await refreshChronLinks();
      flash(`Sent. It shows once ${ownerName}'s device has been online.`, "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  function unlink() {
    const name = link.name;
    const author = link.author;
    const who = memberName || "the member";
    closeProfilePopover();
    S.modal = {
      kind: "confirm",
      title: `Unlink ${name}?`,
      body: `${name}'s messages go back to the old name and picture, and ${who} is no longer shown on them. Their profile is not touched.`,
      confirmLabel: "Unlink",
      onConfirm: async () => {
        S.modal = null;
        busy = true;
        try {
          await api.chronicleLinkRemove(S.activeGuildId, author);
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
</script>

{#if link}
  <section class="persona" data-testid="persona-section" aria-label="Also wrote as {link.name}">
    <button type="button" class="aw" aria-expanded={open} onclick={() => (open = !open)} data-testid="persona-open"
      >Also wrote as <strong>{link.name}</strong></button
    >
    {#if open || notice}
      <div class="more">
        {#if stat}<p class="pl faint" data-testid="persona-count">{stat}</p>{/if}
        <p class="pl" data-testid="persona-link-line">
          {#each line as p, i (i)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}
          {#if seePost}<a href={seePost} target="_blank" rel="noopener noreferrer">See the post</a>{/if}
        </p>
        {#if notice}
          <p class="pn" data-testid="persona-live-notice">
            Your current name and picture now show on these messages.
            <button type="button" class="plink quiet" onclick={() => dismissNotice()} data-testid="persona-notice-dismiss">Dismiss</button>
          </p>
        {/if}
        {#if mine && link.unbound && link.recheck}
          <p class="pn" data-testid="persona-rechecking">Sent. It shows once {ownerName}'s device has been online.</p>
        {/if}
        {#if mine || isOwner}
          <div class="pa">
            {#if mine && link.look}
              <button type="button" class="plink" disabled={busy} onclick={useOldPicture} data-testid="persona-use-picture">Use my old picture</button>
            {/if}
            {#if mine && link.unbound && !link.recheck}
              <button type="button" class="plink" disabled={busy} onclick={recheck} data-testid="persona-recheck">Let everyone check this link</button>
            {/if}
            {#if mine}
              <button type="button" class="plink danger" disabled={busy} onclick={leave} data-testid="persona-leave">Take me off these messages</button>
            {/if}
            {#if isOwner}
              <button type="button" class="plink danger" disabled={busy} onclick={unlink} data-testid="persona-unlink">Unlink</button>
            {/if}
          </div>
        {/if}
      </div>
    {/if}
  </section>
{/if}

<style>
  /* Quiet by design: one line of small type, a footnote to the profile, not
     a second card. */
  .persona {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .aw {
    padding: 0;
    border: 0;
    background: none;
    font: inherit;
    color: var(--text-muted);
    text-align: start;
    cursor: pointer;
  }
  .aw strong {
    color: var(--text);
    font-weight: 600;
  }
  .aw:hover strong {
    text-decoration: underline;
  }
  .aw:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 2px;
  }
  .more {
    margin-top: var(--sp-1);
  }
  .pl {
    margin: 0 0 2px;
    line-height: 1.45;
  }
  .pl.faint {
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .pl strong {
    color: var(--text);
    font-weight: 500;
  }
  .pl a {
    margin-left: var(--sp-1);
    color: var(--text-muted);
    text-decoration: underline;
  }
  .pn {
    margin: var(--sp-1) 0 0;
    line-height: 1.45;
    color: var(--text);
  }
  .pn .plink {
    margin-left: var(--sp-2);
  }
  .plink.quiet {
    color: var(--text-muted);
  }
  .pa {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-3);
    margin-top: var(--sp-1);
  }
  .plink {
    padding: 0;
    border: 0;
    background: none;
    font: inherit;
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
  .plink.danger {
    color: var(--danger-text);
  }
  .plink:disabled {
    opacity: 0.6;
    cursor: default;
  }
</style>
