<script>
  // Who can see a channel, and who can post in it: a channel's access record
  // (app/chanaccess.go). The Access half of the channel editor
  // (ModalChannelSettings), whether it was opened from the channel or from
  // Guild settings › Channels.
  //
  // Two rules. VIEW is enforced by encryption: the channel's messages, files,
  // typing, receipts and calls are sealed under a key wrapped only to the
  // allowed members. SEND is enforced the way mutes are: every honest app
  // refuses and hides posts from someone the rule leaves out.
  //
  // Everything this screen says about WHO comes from the node (ChannelAccess,
  // the same CanSee the node seals with), never from a re-implementation here;
  // a preview record asks the node what saving it would do.
  //
  // The screen leads with its answer: a live summary of who can see the
  // channel. Under it, one choice of three (everyone, everyone except, only)
  // and one picker for the list that choice needs, in which bots, roles and
  // people are all things you pick, side by side. Roles are offered as chips
  // without being searched for: a guild has few, and the old screen hid them
  // behind headings that read like notes. Posting and the enforcement notes
  // fold away under the summary; they are second questions.
  import BotBadge from "../BotBadge.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import Segmented from "../Segmented.svelte";
  import { S, activeGuild, refreshGuilds, refreshRightPanel, flash, memberByFpr, openGuildPage } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { plural } from "../lib/plural.js";
  import Switch from "../Switch.svelte";
  import ConfirmDialog from "./ConfirmDialog.svelte";
  import { draftOf, setChannel, toWire, changes, reasonText } from "../lib/botaccess.js";

  let { channel, onClose, onDirty } = $props();
  const gid = activeGuild()?.id || S.activeGuildId;

  const MODES = [
    { value: "open", label: "Everyone", sub: "Every member of the guild", icon: "globe" },
    { value: "deny", label: "Everyone except…", sub: "Keep out bots, roles or people", icon: "eyeOff" },
    { value: "only", label: "Only…", sub: "Just the roles and people you pick", icon: "lock" },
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
  let postingOpen = $state(false);

  (async () => {
    try {
      current = await api.channelAccess(gid, channel.id);
      view = fromRule(current.acl?.v);
      send = fromRule(current.acl?.s);
      preview = current;
      postingOpen = send.m !== "open";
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
  $effect(() => onDirty?.(changed));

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
  const roleName = (id) => roleOf(id)?.name || "a deleted role";
  const nameOf = (fpr) => memberByFpr(fpr)?.name || fpr.slice(0, 9);

  const lost = $derived(current && preview ? preview.excluded.filter((f) => !current.excluded.includes(f)) : []);
  const gained = $derived(current && preview ? current.excluded.filter((f) => !preview.excluded.includes(f)) : []);
  const nowMuted = $derived(current && preview ? preview.muted.filter((f) => !current.muted.includes(f)) : []);

  // Bots: who the Bots pick acts on, and who says it is a bot without the mark.
  const marked = $derived(preview?.bots || current?.bots || []);
  const unmarked = $derived((S.members || []).filter((m) => m.declaresBot && !m.bot && !m.isSelf));
  const canMark = $derived(!!activeGuild()?.isOwner);

  // Bots that read this channel (docs/BOT-ACCESS.md §5): the gate's answer
  // for each marked bot, from ChannelAccess. The owner, with the guild's bot
  // rule on, lets one in or out from here too: the same record the Bots page
  // edits, signed after a confirmation that says what changes.
  const readers = $derived(current?.botReaders || []);
  let botRule = $state(null); // BotAccess, loaded when there are bots to show
  let botAsk = $state(null); // { fpr, on, said, wire }
  $effect(() => {
    if (readers.length && !botRule) api.botAccess(gid).then((v) => (botRule = v)).catch(() => {});
  });
  const botToggles = $derived(!!botRule?.canEdit && !!botRule?.record?.deny);
  function askBot(r) {
    const d = draftOf(botRule.record, null);
    setChannel(d, r.fingerprint, channel.id, !r.canRead);
    const wire = toWire(d);
    const said = changes(botRule.record, d, nameOf, () => channel.name);
    botAsk = { fpr: r.fingerprint, on: !r.canRead, said, wire };
  }
  async function signBot() {
    const ask = botAsk;
    botAsk = null;
    try {
      await api.setBotAccess(gid, ask.wire, botRule.version, false);
      botRule = await api.botAccess(gid);
      current = await api.channelAccess(gid, channel.id);
      flash(ask.on ? `${nameOf(ask.fpr)} reads #${channel.name} from now on` : `${nameOf(ask.fpr)} no longer reads #${channel.name}`, "success");
    } catch (err) {
      flash(err);
    }
  }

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

  function setMode(rule, m) {
    rule.m = m;
    // Bots are kept out by default whenever the rule restricts: a bot that
    // happens to hold an allowed role should be let in on purpose.
    if (m !== "open" && rule === view && !rule.dr.length && !rule.dp.length) rule.b = true;
  }

  // A rule in words, for the summary: "Everyone except bots and Guests",
  // "Only Moderators and Sam". Names only; who it adds up to is the node's.
  const list = (xs) => (xs.length < 2 ? xs.join("") : `${xs.slice(0, -1).join(", ")} and ${xs.at(-1)}`);
  function sentence(r, all = "Everyone") {
    const deny = [...(r.b ? ["bots"] : []), ...r.dr.map(roleName), ...r.dp.map(nameOf)];
    if (r.m === "deny") return deny.length ? `${all} except ${list(deny)}` : all;
    if (r.m === "only") {
      const allow = [...r.ar.map(roleName), ...r.ap.map(nameOf)];
      const head = allow.length ? `Only ${list(allow)}` : "Only the owner";
      return deny.length ? `${head}, never ${list(deny)}` : head;
    }
    return all;
  }

  const restricting = $derived(draft.v.m !== "open");
  const wasRestricted = $derived(!!current?.restricted);
  const total = $derived((preview?.allowed.length || 0) + (preview?.excluded.length || 0));

  async function save() {
    busy = true;
    try {
      await api.setChannelAccess(gid, channel.id, draft);
      await refreshGuilds();
      flash(restricting ? `#${channel.name}: access saved` : `#${channel.name} is open to everyone`, "success");
      onClose?.();
    } catch (err) {
      flash(err);
      reviewing = false;
    } finally {
      busy = false;
    }
  }

  // The people search of one picker.
  let query = $state({ vdeny: "", vallow: "", sdeny: "", sallow: "" });
  function matches(rule, key) {
    const q = query[key].trim().toLowerCase();
    if (!q) return [];
    const taken = new Set([...rule.ap, ...rule.dp]);
    return (S.members || [])
      .filter((m) => !taken.has(m.fingerprint) && (m.name || "").toLowerCase().includes(q))
      .slice(0, 6);
  }
</script>

<!-- One list of who: bots, roles and people as tokens, with what can still be
     added offered beside it. `allow` picks the people let in by an Only…
     rule; otherwise the ones kept out. -->
{#snippet picker(rule, allow, key, label)}
  {@const roleList = allow ? rule.ar : rule.dr}
  {@const people = allow ? rule.ap : rule.dp}
  {@const offerBots = !allow}
  {@const freeRoles = roles.filter((r) => !roleList.includes(r.id))}
  <div class="picker" role="group" aria-label={label}>
    <div class="tokens" class:empty={!(offerBots && rule.b) && !roleList.length && !people.length}>
      {#if offerBots && rule.b}
        <span class="token bots">
          <span class="tok-ic"><Icon name="bot" size={13} /></span>
          <span class="tok-name">Bots</span>
          <span class="tok-sub">{marked.length ? plural(marked.length, "member") : "none marked yet"}</span>
          {#if canEdit}
            <button class="tok-x" aria-label="Remove Bots" onclick={() => (rule.b = false)}><Icon name="close" size={10} /></button>
          {/if}
        </span>
      {/if}
      {#each roleList as id (id)}
        {@const r = roleOf(id)}
        <span class="token role" style:--role={r?.color || "var(--text-muted)"}>
          <i class="dot"></i>
          <span class="tok-name">{roleName(id)}</span>
          <span class="tok-sub">role</span>
          {#if canEdit}
            <button class="tok-x" aria-label={`Remove ${roleName(id)}`} onclick={() => toggleIn(roleList, id)}><Icon name="close" size={10} /></button>
          {/if}
        </span>
      {/each}
      {#each people as f (f)}
        {@const m = memberByFpr(f)}
        <span class="token person">
          <Avatar name={m?.name || f} emoji={m?.emoji} color={m?.color} image={m?.avatar} size={18} />
          <span class="tok-name">{nameOf(f)}</span>
          {#if m?.bot}<BotBadge />{/if}
          {#if canEdit}
            <button class="tok-x" aria-label={`Remove ${nameOf(f)}`} onclick={() => toggleIn(people, f)}><Icon name="close" size={10} /></button>
          {/if}
        </span>
      {/each}
      {#if !(offerBots && rule.b) && !roleList.length && !people.length}
        <span class="tokens-hint">{allow ? "Nobody yet: only the owner could see it." : "Nobody yet."}</span>
      {/if}
    </div>

    {#if canEdit}
      <div class="add">
        <span class="add-label">Add</span>
        <div class="offers">
          {#if offerBots && !rule.b}
            <button class="offer bots" onclick={() => (rule.b = true)}>
              <Icon name="bot" size={13} /> Bots
            </button>
          {/if}
          {#each freeRoles as r (r.id)}
            <button class="offer role" style:--role={r.color || "var(--text-muted)"} onclick={() => toggleIn(roleList, r.id)}>
              <i class="dot"></i>{r.name}
            </button>
          {/each}
          {#if !roles.length}
            <button class="offer ghostly" onclick={() => openGuildPage("roles")}>
              <Icon name="spark" size={13} /> No roles yet: create one
            </button>
          {/if}
        </div>
        <div class="search-wrap">
          <Icon name="search" size={13} />
          <input
            class="search"
            type="search"
            placeholder="Add a person…"
            bind:value={query[key]}
            aria-label={`Add a person to ${label.toLowerCase()}`}
          />
        </div>
        {#if matches(rule, key).length}
          <div class="results" role="listbox" aria-label="Matching members">
            {#each matches(rule, key) as m (m.fingerprint)}
              <button
                class="pick"
                role="option"
                aria-selected="false"
                onclick={() => {
                  people.push(m.fingerprint);
                  query[key] = "";
                }}
              >
                <Avatar name={m.name} emoji={m.emoji} color={m.color} image={m.avatar} size={20} />
                <span>{m.name}</span>
                {#if m.bot}<BotBadge />{/if}
              </button>
            {/each}
          </div>
        {/if}
      </div>
    {/if}
  </div>
{/snippet}

{#snippet faces(list)}
  <div class="faces" aria-hidden="true">
    {#each list.slice(0, 7) as f (f)}
      {@const m = memberByFpr(f)}
      <span class="face" title={nameOf(f)}>
        <Avatar name={m?.name || f} emoji={m?.emoji} color={m?.color} image={m?.avatar} size={26} />
      </span>
    {/each}
    {#if list.length > 7}<span class="face more">+{list.length - 7}</span>{/if}
  </div>
{/snippet}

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
      <p>An earlier owner set who can read these channels. Until you confirm them, only you can read them.</p>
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

  <!-- The answer first: who can see it, as the node works it out. -->
  <section class="summary" class:open={!restricting} aria-live="polite" aria-label="Who this adds up to">
    <div class="sum-ic"><Icon name={restricting ? "lock" : "globe"} size={18} /></div>
    <div class="sum-body">
      <p class="sum-line">
        <strong>{sentence(view)}</strong>{#if current?.sealed && !current?.restricted && view.m === "open"}<span class="sub">{" except the bots not chosen for it"}</span>{/if}
        can see <span class="chan">#{channel.name}</span>
      </p>
      {#if preview}
        <div class="sum-who">
          {@render faces(preview.allowed)}
          <span class="sum-count">{preview.allowed.length} of {plural(total, "member")}</span>
          {#if preview.excluded.length}
            <span class="sum-out">Kept out: {preview.excluded.map(nameOf).join(", ")}</span>
          {/if}
        </div>
        {#if lost.length || gained.length}
          <p class="sum-diff">
            {#if lost.length}<span class="bad">Would lose access: {lost.map(nameOf).join(", ")}</span>{/if}
            {#if gained.length}<span class="good">Would get access, with earlier messages: {gained.map(nameOf).join(", ")}</span>{/if}
          </p>
        {/if}
      {/if}
    </div>
  </section>

  <section>
    <h3>Who can see it</h3>
    <div class="modes" role="radiogroup" aria-label="Who can read">
      {#each MODES as o (o.value)}
        {@const on = view.m === o.value}
        <button
          class="mode"
          class:on
          role="radio"
          aria-checked={on}
          aria-label={o.label}
          tabindex={on ? 0 : -1}
          disabled={!canEdit}
          onclick={() => setMode(view, o.value)}
          onkeydown={(e) => {
            const d = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
            if (!d) return;
            e.preventDefault();
            const i = (MODES.findIndex((x) => x.value === view.m) + d + MODES.length) % MODES.length;
            setMode(view, MODES[i].value);
            e.currentTarget.parentElement.children[i]?.focus();
          }}
        >
          <span class="mode-ic"><Icon name={o.icon} size={16} /></span>
          <span class="mode-label">{o.label}</span>
          <span class="mode-sub">{o.sub}</span>
        </button>
      {/each}
    </div>

    {#if view.m === "deny"}
      <h4>Keep out</h4>
      {@render picker(view, false, "vdeny", "Keep out")}
    {:else if view.m === "only"}
      <h4>Let in</h4>
      {@render picker(view, true, "vallow", "Let in")}
      <h4 class="sub-h">Keep out anyway <span class="muted">even with a role that is let in</span></h4>
      {@render picker(view, false, "vdeny", "Keep out anyway")}
    {/if}

    {#if restricting && view.b && unmarked.length}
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
  </section>

  <section class="fold">
    <button class="fold-head" aria-expanded={postingOpen} onclick={() => (postingOpen = !postingOpen)}>
      <Icon name="send" size={14} />
      <span class="fold-title">Who can post</span>
      <span class="fold-val">{sentence(send, "Everyone who can see it")}</span>
      <span class="chev" class:open={postingOpen}><Icon name="chevron" size={14} /></span>
    </button>
    {#if postingOpen}
      <div class="fold-body">
        <Segmented label="Who can post" value={send.m} options={SEND_MODES} disabled={!canEdit} onChange={(m) => setMode(send, m)} />
        {#if send.m === "deny"}
          {@render picker(send, false, "sdeny", "Can't post")}
        {:else if send.m === "only"}
          {@render picker(send, true, "sallow", "Can post")}
        {/if}
        {#if preview?.muted.length}
          <p class="sub">Can read, can't post: {preview.muted.map(nameOf).join(", ")}</p>
        {/if}
      </div>
    {/if}
  </section>

  {#if readers.length}
    <section class="bot-readers" aria-label="Bots that read this channel">
      <h4 class="sub-h">Bots that read this channel</h4>
      {#each readers as r (r.fingerprint)}
        <div class="bot-row">
          <span class="bot-ico"><Icon name="bot" size={16} /></span>
          <span class="bot-txt">
            <strong>{r.name}</strong>
            <span class="muted">{r.canRead ? "Reads it" : "Can't read it"} · {reasonText(r.reason)}</span>
          </span>
          {#if botToggles && r.reason !== "channel rule" && r.reason !== "every channel"}
            <button class="bot-sw" role="switch" aria-checked={r.canRead} aria-label={`${r.name} reads #${channel.name}`} onclick={() => askBot(r)}>
              <Switch on={r.canRead} />
            </button>
          {/if}
        </div>
      {/each}
    </section>
  {/if}

  <details class="enforced">
    <summary><Icon name="shield" size={14} /> What is enforced</summary>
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
  </details>

  <div class="actions">
    <button class="ghost" onclick={() => onClose?.()}>{changed ? "Cancel" : "Close"}</button>
    {#if canEdit}
      <button class="primary" disabled={!changed} onclick={() => (reviewing = true)}>Review…</button>
    {/if}
  </div>
{/if}

{#if botAsk}
  <ConfirmDialog
    title={botAsk.on ? `Let ${nameOf(botAsk.fpr)} read #${channel.name}?` : `Stop ${nameOf(botAsk.fpr)} reading #${channel.name}?`}
    body={botAsk.said.join(" ") + " Signed with your key and checked on every member's device."}
    confirmLabel={botAsk.on ? "Let it read" : "Stop it reading"}
    onConfirm={signBot}
    onClose={() => (botAsk = null)}
  />
{/if}

<style>
  section {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3) 0;
  }
  h3 {
    margin: 0;
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  h4 {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  h4 .muted {
    font-weight: 400;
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
    padding: var(--sp-2) 10px;
    border-radius: var(--radius-md);
    background: color-mix(in srgb, var(--text) 5%, transparent);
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

  /* ---- the summary: the answer, first ---- */
  .summary {
    flex-direction: row;
    align-items: flex-start;
    gap: var(--sp-3);
    margin-top: var(--sp-1);
    padding: var(--sp-3);
    border-radius: var(--radius-lg, 12px);
    border: 1px solid color-mix(in srgb, var(--accent) 30%, var(--hairline));
    background: color-mix(in srgb, var(--accent) 7%, var(--bg-2));
  }
  .summary.open {
    border-color: var(--hairline);
    background: color-mix(in srgb, var(--text) 3%, var(--bg-2));
  }
  .sum-ic {
    flex: none;
    display: grid;
    place-items: center;
    width: 36px;
    height: 36px;
    border-radius: 50%;
    color: var(--accent-hover, var(--accent));
    background: color-mix(in srgb, var(--accent) 16%, transparent);
  }
  .summary.open .sum-ic {
    color: var(--text-muted);
    background: color-mix(in srgb, var(--text) 8%, transparent);
  }
  .sum-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .sum-line {
    font-size: var(--fs-ui);
    line-height: 1.35;
    color: var(--text-muted);
  }
  .sum-line strong {
    color: var(--text);
    font-weight: 600;
  }
  .chan {
    color: var(--text);
    font-weight: 500;
  }
  .sum-who {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
  .faces {
    display: flex;
    padding-left: 6px;
  }
  .face {
    display: grid;
    place-items: center;
    margin-left: -6px;
    border-radius: 50%;
    box-shadow: 0 0 0 2px var(--bg-2);
  }
  .face.more {
    width: 26px;
    height: 26px;
    font-size: var(--fs-micro, 11px);
    font-weight: 600;
    color: var(--text-muted);
    background: var(--bg-3);
  }
  .sum-count {
    font-size: var(--fs-small);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }
  .sum-out {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .sum-diff {
    display: flex;
    flex-direction: column;
    gap: 2px;
    font-size: var(--fs-small);
  }

  /* ---- the choice of three ---- */
  .modes {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: var(--sp-2);
  }
  .mode {
    display: grid;
    grid-template-columns: auto 1fr;
    grid-template-rows: auto auto;
    column-gap: var(--sp-2);
    row-gap: 2px;
    align-items: center;
    padding: var(--sp-2) var(--sp-3);
    min-height: 64px;
    text-align: start;
    font-weight: 400;
    border-radius: var(--radius-md);
    border: 1px solid var(--border);
    background: transparent;
    color: var(--text);
    cursor: pointer;
    transition:
      border-color var(--dur-quick) var(--ease-out),
      background-color var(--dur-quick) var(--ease-out),
      box-shadow var(--dur-quick) var(--ease-out);
  }
  .mode:hover:not(:disabled) {
    border-color: var(--border-strong);
    background: color-mix(in srgb, var(--text) 4%, transparent);
  }
  .mode.on {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 9%, transparent);
    box-shadow: inset 0 0 0 1px var(--accent);
  }
  .mode-ic {
    grid-row: 1 / 3;
    display: grid;
    place-items: center;
    width: 30px;
    height: 30px;
    border-radius: 50%;
    color: var(--text-muted);
    background: color-mix(in srgb, var(--text) 7%, transparent);
  }
  .mode.on .mode-ic {
    color: var(--accent-fg, #fff);
    background: var(--accent);
  }
  .mode-label {
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  .mode-sub {
    font-size: var(--fs-small);
    line-height: 1.3;
    color: var(--text-muted);
  }

  /* ---- the picker: tokens, then what can be added ---- */
  .picker {
    display: flex;
    flex-direction: column;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: color-mix(in srgb, var(--text) 2%, transparent);
  }
  .tokens {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    padding: var(--sp-2);
    min-height: 44px;
    align-items: center;
  }
  .tokens-hint {
    font-size: var(--fs-small);
    color: var(--text-muted);
    padding-left: var(--sp-1);
  }
  .token {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 28px;
    padding: 0 var(--sp-1) 0 10px;
    border-radius: 999px;
    font-size: var(--fs-compact);
    background: var(--bg-3);
    border: 1px solid var(--border);
  }
  .token.person {
    padding-left: var(--sp-1);
  }
  .token.bots {
    border-color: color-mix(in srgb, var(--accent) 40%, transparent);
    background: color-mix(in srgb, var(--accent) 12%, var(--bg-3));
  }
  .token.role {
    border-color: color-mix(in srgb, var(--role) 50%, transparent);
    background: color-mix(in srgb, var(--role) 13%, var(--bg-3));
  }
  .tok-ic {
    display: inline-flex;
    color: var(--accent-hover, var(--accent));
  }
  .tok-name {
    font-weight: 500;
  }
  .tok-sub {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .tok-x {
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    padding: 0;
    border: 0;
    border-radius: 50%;
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
  }
  .tok-x:hover {
    color: var(--text);
    background: color-mix(in srgb, var(--text) 10%, transparent);
  }
  .dot {
    width: 8px;
    height: 8px;
    flex: none;
    border-radius: 50%;
    background: var(--role);
  }
  .add {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2);
    border-top: 1px solid var(--hairline);
  }
  .add-label {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .offers {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }
  .offer {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 26px;
    padding: 0 10px;
    border-radius: 999px;
    font-size: var(--fs-compact);
    font-weight: 400;
    border: 1px dashed var(--border-strong);
    background: transparent;
    color: var(--text);
    cursor: pointer;
  }
  .offer:hover {
    border-style: solid;
    background: color-mix(in srgb, var(--text) 6%, transparent);
  }
  .offer.bots :global(svg) {
    color: var(--accent-hover, var(--accent));
  }
  .offer.ghostly {
    color: var(--text-muted);
  }
  .search-wrap {
    flex: 1 1 160px;
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 140px;
    padding-left: var(--sp-2);
    border-radius: 999px;
    border: 1px solid var(--border);
    color: var(--text-muted);
  }
  .search-wrap:focus-within {
    border-color: var(--accent);
  }
  .search {
    flex: 1;
    min-width: 0;
    height: 26px;
    padding: 0 var(--sp-2) 0 0;
    border: 0;
    background: transparent;
    box-shadow: none;
    font-size: var(--fs-compact);
  }
  .search:focus {
    outline: none;
    box-shadow: none;
  }
  .results {
    flex-basis: 100%;
    display: flex;
    flex-direction: column;
  }
  .pick {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-1) var(--sp-2);
    border: 0;
    background: transparent;
    text-align: start;
    font-weight: 400;
    border-radius: var(--radius-sm, 6px);
    cursor: pointer;
  }
  .pick:hover {
    background: color-mix(in srgb, var(--text) 8%, transparent);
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
    padding: 6px var(--sp-2);
    border-radius: var(--radius-md);
    background: color-mix(in srgb, var(--warn, #c98a00) 12%, transparent);
  }
  .declared-row span {
    flex: 1;
  }

  /* ---- posting, folded ---- */
  .fold {
    gap: 0;
    padding: 0;
    border-top: 1px solid var(--hairline);
  }
  .fold-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    min-height: 48px;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: transparent;
    color: var(--text);
    font-weight: 400;
    text-align: start;
    cursor: pointer;
  }
  .fold-head :global(svg) {
    color: var(--text-muted);
  }
  .fold-title {
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  .fold-val {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    text-align: end;
  }
  .chev {
    display: inline-flex;
    transition: transform var(--dur-quick) var(--ease-out);
  }
  .chev.open {
    transform: rotate(90deg);
  }
  .fold-body {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding-bottom: var(--sp-3);
  }

  .enforced {
    border-top: 1px solid var(--hairline);
  }
  .bot-readers {
    border-top: 1px solid var(--hairline);
    padding: var(--sp-2) 0;
  }
  .bot-row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 44px;
  }
  .bot-ico {
    flex: none;
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .bot-txt {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    font-size: var(--fs-ui);
  }
  .bot-txt .muted {
    font-size: var(--fs-small);
  }
  .bot-sw {
    flex: none;
    display: inline-flex;
    align-items: center;
    background: transparent;
    padding: 6px 0 6px 6px;
  }
  .enforced summary {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: 44px;
    font-size: var(--fs-compact);
    font-weight: 600;
    cursor: pointer;
    list-style: none;
  }
  .enforced summary::-webkit-details-marker {
    display: none;
  }
  .enforced summary :global(svg) {
    color: var(--text-muted);
  }
  .enforced ul {
    padding-bottom: var(--sp-3);
    color: var(--text-muted);
  }

  .sub {
    color: var(--text-muted);
  }
  .bad {
    color: var(--danger-text, var(--danger));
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
  button.danger {
    color: var(--danger-fg);
    background: var(--danger);
  }
  .small {
    font-size: var(--fs-compact);
    padding: 3px 10px;
  }
  @media (max-width: 640px) {
    .modes {
      grid-template-columns: 1fr;
    }
  }
</style>
