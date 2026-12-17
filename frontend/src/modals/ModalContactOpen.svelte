<script>
  // Someone's contact link, opened (docs/CONTACT-LINKS.md). Opening it costs
  // nothing on the network: the core checks the link's signature and says
  // whose it is. Only Send request reaches a rendezvous, and only after the
  // person here has seen which one.
  import Modal from "./Modal.svelte";
  import { S, flash, selectGuild } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";

  let { code = "", onClose } = $props();

  let p = $state(null);
  let err = $state("");
  let note = $state("");
  let busy = $state(false);
  let sent = $state("");

  $effect(() => {
    let alive = true;
    api.previewContactLink(code).then(
      (v) => alive && (p = v),
      (e) => alive && (err = e?.message || String(e)),
    );
    return () => (alive = false);
  });

  const who = $derived(p ? p.alias || p.known || p.hint || "Someone" : "");

  async function send() {
    busy = true;
    try {
      const delivered = await api.sendContactRequest(code, note);
      sent = delivered ? "delivered" : "queued";
    } catch (e) {
      flash(e);
    } finally {
      busy = false;
    }
  }

  async function open() {
    onClose();
    if (p?.dm) await selectGuild(p.dm);
  }
</script>

<Modal title="Contact link" {onClose}>
  {#if err}
    <p class="msg">This isn't a contact link Concord can read. Ask for a new one.</p>
  {:else if !p}
    <p class="muted">Reading the link…</p>
  {:else}
    <div class="who" data-testid="contact-open">
      <h3 class="name">{who}</h3>
      {#if p.hint && !p.alias && !p.known}
        <span class="said">the name they gave themselves</span>
      {:else if p.alias}
        <span class="said">your name for them</span>
      {/if}
      <span class="fpr" title="Safety number">{p.fingerprint}</span>
    </div>

    {#if p.self}
      <p class="msg">This is your own link.</p>
    {:else if p.contact}
      <p class="msg">You already have a conversation with them.</p>
      <div class="acts"><button class="primary" onclick={open}>Open it</button></div>
    {:else if sent || p.sent}
      <p class="msg">
        {sent === "queued"
          ? "Your request will go out as soon as their rendezvous answers."
          : "Your request is on its way. If they accept, the conversation opens here."}
      </p>
      <div class="acts"><button class="primary" onclick={onClose}>Done</button></div>
    {:else}
      <p class="msg">
        Ask to talk with them. They see your name, your safety number and your note, and decide.
        Nothing opens until they accept.
      </p>
      <label class="lbl" for="contact-note">Note <span class="muted">(optional)</span></label>
      <textarea id="contact-note" bind:value={note} maxlength="280" rows="3" placeholder="Where you know them from"
      ></textarea>
      {#if !p.knownHost}
        <!-- Only worth saying when it costs something: a rendezvous they chose
             and this device does not use learns where the request came from. -->
        <p class="host warn">
          This goes through {p.hosts.join(", ")}, which you don't use. It will see your network
          address.
        </p>
      {/if}
      <div class="acts">
        <button class="link" onclick={onClose}>Not now</button>
        <button class="primary" disabled={busy} onclick={send}>{busy ? "Sending…" : "Send request"}</button>
      </div>
    {/if}
  {/if}
</Modal>

<style>
  .who {
    display: flex;
    flex-direction: column;
    gap: 2px;
    margin-bottom: var(--sp-4);
  }
  .name {
    margin: 0;
    font-size: var(--fs-title);
    font-weight: 700;
    line-height: 1.2;
  }
  .said {
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-style: italic;
  }
  .fpr {
    margin-top: var(--sp-1);
    font-family: var(--mono-font);
    font-size: var(--fs-small);
    color: var(--text-muted);
    word-break: break-all;
  }
  .msg {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-ui);
    line-height: 1.55;
  }
  .lbl {
    display: block;
    font-size: var(--fs-compact);
    font-weight: 600;
    margin-bottom: var(--sp-1);
  }
  textarea {
    width: 100%;
    box-sizing: border-box;
    font: inherit;
    font-size: var(--fs-ui);
    resize: vertical;
  }
  .host {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .host.warn {
    color: var(--warning, #f0b232);
  }
  .acts {
    display: flex;
    justify-content: flex-end;
    align-items: center;
    gap: var(--sp-4);
    margin-top: var(--sp-4);
  }
</style>
