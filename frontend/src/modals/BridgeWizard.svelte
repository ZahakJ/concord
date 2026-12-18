<script>
  // Connect Discord (docs/DISCORD-BRIDGE.md 9.2, as built in S8). Four short
  // steps for the owner: make a bot, add it to the server, choose channels,
  // tell people and start. The mirror runs on this computer as a child of the
  // app, which is handed the token and keeps it; or on another machine, set
  // up with two commands and one pasted line. Nothing here assumes a
  // particular bot or server.
  import Icon from "../Icon.svelte";
  import Select from "../Select.svelte";
  import { S, flash, refreshBridge, memberByFpr } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";

  let { guild, onDone } = $props();

  const PORTAL = "https://discord.com/developers/applications";
  const STEPS = ["Bot", "Server", "Channels", "Start"];

  let where = $state("here"); // "here" | "there"
  let step = $state("intro"); // intro | bot | server | channels | tell | remote
  const stepIndex = $derived({ bot: 0, remote: 0, server: 1, channels: 2, tell: 3 }[step] ?? -1);

  // ---- the bot and its token (this computer)
  let token = $state("");
  let checking = $state(false);
  let probe = $state(null); // { name, appId, content, servers, invite }
  let last4 = $state("");
  let tokenErr = $state("");
  let hostErr = $state("");
  let timer;

  const WORDS = {
    "token-shape": "That doesn't look like a bot token. It's the long text shown after Reset Token, in three parts joined by dots.",
    "token-app-id": "That's the application ID. The token is on the Bot page, under Reset Token.",
    "token-secret": "That's the client secret. The token is on the Bot page, under Reset Token.",
    "token-user": "That's a personal account's token. Discord only allows this with a bot: follow steps 1 and 2 to make one.",
    "token-invalid": "Discord doesn't accept this token. It may have been reset since you copied it: reset it again and paste the new one.",
    network: "Can't reach Discord from this computer. Check the connection and try again.",
    "not-in-server": "The bot isn't in that server any more. Add it again.",
    join: "The bridge couldn't join the guild. Keep Concord open and try again.",
    "no-token": "Paste the bot's token first.",
    unexpected: "Something unexpected went wrong talking to Discord. Try again.",
  };
  const words = (code) => WORDS[code] || WORDS.unexpected;

  async function begin() {
    hostErr = "";
    if (where === "there") {
      step = "remote";
      loadInvite();
      return;
    }
    step = "bot";
    try {
      const v = await api.discordHostBegin(guild.id);
      if (v?.hasToken && !probe) {
        // A token was kept earlier: carry on from the server.
        last4 = v.last4 || "";
        const r = await api.discordHostServers(guild.id);
        if (r?.ok) {
          probe = r.probe;
          step = "server";
        }
      }
    } catch (e) {
      hostErr = humanError(e);
    }
  }

  function onToken() {
    clearTimeout(timer);
    tokenErr = "";
    probe = null;
    if (!token.trim()) return;
    timer = setTimeout(check, 350);
  }

  async function check() {
    const t = token.trim();
    if (!t) return;
    checking = true;
    tokenErr = "";
    try {
      const r = await api.discordHostCheck(guild.id, t);
      if (r?.ok) {
        probe = r.probe;
        last4 = r.last4 || "";
        // The token is with the bridge now; the page keeps no copy.
        token = "";
      } else {
        tokenErr = words(r?.error);
      }
    } catch (e) {
      tokenErr = humanError(e);
    } finally {
      checking = false;
    }
  }

  async function recheckIntent() {
    try {
      const r = await api.discordHostServers(guild.id);
      if (r?.ok) probe = r.probe;
      else tokenErr = words(r?.error);
    } catch (e) {
      tokenErr = humanError(e);
    }
  }

  // ---- the server
  let space = $state(null); // { id, name, icon }
  $effect(() => {
    if (step !== "server" || where !== "here") return;
    const servers = probe?.servers || [];
    if (!space && servers.length === 1) space = servers[0];
    // Watch for the bot to join the server the owner adds it to.
    const t = setInterval(async () => {
      try {
        const r = await api.discordHostServers(guild.id);
        if (r?.ok) probe = r.probe;
      } catch {
        /* the next tick asks again */
      }
    }, 3000);
    return () => clearInterval(t);
  });
  // No server icons: drawing one would have this page fetch from Discord,
  // and the account's process never talks to Discord (1.1).

  // ---- the channels
  let rooms = $state(null); // [{ id, name, kind, private, tags }]
  let cursors = $state([]);
  let picked = $state({});
  let earlier = $state(true);
  let auto = $state("ask");
  let roomsErr = $state("");
  const archived = (r) => cursors.find((c) => c.remote === r.id && c.channel && !c.noIds);
  const carried = $derived((rooms || []).filter((r) => r.kind));
  const chosen = $derived(carried.filter((r) => picked[r.id]));
  const anyNew = $derived(chosen.some((r) => !archived(r)));

  async function loadRooms(list) {
    roomsErr = "";
    rooms = null;
    try {
      cursors = (await api.archiveCursors(guild.id).catch(() => [])) || [];
      if (!list) {
        const r = await api.discordHostRooms(guild.id, space.id);
        if (!r?.ok) {
          roomsErr = words(r?.error);
          return;
        }
        list = r.rooms || [];
      }
      const hasArchive = cursors.some((c) => c.channel && !c.noIds);
      const p = {};
      for (const r of list) {
        if (!r.kind) continue;
        const a = cursors.find((c) => c.remote === r.id && c.channel && !c.noIds);
        p[r.id] = a ? true : !hasArchive && !r.private;
      }
      picked = p;
      rooms = list;
    } catch (e) {
      roomsErr = humanError(e);
    }
  }

  function toChannels() {
    step = "channels";
    if (where === "here") loadRooms();
  }

  // ---- telling people, and starting
  let told = $state(false);
  let starting = $state(false);
  let startErr = $state("");
  const me = $derived(S.displayName || S.identity?.displayName || "the owner");
  const notice = $derived(
    `This server is mirrored to Concord, an end-to-end encrypted chat app, where the same channels continue. ` +
      `Messages posted in mirrored channels are copied there for the members of our Concord guild. ` +
      `Deleting a message here deletes the copy. If you don't want your messages mirrored, tell ${me}.`,
  );
  async function copy(text, what) {
    try {
      await navigator.clipboard.writeText(text);
      flash(`${what} copied`, "success");
    } catch {
      flash("Couldn't copy", "error");
    }
  }

  function input() {
    return {
      space: space.id,
      spaceName: space.name,
      auto,
      rooms: chosen.map((r) => {
        const a = archived(r);
        return a
          ? { remote: r.id, channel: a.channel, from: a.last }
          : { remote: r.id, name: r.name, kind: r.kind, tags: r.tags || [], all: earlier };
      }),
    };
  }

  async function start() {
    starting = true;
    startErr = "";
    try {
      const r =
        where === "here"
          ? await api.discordHostConnect(guild.id, input())
          : await api.discordConnectRemote(guild.id, line.trim(), input());
      if (!r?.ok) {
        startErr = words(r?.error);
        return;
      }
      await refreshBridge(guild.id);
      onDone?.(where);
    } catch (e) {
      startErr = humanError(e);
    } finally {
      starting = false;
    }
  }

  // ---- another machine
  let invite = $state("");
  let line = $state("");
  let lineErr = $state("");
  let remoteBridge = $state(null); // { fpr, name } from the pasted line
  const shortFpr = (f) => (f || "").split(" ").slice(0, 2).join(" ");
  const home = "CONCORD_HOME=~/concord-bridge";
  const setupCmd = $derived(`${home} concord --bridge setup ${invite || "…"}`);
  const runCmd = `${home} concord --bridge`;
  async function loadInvite() {
    try {
      invite = await api.inviteCode(guild.id);
    } catch (e) {
      hostErr = humanError(e);
    }
  }
  async function readLine() {
    lineErr = "";
    try {
      const c = await api.discordConnectLine(guild.id, line.trim());
      // Who the line names: shown on the Start step, so the owner sees
      // which member becomes the bridge before signing (review 38 N1).
      remoteBridge = { fpr: c.bridge, name: memberByFpr(c.bridge)?.name || c.bot || "" };
      space = { id: c.space, name: c.spaceName };
      probe = { name: c.bot, servers: [space] };
      step = "channels";
      loadRooms(c.rooms || []);
    } catch (e) {
      lineErr = humanError(e);
    }
  }
