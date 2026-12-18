<script>
  // The name an account made from an invite never got (App.svelte,
  // nameAfterInvite). The first-run screen of a personal invite asks no name,
  // since the persona brings one at the consent; when the invite fails, or
  // the person answers No, this asks for it, so no account stays a
  // fingerprint. It has no way out but a name.
  import Modal from "./Modal.svelte";
  import { S, flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { keepTypedArgs } from "../lib/restoreprofile.js";
  import { humanError } from "../lib/errors.js";

  let name = $state("");
  let busy = $state(false);
  let err = $state("");
  const ok = $derived(/\S/.test(name) && [...name.trim()].length <= 32);

  async function save(e) {
    e?.preventDefault();
    if (!ok || busy) return;
    busy = true;
    err = "";
    try {
      const me = await api.identity();
      await api.setProfile(...keepTypedArgs(me, name.trim()));
      S.identity = await api.identity();
      S.displayName = S.identity.displayName || "";
      S.nameAfterInvite = false;
      S.modal = null;
      flash(`You're ${name.trim()}`, "success");
    } catch (x) {
      err = humanError(x);
    } finally {
      busy = false;
    }
  }
</script>

<Modal title="What should people call you?">
  <form class="ask" onsubmit={save} data-testid="name-ask">
    <p class="muted">Your invite didn't bring a name with it. Choose the one people see; you can change it later.</p>
    <input type="text" aria-label="Your name" placeholder="What people see" maxlength="32" autocomplete="off" bind:value={name} />
    {#if err}<p class="err" role="alert">{err}</p>{/if}
    <div class="actions">
      <button class="primary" type="submit" disabled={!ok || busy}>{busy ? "Saving…" : "Continue"}</button>
    </div>
  </form>
</Modal>

<style>
  .ask {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .muted {
    margin: 0;
    color: var(--text-muted);
    line-height: 1.5;
  }
  .err {
    margin: 0;
    color: var(--danger);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
  }
</style>
