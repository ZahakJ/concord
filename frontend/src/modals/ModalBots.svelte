<script>
  // Bots (docs/BOT-ACCESS.md §5): which channels each bot of this guild
  // reads. A view over BotAccess; every answer on it (who is a bot, what it
  // reads, what is suggested, who is on an older version) is the core's. The
  // page only edits a draft of the record (lib/botaccess.js), shows what
  // saving it changes, and asks the core to sign it.
  //
  // Opt-in: until the owner signs a rule that denies bots, a bot reads every
  // channel that does not keep it out, as it always has.
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import Switch from "../Switch.svelte";
  import Segmented from "../Segmented.svelte";
  import { ListRow, SectionHeader, ListSkeleton, LoadError } from "../lib/kit/index.js";
  import { S, flash, activeGuild } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { plural } from "../lib/plural.js";
  import { draftOf, grants, setChannel, setAll, toWire, changes } from "../lib/botaccess.js";

  let { onClose } = $props();
  const gid = S.activeGuildId;

  let view = $state(null);
  let loadErr = $state("");
  let draft = $state(null);
  let open = $state(""); // the bot whose channels are shown
  let reviewing = $state(false);
  let override = $state(false);
  let busy = $state(false);
  let invite = $state("");

  async function load() {
    try {
      view = await api.botAccess(gid);
      draft = draftOf(view.record, view.suggested);
      if (!view.record) draft.deny = false;
      loadErr = "";
    } catch (err) {
      loadErr = humanError(err);
    }
  }
  load();

  const nameOf = (f) => view?.bots.find((b) => b.fingerprint === f)?.name || f.slice(0, 9);
  const chanName = (id) => view?.channels.find((c) => c.id === id)?.name || "a deleted channel";
  const canEdit = $derived(!!view?.canEdit);
  const isOwner = $derived(!!activeGuild()?.isOwner);
  const wire = $derived(draft ? toWire(draft) : null);
  const was = $derived(view?.record ? JSON.stringify(view.record) : JSON.stringify({ deny: false }));
  const changed = $derived(!!wire && JSON.stringify(wire) !== was && !(wire.deny === false && !view?.record));
  const said = $derived(view && draft ? changes(view.record, draft, nameOf, chanName) : []);
  const bot = $derived(view?.bots.find((b) => b.fingerprint === open) || null);
  const textChannels = $derived((view?.channels || []).filter((c) => c.type !== "voice"));
  const voiceChannels = $derived((view?.channels || []).filter((c) => c.type === "voice"));

  // What a bot reads under the draft, in words: what its row says while the
  // owner edits, before anything is signed.
  function reads(b) {
    if (!b.marked) return "Says it is a bot; not marked yet";
    if (!draft?.deny) return "Every channel that does not keep bots out";
    const line = draft.bots.find((x) => x.bot === b.fingerprint);
    if (!line || (!line.all && !line.ch.length)) return "Nothing";
    if (line.all) return "Every channel, including ones made later";
    return plural(line.ch.length, "channel");
  }

  function setDeny(on) {
    if (!canEdit) return;
    if (on && !draft.deny && !view.record) draft = { ...draftOf(null, view.suggested), deny: true };
    else draft.deny = on;
  }

  async function save() {
    busy = true;
    try {
      await api.setBotAccess(gid, wire, view.version, override);
      flash(wire.deny ? "Bots now read only the channels you chose" : "Bots read every open channel again", "success");
      reviewing = false;
      override = false;
      await load();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  async function approve(f) {
    busy = true;
    try {
      await api.markBot(gid, f, true);
      flash("Marked as a bot. It can join now, and reads only what you choose.", "success");
      await load();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  async function makeInvite() {
    try {
      invite = await api.botInviteCode(gid);
    } catch (err) {
      flash(err);
    }
  }
  async function copyInvite() {
    try {
      await navigator.clipboard.writeText(invite);
      flash("Copied the bot invite", "success");
    } catch {
      flash("Couldn't copy the invite", "error");
    }
  }
</script>

{#snippet chanRow(c)}
  {@const on = grants(draft, open, c.id)}
  {@const line = draft.bots.find((x) => x.bot === open)}
  {@const g = line?.ch.find((x) => x.id === c.id)}
  {@const fresh = on && !(view.record?.bots || []).find((x) => x.bot === open)?.ch?.some((x) => x.id === c.id)}
  <div class="ch-row">
    <button
      class="ch-tog"
      role="switch"
      aria-checked={on}
      aria-label={`${bot?.name || "The bot"} reads #${c.name}`}
      disabled={!canEdit || !draft.deny || line?.all}
      onclick={() => (draft = setChannel(draft, open, c.id, !on))}
    >
      <Icon name={c.type === "voice" ? "speaker" : "hash"} size={16} />
      <span class="ch-name">{c.name}</span>
      {#if c.restricted}<span class="ch-note" title="This channel's own rule decides too">Own rule</span>{/if}
      <Switch {on} />
    </button>
    {#if fresh && canEdit}
      <div class="ch-from">
        <Segmented
          size="sm"
          label={`What ${bot?.name || "the bot"} reads in #${c.name}`}
          value={g?.from === 0 ? "all" : "now"}
          options={[
            { value: "now", label: "From now on" },
            { value: "all", label: "Including earlier messages" },
          ]}
          onChange={(v) => (draft = setChannel(draft, open, c.id, true, v === "all"))}
        />
      </div>
    {/if}
  </div>
{/snippet}

<RailShell title={bot ? bot.name : "Bots"} {onClose} onBack={bot ? () => (open = "") : undefined}>
  {#if !view && !loadErr}
    <ListSkeleton rows={3} label="Loading bots" />
  {:else if loadErr}
    <LoadError what="the guild's bots" reason={loadErr} onRetry={load} />
  {:else if view.legacy}
    <p class="note">This guild was created before owners were tied to the guild's key, so which channels bots read can't be enforced in it. A guild created now can.</p>
  {:else if reviewing}
    <div class="review">
      <h3>Before you sign</h3>
      <ul class="said">
        {#each said as line (line)}<li>{line}</li>{/each}
      </ul>
      {#if wire.deny && view.oldBuilds.length}
        <div class="warn-line" role="status">
          <Icon name="alert" size={14} />
          <span
            >{plural(view.oldBuilds.length, "member")} ({view.oldBuilds.map(nameOf).join(", ")})
            {view.oldBuilds.length === 1 ? "was" : "were"} last seen on an older version of Concord. Until
            {view.oldBuilds.length === 1 ? "it updates" : "they update"}, the sealed channels go quiet for
            {view.oldBuilds.length === 1 ? "that member" : "them"}, and what {view.oldBuilds.length === 1 ? "it posts" : "they post"} there
            reaches every bot, marked as sent unprotected.</span
          >
        </div>
        <label class="override">
          <input type="checkbox" bind:checked={override} />
          <span>Sign anyway</span>
        </label>
      {/if}
      <p class="note">Signed with your key and checked on every member's device. A bot keeps what it already received.</p>
      <div class="actions">
        <button class="ghost" onclick={() => (reviewing = false)}>Back</button>
        <button class="primary" disabled={busy || (wire.deny && view.oldBuilds.length > 0 && !override)} onclick={save}>Sign the bot rule</button>
      </div>
    </div>
  {:else if bot}
    <div class="detail">
      <p class="lead">
        {#if bot.owner}{bot.name} belongs to {nameOf(bot.owner)}.{/if}
        {#if !bot.inGuild}Not in the guild yet; approved ahead of joining.{/if}
        {#if bot.oldBuild}<span class="old">Last seen on an older version: under the rule it would read nothing until it updates.</span>{/if}
      </p>
      {#if !draft.deny}
        <p class="note">Bots read every channel that does not keep them out. Choose "Only the channels chosen here" on the Bots page to pick channels.</p>
      {:else}
        {@const line = draft.bots.find((x) => x.bot === open)}
        <button
          class="all-row"
          role="switch"
          aria-checked={!!line?.all}
          disabled={!canEdit}
          onclick={() => (draft = setAll(draft, open, !line?.all))}
        >
          <span class="lbl">
            Every channel
            <span class="sub">Including channels made later. A channel's own rule can still keep it out.</span>
          </span>
          <Switch on={!!line?.all} />
        </button>
        {#if !line?.all}
          <SectionHeader label="Text channels" count={textChannels.filter((c) => grants(draft, open, c.id)).length} />
          <div role="list" aria-label="Text channels">
            {#each textChannels as c (c.id)}<div role="listitem">{@render chanRow(c)}</div>{/each}
          </div>
          {#if voiceChannels.length}
            <SectionHeader label="Voice channels" count={voiceChannels.filter((c) => grants(draft, open, c.id)).length} />
            <div role="list" aria-label="Voice channels">
              {#each voiceChannels as c (c.id)}<div role="listitem">{@render chanRow(c)}</div>{/each}
            </div>
          {/if}
        {/if}
      {/if}
    </div>
    {#if canEdit && changed}
      <div class="actions">
        <button class="primary" onclick={() => (reviewing = true)}>Review…</button>
      </div>
    {/if}
  {:else}
    {#if view.disputed}
      <div class="warn-line" role="status">
        <Icon name="alert" size={14} />
        <span>This device can't tell who owns the guild, so no bot reads anything sealed until that is settled.</span>
      </div>
    {:else if view.held}
      <div class="warn-line" role="status">
        <Icon name="alert" size={14} />
        <span
          >The bot rule is from the previous owner. Until {view.canEdit ? "you sign it again" : "the owner signs it again"}, bots read
          nothing sealed.{#if view.heldLate && view.canEdit} It arrived after you became owner: look at it before you keep it.{/if}</span
        >
      </div>
    {/if}
    {#if !view.enabled}
      <p class="note">This version of Concord follows a bot rule the owner signed, but can't sign one yet. The next release turns it on.</p>
    {/if}

    <div class="choices rule" role="radiogroup" aria-label="What bots read">
      <button class="choice" role="radio" aria-checked={!draft.deny} disabled={!canEdit} onclick={() => setDeny(false)}>
        <span class="lbl">
          Every channel that does not keep them out
          <span class="sub">As members do. A channel's own rule can still keep bots out.</span>
        </span>
        {#if !draft.deny}<Icon name="check" size={15} />{/if}
      </button>
      <button class="choice" role="radio" aria-checked={draft.deny} disabled={!canEdit} onclick={() => setDeny(true)}>
        <span class="lbl">
          Only the channels chosen here
          <span class="sub">Every other channel is sealed with a key no bot holds.</span>
        </span>
        {#if draft.deny}<Icon name="check" size={15} />{/if}
      </button>
    </div>
    {#if draft.deny && !view.record && view.suggested}
      <p class="note">Filled in so nothing breaks: each bot keeps the channels it already posts in or mirrors, with their history.</p>
    {/if}

    {#if view.pending.length}
      <SectionHeader label="Asking to join" count={view.pending.length} />
      <div role="list" aria-label="Bots asking to join">
        {#each view.pending as p (p.fingerprint)}
          <ListRow primary={p.name || p.fingerprint.slice(0, 9)} secondary="Says it is a bot. It joins once you mark it.">
            {#snippet leading()}<span class="bot-ico"><Icon name="bot" size={20} /></span>{/snippet}
            {#snippet trailing()}
              {#if isOwner}
                <button class="ghost" disabled={busy} onclick={() => approve(p.fingerprint)}>Mark as bot</button>
              {/if}
            {/snippet}
          </ListRow>
        {/each}
      </div>
    {/if}

    <SectionHeader label="Bots in this guild" count={view.bots.length} />
    {#if !view.bots.length}
      <p class="note">No member is marked as a bot. A bot that says it is one is marked when it joins.</p>
    {:else}
      <div role="list" aria-label="Bots">
        {#each view.bots as b (b.fingerprint)}
          <ListRow
            primary={b.name}
            secondary={reads(b)}
            meta={b.oldBuild ? "Older version" : ""}
            chevron={b.marked}
            onTap={b.marked ? () => (open = b.fingerprint) : undefined}
            data-bot={b.name}
          >
            {#snippet leading()}<span class="bot-ico"><Icon name="bot" size={20} /></span>{/snippet}
          </ListRow>
        {/each}
      </div>
    {/if}

    {#if isOwner}
      <div class="invite">
        {#if invite}
          <code class="code">{invite}</code>
          <button class="ghost" onclick={copyInvite}><Icon name="copy" size={14} /> Copy</button>
        {:else}
          <button class="ghost" onclick={makeInvite}><Icon name="personPlus" size={14} /> Invite a bot</button>
          <span class="sub">One use. Whoever joins with it is marked as a bot first.</span>
        {/if}
      </div>
    {/if}

    {#if canEdit && changed}
      <div class="actions">
        <button class="primary" onclick={() => (reviewing = true)}>Review…</button>
      </div>
    {/if}
  {/if}
</RailShell>

<style>
  .rule {
    margin-bottom: var(--sp-2);
  }
  .lbl {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }
  .sub {
    font-size: var(--fs-small);
    font-weight: 400;
    color: var(--text-muted);
  }
  .note {
    margin: var(--sp-2) 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .lead {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-ui);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .old {
    display: block;
    color: var(--warn-text);
  }
  .bot-ico {
    display: grid;
    place-items: center;
    width: 40px;
    height: 40px;
    border-radius: var(--radius-md);
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .all-row,
  .ch-tog {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    min-height: 44px;
    padding: var(--sp-2) var(--sp-3);
    background: transparent;
    color: var(--text);
    font-size: var(--fs-ui);
    font-weight: 500;
    text-align: start;
    border-radius: var(--radius-sm);
  }
  .all-row {
    justify-content: space-between;
    margin-bottom: var(--sp-2);
    border-bottom: 1px solid var(--hairline);
    border-radius: 0;
  }
  .ch-tog :global(svg) {
    flex: none;
    color: var(--text-muted);
  }
  .ch-name {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ch-note {
    flex: none;
    font-size: var(--fs-small);
    font-weight: 400;
    color: var(--text-muted);
  }
  @media (pointer: fine) {
    .ch-tog:hover:not(:disabled),
    .all-row:hover:not(:disabled) {
      background: color-mix(in srgb, var(--bg-3) 60%, transparent);
    }
  }
  .ch-tog:disabled,
  .all-row:disabled {
    cursor: default;
  }
  .ch-row + .ch-row,
  [role="listitem"] + [role="listitem"] .ch-row {
    border-top: 1px solid var(--hairline);
  }
  .ch-from {
    padding: 0 var(--sp-3) var(--sp-2) calc(var(--sp-3) + 16px + var(--sp-3));
  }
  .invite {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--sp-2);
    margin-top: var(--sp-4);
    padding-top: var(--sp-3);
    border-top: 1px solid var(--hairline);
  }
  .invite button {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .code {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-small);
    padding: 6px 8px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-4);
  }
  .review h3 {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-title);
  }
  .said {
    margin: 0 0 var(--sp-3);
    padding-inline-start: 1.2em;
    font-size: var(--fs-ui);
    line-height: 1.6;
  }
  .override {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: var(--sp-2) 0;
    font-size: var(--fs-ui);
  }
</style>
