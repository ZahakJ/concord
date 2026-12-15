<script>
  // Connections → Discord (docs/DISCORD-BRIDGE.md 9.3, S5). Members read the
  // mirror's state and channels. The owner also pauses and resumes, answers
  // for channels made on Discord, and, before there is a bridge, starts one
  // from the guild's archive: each channel continues after its last message.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import { S, activeGuild, flash, memberByFpr, refreshBridge } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { chipFor, stateLine, ago } from "../lib/bridgechip.js";
  import BridgeWizard from "./BridgeWizard.svelte";

  let { onClose } = $props();

  const guild = $derived(activeGuild());
  const owner = $derived(!!guild?.isOwner);
  const policy = $derived(S.bridge?.policy || null);
  const status = $derived(S.bridge?.status || null);
  let now = $state(Date.now());
  $effect(() => {
    const t = setInterval(() => (now = Date.now()), 15_000);
    return () => clearInterval(t);
  });
  $effect(() => {
    if (guild?.id) refreshBridge(guild.id);
  });

  const ownerName = $derived(owner ? "You" : (policy?.signer && memberByFpr(policy.signer)?.name) || "The owner");
  const head = $derived(policy ? stateLine(policy, status, now, ownerName) : null);
  const channelName = (id) => guild?.channels?.find((c) => c.id === id)?.name || "removed channel";
  const rooms = $derived(policy?.rooms || []);
  const bridgeName = $derived(policy ? memberByFpr(policy.bridge)?.name || `····${policy.bridge.slice(-4)}` : "");
  // Made on Discord since, and not yet answered for.
  const fresh = $derived(
    (status?.new || []).filter((n) => !rooms.some((r) => r.remote === n.remote) && !(policy?.skip || []).includes(n.remote)),
  );

  let busy = $state(false);
  async function act(fn, done, failed) {
    busy = true;
    try {
      await fn();
      await refreshBridge(guild.id);
      if (done) flash(done, "success");
    } catch (e) {
      flash(`${failed}: ${humanError(e)}`, "error");
    } finally {
      busy = false;
    }
  }
  const setState = (state) =>
    act(() => api.setBridgeState(guild.id, state), state === "paused" ? "Mirror paused" : "Mirror resumed", "Couldn't change the mirror");
  const setAuto = (auto) => act(() => api.setBridgeAuto(guild.id, auto), "", "Couldn't change it");
  // Re-check this channel (4.5): the bridge reads it again from the time
  // chosen and sets right what changed on Discord while nobody listened.
  let rechecking = $state(""); // channel whose range is being chosen
  let recheckDays = $state(30);
  const recheck = (r) =>
    act(
      () => api.recheckBridgeRoom(guild.id, r.channel, Number(recheckDays)),
      `#${channelName(r.channel)} will be re-checked`,
      "Couldn't ask for a re-check",
    ).then(() => (rechecking = ""));
  const recheckAsked = (r) => r.recheckAt && now - r.recheckAt * 1000 < 3600_000;
  const adopt = (n, mirror) =>
    act(() => api.adoptBridgeRoom(guild.id, n.remote, mirror), mirror ? `#${n.name} is mirrored` : "", "Couldn't answer");

  // ---- where it runs, and its token (this computer hosts it)
  let host = $state(null); // HostView
  $effect(() => {
    if (!owner || !policy || !guild?.id) return;
    const load = () =>
      api
        .discordHostStatus(guild.id)
        .then((v) => (host = v))
        .catch(() => {});
    load();
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  });
  const runsHere = $derived(!!host?.hosted);
  const hostLine = $derived.by(() => {
    if (!runsHere) return `Runs on another machine as ${bridgeName}`;
    if (host.state === "restarting") return "Restarting on this computer…";
    if (host.state === "starting") return "Starting on this computer…";
    return `Runs on this computer as ${bridgeName}`;
  });
  // Replace the token: paste, checked by the bridge, kept by the bridge.
  let replacing = $state(false);
  let newToken = $state("");
  let replaceErr = $state("");
  async function replaceToken() {
    replaceErr = "";
    busy = true;
    try {
      await api.discordHostBegin(guild.id);
      const r = await api.discordHostCheck(guild.id, newToken.trim());
      if (!r?.ok) {
        replaceErr = r?.error === "token-invalid" ? "Discord doesn't accept this token." : "That isn't a bot token Discord accepts.";
        return;
      }
      newToken = "";
      const k = await api.discordHostKeep(guild.id);
      if (!k?.ok) {
        replaceErr =
          k?.error === "not-in-server"
            ? `That bot isn't in ${policy.spaceName}. Add it there first, or paste the mirror's own bot's token.`
            : "Couldn't keep the new token.";
        return;
      }
      replacing = false;
      flash("Token replaced", "success");
      host = await api.discordHostStatus(guild.id);
    } catch (e) {
      replaceErr = humanError(e);
    } finally {
      busy = false;
    }
  }
</script>

