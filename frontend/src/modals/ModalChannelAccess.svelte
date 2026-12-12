<script>
  // "Who can see this": a channel's access record (app/chanaccess.go).
  //
  // Two rules. VIEW is enforced by encryption: the channel's messages, files,
  // typing, receipts and calls are sealed under a key wrapped only to the
  // allowed members. SEND is enforced the way mutes are: every honest app
  // refuses and hides posts from someone the rule leaves out.
  //
  // Everything this screen says about WHO comes from the node (ChannelAccess,
  // the same CanSee the node seals with), never from a re-implementation here;
  // a preview record asks the node what saving it would do.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import Segmented from "../Segmented.svelte";
  import Switch from "../Switch.svelte";
  import { S, activeGuild, refreshGuilds, refreshRightPanel, flash, memberByFpr } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { plural } from "../lib/plural.js";

  let { channel, onClose } = $props();
  const gid = activeGuild()?.id || S.activeGuildId;

  const MODES = [
    { value: "open", label: "Everyone" },
    { value: "deny", label: "Everyone except…" },
    { value: "only", label: "Only…" },
  ];
  const SEND_MODES = [
    { value: "open", label: "Everyone who can see it" },
    { value: "deny", label: "Everyone except…" },
    { value: "only", label: "Only…" },
  ];

  const blank = (m = "open") => ({ m, b: m !== "open", dr: [], dp: [], ar: [], ap: [] });
  const fromRule = (r) => ({
    m: r?.m || "open",
    b: !!r?.b,
    dr: [...(r?.dr || [])],
    dp: [...(r?.dp || [])],
    ar: [...(r?.ar || [])],
    ap: [...(r?.ap || [])],
  });

  let current = $state(null); // ChannelAccessView as saved
  let preview = $state(null); // ChannelAccessView of the draft
  let view = $state(blank());
  let send = $state(blank());
  let loadErr = $state("");
  let busy = $state(false);
  let reviewing = $state(false);

  (async () => {
    try {
      current = await api.channelAccess(gid, channel.id);
      view = fromRule(current.acl?.v);
      send = fromRule(current.acl?.s);
      preview = current;
    } catch (err) {
      loadErr = String(err?.message || err);
    }
  })();

  // The wire record: an open rule carries nothing else, so turning a rule
  // off and on again does not resurrect a list nobody can see.
  const clean = (r) =>
    r.m === "open"
      ? { m: "open" }
      : {
          m: r.m,
          ...(r.b ? { b: true } : {}),
          ...(r.dr.length ? { dr: r.dr } : {}),
          ...(r.dp.length ? { dp: r.dp } : {}),
          ...(r.m === "only" && r.ar.length ? { ar: r.ar } : {}),
          ...(r.m === "only" && r.ap.length ? { ap: r.ap } : {}),
        };
  const draft = $derived({ v: clean(view), s: clean(send) });
  const draftKey = $derived(JSON.stringify(draft));
  const savedKey = $derived(current ? JSON.stringify({ v: clean(fromRule(current.acl?.v)), s: clean(fromRule(current.acl?.s)) }) : "");
  const changed = $derived(!!current && draftKey !== savedKey);
  const canEdit = $derived(!!current?.canEdit);

  // Ask the node what the draft adds up to. Debounced; the last answer wins.
  let seq = 0;
  let timer;
  $effect(() => {
    const key = draftKey;
    if (!current) return;
    clearTimeout(timer);
    const mine = ++seq;
    timer = setTimeout(async () => {
      try {
        const p = await api.channelAccess(gid, channel.id, JSON.parse(key));
        if (mine === seq) preview = p;
      } catch {
        /* keep the last good answer */
      }
    }, 120);
    return () => clearTimeout(timer);
  });

  const roles = $derived((S.roles || []).filter((r) => r.name));
  const roleOf = (id) => roles.find((r) => r.id === id);
  const nameOf = (fpr) => memberByFpr(fpr)?.name || fpr.slice(0, 9);

  const lost = $derived(current && preview ? preview.excluded.filter((f) => !current.excluded.includes(f)) : []);
  const gained = $derived(current && preview ? current.excluded.filter((f) => !preview.excluded.includes(f)) : []);
  // Out already, and staying out: the ones about to lose access are named on
  // their own line below, not twice.
  const keptOut = $derived(preview ? preview.excluded.filter((f) => !lost.includes(f)) : []);
  const nowMuted = $derived(current && preview ? preview.muted.filter((f) => !current.muted.includes(f)) : []);

  // Bots: what the switch acts on, and who says it is a bot without the mark.
  const marked = $derived(preview?.bots || current?.bots || []);
  const unmarked = $derived((S.members || []).filter((m) => m.declaresBot && !m.bot && !m.isSelf));
  const canMark = $derived(!!activeGuild()?.isOwner);

  async function mark(fpr) {
    try {
      await api.markBot(gid, fpr, true);
      await refreshRightPanel();
      current = await api.channelAccess(gid, channel.id);
      flash(`${nameOf(fpr)} is marked as a bot`, "success");
    } catch (err) {
      flash(err);
    }
  }

  // Access an earlier owner set, waiting for this owner to sign it again.
  let confirming = $state(false);
  async function discardHeld(channelID) {
    confirming = true;
    try {
      await api.discardHeld(gid, channelID);
      current = await api.channelAccess(gid, channel.id);
      flash("Discarded; the channel is open", "success");
    } catch (err) {
      flash(err);
    } finally {
      confirming = false;
    }
  }
  async function confirmHeld(channelID) {
    confirming = true;
    try {
      const n = await api.confirmHeld(gid, channelID);
      current = await api.channelAccess(gid, channel.id);
      flash(n === 1 ? "1 setting confirmed" : `${n} settings confirmed`, "success");
    } catch (err) {
      flash(err);
    } finally {
      confirming = false;
    }
  }

  function toggleIn(list, id) {
    const i = list.indexOf(id);
    if (i >= 0) list.splice(i, 1);
    else list.push(id);
  }

  let query = $state({ v: "", s: "" });
  const matches = (rule, which) => {
    const q = query[which].trim().toLowerCase();
    if (!q) return [];
    const taken = new Set(rule.m === "only" ? [...rule.ap, ...rule.dp] : rule.dp);
    return (S.members || [])
      .filter((m) => !taken.has(m.fingerprint) && (m.name || "").toLowerCase().includes(q))
      .slice(0, 6);
  };

  function setMode(rule, m) {
    rule.m = m;
    // Bots are kept out by default whenever the rule restricts: a bot that
    // happens to hold an allowed role should be let in on purpose.
    if (m !== "open" && rule === view && !rule.dr.length && !rule.dp.length) rule.b = true;
  }

  const restricting = $derived(draft.v.m !== "open");
  const wasRestricted = $derived(!!current?.restricted);

  async function save() {
    busy = true;
    try {
      await api.setChannelAccess(gid, channel.id, draft);
      await refreshGuilds();
      flash(restricting ? `#${channel.name}: access saved` : `#${channel.name} is open to everyone`, "success");
      onClose();
    } catch (err) {
      flash(err);
      reviewing = false;
    } finally {
      busy = false;
    }
  }
