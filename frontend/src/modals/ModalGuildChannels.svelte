<script>
  // Guild settings › Channels: every channel in the guild, in the order the
  // sidebar draws them, under collapsible categories, with a sticky search.
  // A row is the channel's glyph and name, and a lock when not everyone can
  // see it; a tap opens the channel editor (ModalChannelSettings), where
  // deleting lives. Reorder mode drags a row within its category. Large
  // guilds open with the categories folded (docs/SETTINGS-DESIGN.md).
  //
  // Threads are left out: they belong to their forum, not to this list.
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import { S, activeGuild, reorderChannel } from "../lib/state.svelte.js";
  import { PERM, has } from "../lib/perms.js";
  import { ListRow, SearchField, StickyBar, SectionHeader, dragsort, WindowList, ReorderBar, NoResults, ToolButton } from "../lib/kit/index.js";

  let { onClose } = $props();

  const g = $derived(activeGuild());
  const canManage = $derived(!!g && (g.isOwner || has(g.myPerms || 0, PERM.MANAGE_CHANNELS)));

  const byPos = (a, b) => (a.position || 0) - (b.position || 0);
  const groups = $derived.by(() => {
    const chans = (g?.channels || []).filter((c) => !c.parent);
    const cats = [...(g?.categories || [])].sort(byPos);
    const out = [{ id: "", name: "No category", channels: chans.filter((c) => !c.category).sort(byPos) }];
    for (const cat of cats) out.push({ id: cat.id, name: cat.name, channels: chans.filter((c) => c.category === cat.id).sort(byPos) });
    return out.filter((grp) => grp.channels.length || grp.id);
  });

  const glyph = (c) => (c.type === "voice" ? "speaker" : c.type === "forum" ? "forum" : c.type === "announcement" ? "megaphone" : c.view === "dashboard" ? "dashboard" : "hash");

  // Only a restricted channel says who can see it; open is the default.
  const accessLabel = (c) => (c.access ? c.access[0].toUpperCase() + c.access.slice(1) : "Restricted");
  let q = $state("");
  let sorting = $state(false);
  const total = $derived(groups.reduce((n, grp) => n + grp.channels.length, 0));
  // Folded categories, by id. A guild past 40 channels opens folded.
  let folded = $state(null);
  $effect(() => {
    if (folded === null && g) folded = new Set(total > 40 ? groups.filter((grp) => grp.id).map((grp) => grp.id) : []);
  });
  const isOpen = (grp) => !!q.trim() || !folded?.has(grp.id);
  function toggle(grp) {
    const f = new Set(folded);
    f.has(grp.id) ? f.delete(grp.id) : f.add(grp.id);
    folded = f;
  }
  const visible = $derived.by(() => {
    const t = q.trim().toLowerCase().replace(/^#/, "");
    if (!t) return groups;
    return groups.map((grp) => ({ ...grp, channels: grp.channels.filter((c) => c.name.toLowerCase().includes(t)) })).filter((grp) => grp.channels.length);
  });

  function edit(c, tab = "general") {
    S.modalStack = [...S.modalStack, S.modal];
    S.modal = { kind: "channelSettings", channel: c, tab, from: "guildChannels" };
  }
  const phone = $derived(S.isMobile);
  function startSort() {
    sorting = true;
    q = "";
  }
  const pageMenu = $derived(phone && canManage && total > 1 && !sorting ? [{ label: "Reorder channels", icon: "move", onClick: startSort }] : null);
  // One flat list for the window: a header per category (uncategorised
  // channels come first and have none), then its rows when it is open.
  const flat = $derived.by(() => {
    const out = [];
    for (const grp of visible) {
      const open = isOpen(grp);
      if (grp.id) out.push({ k: "h:" + grp.id, h: true, grp, open });
      if (!open) continue;
      grp.channels.forEach((c, i) => out.push({ k: c.id, c, grp, i }));
      if (grp.id && !grp.channels.length) out.push({ k: "e:" + grp.id, e: true });
    }
    return out;
  });
  const rowH = $derived(phone ? 48 : 40);
  function moveIn(grp) {
    return (from, to) => reorderChannel(grp.channels[from], grp.id, to);
  }
  function addChannel() {
    S.modalStack = [];
    S.modal = { kind: "channel" };
  }
</script>

{#snippet newAction()}
  <button class="iconbtn" aria-label="New channel" title="New channel" onclick={addChannel}><Icon name="plus" size={20} /></button>
{/snippet}

<RailShell title="Channels" action={phone && canManage && !sorting ? newAction : undefined} menu={pageMenu} {onClose}>
  <div class="col">
    <StickyBar>
      {#if sorting}
        <ReorderBar what="channels" onDone={() => (sorting = false)} />
      {:else}
        <div class="bar">
          <div class="bar-s"><SearchField bind:value={q} label="Search channels" /></div>
          {#if !phone && canManage}
            {#if total > 1}<ToolButton icon="move" label="Reorder" onclick={startSort} />{/if}
            <ToolButton icon="plus" label="New channel" primary onclick={addChannel} />
          {/if}
        </div>
      {/if}
    </StickyBar>
    {#if flat.length}
      <WindowList items={flat} key={(it) => it.k} height={(it) => (it.h ? 40 : it.e ? 36 : rowH)} overscan={sorting ? 1e9 : 600} label="Channels" role="list">
        {#snippet row(it)}
          {#if it.h}
            <div class="hd" role="listitem">
              <SectionHeader
                label={it.grp.name}
                count={it.grp.channels.length}
                expanded={it.open}
                onToggle={q.trim() ? undefined : () => toggle(it.grp)}
              />
            </div>
          {:else if it.e}
            <p class="none" role="listitem">Empty</p>
          {:else}
            {@const c = it.c}
            <ListRow
              class="k-compact"
              data-channel={c.name}
              data-sort-row
              primary={c.name}
              meta={c.restricted ? accessLabel(c) : ""}
              chevron={!sorting}
              aria-label={sorting ? undefined : `Edit #${c.name}`}
              onTap={sorting ? undefined : () => edit(c)}
            >
              {#snippet leading()}<Icon name={glyph(c)} size={16} />{/snippet}
              {#snippet trailing()}
                {#if sorting}
                  <button class="iconbtn grip" aria-label={`Move #${c.name}`} use:dragsort={{ index: it.i, count: it.grp.channels.length, onMove: moveIn(it.grp) }}
                    ><Icon name="grip" size={18} /></button
                  >
                {:else if c.restricted}
                  <span class="lock" title="Not everyone can see this"><Icon name="lock" size={13} /></span>
                {/if}
              {/snippet}
            </ListRow>
          {/if}
        {/snippet}
      </WindowList>
    {:else}
      <NoResults query={q} onClear={() => (q = "")} />
    {/if}
  </div>
</RailShell>

<style>
  .col {
    display: flex;
    flex-direction: column;
    inline-size: 100%;
    max-inline-size: 640px;
  }
  .bar {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .bar-s {
    flex: 1;
    min-inline-size: 0;
  }
  .grip {
    inline-size: 44px;
    block-size: 44px;
    cursor: grab;
    color: var(--text-muted);
  }
  .hd {
    box-shadow: inset 0 1px 0 var(--border);
  }
  .col :global(.k-row.k-dragging) {
    position: relative;
    z-index: 3;
    background: var(--bg-elevated);
    box-shadow: var(--shadow-pop);
  }
  .lock {
    display: grid;
    color: var(--text-muted);
  }
  .none {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    min-block-size: 36px;
    box-sizing: border-box;
    color: var(--text-faint);
    font-size: var(--fs-compact);
  }
</style>
