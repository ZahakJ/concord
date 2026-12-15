<script>
  // "Where it answers": every guild an agent could be in, and per channel
  // whether it answers. Shared by the setup dialog and the Agents page so the
  // two cannot drift. It owns no state of its own: the parent re-fetches the
  // agent after a change and hands the new view back in.
  import { api } from "../lib/api.js";
  import { S, flash } from "../lib/state.svelte.js";
  import { AGENT_MODES } from "../lib/agentbadge.js";
  import Segmented from "../Segmented.svelte";

  let { agent, onChange = () => {} } = $props();

  // The pairing DM is how the owner talks to the agent, not a place it
  // answers. Where the agent is not a member, only an ordinary guild is
  // offered: it gets into a group DM by being added when the group is made.
  const rows = $derived(
    S.guilds
      .filter((g) => g.id !== agent.dm)
      .map((g) => ({ g, member: (agent.guilds || []).includes(g.id) }))
      .filter((r) => r.member || !r.g.kind),
  );

  async function setMode(ch, mode) {
    try {
      await api.setAgentChannel(agent.fingerprint, ch.id, mode);
      onChange();
    } catch (e) {
      flash(e);
    }
  }

  async function add(g) {
    try {
      await api.agentJoin(agent.fingerprint, g.id);
      flash("Invite sent. It appears here when it has joined.", "success");
    } catch (e) {
      flash(e);
    }
  }
</script>

<div class="where">
  <p class="muted help">Off by default. It answers only when @mentioned, as a reply, and only in the channels you turn on here.</p>
  <p class="muted help">"Answers anyone" sends other members' @mentions to the model the agent runs. With Claude Code, that is Anthropic.</p>
  {#each rows as { g, member } (g.id)}
    <section class="guild">
      <h4>{g.name}</h4>
      {#if member}
        {#each (g.channels || []).filter((c) => c.type === "text") as ch (ch.id)}
          <div class="chan">
            <span class="cname">{g.kind === "dm" ? "This group" : `# ${ch.name}`}</span>
            <Segmented
              size="sm"
              label="Where {agent.name || 'the agent'} answers in {ch.name}"
              value={agent.channels?.[ch.id] || "off"}
              options={AGENT_MODES}
              onChange={(v) => setMode(ch, v)}
            />
          </div>
        {/each}
      {:else}
        <div class="chan">
          <span class="muted">{g.canManage ? "Not a member" : "Not a member. Only someone who may invite here can add it."}</span>
          {#if g.canManage}
            <button class="quiet sm" onclick={() => add(g)}>Add to {g.name}</button>
          {/if}
        </div>
      {/if}
    </section>
  {:else}
    <p class="muted">No guilds yet.</p>
  {/each}
</div>

<style>
  .where {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .help {
    margin: 0;
  }
  .guild h4 {
    margin: var(--sp-2) 0 var(--sp-1);
    font-size: var(--fs-ui);
  }
  .chan {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    flex-wrap: wrap;
    padding: var(--sp-1) 0;
  }
  .cname {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
