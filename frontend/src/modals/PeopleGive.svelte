<script>
  // Give to…, Move and Restore on a name's sheet in People (docs/MIGRATION-
  // DISCORD.md 2.19). The core makes the offer blind: the table never says
  // whom it is for, and only this device can tell the owner. Nothing here
  // gives or takes a role; roles are given the ordinary way.
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import { S, appLocale, nameFor } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { ownerLine, canGive, canMove, pickable } from "../lib/offers.js";
  import { whyNot } from "../lib/handinvite.js";

  let { gid, row, offers = [], busy = false, act, onMinted } = $props();

  const locale = appLocale();
  let picking = $state(""); // "" | "give" | "move"
  let q = $state("");
  let moving = $state(null); // the member a move is about to go to

  const ov = $derived(offers.find((o) => o.author === row.author) || null);
  const line = $derived(ownerLine(ov, ov?.member ? nameFor(ov.member) : "", locale));
  const people = $derived(
    pickable(S.members, { self: S.identity?.fingerprint || "", holder: row.member || "", q }),
  );

  function close() {
    picking = "";
    q = "";
    moving = null;
  }
  const give = (m) =>
    act(async () => {
      const r = await api.chronicleOfferGive(gid, row.author, m.fingerprint);
      close();
      // Waiting for their devices: the sheet's line says so, not a toast.
      return r?.state === "waiting" ? { quiet: true } : r;
    }, `Offered ${row.name} to ${m.name}`);
  const giveAbsent = () =>
    act(async () => {
      const l = await api.chronicleOfferInvite(gid, row.author);
      close();
      onMinted?.(l);
    }, `${row.name} is held for the person you send the link to`);
  const takeBack = () => act(() => api.chronicleOfferTakeBack(gid, row.author), `The offer of ${row.name} is taken back`);
  const move = (m) =>
    act(async () => {
      await api.chronicleOfferMove(gid, row.author, m.fingerprint);
      close();
    }, `${row.name} is offered to ${m.name}`);
  const restore = () => act(() => api.chronicleOfferRestore(gid, row.author), `${row.name} is back with its earlier holder`);
</script>

