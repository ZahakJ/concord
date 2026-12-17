<script>
  // Connections → Discord (docs/DISCORD-BRIDGE.md 9.3, S5). Members read the
  // mirror's state and channels. The owner also pauses and resumes, ends the
  // mirror (14.1), answers for channels made on Discord, and, before there is
  // a bridge, starts one from the guild's archive: each channel continues
  // after its last message. A mirror the owner ended is drawn as none at all.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import { S, activeGuild, flash, memberByFpr, refreshBridge } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { chipFor, stateLine, ago, rowStateText, mirrorSummary } from "../lib/bridgechip.js";
  import BridgeWizard from "./BridgeWizard.svelte";
  import MoveRecord from "./MoveRecord.svelte";
  import { moveRecordAdmin } from "../lib/moverecord.js";
  import Select from "../Select.svelte";

  let { onClose } = $props();
  // The owner asked to connect again after an end: the wizard, in place.
  let reconnecting = $state(false);

  const guild = $derived(activeGuild());
  const owner = $derived(!!guild?.isOwner);
  // An ended mirror (state "off") is no mirror here: the page leads with
  // the move record for the owner and Manage guild, the owner may connect
  // again from a quiet link under it, and a member sees nothing.
  const policy = $derived(S.bridge?.policy && S.bridge.policy.state !== "off" ? S.bridge.policy : null);
  const status = $derived(S.bridge?.status || null);
  // The move record (14.2): the owner and Manage guild, under the page while
  // the mirror runs and after it ends. An admin who is not the owner sees
  // only the record once it has ended.
  const admin = $derived(moveRecordAdmin(guild));
  const mirrored = $derived(!!S.bridge?.policy);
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
  // The rooms that still mirror: one ended alone, or carried over from an
  // ended mirror at a reconnect (14.1), is an ordinary channel.
  const rooms = $derived((policy?.rooms || []).filter((r) => r.mode !== "ended"));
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
  // End the mirror (14.1): one confirm, in place. The bridge erases its bot
  // token when it reads the end; the answer says whether this computer's
  // already has.
  let ending = $state(false);
  async function endMirror() {
    busy = true;
    try {
      const r = await api.endBridgeMirror(guild.id);
      ending = false;
      await refreshBridge(guild.id);
      flash(
        // The same step the confirm promised (EndBridgeMirror): a bridge on
        // this computer has stopped and deleted the token by the time this
        // answers; one elsewhere, or offline, does it once it connects.
        r?.erased ? "The mirror has ended, and the bot's token is gone from this computer." : "The mirror has ended. The bridge will delete the bot's token as soon as it gets the news.",
        "success",
      );
    } catch (e) {
      flash(`Couldn't end the mirror: ${humanError(e)}`, "error");
    } finally {
      busy = false;
    }
  }
  const setAuto = (auto) => act(() => api.setBridgeAuto(guild.id, auto), "", "Couldn't change it");
  // Re-check this channel (4.5): the bridge reads it again from the time
  // chosen and sets right what changed on Discord while nobody listened.
  //
  // One action for the page, not a link on every row: it opens a line that
  // asks which channel (every channel, by default) and how far back.
  let rechecking = $state(false); // the re-check line is open
  let recheckWhich = $state(""); // a channel id, or "" for every channel
  let recheckDays = $state(30);
  const canRecheck = (r) => r.mode !== "ended";
  const RECHECK_SPANS = [
    { value: 7, label: "the last week" },
    { value: 30, label: "the last month" },
    { value: 90, label: "the last 3 months" },
    { value: 365, label: "the last year" },
  ];
  const AUTO_CHOICES = [
    { value: "public", label: "Mirror automatically", sub: "Public ones are mirrored as they appear." },
    { value: "ask", label: "Ask me", sub: "They are listed here until you answer." },
    { value: "never", label: "Ignore", sub: "Nothing made later is mirrored." },
  ];
  const recheck = () => {
    const which = rooms.filter((r) => canRecheck(r) && (!recheckWhich || r.channel === recheckWhich));
    const days = Number(recheckDays);
    return act(
      async () => {
        for (const r of which) await api.recheckBridgeRoom(guild.id, r.channel, days);
      },
      which.length === 1 ? `#${channelName(which[0].channel)} will be re-checked` : `${which.length} channels will be re-checked`,
      "Couldn't ask for a re-check",
    ).then(() => (rechecking = false));
  };
  const recheckAsked = (r) => r.recheckAt && now - r.recheckAt * 1000 < 3600_000;
  const chips = $derived(rooms.map((r) => chipFor(policy, status, r.channel, now, ownerName)));
  const summary = $derived(mirrorSummary(chips.map((c) => c?.kind || "ended")));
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

