<script>
  // A contact's menu on their page: shut them out or let them back in, one
  // plain question first, and where the change has got to.
  import { tick } from "svelte";
  import Icon from "../Icon.svelte";
  import { openContextMenu } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { pushLayer } from "../lib/navstack.svelte.js";
  import { LET_BACK, shutState, shutStoreLine, shutWaiting } from "../lib/social.js";

  let { id, name, shut, entry, onchanged } = $props();

  let asking = $state(false);
  let busy = $state(false);
  let failed = $state("");
  let options = $state(null);
  // Escape and the system back give up the question, not the page.
  $effect(() => {
    if (asking) return pushLayer("social-shut", leave);
  });
  // The question's buttons go with it: focus returns to what opened it.
  function leave() {
    asking = false;
    tick().then(() => options?.focus());
  }

  function menu(e) {
    const ask = () => ((failed = ""), (asking = true));
    openContextMenu(
      e,
      [
        shut
          ? { label: "Let back in…", icon: "personPlus", onClick: ask }
          : { label: "Shut out…", icon: "close", danger: true, onClick: ask },
      ],
      { anchorEl: e.currentTarget },
    );
  }

  async function act() {
    busy = true;
    failed = "";
    try {
      await (shut ? api.socialLetBack(id) : api.socialShutOut(id));
      leave();
      await onchanged();
    } catch (err) {
      failed = `Not done: ${humanError(err)}`;
    } finally {
      busy = false;
    }
  }

  const state = $derived(shutState(entry));
  const focus = (node) => {
    node.focus();
    node.closest(".confirm")?.scrollIntoView?.({ block: "nearest" });
  };
</script>

<div class="shut">
  {#if !entry?.full}
    <button bind:this={options} type="button" class="ghost options" aria-haspopup="menu" onclick={menu}>
      <Icon name="dots" size={16} /> Contact options
    </button>
  {/if}

  {#if asking}
    <div class="confirm" role="group" aria-label="{shut ? 'Let back in' : 'Shut out'} {name}?">
      <p class="title">{shut ? `Let ${name} back in?` : `Shut out ${name}?`}</p>
      {#if shut}
        <p>{LET_BACK}</p>
      {:else}
        <p>
          Nothing new of yours will open for them, and you stop reading their posts. They keep what they have already
          read. No message is sent, but they can see that your page no longer opens.
        </p>
      {/if}
      <div class="row">
        <button type="button" class="link" onclick={leave} use:focus>Cancel</button>
        <button type="button" class={shut ? "primary" : "ghost danger"} disabled={busy} onclick={act}>
          {#if shut}
            {busy ? "Letting back…" : "Let back in"}
          {:else}
            {busy ? "Shutting out…" : "Shut out"}
          {/if}
        </button>
      </div>
    </div>
  {/if}
  {#if failed}<p class="warn" role="alert">{failed}</p>{/if}

  <div role="status">
    {#if state}<p class="state">{state}</p>{/if}
    {#if entry?.full}
      <p>
        Your list of shut-out people is full, so they were disconnected instead. Connecting with them by code again
        would let them in.
      </p>
    {/if}
    {#if entry && !entry.done && !entry.lost && entry.stores.length}
      <ul>
        {#each entry.stores as s (s.id)}
          <li>{shutStoreLine(s)}</li>
        {/each}
      </ul>
    {/if}
    {#if entry && !entry.lost}
      {#if entry.unknown}
        <p>Your other devices could not be listed, so none of them is known to have heard.</p>
      {:else if entry.waiting.length}
        <p>{shutWaiting(entry, name)}</p>
      {/if}
    {/if}
  </div>
</div>

<style>
  .shut {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-2);
    padding-bottom: var(--sp-3);
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  p {
    margin: 0;
  }
  ul {
    margin: var(--sp-1) 0;
    padding-inline-start: var(--sp-4);
  }
  .state,
  .title {
    color: var(--text);
    font-weight: 600;
  }
  .options {
    color: var(--text);
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: 32px;
  }
  .confirm {
    align-self: stretch;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }
  .row {
    display: flex;
    justify-content: flex-end;
    align-items: center;
    gap: var(--sp-4);
  }
  .row button {
    min-height: 32px;
  }
  .warn {
    color: var(--danger);
  }
  @media (pointer: coarse) {
    .options,
    .row button {
      min-height: 44px;
    }
  }
</style>
