<script>
  // Settings, Agents: the agents you have approved, where each answers, and
  // the one-tap Revoke. Revoke asks nothing on purpose: it is the way out, and
  // an agent you want gone should not sit behind a second dialog.
  import { onMount, onDestroy } from "svelte";
  import { api, on } from "../lib/api.js";
  import { flash, openPanel } from "../lib/state.svelte.js";
  import RailShell from "./RailShell.svelte";
  import AgentChannels from "./AgentChannels.svelte";

  let { onClose } = $props();

  let list = $state(null);
  let open = $state({}); // fingerprint -> expanded

  async function load() {
    try {
      list = (await api.agents()) || [];
    } catch (e) {
      if (list === null) list = [];
      flash(e);
    }
  }

  async function revoke(a) {
    try {
      await api.revokeAgent(a.fingerprint);
      flash("Revoked. Your name is off it and it was told to leave.", "success");
    } catch (e) {
      flash(e);
    }
    load();
  }

  const short = (f) => String(f || "").slice(0, 9);
  const since = (ms) => (ms ? new Date(ms).toLocaleDateString() : "");

  let off = null;
  onMount(() => {
    load();
    // A guild's membership changes when an agent finishes joining.
    off = on("guild-updated", load);
  });
  onDestroy(() => off?.());
</script>

<RailShell title="Agents" here="agents" {onClose}>
  <p class="muted">
    Agents are AI bots with their own account. Each shows as a bot with your name in the guilds you own, answers
    @mentions like any member except where you turn it off, and can be revoked here.
  </p>
  {#if list?.length}
    <ul class="agents">
      {#each list as a (a.fingerprint)}
        <li class="agent">
          <div class="head">
            <div class="who">
              <strong>{a.name || "Unnamed"}</strong>
              <span class="muted small"><span class="mono">{short(a.fingerprint)}</span> · Since {since(a.since)}</span>
            </div>
            <button class="quiet sm" aria-expanded={!!open[a.fingerprint]} onclick={() => (open[a.fingerprint] = !open[a.fingerprint])}>
              Where it answers
            </button>
            <button class="danger sm" onclick={() => revoke(a)}>Revoke</button>
          </div>
          {#if open[a.fingerprint]}
            <AgentChannels agent={a} onChange={load} />
          {/if}
        </li>
      {/each}
    </ul>
  {:else if list}
    <p class="muted">No agents yet.</p>
  {/if}

  <p class="muted small">
    Revoking takes your name off it in your guilds and tells it to leave and stop. It cannot remove a member from a
    guild: if a revoked agent stays somewhere, remove it there like any member.
  </p>
  <div class="actions">
    <button class="primary" onclick={() => openPanel("addAgent", "agents")}>Add an agent</button>
  </div>
</RailShell>

<style>
  .agents {
    list-style: none;
    margin: var(--sp-3) 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .agent {
    padding: var(--sp-2) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
  }
  .who {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  .small {
    font-size: var(--fs-compact);
  }
</style>
