<script>
  // "Add an agent": start it, approve it, pick where it answers. The pairing
  // code is only a one-time invite to a private chat between the owner and the
  // agent, so nothing here hands over an account.
  import { onMount, onDestroy } from "svelte";
  import { api, on } from "../lib/api.js";
  import { S, flash } from "../lib/state.svelte.js";
  import { AGENT_RUNTIMES, pairCommand, pairReady, validModel } from "../lib/agentbadge.js";
  import Modal from "./Modal.svelte";
  import Segmented from "../Segmented.svelte";
  import AgentChannels from "./AgentChannels.svelte";

  let { onClose } = $props();

  let step = $state(1);
  let invite = $state(null); // { code, guildId }
  let runtime = $state("claude");
  let model = $state("");
  let pending = $state(null);
  let agent = $state(null);
  let copied = $state(""); // which was copied: "command" or "code"
  let busy = $state(false);
  let trouble = $state(""); // why the pairing cannot go on, when it cannot
  let timer = null;
  let off = null;

  const command = $derived(pairCommand(runtime, model));
  const ready = $derived(pairReady(runtime, model));

  function stop() {
    clearInterval(timer);
    timer = null;
  }

  async function poll() {
    if (!invite || step === 3) return;
    try {
      const p = await api.agentPending(invite.guildId);
      trouble = "";
      if (p) {
        pending = p;
        step = 2;
      }
    } catch (e) {
      // Said in the dialog, not as a toast: the poll repeats every second.
      trouble = String(e?.message || e);
    }
  }

  onMount(async () => {
    // A guild's membership changes when the agent finishes joining it.
    off = on("guild-updated", () => {
      if (step === 3) reload();
    });
    try {
      invite = await api.agentInvite();
    } catch (e) {
      flash(e);
      onClose();
      return;
    }
    timer = setInterval(poll, 1000);
  });

  onDestroy(() => {
    stop();
    off?.();
    // Not approved: drop the pairing, so the code cannot be used later and
    // an account that was turned down is not left in a chat with you.
    if (invite && step < 3) api.cancelAgentInvite(invite.guildId).catch(() => {});
  });

  async function copy(what) {
    try {
      await navigator.clipboard?.writeText(what === "code" ? invite.code : command);
      copied = what;
      flash(what === "code" ? "Code copied" : "Command copied", "success");
      setTimeout(() => (copied = ""), 1600);
    } catch {
      /* clipboard denied: it is on screen to select */
    }
  }

  async function approve() {
    busy = true;
    try {
      await api.approveAgent(invite.guildId, pending.fingerprint);
      stop();
      await reload(pending.fingerprint);
      step = 3;
    } catch (e) {
      flash(e);
    }
    busy = false;
  }

  async function reload(fpr = agent?.fingerprint) {
    // Approval has gone through by now, so step 3 always has an agent to
    // show, even if the list could not be read.
    const fallback = agent || { fingerprint: fpr, name: pending?.name || "", dm: invite.guildId, channels: {}, guilds: [] };
    try {
      agent = (await api.agents()).find((a) => a.fingerprint === fpr) || fallback;
    } catch (e) {
      agent = fallback;
      flash(e);
    }
  }
</script>

<Modal title="Add an agent" {onClose}>
  {#if step === 1}
    <h3 class="step">1. Start it</h3>
    <Segmented label="Runtime" value={runtime} options={AGENT_RUNTIMES} onChange={(v) => (runtime = v)} />
    <label class="field">
      <span>Model</span>
      <input
        type="text"
        bind:value={model}
        autocomplete="off"
        spellcheck="false"
        placeholder={runtime === "local" ? "required, e.g. the name of a model you have pulled" : "optional"}
      />
    </label>
    {#if invite}
      {#if ready}
        <div class="cmd">
          <code>{command}</code>
          <button class="quiet sm" onclick={() => copy("command")}>{copied === "command" ? "Copied" : "Copy"}</button>
        </div>
        <p class="muted">It asks for the pairing code. Paste this:</p>
        <div class="cmd">
          <code>{invite.code}</code>
          <button class="quiet sm" onclick={() => copy("code")}>{copied === "code" ? "Copied" : "Copy"}</button>
        </div>
        {#if model.trim() && !validModel(model)}
          <p class="muted">That model name has characters a command cannot carry, so it was left out.</p>
        {/if}
      {:else}
        <p class="muted">Type the name of the local model to get the command.</p>
      {/if}
      <p class="muted">
        Run this on the computer the agent will live on. It creates the agent's own account there. Nothing of yours
        is copied: the code only opens a private chat between you and it.
      </p>
      {#if trouble}
        <p class="trouble" role="alert">{trouble}</p>
      {:else}
        <p class="muted waiting" role="status"><span class="spin"></span> Waiting for it to connect…</p>
      {/if}
    {:else}
      <p class="muted">Getting a code…</p>
    {/if}
  {:else if step === 2 && pending}
    <h3 class="step">2. Approve</h3>
    <div class="card">
      <strong>{pending.name || "Unnamed"}</strong>
      <code class="fpr">{pending.fingerprint}</code>
      <p class="muted">Compare this with the fingerprint in the terminal. If they match, this is your agent.</p>
      {#if trouble}
        <p class="trouble" role="alert">{trouble}</p>
      {:else if !pending.declaresBot}
        <p class="muted" role="status">Waiting for it to say it is a bot…</p>
      {/if}
    </div>
    <div class="actions">
      <button class="quiet" onclick={() => onClose()}>Not mine</button>
      <button class="primary" disabled={!pending.declaresBot || busy || !!trouble} onclick={approve}>Approve</button>
    </div>
  {:else if step === 3 && agent}
    <h3 class="step">3. Where it answers</h3>
    <p>
      {agent.name || "Unnamed"} is your agent. In chats it shows as
      <span class="bot-tag">BOT · {S.displayName}</span>
    </p>
    <AgentChannels {agent} onChange={reload} />
    <p class="muted">Change this any time in Settings, Agents. Revoke is one tap there.</p>
    <div class="actions">
      <button class="primary" onclick={() => onClose()}>Done</button>
    </div>
  {/if}
</Modal>

<style>
  .step {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-ui);
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    margin: var(--sp-3) 0;
  }
  .cmd {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--bg-sunken, transparent);
  }
  .cmd code {
    flex: 1;
    min-width: 0;
    overflow-wrap: anywhere;
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: var(--fs-compact);
    user-select: all;
  }
  .card {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding: var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }
  .card p {
    margin: 0;
  }
  .fpr {
    font-family: var(--font-mono, ui-monospace, monospace);
    overflow-wrap: anywhere;
  }
  .trouble {
    margin: 0;
    color: var(--danger);
  }
  .waiting {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .spin {
    width: 12px;
    height: 12px;
    border: 2px solid color-mix(in srgb, var(--text-muted) 35%, transparent);
    border-top-color: var(--accent-hover);
    border-radius: 50%;
    animation: agent-spin 0.7s linear infinite;
  }
  @keyframes agent-spin {
    to {
      transform: rotate(360deg);
    }
  }
  .bot-tag {
    display: inline-block;
    margin-left: var(--sp-1);
    padding: 0 4px;
    border-radius: 4px;
    font-size: var(--fs-micro);
    font-weight: 700;
    letter-spacing: 0.05em;
    line-height: 15px;
    background: var(--accent);
    color: var(--on-accent, #fff);
  }
</style>
