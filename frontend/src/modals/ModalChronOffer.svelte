<script>
  // A name the guild's owner is giving this account (docs/MIGRATION-DISCORD.md
  // 2.19; the design's 4.7). The offer reached this device sealed to the
  // account: nobody else can read whom it is for. Accept signs this
  // account's consent to the offer; the owner's device then links the name
  // by itself. No thanks tells only the owner's device, and nobody else.
  // Closing the sheet chooses neither: the offer waits.
  import Modal from "./Modal.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import { S, appLocale, faceFor, flash, refreshChronLinks } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { offerEnds } from "../lib/offers.js";

  let { onClose } = $props();
  const start = S.modal || {};
  const gid = start.guildId || S.activeGuildId;
  // After Accept the offer leaves the list once the link lands; the sheet
  // keeps what it showed, now accepted.
  let kept = $state(null);
  const offer = $derived((S.chronOffers || []).find((o) => o.pid === start.pid) || kept || null);
  const guild = $derived((S.guilds || []).find((g) => g.id === gid));
  const owner = $derived(guild?.ownerFingerprint ? faceFor(guild.ownerFingerprint).name : "The owner");
  let err = $state("");
  let sending = $state("");

  async function answer(yes) {
    if (!offer || sending) return;
    sending = yes ? "accept" : "decline";
    err = "";
    try {
      if (yes) {
        await api.chronicleOfferAccept(gid, offer.pid);
        kept = { ...offer, accepted: true };
        flash(`You accepted ${offer.name}. Its messages become yours the next time ${owner} is online.`, "success");
        onClose?.();
      } else await api.chronicleOfferDecline(gid, offer.pid);
      await refreshChronLinks(gid).catch(() => {});
      if (!yes) {
        flash(`Turned down. Only ${owner} is told.`, "success");
        onClose?.();
      }
    } catch (e) {
      err = humanError(e);
    } finally {
      sending = "";
    }
  }
</script>

<Modal title={offer?.accepted ? "Accepted" : "A name for you"} subtitle={guild?.name || ""} {onClose}>
  {#if offer}
    <div class="of" data-testid="offer-sheet">
      <div class="who">
        <Avatar name={offer.name} image={offer.avatar || ""} size={56} />
        <div class="who-text">
          <span class="pname">{offer.name}</span>
          <span class="meta">From the imported history</span>
        </div>
      </div>
      {#if offer.accepted}
        <p class="ask" data-testid="offer-accepted">
          You accepted <strong>{offer.name}</strong>. Its messages become yours the next time {owner} is online.
        </p>
        <div class="actions">
          <button type="button" class="primary" onclick={() => onClose?.()}>Done</button>
        </div>
      {:else}
        <p class="ask">
          <strong>{owner}</strong> is offering you <strong>{offer.name}</strong>. If you accept, what {offer.name} wrote shows under
          your name and picture, and the guild sees one line saying you wrote here as {offer.name}.
        </p>
        <p class="note">
          <span class="note-ic" aria-hidden="true"><Icon name="lock" size={15} /></span>
          <span>Only you and {owner} know this offer is for you. If you turn it down, nobody else learns which name it was. It stays open until {offerEnds(offer, appLocale())}.</span>
        </p>
        {#if err}<p class="err" role="alert">{err}</p>{/if}
        <div class="actions">
          <button type="button" class="ghost" disabled={!!sending} onclick={() => answer(false)} data-testid="offer-decline">
            {sending === "decline" ? "Sending…" : "Turn down"}
          </button>
          <button type="button" class="primary" disabled={!!sending} onclick={() => answer(true)} data-testid="offer-accept">
            {sending === "accept" ? "Signing…" : `Accept ${offer.name}`}
          </button>
        </div>
      {/if}
    </div>
  {:else}
    <p class="empty">This offer is no longer open.</p>
  {/if}
</Modal>

<style>
  .of {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }
  .who {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .who-text {
    display: flex;
    flex-direction: column;
    min-width: 0;
    gap: 2px;
  }
  .pname {
    font-size: var(--fs-lg);
    font-weight: 700;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .meta {
    color: var(--text-muted);
    font-size: var(--fs-sm);
  }
  .ask {
    margin: 0;
    line-height: 1.5;
  }
  .note {
    display: flex;
    gap: var(--sp-2);
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-muted);
  }
  .note-ic {
    display: inline-flex;
    flex: none;
    margin-top: 2px;
  }
  .err {
    color: var(--danger);
    margin: 0;
  }
  .empty {
    color: var(--text-muted);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
</style>
