<script>
  // "Imported as …" on a member's profile card (docs/MIGRATION-DISCORD.md
  // 2.6). A linked persona's rows, archived and mirrored, open the member's
  // own card; this quiet section under it holds what the archive card held
  // for a link: the link line, the archive's name and portrait, and the
  // controls. The member may use the archive's name and picture (2.9) or
  // leave the persona (2.8); the owner may unlink. The core refuses each of
  // them to anyone else, so this file only decides what is offered.
  import Icon from "./Icon.svelte";
  import UnconfirmedMark from "./UnconfirmedMark.svelte";
  import { S, activeGuild, faceFor, flash, refreshChronLinks, closeProfilePopover } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { linkLine, postURL } from "./lib/chronlink.js";

  let { link } = $props();

  const g = $derived(activeGuild());
  const me = $derived(S.identity?.fingerprint || "");
  const mine = $derived(!!link && link.member === me);
  const isOwner = $derived(!!g?.isOwner);
  const ownerName = $derived(g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "the owner");
  const memberName = $derived(link ? faceFor(link.member).name : "");
  const line = $derived(link ? linkLine(link, memberName || "a member", ownerName) : []);
  const seePost = $derived(link ? postURL(link.post) : "");
  let busy = $state(false);

  function useLook() {
    closeProfilePopover();
    S.modal = { kind: "chronLook", guildId: S.activeGuildId, author: link.author };
  }

  function leave() {
    const name = link.name;
    const claimId = link.evidence;
    closeProfilePopover();
    S.modal = {
      kind: "confirm",
      title: "Leave this persona?",
      body: `Your link to ${name} ends now, for everyone, and cannot be restored. The messages stay in the archive under ${name}. You can ask again later with a new request.`,
      confirmLabel: "Leave persona",
      onConfirm: async () => {
        S.modal = null;
        try {
          await api.chronicleLinkWithdraw(S.activeGuildId, claimId);
          await refreshChronLinks();
          flash(`You left ${name}`, "success");
        } catch (err) {
          flash(err);
        }
      },
    };
  }

  function unlink() {
    const name = link.name;
    const author = link.author;
    const who = memberName || "The member";
    closeProfilePopover();
    S.modal = {
      kind: "confirm",
      title: `Unlink ${name}?`,
      body: `${who} stops being shown as ${name}. Their profile is not touched. A new link needs a new request from them.`,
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
  <section class="persona" data-testid="persona-section" aria-label="Imported as {link.name}">
    <div class="ph">
      <Icon name="clock" size={12} />
      <span class="pt">Imported as <strong>{link.name}</strong></span>
      {#if link.unconfirmed}<UnconfirmedMark persona={link.name} />{/if}
    </div>
    <p class="pl" data-testid="persona-link-line">
      {#each line as p, i (i)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}
      {#if seePost}<a href={seePost} target="_blank" rel="noopener noreferrer">See the post</a>{/if}
    </p>
    {#if mine || isOwner}
      <div class="pa">
        {#if mine}
          <button type="button" class="plink" disabled={busy} onclick={useLook} data-testid="persona-use-look">Use this name and picture</button>
          <button type="button" class="plink danger" disabled={busy} onclick={leave} data-testid="persona-leave">Leave this persona</button>
        {/if}
        {#if isOwner}
          <button type="button" class="plink danger" disabled={busy} onclick={unlink} data-testid="persona-unlink">Unlink</button>
        {/if}
      </div>
    {/if}
  </section>
{/if}

<style>
  /* Quiet by design: small type and text buttons under the card's own
     divider. No box, no pill: a footnote to the profile, not a second card. */
  .persona {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .ph {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .pt strong {
    color: var(--text);
    font-weight: 600;
  }
  .pl {
    margin: var(--sp-1) 0 0;
    line-height: 1.45;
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