</script>

{#if S.isMobile}
  <div class="phone">
    <span class="mark" aria-hidden="true"><Icon name="screen" size={22} /></span>
    <h2>This needs a computer</h2>
    <p>The mirror runs on a computer that stays on. Open Concord there and choose <b>Discord</b> in this guild's settings. You can watch and pause it from here afterwards.</p>
  </div>
{:else}
  {#if stepIndex >= 0}
    <ol class="steps" aria-label="Steps">
      {#each STEPS as s, i (s)}
        <li class:done={i < stepIndex} class:now={i === stepIndex}>
          <span class="n">{#if i < stepIndex}<Icon name="check" size={12} />{:else}{i + 1}{/if}</span>{s}
        </li>
      {/each}
    </ol>
  {/if}

  {#if step === "intro"}
    <div class="hero">
      <span class="glyph" aria-hidden="true">
        <svg viewBox="0 0 24 24" width="30" height="30"><path fill="currentColor" d="M20.317 4.37a19.79 19.79 0 0 0-4.885-1.515.074.074 0 0 0-.079.037c-.21.375-.444.865-.608 1.25a18.27 18.27 0 0 0-5.487 0 12.64 12.64 0 0 0-.617-1.25.077.077 0 0 0-.079-.037A19.74 19.74 0 0 0 3.677 4.37a.07.07 0 0 0-.032.028C.533 9.046-.32 13.58.099 18.058a.082.082 0 0 0 .031.056 19.9 19.9 0 0 0 5.993 3.03.078.078 0 0 0 .084-.028c.462-.63.874-1.295 1.226-1.994a.076.076 0 0 0-.041-.106 13.1 13.1 0 0 1-1.872-.892.077.077 0 0 1-.008-.128c.126-.094.252-.192.372-.291a.074.074 0 0 1 .078-.01c3.928 1.793 8.18 1.793 12.062 0a.074.074 0 0 1 .078.009c.12.1.246.198.373.292a.077.077 0 0 1-.006.128 12.3 12.3 0 0 1-1.873.891.077.077 0 0 0-.041.107c.36.698.772 1.363 1.225 1.993a.076.076 0 0 0 .084.029 19.84 19.84 0 0 0 6.002-3.03.077.077 0 0 0 .032-.055c.5-5.177-.838-9.674-3.549-13.66a.061.061 0 0 0-.031-.029ZM8.02 15.331c-1.183 0-2.157-1.086-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.095 2.157 2.42 0 1.332-.956 2.418-2.157 2.418Zm7.975 0c-1.183 0-2.157-1.086-2.157-2.419 0-1.333.955-2.419 2.157-2.419 1.21 0 2.176 1.095 2.157 2.42 0 1.332-.946 2.418-2.157 2.418Z" /></svg>
      </span>
      <h2>Mirror your Discord server</h2>
      <p class="lede">New messages, edits and files on Discord appear here moments later, under the names people use there.</p>
      <ul class="points">
        <li><Icon name="eye" size={14} />Your server is only read. Nothing is posted there.</li>
        <li><Icon name="lock" size={14} />Nobody in your guild connects to Discord. One computer of yours does the copying.</li>
        <li><Icon name="pause" size={14} />Pause or stop any time. What was copied stays.</li>
      </ul>
    </div>
    <div class="where" role="radiogroup" aria-label="Where it runs">
      <button class="opt" class:on={where === "here"} role="radio" aria-checked={where === "here"} onclick={() => (where = "here")}>
        <Icon name="screen" size={18} />
        <span><b>This computer</b><small>Live while Concord is open here</small></span>
      </button>
      <button class="opt" class:on={where === "there"} role="radio" aria-checked={where === "there"} onclick={() => (where = "there")}>
        <Icon name="drive" size={18} />
        <span><b>A machine that stays on</b><small>A home server or a rented one</small></span>
      </button>
    </div>
    <div class="actions"><button class="primary big" onclick={begin}>Get started</button></div>

  {:else if step === "bot"}
    <h2>Make a bot</h2>
    <ol class="cards">
      <!-- One mark for all three: a bullet until the token proves the step
           done, then a check (walkthrough 014). -->
      <li class:ok={!!probe}>
        <span class="num" aria-hidden="true">{#if probe}<Icon name="check" size={13} />{/if}</span>
        <div class="body">
          <b>Create an application</b>
          <span>Choose <i>New Application</i> and give it any name, such as <i>Concord Bridge</i>.</span>
        </div>
        <a class="btn" href={PORTAL} target="_blank" rel="noreferrer">Open Discord <Icon name="forward" size={12} /></a>
      </li>
      <li class:warn={probe && !probe.content} class:ok={!!probe?.content}>
        <span class="num" aria-hidden="true">{#if probe?.content}<Icon name="check" size={13} />{/if}</span>
        <div class="body">
          <b>Turn on Message Content Intent</b>
          <span>On the application's <i>Bot</i> page, switch it on and save. Without it, messages arrive empty.</span>
        </div>
        <!-- Offered before the token: until Discord says which application,
             the portal's list, where the application opens on its Bot page. -->
        <a class="btn" href={probe?.appId ? `${PORTAL}/${probe.appId}/bot` : PORTAL} target="_blank" rel="noreferrer">Open Bot page <Icon name="forward" size={12} /></a>
      </li>
      <li class:ok={!!probe}>
        <span class="num" aria-hidden="true">{#if probe}<Icon name="check" size={13} />{/if}</span>
        <div class="body">
          <b>Paste the token</b>
          <span>On the same page choose <i>Reset Token</i>, then copy it.</span>
          {#if !probe}
            <input
              class="token masked"
              type="text"
              autocomplete="off"
              autocapitalize="off"
              data-1p-ignore
              data-lpignore="true"
              spellcheck="false"
              placeholder="Bot token"
              aria-label="Bot token"
              bind:value={token}
              oninput={onToken}
              disabled={checking}
            />
          {/if}
        </div>
      </li>
    </ol>
    {#if checking}
      <p class="say"><span class="spin" aria-hidden="true"></span>Checking with Discord…</p>
    {:else if tokenErr}
      <p class="say bad" role="alert">{tokenErr}</p>
    {:else if probe && !probe.content}
      <p class="say warn">
        Connected as <b>{probe.name}</b>, but Message Content Intent is off.
        <button class="link" onclick={recheckIntent}>I've turned it on</button>
      </p>
    {:else if probe}
      <p class="say good"><Icon name="check" size={14} />Connected as <b>{probe.name}</b> <span class="muted">· token ending {last4.replace("…", "")}</span></p>
    {:else}
      <p class="say muted"><Icon name="lock" size={13} />The token stays on this computer, encrypted. Treat it like a password.</p>
    {/if}
    {#if hostErr}<p class="say bad" role="alert">{hostErr}</p>{/if}
    <div class="actions">
      <button class="ghost" onclick={() => (step = "intro")}>Back</button>
      <button class="primary" disabled={!probe?.content} onclick={() => (step = "server")}>Continue</button>
    </div>

  {:else if step === "server"}
    <h2>Add it to your server</h2>
    <p class="lede">Discord asks which server. Choose yours and approve. The bot can only see channels and read their history.</p>
    <!-- The way in until the bot is in a server; once one is there to pick,
         Continue is the next thing and this steps back to a quiet link. -->
    {#if !probe?.servers?.length}
      <a class="btn primary wide" href={probe?.invite} target="_blank" rel="noreferrer">Add to Discord <Icon name="forward" size={13} /></a>
    {/if}
    {#if probe?.servers?.length}
      <ul class="servers" role="radiogroup" aria-label="Server">
        {#each probe.servers as s (s.id)}
          <li>
            <button class="server" class:on={space?.id === s.id} role="radio" aria-checked={space?.id === s.id} onclick={() => (space = s)}>
              <span class="initial">{s.name.slice(0, 1)}</span>
              <b>{s.name}</b>
              {#if space?.id === s.id}<Icon name="check" size={15} />{/if}
            </button>
          </li>
        {/each}
      </ul>
      <p class="say muted">Not listed? <a class="quiet-a" href={probe?.invite} target="_blank" rel="noreferrer">Add it to another server <Icon name="forward" size={12} /></a></p>
    {:else}
      <p class="say"><span class="spin" aria-hidden="true"></span>Waiting for the bot to join…</p>
    {/if}
    <div class="actions">
      <button class="ghost" onclick={() => (step = "bot")}>Back</button>
      <button class="primary" disabled={!space} onclick={toChannels}>Continue</button>
    </div>

  {:else if step === "remote"}
    <h2>Set it up on that machine</h2>
    <ol class="cards">
      <li>
        <span class="num" aria-hidden="true"></span>
        <div class="body">
          <b>Make a bot</b>
          <span>Create an application, turn on <i>Message Content Intent</i> on its Bot page, add it to your server, and copy its token.</span>
        </div>
        <a class="btn" href={PORTAL} target="_blank" rel="noreferrer">Open Discord <Icon name="forward" size={12} /></a>
      </li>
      <li>
        <span class="num" aria-hidden="true"></span>
        <div class="body">
          <b>Run this there</b>
          <span>It asks for a passphrase and the token, and joins this guild.</span>
          <div class="cmd"><code>{setupCmd}</code><button class="icon" aria-label="Copy" onclick={() => copy(setupCmd, "Command")}><Icon name="copy" size={14} /></button></div>
        </div>
      </li>
      <li>
        <span class="num" aria-hidden="true"></span>
        <div class="body">
          <b>Paste the line it prints</b>
          <input class="token" spellcheck="false" placeholder="concord-bridge:…" aria-label="The line the bridge printed" bind:value={line} />
        </div>
      </li>
    </ol>
    {#if lineErr}<p class="say bad" role="alert">{lineErr}</p>{/if}
    {#if hostErr}<p class="say bad" role="alert">{hostErr}</p>{/if}
    <div class="actions">
      <button class="ghost" onclick={() => (step = "intro")}>Back</button>
      <button class="primary" disabled={!line.trim()} onclick={readLine}>Continue</button>
    </div>

  {:else if step === "channels"}
    <h2>Choose channels</h2>
    {#if roomsErr}
      <p class="say bad" role="alert">{roomsErr}</p>
    {:else if !rooms}
      <p class="say"><span class="spin" aria-hidden="true"></span>Reading {space?.name}…</p>
    {:else}
      <div class="chans">
        {#each carried as r (r.id)}
          {@const a = archived(r)}
          <label class="chan">
            <input type="checkbox" bind:checked={picked[r.id]} />
            <span class="ctext">
              <span class="cname"><Icon name={r.kind === "forum" ? "forum" : r.kind === "announcement" ? "megaphone" : "hash"} size={14} />{r.name}{#if r.private}<span class="lock" aria-hidden="true"><Icon name="lock" size={12} /></span>{/if}</span>
              <!-- What the two marks mean, said on the row in plain words:
                   they were pills ("Continues the archive", "Private on
                   Discord") that named a state and explained nothing. -->
              {#if a || r.private}
                <span class="ccap">
                  {#if a}Its imported history is already here; the mirror picks up after it.{/if}
                  {#if r.private}Private on Discord: only some roles see it there, so here only you will until you open it up.{/if}
                </span>
              {/if}
            </span>
          </label>
        {/each}
      </div>
      <div class="opts">
        {#if anyNew}
          <label class="row"><span>Copy earlier messages too</span><input type="checkbox" class="switch" bind:checked={earlier} /></label>
        {/if}
        <div class="row">
          <span>Channels made on Discord later</span>
          <Select
            plain
            label="Channels made on Discord later"
            value={auto}
            onPick={(v) => (auto = v)}
            options={[
              { value: "ask", label: "Ask me", sub: "They wait on the Discord page until you answer." },
              { value: "public", label: "Mirror public ones", sub: "Public channels are mirrored as they appear." },
              { value: "never", label: "Ignore", sub: "Nothing made later is mirrored." },
            ]}
          />
        </div>
      </div>
    {/if}
    <div class="actions">
      <button class="ghost" onclick={() => (step = where === "here" ? "server" : "remote")}>Back</button>
      <button class="primary" disabled={!chosen.length} onclick={() => (step = "tell")}>
        Mirror {chosen.length} channel{chosen.length === 1 ? "" : "s"}
      </button>
    </div>

  {:else if step === "tell"}
    <h2>Tell people on Discord</h2>
    <p class="lede">Post this in <b>{space?.name}</b> and pin it, so people know their messages are copied. Change the wording if you like.</p>
    <blockquote class="notice">{notice}</blockquote>
    {#if where === "there" && remoteBridge}
      <div class="becomes">
        <span class="initial bot" aria-hidden="true">{(remoteBridge.name || "?").slice(0, 1)}</span>
        <span class="bwho"><b>{remoteBridge.name || "Unnamed bot"}</b> becomes this guild's bridge</span>
        <code class="fpr" title={remoteBridge.fpr}>{shortFpr(remoteBridge.fpr)}</code>
      </div>
    {/if}
    <div class="tellrow">
      <button onclick={() => copy(notice, "Notice")}><Icon name="copy" size={14} />Copy</button>
      <label class="check"><input type="checkbox" bind:checked={told} />I've told my members</label>
    </div>
    <p class="say muted">Everyone in this guild sees a note that it now mirrors {space?.name}. Nothing written here goes to Discord.</p>
    {#if startErr}<p class="say bad" role="alert">{startErr}</p>{/if}
    <div class="actions">
      <button class="ghost" disabled={starting} onclick={() => (step = "channels")}>Back</button>
      <button class="primary big" disabled={!told || starting} onclick={start}>
        {#if starting}<span class="spin" aria-hidden="true"></span>Adding the bridge…{:else}Start the mirror{/if}
      </button>
    </div>
    {#if where === "there"}
      <p class="say muted">Then keep it running there: <code>{runCmd}</code></p>
    {/if}
  {/if}
{/if}

<style>
  h2 {
    font-size: 20px;
    font-weight: 700;
    letter-spacing: -0.01em;
    margin: 0 0 var(--sp-2);
  }
  .lede {
    color: var(--text-muted);
    margin: 0 0 var(--sp-4);
    line-height: 1.5;
  }
  .muted {
    color: var(--text-muted);
  }
  .steps {
    display: flex;
    gap: var(--sp-4);
    list-style: none;
    padding: 0;
    margin: 0 0 var(--sp-5, 24px);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .steps li {
    display: flex;
    align-items: center;
    gap: 7px;
  }
  /* The steps as type: a numeral in the step's ink, no discs (house
     taste: calm, typographic, container-light; walkthrough 012). The step
     you are on is the accent and an underline; a done one, a check. */
  .steps .n {
    display: inline-grid;
    place-items: center;
    min-width: 10px;
    font-weight: 600;
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
    color: var(--text-faint);
  }
  .steps li.now {
    color: var(--text);
    font-weight: 600;
    text-decoration: underline;
    text-decoration-color: var(--accent);
    text-decoration-thickness: 2px;
    text-underline-offset: 6px;
  }
  .steps li.now .n {
    color: var(--accent-hover);
  }
  .steps li.done .n {
    color: var(--ok);
  }
  .hero {
    text-align: center;
    padding: var(--sp-3) 0 var(--sp-2);
  }
  .hero .lede {
    max-width: 440px;
    margin-inline: auto;
  }
  .glyph {
    display: inline-grid;
    place-items: center;
    width: 64px;
    height: 64px;
    border-radius: 20px;
    color: #fff;
    background: linear-gradient(145deg, #7c86ff, #5865f2);
    box-shadow: 0 10px 30px -10px #5865f2;
    margin-bottom: var(--sp-3);
  }
  .points {
    list-style: none;
    padding: 0;
    margin: 0 auto var(--sp-4);
    display: grid;
    gap: 10px;
    max-width: 440px;
    text-align: left;
  }
  .points li {
    display: flex;
    gap: 10px;
    align-items: baseline;
    line-height: 1.45;
  }
  .points :global(svg) {
    flex: none;
    color: var(--accent);
    transform: translateY(2px);
  }
  .where {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: var(--sp-2);
  }
  /* A choice of two as two lines of type, not two bordered cards: the one
     chosen wears the accent's ink and a hairline beneath it. */
  .opt {
    display: flex;
    gap: var(--sp-3);
    align-items: center;
    text-align: left;
    padding: 10px 4px;
    border: 0;
    border-bottom: 1px solid var(--hairline);
    border-radius: 0;
    background: transparent;
    color: var(--text-muted);
  }
  .opt span {
    display: grid;
    gap: 2px;
  }
  .opt small {
    color: var(--text-muted);
    font-size: var(--fs-small);
  }
  .opt.on {
    border-bottom: 2px solid var(--accent);
    color: var(--text);
  }
  .opt.on :global(svg) {
    color: var(--accent-hover);
  }
  .cards {
    list-style: none;
    padding: 0;
    margin: 0 0 var(--sp-3);
    display: grid;
    gap: 2px;
  }
  .cards li {
    display: flex;
    gap: 14px;
    align-items: flex-start;
    padding: 14px 0;
    border-bottom: 1px solid var(--border);
  }
  .cards li:last-child {
    border-bottom: none;
  }
  .quiet-a {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    color: var(--accent-hover);
    font-weight: 600;
    text-decoration: none;
  }
  .quiet-a:hover {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  /* A ring, not a second number: the steps above already count (walkthrough
     013, "1 Bot" over a card numbered 1). Done, it holds a check. */
  .num {
    flex: none;
    display: grid;
    place-items: center;
    width: 16px;
    height: 16px;
    margin: 3px 5px 0;
    border-radius: 50%;
    color: var(--accent);
    box-shadow: inset 0 0 0 1.5px color-mix(in srgb, var(--accent) 55%, transparent);
  }
  /* Not done yet: a plain bullet, which reads as a list item rather than an
     empty checkbox to tick (walkthrough 014). */
  .num:empty {
    box-shadow: none;
  }
  .num:empty::before {
    content: "";
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--text-faint);
  }
  .cards li.ok .num {
    color: var(--ok);
    box-shadow: none;
  }
  .cards li.warn .num {
    color: var(--warn-text);
    background: color-mix(in srgb, var(--warn) 18%, transparent);
  }
  .body {
    flex: 1;
    display: grid;
    gap: 3px;
    min-width: 0;
  }
  .body > span {
    color: var(--text-muted);
    line-height: 1.45;
  }
  .btn {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 7px 12px;
    border-radius: var(--radius-sm, 8px);
    border: 1px solid var(--border);
    color: var(--text);
    text-decoration: none;
    font-weight: 600;
    font-size: var(--fs-ui);
    white-space: nowrap;
  }
  .btn:hover {
    background: color-mix(in srgb, var(--text-muted) 10%, transparent);
  }
  .btn.primary {
    background: #5865f2;
    border-color: #5865f2;
    color: #fff;
  }
  .btn.primary:hover {
    background: #4752c4;
  }
  .btn.wide {
    justify-content: center;
    width: 100%;
    padding: 11px;
    margin-bottom: var(--sp-3);
  }
  /* The token is masked by the font, not by type="password": a password
     field makes the browser offer to save it (review 38 N2). */
  .masked {
    -webkit-text-security: disc;
    text-security: disc;
  }
  .becomes {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 10px 12px;
    margin-bottom: var(--sp-3);
    border-radius: var(--radius-sm, 8px);
    border: 1px solid var(--border);
  }
  .becomes .bwho {
    flex: 1;
  }
  .becomes .initial {
    width: 28px;
    height: 28px;
    border-radius: 9px;
  }
  .fpr {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .token {
    margin-top: var(--sp-2);
    width: 100%;
    font-family: var(--font-mono, monospace);
  }
  .say {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: var(--sp-2) 0 0;
    line-height: 1.45;
  }
  .say.bad {
    color: var(--danger, #e5484d);
  }
  .say.good {
    color: var(--ok);
  }
  .say.good b,
  .say.warn b {
    color: var(--text);
  }
  .say.warn {
    color: var(--warn-text);
  }
  .say code {
    font-size: var(--fs-small);
  }
  button.link {
    background: none;
    border: none;
    padding: 0;
    color: var(--accent);
    font-weight: 600;
    cursor: pointer;
  }
  .spin {
    width: 13px;
    height: 13px;
    border-radius: 50%;
    border: 2px solid color-mix(in srgb, currentColor 25%, transparent);
    border-top-color: currentColor;
    animation: spin 0.8s linear infinite;
    flex: none;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  .servers {
    list-style: none;
    padding: 0;
    margin: 0;
    display: grid;
    gap: 6px;
  }
  .server {
    width: 100%;
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-2) var(--sp-1);
    border: 0;
    border-bottom: 1px solid var(--hairline);
    border-radius: 0;
    background: transparent;
    text-align: left;
  }
  .server b {
    flex: 1;
  }
  .server.on {
    color: var(--text);
  }
  .server.on :global(svg) {
    color: var(--accent);
  }
  .initial {
    width: 32px;
    height: 32px;
    border-radius: 10px;
    flex: none;
  }
  .initial {
    display: grid;
    place-items: center;
    font-weight: 700;
    color: #fff;
    background: #5865f2;
  }
  .chans {
    max-height: 300px;
    overflow: auto;
    border-block: 1px solid var(--border);
  }
  .chan {
    display: flex;
    align-items: center;
    gap: 10px;
    min-height: 38px;
    padding: 6px 4px;
    cursor: pointer;
  }
  /* A row with a caption keeps its box on the name's line. */
  .chan:has(.ccap) {
    align-items: flex-start;
  }
  .chan:has(.ccap) input {
    margin-top: 3px;
  }
  .ctext {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .ccap {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .lock {
    display: inline-grid;
    color: var(--text-faint);
  }
  .chan + .chan {
    border-top: 1px solid color-mix(in srgb, var(--border) 60%, transparent);
  }
  .cname {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex: 1;
    font-weight: 600;
    min-width: 0;
  }
  .cname :global(svg) {
    color: var(--text-muted);
  }
  .opts {
    display: grid;
    margin-top: var(--sp-2);
  }
  .row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    min-height: 42px;
  }
  .notice {
    margin: 0 0 var(--sp-3);
    padding: 14px 16px;
    border-left: 3px solid #5865f2;
    border-radius: 0 var(--radius-sm, 8px) var(--radius-sm, 8px) 0;
    background: color-mix(in srgb, #5865f2 7%, transparent);
    line-height: 1.55;
  }
  .tellrow {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .tellrow button,
  .actions button {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .check {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-2);
    font-weight: 600;
  }
  .cmd {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-top: var(--sp-2);
    padding: var(--sp-2) var(--sp-2) var(--sp-2) var(--sp-3);
    border-radius: var(--radius-sm, 8px);
    background: color-mix(in srgb, var(--text-muted) 10%, transparent);
  }
  .cmd code {
    flex: 1;
    overflow-wrap: anywhere;
    font-size: var(--fs-small);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-4);
  }
  .actions .ghost {
    margin-right: auto;
  }
  button.big {
    padding-inline: 22px;
  }
  .phone {
    text-align: center;
    padding: var(--sp-4) var(--sp-2);
  }
  .phone .mark {
    display: inline-grid;
    place-items: center;
    width: 52px;
    height: 52px;
    border-radius: var(--radius-lg);
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    margin-bottom: var(--sp-3);
  }
  .phone p {
    color: var(--text-muted);
    line-height: 1.5;
  }
</style>
