<script>
  // What the feed says about shutting out without being asked
  // (docs/SOCIAL.md §3.6): an act another device undid, which stays up until
  // the person answers, one that is not on every store, and devices that have
  // not confirmed it.
  import { tick } from "svelte";
  import Icon from "../Icon.svelte";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { LET_BACK, nameOf, shutLost, shutWaiting } from "../lib/social.js";

  let { entries, people, onchanged, onperson = null } = $props();

  let busy = $state("");
  let asking = $state(""); // whose let-back is about to be done
  let failed = $state("");
  let list = $state(null);
  const who = (e) => nameOf({ name: people.get(e.id)?.name || e.name });

  // The question's buttons go with it: focus returns to what opened it, or, with
  // that notice answered, to the next one's first button.
  function leave(e) {
    asking = "";
    refocus(e.id);
  }
  async function refocus(id) {
    await tick();
    const at = [...(list?.children || [])].find((li) => li.dataset.id === id) || list;
    at?.querySelector("button")?.focus();
  }

  async function answer(e, call) {
    busy = e.id;
    failed = "";
    try {
      await call(e.id);
      asking = "";
      await onchanged();
      refocus(e.id);
    } catch (err) {
      failed = `Not done: ${humanError(err)}`;
    } finally {
      busy = "";
    }
  }
  const focus = (node) => node.focus();
</script>

{#if entries.length}
  <ul class="notices" aria-label="Shut out" bind:this={list}>
    {#each entries as e (e.id)}
      <li class:lost={e.lost} data-id={e.id}>
        <span class="mark" aria-hidden="true"><Icon name="alert" size={14} /></span>
        <div>
          {#if e.lost}
            {@const ask = shutLost(e, who(e))}
            <p>{ask.line}</p>
            <!-- out is how the record has them: the act undone was the other
                 one. Letting back opens the page to them, so it is asked as it
                 is on their page; shutting out again only closes it. -->
            {#if asking === e.id && e.out}
              <p>{LET_BACK}</p>
              <div class="row">
                <button type="button" class="link" onclick={() => leave(e)} use:focus>Cancel</button>
                <button type="button" class="link" disabled={busy === e.id} onclick={() => answer(e, api.socialLetBack)}>
                  Let back in
                </button>
              </div>
            {:else}
              <div class="row">
                <button
                  type="button"
                  class="link"
                  disabled={busy === e.id}
                  onclick={() => (e.out ? (asking = e.id) : answer(e, api.socialShutOut))}>{ask.again}{e.out ? "…" : ""}</button
                >
                <button type="button" class="link" disabled={busy === e.id} onclick={() => answer(e, api.socialKeepAsItIs)}>
                  Keep it as it is
                </button>
              </div>
            {/if}
          {:else}
            {#if !e.done}
              <p>{e.out ? "Shutting out" : "Letting back in"} {who(e)} is not finished.</p>
            {/if}
            {#if e.waiting?.length}
              <p>{shutWaiting(e, who(e))}</p>
            {/if}
            {#if onperson && e.out}
              <div class="row">
                <button type="button" class="link" onclick={() => onperson(e.id)}>Details</button>
              </div>
            {/if}
          {/if}
        </div>
      </li>
    {/each}
  </ul>
  {#if failed}<p class="warn" role="alert">{failed}</p>{/if}
{/if}

<style>
  .notices {
    list-style: none;
    margin: 0 0 var(--sp-3);
    padding: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
  }
  li {
    display: flex;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--warn-soft);
  }
  li + li {
    margin-top: var(--sp-2);
  }
  .mark {
    flex: none;
    color: var(--warn);
  }
  p {
    margin: 0;
  }
  .row {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-3);
    margin-top: var(--sp-1);
  }
  .row button {
    min-height: 24px;
  }
  .warn {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-small);
    color: var(--danger);
  }
  @media (pointer: coarse) {
    .row button {
      min-height: 44px;
    }
  }
</style>
