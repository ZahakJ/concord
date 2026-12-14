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
  const adopt = (n, mirror) =>
    act(() => api.adoptBridgeRoom(guild.id, n.remote, mirror), mirror ? `#${n.name} is mirrored` : "", "Couldn't answer");

  // ---- starting, for the owner of a guild with no bridge yet ----
  let cursors = $state(null); // [{remote, name, channel, last, noIds}] or null
  let cursorErr = $state("");
  let picked = $state({}); // remote -> bool
  let bridgeFp = $state("");
  let spaceId = $state("");
  let spaceName = $state("");
  let auto = $state("public");
  const candidates = $derived(
    (S.members || []).filter((m) => !m.isSelf).sort((a, b) => Number(!!b.bot) - Number(!!a.bot)),
  );
  $effect(() => {
    if (!owner || policy || cursors || cursorErr || !guild?.id) return;
    api
      .archiveCursors(guild.id)
      .then((list) => {
        cursors = list || [];
        const p = {};
        for (const c of cursors) p[c.remote] = !c.noIds && !!c.channel;
        picked = p;
      })
      .catch((e) => (cursorErr = humanError(e)));
    if (!spaceName) spaceName = guild.name || "";
  });
  const chosen = $derived((cursors || []).filter((c) => picked[c.remote] && !c.noIds && c.channel));
  const canStart = $derived(!!bridgeFp && /^[0-9]{1,20}$/.test(spaceId.trim()) && spaceName.trim() && chosen.length > 0);

  function start() {
    const at = Math.floor(Date.now() / 1000);
    act(
      () =>
        api.setBridgePolicy(guild.id, {
          bridge: bridgeFp,
          net: "discord",
          space: spaceId.trim(),
          spaceName: spaceName.trim(),
          state: "on",
          auto,
          rooms: chosen.map((c) => ({ channel: c.channel, remote: c.remote, mode: "mirror", local: false, since: at, from: c.last })),
        }),
      "Mirror set; it starts when the bridge sees it",
      "Couldn't start the mirror",
    );
  }
</script>

<Modal title={policy ? `Discord · ${policy.spaceName}` : "Discord"} {onClose}>
  {#if policy}
    <div class="head">
      {#if head}
        <span class="state {head.kind}" title={head.tip}><span class="dot" aria-hidden="true"></span>{head.label}</span>
        {#if head.synced}<span class="muted small">{head.synced}</span>{/if}
      {/if}
      <span class="muted small grow">via {bridgeName}</span>
      {#if owner && policy.state !== "off"}
        {#if policy.state === "paused"}
          <button class="primary" disabled={busy} onclick={() => setState("on")}><Icon name="play" size={14} /> Resume</button>
        {:else}
          <button disabled={busy} onclick={() => setState("paused")}><Icon name="pause" size={14} /> Pause</button>
        {/if}
      {/if}
    </div>

    {#if owner && fresh.length}
      <h3>New on Discord</h3>
      <ul class="rows">
        {#each fresh as n (n.remote)}
          <li>
            <span class="name"># {n.name}</span>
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
          {#if rs?.last}<span class="muted small">{ago(now - rs.last * 1000)} ago</span>{/if}
          {#if c}<span class="state {c.kind}" title={c.tip}><span class="dot" aria-hidden="true"></span>{c.label}</span>{/if}
        </li>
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
    {/if}
  {:else if !owner}
    <p class="muted small">No Discord mirror here.</p>
  {:else}
    <label class="field">
      <span>Bridge account</span>
      <select bind:value={bridgeFp}>
        <option value="">Choose a member</option>
        {#each candidates as m (m.fingerprint)}
          <option value={m.fingerprint}>{m.name || m.fingerprint.slice(0, 12)}{m.bot ? " (bot)" : ""}</option>
        {/each}
      </select>
    </label>
    <label class="field">
      <span>Discord server id</span>
      <input inputmode="numeric" placeholder="1101234567890123456" bind:value={spaceId} />
    </label>
    <label class="field">
      <span>Server name</span>
      <input bind:value={spaceName} maxlength="100" />
    </label>
    <label class="field">
      <span>New Discord channels</span>
      <select bind:value={auto}>
        <option value="public">Mirror automatically</option>
        <option value="ask">Ask me</option>
        <option value="never">Ignore</option>
      </select>
    </label>

    <h3>Channels from the archive</h3>
    {#if cursorErr}
      <p class="muted small">No archive to continue: {cursorErr}</p>
    {:else if !cursors}
      <p class="muted small">Reading the archive…</p>
    {:else}
      <ul class="rows">
        {#each cursors as c (c.remote)}
          <li>
            <label class="pick">
              <input type="checkbox" bind:checked={picked[c.remote]} disabled={c.noIds || !c.channel} />
              <span class="name"># {c.name}</span>
            </label>
            <span class="grow"></span>
            {#if c.noIds}
              <span class="tag">No message ids in the archive</span>
            {:else if !c.channel}
              <span class="tag">Not placed here</span>
            {:else}
              <span class="muted small">into #{channelName(c.channel)}</span>
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
    <div class="actions">
      <button class="primary" disabled={!canStart || busy} onclick={start}>
        Mirror {chosen.length} channel{chosen.length === 1 ? "" : "s"}
      </button>
    </div>
  {/if}
</Modal>

<style>
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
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