{#if !row.you}
  <section class="give" class:has-line={!!line} data-testid="people-give">
    {#if line}<p class="give-line" data-testid="people-give-line">{line}</p>{/if}
    {#if !picking}
      <div class="acts">
        {#if ov && (ov.state === "offered" || ov.state === "waiting")}
          <button type="button" class="text strong" disabled={busy} onclick={takeBack} data-testid="people-give-takeback">Take back</button>
        {/if}
        {#if canGive(row, ov)}
          <button type="button" class="text strong" disabled={busy} onclick={() => (picking = "give")} data-testid="people-give-open">Give to…</button>
        {/if}
        {#if canMove(row, ov)}
          <button type="button" class="text" disabled={busy} onclick={() => (picking = "move")} data-testid="people-move-open">Move to another account…</button>
        {/if}
        {#if ov?.restorable}
          <button type="button" class="text" disabled={busy} onclick={restore} data-testid="people-restore">Put back the earlier link</button>
        {/if}
      </div>
      {#if canGive(row, ov) && !ov}
        <p class="quiet-line">Give to… offers this name to one person. Only they see the offer, and it is theirs once they accept.</p>
      {/if}
    {:else if moving}
      <p class="confirm">
        {row.memberName || "Its holder"}'s link ends now, and {row.name} is offered to {moving.name}. Roles stay as they are.
        <button type="button" class="text del" disabled={busy} onclick={() => move(moving)} data-testid="people-move-confirm">Move</button>
        <button type="button" class="text" onclick={() => (moving = null)}>Keep</button>
      </p>
    {:else}
      <div class="pick" data-testid="people-give-pick">
        <div class="pick-head">
          <strong>{picking === "move" ? `Move ${row.name} to` : `Give ${row.name} to`}</strong>
          <button type="button" class="text" onclick={close}>Cancel</button>
        </div>
        <input type="search" bind:value={q} placeholder="Find someone in the guild" aria-label="Find someone in the guild" data-testid="people-give-search" />
        <ul class="people">
          {#each people.slice(0, 30) as m (m.fingerprint)}
            <li>
              <button type="button" class="who" disabled={busy} onclick={() => (picking === "move" ? (moving = m) : give(m))} data-testid="people-give-member">
                <Avatar name={m.name} image={m.avatar || ""} size={24} />
                <span class="nm">{m.name}</span>
              </button>
            </li>
          {/each}
          {#if !people.length}<li class="faint">{q.trim() ? "Nobody in the guild by that name." : "Nobody else in the guild to choose."}</li>{/if}
        </ul>
        {#if picking === "give" && row.invitable}
          <button type="button" class="who absent" disabled={busy} onclick={giveAbsent} data-testid="people-give-absent">
            <span class="absent-ic" aria-hidden="true"><Icon name="link" size={14} /></span>
            <span class="col"
              ><span class="nm">Someone not here</span><span class="sub"
                >You send them a link. It is theirs once they read you the four digits Concord shows them.</span
              ></span
            >
          </button>
        {:else if picking === "give" && row.inviteWhyNot && row.inviteWhyNot !== "linked"}
          <!-- Why "Someone not here" is not offered, in the core's reason. -->
          <p class="quiet-line" data-testid="people-give-absent-why">Not to someone outside the guild: {whyNot(row.inviteWhyNot, row.name)}</p>
        {/if}
      </div>
    {/if}
  </section>
{/if}

<style>
  .give {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .give.has-line {
    padding: var(--sp-3);
    border-radius: var(--radius-md, 10px);
    background: color-mix(in srgb, var(--accent) 6%, transparent);
    border: 1px solid color-mix(in srgb, var(--accent) 18%, transparent);
  }
  .text {
    all: unset;
    cursor: pointer;
    font-size: var(--fs-ui);
    color: var(--text-muted);
    padding: 2px 0;
  }
  .text.strong {
    color: var(--accent-hover);
    font-weight: 600;
  }
  .text.del {
    color: var(--danger-text);
    font-weight: 600;
  }
  .text:hover:not(:disabled) {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  .text:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .text:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 4px;
  }
  .give-line {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.5;
  }
  .acts {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-4);
    align-items: baseline;
  }
  .quiet-line {
    margin: 0;
    color: var(--text-faint);
    font-size: var(--fs-small);
    line-height: 1.5;
  }
  .confirm {
    margin: 0;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-1) var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .pick {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3);
    border-radius: var(--radius-md, 10px);
    background: color-mix(in srgb, var(--text) 4%, transparent);
    border: 1px solid color-mix(in srgb, var(--text) 10%, transparent);
  }
  .pick-head {
    display: flex;
    justify-content: space-between;
    align-items: baseline;
  }
  .people {
    list-style: none;
    margin: 0;
    padding: 0;
    max-height: 220px;
    overflow-y: auto;
  }
  .who {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-sm, 6px);
    background: none;
    border: 0;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
  }
  .who:hover,
  .who:focus-visible {
    background: color-mix(in srgb, var(--accent) 10%, transparent);
  }
  .nm {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .absent {
    align-items: flex-start;
    border-top: 1px solid color-mix(in srgb, var(--text) 8%, transparent);
    border-radius: 0 0 var(--radius-sm, 6px) var(--radius-sm, 6px);
    padding-top: var(--sp-2);
  }
  .absent-ic {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex: none;
    width: 24px;
    height: 24px;
    border-radius: 50%;
    color: var(--accent-hover);
    background: color-mix(in srgb, var(--accent) 14%, transparent);
  }
  .col {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .sub {
    color: var(--text-muted);
    font-size: var(--fs-small);
    line-height: 1.4;
  }
  .faint {
    color: var(--text-faint);
    font-size: var(--fs-small);
    padding: var(--sp-1) var(--sp-2);
  }
</style>