</script>

{#snippet ruleEditor(rule, which)}
  {#if rule.m !== "open"}
    <div class="rule">
      {#if which === "v"}
        <div class="row bots">
          <div class="row-text">
            <strong>Keep bots out</strong>
            <span class="muted tiny">
              {#if marked.length}
                {plural(marked.length, "member")} marked as a bot: {marked.map(nameOf).join(", ")}.
              {:else}
                No member is marked as a bot yet.
              {/if}
            </span>
          </div>
          <button
            class="switch-btn"
            role="switch"
            aria-checked={rule.b}
            aria-label="Keep bots out"
            disabled={!canEdit}
            onclick={() => (rule.b = !rule.b)}><Switch on={rule.b} /></button
          >
        </div>
        {#if rule.b && unmarked.length}
          <div class="declared">
            {#each unmarked as m (m.fingerprint)}
              <div class="declared-row">
                <Avatar name={m.name} emoji={m.emoji} color={m.color} image={m.avatar} size={22} />
                <span><strong>{m.name || m.fingerprint.slice(0, 9)}</strong> says it is a bot but is not marked, so it is let in.</span>
                {#if canMark}
                  <button class="small" onclick={() => mark(m.fingerprint)}>Mark as bot</button>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      {/if}

      {#if rule.m === "only"}
        <div class="field">
          <strong>Roles let in</strong>
          <div class="chips">
            {#each roles as r (r.id)}
              <button
                class="chip"
                class:on={rule.ar.includes(r.id)}
                style:--role={r.color || "var(--text-muted)"}
                disabled={!canEdit}
                aria-pressed={rule.ar.includes(r.id)}
                onclick={() => toggleIn(rule.ar, r.id)}><i class="dot"></i>{r.name}</button
              >
            {:else}
              <span class="muted tiny">This guild has no roles. Add people below, or create roles first.</span>
            {/each}
          </div>
        </div>
        <div class="field">
          <strong>People let in</strong>
          {@render people(rule, rule.ap, which)}
        </div>
      {/if}

      <div class="field">
        <strong>{rule.m === "only" ? "Roles kept out anyway" : "Roles kept out"}</strong>
        <div class="chips">
          {#each roles as r (r.id)}
            <button
              class="chip deny"
              class:on={rule.dr.includes(r.id)}
              style:--role={r.color || "var(--text-muted)"}
              disabled={!canEdit}
              aria-pressed={rule.dr.includes(r.id)}
              onclick={() => toggleIn(rule.dr, r.id)}><i class="dot"></i>{r.name}</button
            >
          {:else}
            <span class="muted tiny">This guild has no roles.</span>
          {/each}
        </div>
      </div>
      <div class="field">
        <strong>{rule.m === "only" ? "People kept out anyway" : "People kept out"}</strong>
        {@render people(rule, rule.dp, which)}
      </div>
    </div>
  {/if}
{/snippet}

{#snippet people(rule, list, which)}
  <div class="chips">
    {#each list as f (f)}
      {@const m = memberByFpr(f)}
      <span class="chip person on">
        <Avatar name={m?.name || f} emoji={m?.emoji} color={m?.color} image={m?.avatar} size={18} />
        {nameOf(f)}
        {#if canEdit}
          <button class="x" aria-label={`Remove ${nameOf(f)}`} onclick={() => toggleIn(list, f)}
            ><Icon name="close" size={10} /></button
          >
        {/if}
      </span>
    {/each}
  </div>
  {#if canEdit}
    <input
      class="search"
      type="search"
      placeholder="Add a member…"
      bind:value={query[which]}
      aria-label="Search members to add"
    />
    {#each matches(rule, which) as m (m.fingerprint)}
      <button
        class="pick"
        onclick={() => {
          list.push(m.fingerprint);
          query[which] = "";
        }}
      >
        <Avatar name={m.name} emoji={m.emoji} color={m.color} image={m.avatar} size={20} />
        <span>{m.name}</span>
        {#if m.bot}<span class="bot-tag">BOT</span>{/if}
      </button>
    {/each}
  {/if}
{/snippet}

{#snippet faces(list, cls = "")}
  <div class="faces {cls}">
    {#each list.slice(0, 18) as f (f)}
      {@const m = memberByFpr(f)}
      <span class="face" title={nameOf(f)}>
        <Avatar name={m?.name || f} emoji={m?.emoji} color={m?.color} image={m?.avatar} size={26} />
      </span>
    {/each}
    {#if list.length > 18}<span class="more">+{list.length - 18}</span>{/if}
  </div>
{/snippet}

<Modal title="Who can see this" subtitle={`#${channel?.name || "channel"}`} size="l" {onClose}>
  {#if loadErr}
    <p class="err">{loadErr}</p>
  {:else if !current}
    <p class="muted">Loading…</p>
  {:else if reviewing}
    <!-- The consequences, named, before anything is published. -->
    <div class="review">
      <h3>Before you save</h3>
      <ul>
        {#if lost.length}
          <li class="bad">
            <strong>{plural(lost.length, "member")} lose access:</strong>
            {lost.map(nameOf).join(", ")}. They keep what their app already received; an up-to-date app deletes it. New messages use a new key they don't have.
          </li>
        {/if}
        {#if gained.length}
          <li class="good">
            <strong>{plural(gained.length, "member")} get access:</strong>
            {gained.map(nameOf).join(", ")}. They will see earlier messages too.
          </li>
        {/if}
        {#if nowMuted.length}
          <li><strong>{plural(nowMuted.length, "member")} can read but no longer post:</strong> {nowMuted.map(nameOf).join(", ")}.</li>
        {/if}
        {#if restricting && !wasRestricted}
          <li>
            Messages already sent here stay on the devices that received them. For something sensitive from the start, a new channel is cleaner.
          </li>
        {/if}
        {#if !restricting && wasRestricted}
          <li class="bad">Everyone in the guild will be able to read this channel's history.</li>
        {/if}
        {#if !lost.length && !gained.length && !nowMuted.length && restricting === wasRestricted}
          <li>Nobody's access changes today; the rule applies to whoever joins or changes role later.</li>
        {/if}
      </ul>
    </div>
    <div class="actions">
      <button class="ghost" onclick={() => (reviewing = false)} disabled={busy}>Back</button>
      <button class="primary" class:danger={lost.length > 0} onclick={save} disabled={busy}>Save access</button>
    </div>
  {:else}
    {#if current.legacy}
      <p class="note">This guild was created before owners were tied to the guild's key, so channel access can't be enforced in it. A guild created now can.</p>
    {:else if current.disputed}
      <p class="note">
        This device saw a conflicting change of owner, so channels with access settings are closed to everyone here.
        Resolve it from the banner above the messages.
      </p>
    {:else if current.heldAll}
      <div class="note held">
        <p>
          An earlier owner set who can read these channels. Until you confirm them, only you can read them.
        </p>
        <ul>
          {#each current.heldAll.channels as h (h.id)}
            <li>
              <span>
                <strong>#{h.name || h.id.slice(0, 8)}</strong>: {h.rule}
                {#if h.late}
                  <em class="late">Arrived after you became owner. A former owner can still sign changes dated before the handover; keep it only if you expected it.</em>
                {/if}
              </span>
              <span class="held-acts">
                <button class="ghost" onclick={() => confirmHeld(h.id)} disabled={confirming}>Keep</button>
                <button class="ghost" onclick={() => discardHeld(h.id)} disabled={confirming}>Discard</button>
              </span>
            </li>
          {/each}
          {#if current.heldAll.bots > 0}
            <li>
              {current.heldAll.bots === 1 ? "1 bot decision" : `${current.heldAll.bots} bot decisions`}{#if current.heldAll.lateBots > 0}
                ({current.heldAll.lateBots} arrived after you became owner; mark bots yourself from the member list){/if}
            </li>
          {/if}
        </ul>
        {#if current.heldAll.channels.some((h) => !h.late) || current.heldAll.bots > current.heldAll.lateBots}
          <button class="primary" onclick={() => confirmHeld("")} disabled={confirming}>Keep all you already had</button>
        {/if}
      </div>
    {:else if !current.enabled}
      <p class="note">This build shows channel access but cannot change it yet.</p>
    {:else if current.held}
      <p class="note">This channel's access was set by an earlier owner. Only the owner can read it until the owner confirms it.</p>
    {:else if !canEdit}
      <p class="note">Only the owner can change this.</p>
    {/if}

    <section>
      <h3><Icon name="eye" size={14} /> Who can read</h3>
      <Segmented label="Who can read" value={view.m} options={MODES} disabled={!canEdit} onChange={(m) => setMode(view, m)} />
      {@render ruleEditor(view, "v")}
    </section>

    <section>
      <h3><Icon name="send" size={14} /> Who can post</h3>
      <Segmented label="Who can post" value={send.m} options={SEND_MODES} disabled={!canEdit} onChange={(m) => setMode(send, m)} />
      {@render ruleEditor(send, "s")}
    </section>

    <section class="roster">
      <h3><Icon name="key" size={14} /> Who this adds up to</h3>
      {#if preview}
        {#if draft.v.m === "open"}
          <p>Everyone in the guild can read <strong>#{channel.name}</strong> ({plural(preview.allowed.length, "member")}).</p>
        {:else}
          <p><strong>{plural(preview.allowed.length, "member")}</strong> will hold the key.</p>
          {@render faces(preview.allowed)}
        {/if}
        {#if keptOut.length}
          <p class="sub">Kept out: {keptOut.map(nameOf).join(", ")}</p>
        {/if}
        {#if preview.muted.length}
          <p class="sub">Can read, can't post: {preview.muted.map(nameOf).join(", ")}</p>
        {/if}
        {#if lost.length}
          <p class="bad">Would lose access: {lost.map(nameOf).join(", ")}</p>
        {/if}
        {#if gained.length}
          <p class="good">Would get access, with earlier messages: {gained.map(nameOf).join(", ")}</p>
        {/if}
      {/if}
    </section>

    <section class="enforced">
      <h3><Icon name="shield" size={14} /> What is enforced</h3>
      <ul>
        {#if draft.v.m !== "open"}
          <li>Messages, files, typing, read receipts and calls here are encrypted with a key only these members hold. Nobody else's app ever receives it.</li>
          {#if draft.v.b}
            <li>Members marked as bots are kept out unless named above. Only the owner marks bots; a bot cannot unmark itself.</li>
          {/if}
          <li>Someone who loses access keeps what they already received; an up-to-date app deletes it. Everything after uses a new key.</li>
          <li>The channel's name and this list are visible to the whole guild. What is said in it is not.</li>
        {:else}
          <li>Everyone in the guild holds the guild's key and can read this channel.</li>
        {/if}
        {#if draft.s.m !== "open"}
          <li>Posting limits are kept by members' apps, like mutes: posts from someone not allowed are refused and hidden. A modified app can still send one.</li>
        {/if}
        <li>The owner always has access. Only the owner can change this, and nobody can forge or backdate the owner's change.</li>
        {#if (draft.v.dr?.length || draft.v.ar?.length || draft.s.dr?.length || draft.s.ar?.length) && draft.v.m !== "open"}
          <li>Roles come from the guild's moderators. Someone who once could hand out roles could still backdate a role grant to themselves; name people instead of roles where that matters.</li>
        {/if}
        {#if preview?.oldBuilds > 0 && draft.v.m !== "open"}
          <li class="bad">{plural(preview.oldBuilds, "member")} with access {preview.oldBuilds === 1 ? "was" : "were"} last seen on an app version that can't read this channel until updated.</li>
        {/if}
      </ul>
    </section>

    <div class="actions">
      <button class="ghost" onclick={onClose}>{changed ? "Cancel" : "Close"}</button>
      {#if canEdit}
        <button class="primary" disabled={!changed} onclick={() => (reviewing = true)}>Review…</button>
      {/if}
    </div>
  {/if}
</Modal>

<style>
  section {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3) 0;
    border-bottom: 1px solid var(--border);
  }
  section:last-of-type {
    border-bottom: 0;
  }
  h3 {
    margin: 0;
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  p,
  li {
    margin: 0;
    font-size: var(--fs-compact);
    line-height: 1.45;
  }
  ul {
    margin: 0;
    padding-left: 1.1em;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .note {
    padding: 8px 10px;
    border-radius: var(--radius-s, 6px);
    background: var(--bg-soft, rgba(127, 127, 127, 0.08));
  }
  .note.held ul {
    margin: var(--sp-2) 0;
    padding-left: 18px;
  }
  .note.held .late {
    display: block;
    color: var(--text-muted);
  }
  .note.held .held-acts {
    display: flex;
    gap: var(--sp-1);
  }
  .note.held li {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
  }
  .rule {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-2) 0 0 var(--sp-2);
    border-left: 2px solid var(--border);
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .row-text {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
  }
  .switch-btn {
    /* The track is a span: it keeps its 36px only as a flex item. */
    display: inline-flex;
    flex: none;
    background: none;
    border: 0;
    padding: 0;
    cursor: pointer;
  }
  .declared {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .declared-row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    font-size: var(--fs-compact);
    padding: 6px 8px;
    border-radius: var(--radius-s, 6px);
    background: color-mix(in srgb, var(--warn, #c98a00) 12%, transparent);
  }
  .declared-row span {
    flex: 1;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .field > strong {
    font-size: var(--fs-compact);
    font-weight: 500;
  }
  .chips {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }
  .chip {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 3px 10px;
    border-radius: 999px;
    border: 1px solid var(--border-strong, var(--border));
    background: transparent;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    cursor: pointer;
  }
  .chip .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--role);
  }
  .chip.on {
    color: var(--text);
    border-color: var(--role, var(--accent));
    background: color-mix(in srgb, var(--role, var(--accent)) 16%, transparent);
  }
  .chip.deny.on {
    border-color: var(--danger);
    background: color-mix(in srgb, var(--danger) 14%, transparent);
  }
  .chip.person {
    cursor: default;
    padding-left: 3px;
  }
  .x {
    background: none;
    border: 0;
    padding: 2px;
    color: inherit;
    cursor: pointer;
    display: inline-flex;
  }
  .search {
    max-width: 280px;
  }
  .pick {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    max-width: 280px;
    padding: var(--sp-1) var(--sp-2);
    border: 0;
    background: transparent;
    text-align: left;
    border-radius: var(--radius-s, 6px);
    cursor: pointer;
  }
  .pick:hover {
    background: var(--bg-hover, rgba(127, 127, 127, 0.12));
  }
  .bot-tag {
    font-size: var(--fs-micro);
    font-weight: 700;
    letter-spacing: 0.04em;
    padding: 1px 5px;
    border-radius: 4px;
    background: var(--accent);
    color: var(--on-accent, #fff);
  }
  .faces {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
  }
  .more {
    align-self: center;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .sub {
    color: var(--text-muted);
  }
  .bad {
    color: var(--danger);
  }
  .good {
    color: var(--success, #2f9e44);
  }
  .err {
    color: var(--danger);
  }
  .review h3 {
    margin-bottom: var(--sp-2);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }
  button.danger {
    color: var(--danger-fg);
    background: var(--danger);
  }
  .small {
    font-size: var(--fs-compact);
    padding: 3px 10px;
  }
</style>
