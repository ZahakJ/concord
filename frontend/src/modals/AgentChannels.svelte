<script>
  // "Where it answers": every guild an agent could be in, and per channel
  // how it answers. Shared by the setup dialog and the Agents page so the
  // two cannot drift. It owns no state of its own: the parent re-fetches the
  // agent after a change and hands the new view back in.
  //
  // A channel is a row: its name, and the mode as words at the trailing end.
  // Four modes did not fit a phone as a segmented control (the fourth was cut
  // off at 390px), and a row of them per channel was a wall of controls; the
  // picker opens the four with the line that says what each does.
  import { api } from "../lib/api.js";
  import { S, flash } from "../lib/state.svelte.js";
  import { AGENT_MODES, agentChannelMode } from "../lib/agentbadge.js";
  import Select from "../Select.svelte";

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
  {#each rows as { g, member } (g.id)}
    <section class="guild" aria-label={g.name}>
      <h4>{g.name}</h4>
      {#if member}
        {#each (g.channels || []).filter((c) => c.type === "text") as ch (ch.id)}
          {@const mode = agentChannelMode(agent, ch.id)}
          <div class="chan" class:off={mode === "off"} data-agent-channel={ch.name}>
            <span class="cname">{#if g.kind === "dm"}This group{:else}<span class="hash" aria-hidden="true">#</span>{ch.name}{/if}</span>
            <Select
              plain
              label="How {agent.name || 'the agent'} answers in {ch.name}"
              value={mode}
              options={AGENT_MODES}
              onPick={(v) => v !== mode && setMode(ch, v)}
            />
          </div>
        {/each}
      {:else}
        <div class="chan">
          <span class="cname muted">{g.canManage ? "Not a member" : "Not a member. Someone who may invite here can add it."}</span>
          {#if g.canManage}
            <button class="link" onclick={() => add(g)}>Add to {g.name}</button>
          {/if}
        </div>
      {/if}
    </section>
  {:else}
    <p class="muted none">No guilds yet. It answers where you add it.</p>
  {/each}
  {#if agent.default === "off"}
    <p class="cap">Paired before agents answered by default, after you had chosen channels: your choices stand, and channels you did not name are off.</p>
  {/if}
</div>

<style>
  .where {
    display: flex;
    flex-direction: column;
  }
  .guild + .guild {
    margin-top: var(--sp-3);
  }
  .guild h4 {
    margin: 0;
    padding-block: var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text-muted);
  }
  .chan {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    min-height: 40px;
  }
  .chan + .chan {
    border-top: 1px solid var(--hairline);
  }
  .cname {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-ui);
  }
  .hash {
    margin-inline-end: 6px;
    color: var(--text-faint);
  }
  /* A channel it is silent in reads as set aside. */
  .chan.off .cname {
    color: var(--text-muted);
  }
  .none,
  .cap {
    margin: 0;
    font-size: var(--fs-compact);
    line-height: 1.5;
  }
  .cap {
    margin-top: var(--sp-2);
    color: var(--text-muted);
  }
  :global(:root[data-phone]) .chan {
    min-height: 48px;
  }
</style>
