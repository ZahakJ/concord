<script>
  // The channel editor: one surface for everything a channel is, opened from
  // the channel itself (its menu's Channel settings… and Who can see this…,
  // the header's access chip) and from Guild settings › Channels. Two pages:
  //
  //   General  name, topic, category, slow mode, how long it keeps messages,
  //            and deleting it.
  //   Access   who can see it and who can post (AccessEditor).
  //
  // It is a RailShell page with no `here`, so reached from the guild hub it
  // keeps the hub's rail and box (Channels stays lit), and reached from a
  // channel it is an ordinary dialog. The same editor either way: the owner
  // could not find channel editing in Guild settings, and two editors would
  // have drifted.
  import RailShell from "./RailShell.svelte";
  import { TextRow } from "../lib/kit/index.js";
  import SettingsSection from "./SettingsSection.svelte";
  import Select from "../Select.svelte";
  import Icon from "../Icon.svelte";
  import AccessEditor from "./AccessEditor.svelte";
  import LayoutPick from "./LayoutPick.svelte";
  import { S, activeGuild, refreshGuilds, flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { PERM, has } from "../lib/perms.js";
  import { RETAIN_OPTIONS, retainLabel as retainSecsLabel } from "../lib/retention.js";
  import { slugChannelName } from "../lib/guildtemplates.js";
  import { untrack } from "svelte";

  let { channel, tab: startTab = "general", onClose } = $props();

  const g = $derived(activeGuild());
  const gid = untrack(() => activeGuild()?.id || S.activeGuildId);
  // The live record: after a save the guild refreshes and this follows it.
  const ch = $derived(g?.channels.find((c) => c.id === channel.id) || channel);
  const isVoice = $derived(ch?.type === "voice");
  const isThread = $derived(!!ch?.parent);
  // Only a guild's text channel has a layout (lib/dashboard.js isDashboard).
  const hasLayout = $derived(!!g && !g.kind && (ch?.type || "text") === "text" && !isThread);

  const canManage = $derived(!!g && (g.isOwner || has(g.myPerms || 0, PERM.MANAGE_CHANNELS)));
  const canRetain = $derived(has(g?.myPerms || 0, PERM.MANAGE_GUILD));
  const accessShown = $derived(!isThread && ((g?.channelAccess && g?.isOwner) || ch?.restricted));

  let tab = $state(untrack(() => startTab));
  $effect(() => {
    if (tab === "access" && !accessShown) tab = "general";
  });

  // ---- General ----
  const SLOW_OPTS = [
    [0, "Off"],
    [5, "5 seconds"],
    [30, "30 seconds"],
    [60, "1 minute"],
    [300, "5 minutes"],
    [900, "15 minutes"],
  ];
  const RETAIN = [{ secs: -1, label: "Guild default" }, ...RETAIN_OPTIONS];
  const retainLabel = (secs) => (secs < 0 ? "Guild default" : retainSecsLabel(secs));

  // What was there when the page opened (or last saved); the form diffs
  // against it so Save only sends what changed.
  let base = $state(untrack(() => snapshot(channel, 0)));
  let name = $state(untrack(() => channel?.name || ""));
  let topic = $state(untrack(() => channel?.topic || ""));
  let category = $state(untrack(() => channel?.category || ""));
  let slow = $state(untrack(() => Number(channel?.slowMode) || 0));
  let view = $state(untrack(() => (channel?.view === "dashboard" ? "dashboard" : "")));
  let retain = $state(-1);
  let guildRetain = $state(0);
  let busy = $state(false);

  function snapshot(c, gr) {
    const eff = Number(c?.retention) || 0;
    return {
      name: c?.name || "",
      topic: c?.topic || "",
      category: c?.category || "",
      slow: Number(c?.slowMode) || 0,
      view: c?.view === "dashboard" ? "dashboard" : "",
      retain: eff === gr ? -1 : eff,
    };
  }
  (async () => {
    try {
      guildRetain = (await api.guildRetention(gid)) || 0;
    } catch {
      /* older backend: no policy support */
    }
    base = snapshot(channel, guildRetain);
    retain = base.retain;
  })();

  const finalName = $derived(isVoice ? name.trim() : slugChannelName(name));
  const nameChanged = $derived(!!finalName && finalName !== base.name);
  const metaChanged = $derived(topic.trim() !== base.topic || category !== base.category);
  const slowChanged = $derived(slow !== base.slow);
  const viewChanged = $derived(hasLayout && view !== base.view);
  const retainChanged = $derived(canRetain && retain !== base.retain);
  const generalDirty = $derived(nameChanged || metaChanged || slowChanged || viewChanged || retainChanged);
  let accessDirty = $state(false);

  const categories = $derived([{ value: "", label: "No category" }, ...(g?.categories || []).map((c) => ({ value: c.id, label: c.name }))]);

  async function saveGeneral() {
    if (busy || !generalDirty) return;
    busy = true;
    try {
      if (nameChanged) await api.renameChannel(gid, ch.id, finalName);
      if (metaChanged) await api.setChannelMeta(gid, ch.id, ch.type || "", category, ch.position || 0, topic.trim());
      if (slowChanged) await api.setSlowMode(gid, ch.id, slow);
      if (viewChanged) await api.setChannelView(gid, ch.id, view);
      // 0 seconds is how the op says "no override" as well as "keep forever";
      // inheriting a guild that keeps forever IS keeping forever.
      if (retainChanged) await api.setRetention(gid, ch.id, retain < 0 ? 0 : retain);
      await refreshGuilds();
      base = { name: finalName, topic: topic.trim(), category, slow, view, retain };
      name = finalName;
      flash(`#${finalName} saved`, "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  // Deleting asks first, and comes back to where it was opened from: the
  // channel list in Guild settings, or nowhere.
  function remove() {
    const back = S.modalStack.at(-1);
    const fromHub = back?.kind === "guildChannels";
    const stack = S.modalStack.slice(0, -1);
    S.modal = {
      kind: "confirm",
      title: `Delete #${ch.name}?`,
      body: "This removes the channel and its messages for everyone.",
      confirmLabel: "Delete",
      onConfirm: async () => {
        try {
          await api.deleteChannel(gid, ch.id);
          await refreshGuilds();
          flash(`#${ch.name} deleted`, "success");
        } catch (err) {
          flash(err);
        }
        if (fromHub) {
          S.modalStack = stack;
          S.modal = back;
        } else {
          S.modal = null;
        }
      },
    };
  }

  const TABS = $derived([
    { id: "general", label: "General", icon: "gear" },
    ...(accessShown ? [{ id: "access", label: "Access", icon: "lock" }] : []),
  ]);
  function tabKey(e) {
    const d = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
    if (!d) return;
    e.preventDefault();
    const i = (TABS.findIndex((t) => t.id === tab) + d + TABS.length) % TABS.length;
    tab = TABS[i].id;
    e.currentTarget.parentElement.children[i]?.focus();
  }
</script>

<RailShell title={`#${ch?.name || "channel"}`} {onClose} size="l">
  <div class="head">
    <div class="ident">
      <span class="glyph"><Icon name={isVoice ? "speaker" : ch?.type === "forum" ? "forum" : ch?.type === "announcement" ? "megaphone" : hasLayout && view === "dashboard" ? "dashboard" : "hash"} size={16} /></span>
      {#if ch?.restricted}
        <button class="access-chip" onclick={() => (tab = "access")}>
          <Icon name="lock" size={11} />
          {ch.access ? ch.access[0].toUpperCase() + ch.access.slice(1) : "Restricted"}
        </button>
      {/if}
    </div>
    {#if TABS.length > 1}
      <div class="tabs" role="tablist" aria-label="Channel settings">
        {#each TABS as t (t.id)}
          <button
            role="tab"
            class="tab"
            class:on={tab === t.id}
            aria-selected={tab === t.id}
            tabindex={tab === t.id ? 0 : -1}
            onclick={() => (tab = t.id)}
            onkeydown={tabKey}
          >
            <Icon name={t.icon} size={14} />
            {t.label}
            {#if (t.id === "general" && generalDirty) || (t.id === "access" && accessDirty)}<i class="dirty" aria-label="unsaved"></i>{/if}
          </button>
        {/each}
      </div>
    {/if}
  </div>

  {#if tab === "access"}
    {#key ch.id}
      <AccessEditor channel={ch} onClose={() => onClose?.()} onDirty={(d) => (accessDirty = d)} />
    {/key}
  {:else}
    <!-- What the channel is, how it keeps its messages, and deleting it in a
         danger zone of its own. The two form sections sit flat on the page
         (cs-form): their fields are boxes already, and a card around boxes
         was a card in a card. -->
    <SettingsSection label="About">
    <div class="form cs-form">
      <TextRow
        label="Name"
        bind:value={name}
        maxlength={80}
        placeholder="channel-name"
        readonly={!canManage}
        hint={!isVoice && name.trim() && finalName !== name.trim() ? `Saved as #${finalName}` : ""}
      />
      {#if !isVoice}
        <TextRow
          label="Topic"
          bind:value={topic}
          multiline
          maxlength={1024}
          placeholder="What's this channel about?"
          readonly={!canManage}
          empty="No topic"
        />
      {/if}
      {#if !isThread}
        <div class="fld">
          <span class="lbl">Category</span>
          <Select label="Category" value={category} options={categories} disabled={!canManage} onPick={(v) => (category = v)} />
        </div>
      {/if}
    </div>
    </SettingsSection>

    {#if hasLayout}
      <SettingsSection label="Layout">
        <div class="form cs-form">
          <LayoutPick value={view} disabled={!canManage} onPick={(v) => (view = v)} />
          <span class="hint">
            For everyone in the guild. The grid holds panels made by people who manage this channel; anyone can switch to the
            timeline, and older Concord builds show only the timeline.
          </span>
        </div>
      </SettingsSection>
    {/if}

    {#if !isVoice || canRetain}
    <SettingsSection label="Messages">
    <div class="form cs-form">
      {#if !isVoice}
        <div class="fld">
          <span class="lbl">Slow mode</span>
          <Select
            label="Slow mode interval"
            value={slow}
            options={SLOW_OPTS.map(([secs, label]) => ({ value: secs, label }))}
            disabled={!canManage}
            onPick={(v) => (slow = Number(v))}
          />
          <span class="hint">One message per member per interval. Moderators are exempt.</span>
        </div>
      {/if}
      {#if canRetain}
        <div class="fld">
          <span class="lbl">Message history</span>
          <Select
            label="How long this channel keeps messages"
            value={retain}
            options={RETAIN.map((r) => ({ value: r.secs, label: r.label }))}
            onPick={(v) => (retain = Number(v))}
          />
          <span class="hint">
            {#if retain < 0}
              Follows the guild ({retainLabel(guildRetain)}).
            {:else if retain === 0}
              Nothing in this channel is removed by age, whatever the guild says.
            {:else}
              Every member's app prunes its own copy past {retainLabel(retain)}. No server enforces it: a modified app can keep whatever it likes.
            {/if}
          </span>
        </div>
      {/if}
    </div>
    </SettingsSection>
    {/if}

    {#if canManage}
      <SettingsSection label="Danger zone" tone="danger">
        <div class="danger-row">
          <span class="danger-text">
            <strong>Delete #{ch?.name}</strong>
            <span class="hint">Its messages go for every member. You are asked to confirm.</span>
          </span>
          <button class="ghost del" onclick={remove}><Icon name="trash" size={14} /> Delete channel</button>
        </div>
      </SettingsSection>
    {/if}

    <div class="actions">
      <span class="spacer"></span>
      <button class="ghost" onclick={() => onClose?.()}>{generalDirty ? "Cancel" : "Close"}</button>
      {#if canManage}
        <button class="primary" disabled={!generalDirty || busy} onclick={saveGeneral}>Save</button>
      {/if}
    </div>
  {/if}
</RailShell>

<style>
  .head {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding-bottom: var(--sp-1);
  }
  .ident {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-width: 0;
    color: var(--text-muted);
    font-size: var(--fs-small);
  }
  .glyph {
    display: grid;
    place-items: center;
    width: 24px;
    height: 24px;
    border-radius: var(--radius-sm, 6px);
    background: color-mix(in srgb, var(--text) 7%, transparent);
  }
  .access-chip {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
    max-width: 60%;
    height: 22px;
    padding: 0 9px 0 7px;
    margin-left: var(--sp-1);
    border: 1px solid color-mix(in srgb, var(--accent) 35%, var(--hairline));
    border-radius: 999px;
    background: color-mix(in srgb, var(--accent) 8%, transparent);
    color: var(--text);
    font-size: var(--fs-small);
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    cursor: pointer;
  }
  .access-chip :global(svg) {
    flex: none;
    color: var(--accent);
  }
  .tabs {
    display: flex;
    gap: var(--sp-1);
    border-bottom: 1px solid var(--hairline);
  }
  .tab {
    position: relative;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 36px;
    padding: 0 var(--sp-3);
    margin-bottom: -1px;
    border: 0;
    border-bottom: 2px solid transparent;
    border-radius: 0;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    font-weight: 500;
    cursor: pointer;
  }
  .tab:hover {
    color: var(--text);
  }
  .tab.on {
    color: var(--text);
    border-bottom-color: var(--accent);
  }
  .dirty {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent);
  }
  :global(.set-sec > .card:has(> .cs-form)) {
    padding: 0;
    background: none;
    border: none;
    border-radius: 0;
  }
  .form {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4, 20px);
    padding: var(--sp-1) 0 var(--sp-3);
  }
  .fld {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .lbl {
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  .hint {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .actions .spacer {
    flex: 1;
  }
  .danger-row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    flex-wrap: wrap;
  }
  .danger-text {
    flex: 1;
    min-width: 12rem;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .del {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--danger-text, var(--danger));
  }
</style>
