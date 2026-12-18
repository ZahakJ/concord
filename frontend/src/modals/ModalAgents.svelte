<script>
  // Settings, Agents: the agents you have paired, whether each is up, where
  // each answers, and the way out.
  //
  // The page reads top to bottom as the questions a person has. Who is paired
  // and are they up (the list: a face, a name, a line of status). What one of
  // them does where (open its row: a channel per line, the mode as words).
  // What the modes mean (the glossary, all four, the default marked). How to
  // get one (Add an agent; a bot you already run keeps its account with
  // `pair --adopt`). No boxes: rows, hairlines and headings.
  //
  // Revoke asks nothing on purpose: it is the way out, and an agent you want
  // gone should not sit behind a second dialog. It lives in the agent's own
  // open row, last, so it is not a red button down the side of a list.
  import { onMount, onDestroy } from "svelte";
  import { api, on } from "../lib/api.js";
  import { S, flash, openPanel, personByFpr } from "../lib/state.svelte.js";
  import { AGENT_MODES, AGENT_DEFAULT_MODE, agentOnline, agentAnswerCount } from "../lib/agentbadge.js";
  import RailShell from "./RailShell.svelte";
  import AgentChannels from "./AgentChannels.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";

  let { onClose } = $props();

  let list = $state(null);
  let open = $state({}); // fingerprint -> expanded
  let copied = $state(false);

  const ADOPT = "concord agent pair --adopt";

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

  async function copyAdopt() {
    try {
      await navigator.clipboard?.writeText(ADOPT);
      copied = true;
      setTimeout(() => (copied = false), 1600);
    } catch {
      /* clipboard denied: it is on screen to select */
    }
  }

  const short = (f) => String(f || "").slice(0, 9);
  const since = (ms) => (ms ? new Date(ms).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" }) : "");
  const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

  // One line of status: up or not, and how far it reaches.
  function status(a) {
    const guilds = (a.guilds || []).length;
    if (!guilds) return "In no guild yet";
    const n = agentAnswerCount(a, S.guilds);
    return n ? `${plural(n, "channel", "channels")} in ${plural(guilds, "guild", "guilds")}` : "Off in every channel";
  }

  // A list of one is its own page: it opens with its channels showing.
  const isOpen = (a) => open[a.fingerprint] ?? list?.length === 1;

  let off = null;
  onMount(() => {
    load();
    // A guild's membership changes when an agent finishes joining.
    off = on("guild-updated", load);
  });
  onDestroy(() => off?.());
</script>

<RailShell title="Agents" here="agents" {onClose}>
  <div class="page">
    {#if list?.length}
      <section>
        <h3 class="h">Paired <span class="n">{list.length}</span></h3>
        <ul class="agents">
          {#each list as a (a.fingerprint)}
            {@const face = personByFpr(a.fingerprint)}
            {@const up = agentOnline(a, S.guilds)}
            {@const shown = isOpen(a)}
            <li class="agent" class:open={shown} data-agent={a.name || "Unnamed"}>
              <button class="head" aria-expanded={shown} onclick={() => (open[a.fingerprint] = !shown)}>
                <Avatar name={a.name || "Agent"} emoji={face?.emoji} color={face?.color} image={face?.avatar} size={36} online={up} />
                <span class="who">
                  <span class="name">{a.name || "Unnamed"}</span>
                  <span class="state"><span class="pres" class:up data-agent-presence>{up ? "Online" : "Offline"}</span> · {status(a)}</span>
                </span>
                <span class="chev" aria-hidden="true"><Icon name="chevron" size={14} /></span>
              </button>
              {#if shown}
                <div class="detail">
                  <AgentChannels agent={a} onChange={load} />
                  <p class="meta">Its own account, <span class="mono">{short(a.fingerprint)}</span> · Paired {since(a.since)}</p>
                  <button class="link revoke" onclick={() => revoke(a)}>Revoke</button>
                  <p class="cap">
                    Takes your name off it and tells it to leave and stop. If it stays in a guild anyway, remove it there
                    like any member.
                  </p>
                </div>
              {/if}
            </li>
          {/each}
        </ul>
      </section>
    {:else if list}
      <!-- Kept word for word: the pairing spec waits for it after a revoke. -->
      <p class="lead"><strong>No agents yet.</strong> An agent is an AI bot with an account of its own, paired to you.</p>
    {/if}

    <section>
      <h3 class="h">What an agent does</h3>
      <ul class="facts">
        <li>Answers whoever @mentions it or replies to it, as a threaded reply, in the channels it is in.</li>
        <li>Shows as a bot with your name on its badge in the guilds you own, and as a plain bot elsewhere.</li>
        <li>Goes only where you are: it leaves any guild or chat you are not a member of.</li>
        <li>Is never you. It has its own account and key, mentions nobody, and can be revoked at any time.</li>
      </ul>
    </section>

    <section>
      <h3 class="h">How it answers, channel by channel</h3>
      <dl class="modes">
        {#each AGENT_MODES as m (m.value)}
          <div class="mode">
            <dt>{m.label}{#if m.value === AGENT_DEFAULT_MODE}<span class="dflt">Default</span>{/if}</dt>
            <dd>{m.sub}{#if m.value === "all"}{" "}Only you can turn it on.{/if}</dd>
          </div>
        {/each}
      </dl>
      <p class="cap">
        Other members get at most 20 answers in 10 minutes; you are not counted. What it is asked goes to the model it
        runs: with Claude Code, that is Anthropic; a local model keeps it on its machine.
      </p>
    </section>

    <section>
      <h3 class="h">Pairing</h3>
      <p class="cap first">
        Add an agent gives one command and a one-time code. Run it on the computer the agent will live on, compare the
        fingerprint, approve.
      </p>
      <div class="adopt">
        <span class="adopt-say">A bot you already run keeps its account, guilds and fingerprint:</span>
        <span class="cmdline">
          <code>{ADOPT}</code>
          <button class="link" onclick={copyAdopt}>{copied ? "Copied" : "Copy"}</button>
        </span>
      </div>
    </section>
  </div>
  <div class="actions">
    <button class="primary" onclick={() => openPanel("addAgent", "agents")}>Add an agent</button>
  </div>
</RailShell>

<style>
  .page {
    display: flex;
    flex-direction: column;
    gap: var(--sp-6);
    max-width: 640px;
    text-align: start;
  }
  section {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .h {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text-muted);
  }
  .h .n {
    margin-inline-start: 4px;
    font-weight: 500;
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .lead {
    margin: 0;
    font-size: var(--fs-body);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .lead strong {
    color: var(--text);
    font-weight: 600;
  }

  /* ---- the paired agents ---------------------------------------------- */
  .agents {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .agent + .agent {
    border-top: 1px solid var(--hairline);
  }
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: calc(100% + 2 * var(--sp-2));
    margin-inline: calc(-1 * var(--sp-2));
    min-height: 60px;
    padding: var(--sp-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text);
    text-align: start;
    cursor: pointer;
  }
  @media (pointer: fine) {
    .head:hover {
      background: color-mix(in srgb, var(--text) 5%, transparent);
    }
  }
  .head:active {
    background: color-mix(in srgb, var(--text) 9%, transparent);
  }
  .who {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .name {
    font-size: var(--fs-body);
    font-weight: 600;
    line-height: 1.25;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .state {
    font-size: var(--fs-compact);
    line-height: 1.4;
    color: var(--text-muted);
  }
  .pres.up {
    color: var(--text);
    font-weight: 500;
  }
  .chev {
    flex: none;
    display: grid;
    color: var(--text-faint);
    transition: rotate var(--dur-quick) ease;
  }
  .agent.open .chev {
    rotate: 90deg;
  }
  :global([dir="rtl"]) .chev {
    scale: -1 1;
  }
  /* The open row: its channels start on the name's own line. */
  .detail {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    padding: 0 0 var(--sp-4) calc(36px + var(--sp-3));
  }
  :global([dir="rtl"]) .detail {
    padding: 0 calc(36px + var(--sp-3)) var(--sp-4) 0;
  }
  .meta,
  .cap {
    margin: 0;
    font-size: var(--fs-compact);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .meta {
    margin-top: var(--sp-3);
  }
  .mono {
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: 0.95em;
  }
  .revoke {
    align-self: flex-start;
    margin-top: var(--sp-3);
    min-height: 32px;
    font-weight: 600;
    color: var(--danger-text);
  }

  /* ---- what it does ---------------------------------------------------- */
  .facts {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .facts li {
    padding-block: 10px;
    font-size: var(--fs-ui);
    line-height: 1.45;
  }
  .facts li + li {
    border-top: 1px solid var(--hairline);
  }

  /* ---- the modes: a glossary, the term on one line down the page -------- */
  .modes {
    margin: 0;
  }
  .mode {
    display: grid;
    grid-template-columns: 168px minmax(0, 1fr);
    column-gap: var(--sp-4);
    align-items: baseline;
    padding-block: 10px;
  }
  .mode + .mode {
    border-top: 1px solid var(--hairline);
  }
  dt {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  dd {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .dflt {
    margin-inline-start: var(--sp-2);
    font-size: var(--fs-small);
    font-weight: 500;
    color: var(--accent-hover);
  }
  .modes + .cap {
    margin-top: var(--sp-2);
  }

  /* ---- pairing ---------------------------------------------------------- */
  .cap.first {
    font-size: var(--fs-ui);
    color: var(--text);
  }
  .adopt {
    display: flex;
    flex-direction: column;
    gap: 2px;
    margin-top: var(--sp-3);
    font-size: var(--fs-compact);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .cmdline {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    flex-wrap: wrap;
  }
  .cmdline code {
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: var(--fs-compact);
    color: var(--text);
    user-select: all;
  }

  :global(:root[data-phone]) .mode {
    grid-template-columns: minmax(0, 1fr);
    row-gap: 2px;
  }
  :global(:root[data-phone]) .head {
    min-height: 64px;
  }
</style>