<Modal title="Discord" size={owner && !policy ? "m" : "l"} {onClose}>
  {#if policy}
    <div class="head">
      <span class="tile" aria-hidden="true">
        <svg viewBox="0 0 24 24" width="22" height="22"><path fill="currentColor" d="M20.317 4.37a19.79 19.79 0 0 0-4.885-1.515.074.074 0 0 0-.079.037c-.21.375-.444.865-.608 1.25a18.27 18.27 0 0 0-5.487 0 12.64 12.64 0 0 0-.617-1.25.077.077 0 0 0-.079-.037A19.74 19.74 0 0 0 3.677 4.37a.07.07 0 0 0-.032.028C.533 9.046-.32 13.58.099 18.058a.082.082 0 0 0 .031.056 19.9 19.9 0 0 0 5.993 3.03.078.078 0 0 0 .084-.028c.462-.63.874-1.295 1.226-1.994a.076.076 0 0 0-.041-.106 13.1 13.1 0 0 1-1.872-.892.077.077 0 0 1-.008-.128c.126-.094.252-.192.372-.291a.074.074 0 0 1 .078-.01c3.928 1.793 8.18 1.793 12.062 0a.074.074 0 0 1 .078.009c.12.1.246.198.373.292a.077.077 0 0 1-.006.128 12.3 12.3 0 0 1-1.873.891.077.077 0 0 0-.041.107c.36.698.772 1.363 1.225 1.993a.076.076 0 0 0 .084.029 19.84 19.84 0 0 0 6.002-3.03.077.077 0 0 0 .032-.055c.5-5.177-.838-9.674-3.549-13.66a.061.061 0 0 0-.031-.029ZM8.02 15.331c-1.183 0-2.157-1.086-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.095 2.157 2.42 0 1.332-.956 2.418-2.157 2.418Zm7.975 0c-1.183 0-2.157-1.086-2.157-2.419 0-1.333.955-2.419 2.157-2.419 1.21 0 2.176 1.095 2.157 2.42 0 1.332-.946 2.418-2.157 2.418Z" /></svg>
      </span>
      <div class="who">
        <div class="titleline">
          <b class="server">{policy.spaceName}</b>
          {#if head}
            <span class="state {head.kind}" title={head.tip}><span class="dot" aria-hidden="true"></span>{head.label}</span>
          {/if}
        </div>
        <span class="muted small">
          {#if head?.synced}{head.synced}{" · "}{/if}{owner ? hostLine : `via ${bridgeName}`}
        </span>
      </div>
      {#if owner && policy.state !== "off"}
        {#if policy.state === "paused"}
          <button class="primary" disabled={busy} onclick={() => setState("on")}><Icon name="play" size={14} /> Resume</button>
        {:else}
          <button disabled={busy} onclick={() => setState("paused")}><Icon name="pause" size={14} /> Pause</button>
        {/if}
      {/if}
    </div>

    {#if owner && runsHere && host.problem === "token-invalid"}
      <div class="alert">
        <Icon name="alert" size={15} />
        <span class="grow">Discord no longer accepts the bot's token. It was probably reset.</span>
        {#if !replacing}<button class="primary" onclick={() => (replacing = true)}>Replace token</button>{/if}
      </div>
    {/if}
    {#if owner && runsHere && replacing}
      <div class="replace">
        <input class="masked" type="text" autocomplete="off" autocapitalize="off" data-1p-ignore data-lpignore="true" spellcheck="false" placeholder="New bot token" aria-label="New bot token" bind:value={newToken} disabled={busy} />
        <button class="primary" disabled={busy || !newToken.trim()} onclick={replaceToken}>Save</button>
        <button disabled={busy} onclick={() => ((replacing = false), (newToken = ""), (replaceErr = ""))}>Cancel</button>
      </div>
      {#if replaceErr}<p class="bad small" role="alert">{replaceErr}</p>{/if}
    {/if}

    {#if owner && fresh.length}
      <h3>New on Discord</h3>
      <ul class="rows">
        {#each fresh as n (n.remote)}
          <li>
            <span class="name"># {n.name}</span>
            {#if n.kind === "forum"}<span class="tag kind">Forum{n.tags?.length ? ` · ${n.tags.length} tags` : ""}</span>{/if}
            {#if n.private}<span class="tag">Private on Discord</span>{/if}
            <span class="grow"></span>
            <button class="primary" disabled={busy} onclick={() => adopt(n, true)}>Mirror</button>
            <button disabled={busy} onclick={() => adopt(n, false)}>Skip</button>
          </li>
        {/each}
      </ul>
    {/if}

    <h3>Channels</h3>
    <ul class="rows">
      {#each rooms as r (r.channel)}
        {@const c = chipFor(policy, status, r.channel, now, ownerName)}
        {@const rs = status?.rooms?.[r.channel]}
        <li>
          <span class="name"># {channelName(r.channel)}</span>
          <span class="grow"></span>
          {#if recheckAsked(r)}<span class="muted small">Re-check asked</span>
          {:else if rs?.last}<span class="muted small">{ago(now - rs.last * 1000)} ago</span>{/if}
          {#if c}<span class="state {c.kind}" title={c.tip}><span class="dot" aria-hidden="true"></span>{c.label}</span>{/if}
          {#if owner && policy.state !== "off" && r.mode !== "ended" && rechecking !== r.channel}
            <button class="quiet" disabled={busy} onclick={() => (rechecking = r.channel)}>Re-check…</button>
          {/if}
        </li>
        {#if rechecking === r.channel}
          <li class="recheck">
            <span class="muted small explain"
              >Read #{channelName(r.channel)} again from Discord and apply the deletes, edits, reactions and pins made there over</span
            >
            <select bind:value={recheckDays} disabled={busy} aria-label="How far back">
              <option value={7}>the last week</option>
              <option value={30}>the last month</option>
              <option value={90}>the last 3 months</option>
              <option value={365}>the last year</option>
            </select>
            <span class="grow"></span>
            <button class="primary" disabled={busy} onclick={() => recheck(r)}>Re-check</button>
            <button disabled={busy} onclick={() => (rechecking = "")}>Cancel</button>
          </li>
        {/if}
      {/each}
    </ul>

    {#if owner && policy.state !== "off"}
      <label class="field inline">
        <span>New Discord channels</span>
        <select value={policy.auto} disabled={busy} onchange={(e) => setAuto(e.currentTarget.value)}>
          <option value="public">Mirror automatically</option>
          <option value="ask">Ask me</option>
          <option value="never">Ignore</option>
        </select>
      </label>
      {#if runsHere && host.problem !== "token-invalid" && !replacing}
        <div class="field inline">
          <span>Bot token{#if host.last4}{" "}<span class="muted">ending {host.last4.replace("…", "")}</span>{/if}</span>
          <button class="quiet" onclick={() => (replacing = true)}>Replace…</button>
        </div>
      {/if}
    {/if}
  {:else if !owner}
    <p class="muted small">This guild doesn't mirror a Discord server.</p>
  {:else}
    <BridgeWizard {guild} />
  {/if}
</Modal>

<style>
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding-bottom: var(--sp-3);
  }
  .tile {
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    flex: none;
    border-radius: 14px;
    color: #fff;
    background: linear-gradient(145deg, #7c86ff, #5865f2);
  }
  .who {
    flex: 1;
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .titleline {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .server {
    font-size: 18px;
    letter-spacing: -0.01em;
  }
  .alert,
  .replace {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: 10px 12px;
    border-radius: var(--radius-sm, 8px);
    margin-bottom: var(--sp-2);
  }
  .alert {
    color: var(--warn-text);
    background: color-mix(in srgb, var(--warn) 14%, transparent);
  }
  .masked {
    -webkit-text-security: disc;
    text-security: disc;
  }
  .replace input {
    flex: 1;
    font-family: var(--font-mono, monospace);
  }
  .bad {
    color: var(--danger, #e5484d);
  }
  .grow {
    flex: 1;
  }
  .small {
    font-size: var(--fs-small);
  }
  h3 {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
    margin: var(--sp-4) 0 var(--sp-1);
  }
  button {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    margin-top: var(--sp-3);
  }
  .rows {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .rows li {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: 36px;
    border-top: 1px solid var(--border);
  }
  .pick {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .name {
    font-weight: 600;
  }
  .tag {
    font-size: var(--fs-small);
    padding: 1px 7px;
    border-radius: 999px;
    color: var(--warn-text);
    background: color-mix(in srgb, var(--warn) 14%, transparent);
  }
  .tag.kind {
    color: var(--text-muted);
    background: color-mix(in srgb, var(--text-muted) 12%, transparent);
  }
  button.quiet {
    background: transparent;
    border-color: transparent;
    color: var(--text-muted);
    font-size: var(--fs-small);
    padding: 2px var(--sp-2);
  }
  button.quiet:hover:not(:disabled) {
    color: var(--text);
    background: color-mix(in srgb, var(--text-muted) 12%, transparent);
  }
  .rows li.recheck .explain {
    flex-basis: 100%;
  }
  .rows li.recheck {
    flex-wrap: wrap;
    padding: var(--sp-2);
    border-top: none;
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--accent) 6%, transparent);
  }
  .field {
    display: grid;
    gap: var(--sp-1);
    margin: 10px 0;
    font-size: var(--fs-ui);
  }
  .field.inline {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-top: var(--sp-4);
  }
  .state {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 1px 9px 1px 7px;
    border-radius: 999px;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
    background: color-mix(in srgb, var(--text-muted) 12%, transparent);
  }
  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: currentColor;
  }
  .state.live,
  .state.bridged {
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 14%, transparent);
  }
  .state.waiting,
  .state.problem {
    color: var(--warn-text);
    background: color-mix(in srgb, var(--warn) 16%, transparent);
  }
  .state.offline .dot {
    background: transparent;
    box-shadow: inset 0 0 0 1.5px currentColor;
  }
</style>