<!-- After the end the page is the move's record, and says so. -->
<Modal title={!policy && mirrored && admin && !reconnecting ? "Move record" : "Discord"} size={owner && !policy && !mirrored ? "m" : "l"} {onClose}>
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
          <!-- A word in the accent's ink, like the page's other acts: a big
               filled button here outweighed everything on a phone. -->
          <button class="link state-act" disabled={busy} onclick={() => setState("on")}><Icon name="play" size={13} /> Resume</button>
        {:else}
          <button class="link state-act" disabled={busy} title="Stop copying for now. The channels stay a read-only copy until you resume." onclick={() => setState("paused")}><Icon name="pause" size={13} /> Pause</button>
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
            <span class="what">
              <span class="name"><span class="hash" aria-hidden="true">#</span>{n.name}</span>
              {#if n.kind === "forum" || n.private}
                <span class="cap">
                  {#if n.kind === "forum"}Forum{n.tags?.length ? ` · ${n.tags.length} tags` : ""}{/if}{#if n.kind === "forum" && n.private}{" · "}{/if}{#if n.private}Private on Discord: only some roles see it there, so here only you will until you open it up{/if}
                </span>
              {/if}
            </span>
            <button class="primary" disabled={busy} onclick={() => adopt(n, true)}>Mirror</button>
            <button disabled={busy} onclick={() => adopt(n, false)}>Skip</button>
          </li>
        {/each}
      </ul>
    {/if}

    <div class="sec">
      <h3>Channels</h3>
      <span class="sum" data-mirror-summary>{summary}</span>
      {#if owner && policy.state !== "off" && rooms.some(canRecheck) && !rechecking}
        <button class="link" disabled={busy} onclick={() => ((recheckWhich = ""), (rechecking = true))}>Re-check…</button>
      {/if}
    </div>
    {#if rechecking}
      <div class="recheck">
        <span class="say">Read again from Discord and apply the deletes, edits, reactions and pins made there.</span>
        <div class="choose">
          <Select
            label="Which channel"
            value={recheckWhich}
            onPick={(v) => (recheckWhich = v)}
            options={[{ value: "", label: "Every channel" }, ...rooms.filter(canRecheck).map((r) => ({ value: r.channel, label: `# ${channelName(r.channel)}` }))]}
          />
          <Select label="How far back" value={recheckDays} onPick={(v) => (recheckDays = v)} options={RECHECK_SPANS} />
        </div>
        <div class="go">
          <button disabled={busy} onclick={() => (rechecking = false)}>Cancel</button>
          <button class="primary" disabled={busy} onclick={recheck}>Re-check</button>
        </div>
      </div>
    {/if}
    <ul class="rows">
      {#each rooms as r, i (r.channel)}
        {@const c = chips[i]}
        {@const rs = status?.rooms?.[r.channel]}
        {@const words = rowStateText(c)}
        <li>
          <span class="name"><span class="hash" aria-hidden="true">#</span>{channelName(r.channel)}</span>
          <span class="grow"></span>
          <span class="st {c?.kind || ''}" title={c?.tip}>
            {#if words}<span class="words">{words}</span>{/if}
            {#if recheckAsked(r)}<span class="when">Re-check asked</span>
            {:else if rs?.last}<span class="when">{ago(now - rs.last * 1000)} ago</span>{/if}
            {#if c && c.kind !== "connecting"}<span class="dot" aria-hidden="true"></span>{/if}{#if c}<span class="sr-only">{c.label}</span>{/if}
          </span>
        </li>
      {/each}
    </ul>

    {#if owner && policy.state !== "off"}
      <div class="setting">
        <span class="s-text">
          <span class="s-title">Channels made on Discord later</span>
        </span>
        <Select plain label="Channels made on Discord later" value={policy.auto} disabled={busy} onPick={(v) => v !== policy.auto && setAuto(v)} options={AUTO_CHOICES} />
      </div>
      {#if runsHere && host.problem !== "token-invalid" && !replacing}
        <div class="setting">
          <span class="s-text">
            <span class="s-title">Bot token</span>
            {#if host.last4}<span class="cap">Ends in {host.last4.replace("…", "")}. Kept by the bridge on this computer.</span>{/if}
          </span>
          <button class="link" onclick={() => (replacing = true)}>Replace</button>
        </div>
      {/if}
      {#if !ending}
        <div class="setting">
          <span class="s-text">
            <span class="s-title">End the mirror</span>
            <span class="cap">For when the move is over. The channels become ordinary channels here.</span>
          </span>
          <button class="link danger" disabled={busy} onclick={() => (ending = true)}>End the mirror…</button>
        </div>
      {:else}
        <div class="ending" data-end-mirror role="group" aria-labelledby="end-mirror-title">
          <b id="end-mirror-title">End the mirror from {policy.spaceName}?</b>
          <p class="say">
            Its channels become ordinary Concord channels that everyone here can post in. Everything already copied stays,
            and the old names stay open to claim. Anything not copied yet stays on Discord.
          </p>
          <p class="say">
            The bridge stops and deletes the bot's token as soon as it gets the news. Nothing changes on Discord; remove the bot there when you like.
            Mirroring again later means connecting from the start.
          </p>
          <div class="go">
            <button disabled={busy} onclick={() => (ending = false)}>Cancel</button>
            <button class="danger" disabled={busy} onclick={endMirror}>{busy ? "Ending…" : "End the mirror"}</button>
          </div>
        </div>
      {/if}
    {/if}
  {:else if mirrored && admin && !reconnecting}
    <MoveRecord {guild} lead />
    {#if owner}
      <p class="again">
        <button class="link" onclick={() => (reconnecting = true)}><Icon name="globe" size={13} /> Connect Discord again…</button>
        <span class="muted small">Mirror the old guild here once more.</span>
      </p>
    {/if}
  {:else if !owner}
    <p class="muted small">This guild doesn't mirror Discord.</p>
  {:else}
    <BridgeWizard {guild} />
  {/if}
  {#if admin && policy}
    <MoveRecord {guild} />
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
    flex-wrap: wrap;
    align-items: center;
    gap: 2px var(--sp-2);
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
  .sec {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    margin: var(--sp-4) 0 var(--sp-1);
  }
  .sec h3 {
    margin: 0;
  }
  /* The page's summary: how many channels, and how many in each state. */
  .sum {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  button.link {
    font-size: var(--fs-compact);
    font-weight: 600;
    white-space: nowrap;
    flex: none;
  }
  /* After the end: connecting again is a quiet line under the record. */
  .again {
    margin: var(--sp-4) 0 0;
  }
  .again {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-1) var(--sp-3);
  }
  .again button.link {
    display: inline-flex;
    align-items: center;
    gap: 5px;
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
    padding-block: var(--sp-1);
  }
  .rows li + li {
    border-top: 1px solid var(--hairline);
  }
  .what {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .name {
    font-weight: 500;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .hash {
    margin-inline-end: 6px;
    color: var(--text-faint);
    font-weight: 400;
  }
  .cap {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }
  /* A row's state: words only when it is not simply live, when it last
     heard from Discord, then the dot, all at the trailing edge and all
     quiet. No pill. */
  .st {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: var(--sp-2);
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .st .words {
    color: var(--text);
  }
  .st.waiting .words,
  .st.problem .words {
    color: var(--warn-text);
  }
  .st .dot {
    color: var(--text-faint);
  }
  .st.live .dot,
  .st.bridged .dot {
    color: var(--presence-on, var(--ok));
  }
  .st.catching .dot {
    color: var(--accent-hover);
  }
  .st.waiting .dot,
  .st.problem .dot {
    color: var(--warn);
  }
  .st.offline .dot,
  .st.ended .dot {
    background: transparent;
    box-shadow: inset 0 0 0 1.5px currentColor;
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
  /* Ending: one confirm in place of the row that asked for it. */
  .ending {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3) 0;
    border-top: 1px solid var(--hairline);
  }
  .ending .say {
    margin: 0;
    font-size: var(--fs-compact);
    line-height: 1.5;
    color: var(--text-muted);
  }
  button.link.danger {
    color: var(--danger, #e5484d);
  }
  /* The re-check line: what it does, which channel, how far back. */
  .recheck {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-2) 0 var(--sp-3);
    border-bottom: 1px solid var(--hairline);
  }
  .recheck .say {
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .choose {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    gap: var(--sp-2);
  }
  .go {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
  }
  /* A setting under the list: its name (and a caption) at the leading edge,
     its value or its one action as words at the trailing one. */
  .setting {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-4);
    min-height: 48px;
    padding-block: var(--sp-3);
    /* The page body is a flex column: a row that shrank let a two-line
       caption run into the next row on a phone. */
    flex: none;
    border-top: 1px solid var(--hairline);
  }
  .rows + .setting {
    margin-top: var(--sp-4);
  }
  .s-text {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
  }
  .s-title {
    font-size: var(--fs-ui);
    font-weight: 500;
  }
  /* The header's own state, beside the server's name: a dot and words. */
  .state {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    white-space: nowrap;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .dot {
    flex: none;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: currentColor;
  }
  .state.live .dot,
  .state.bridged .dot {
    color: var(--presence-on, var(--ok));
  }
  .state.live,
  .state.bridged {
    color: var(--text);
  }
  .state.waiting,
  .state.problem {
    color: var(--warn-text);
  }
  .state.offline .dot {
    background: transparent;
    box-shadow: inset 0 0 0 1.5px currentColor;
  }
  :global(:root[data-phone]) .choose {
    grid-template-columns: minmax(0, 1fr);
  }
  .state-act {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    flex: none;
  }
</style>
