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
  import { ListRow, SearchField, StickyBar, SectionHeader, dragsort } from "../lib/kit/index.js";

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

  const glyph = (c) => (c.type === "voice" ? "speaker" : c.type === "forum" ? "forum" : c.type === "announcement" ? "megaphone" : "hash");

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
  function moveIn(grp) {
    return (from, to) => reorderChannel(grp.channels[from], grp.id, to);
  }
  function addChannel() {
    S.modalStack = [];
    S.modal = { kind: "channel" };
  }
</script>

<RailShell title="Channels" lead={false} {onClose}>
  <StickyBar>
    <div class="bar">
      {#if sorting}
        <strong class="bar-t">Drag to reorder</strong>
        <button class="primary" onclick={() => (sorting = false)}>Done</button>
      {:else}
        <div class="bar-s"><SearchField bind:value={q} label="Search channels" /></div>
        {#if canManage && total > 1}
          <button class="iconbtn bar-b" aria-label="Reorder channels" title="Reorder" onclick={() => ((sorting = true), (q = ""))}><Icon name="move" size={18} /></button>
        {/if}
        {#if canManage}
          <button class="iconbtn bar-b" aria-label="New channel" title="New channel" onclick={addChannel}><Icon name="plus" size={18} /></button>
        {/if}
      {/if}
    </div>
  </StickyBar>

  <div class="groups">
  {#each visible as grp (grp.id)}
    {@const open = isOpen(grp)}
    <section class="grp">
      {#if grp.id || visible.length > 1}
        <SectionHeader label={grp.name} count={grp.channels.length} expanded={open} onToggle={q.trim() ? undefined : () => toggle(grp)} controls={`chs-${grp.id || "none"}`} />
      {/if}
      {#if open}
        <div class="rows" role={sorting ? "list" : "group"} id={`chs-${grp.id || "none"}`} aria-label={grp.name}>
          {#each grp.channels as c, i (c.id)}
            <ListRow
              class="k-compact"
              role={sorting ? "listitem" : "button"}
              data-channel={c.name}
              data-sort-row
              primary={c.name}
              meta={c.restricted ? accessLabel(c) : ""}
              aria-label={sorting ? undefined : `Edit #${c.name}`}
              onTap={sorting ? undefined : () => edit(c)}
            >
              {#snippet leading()}<Icon name={c.restricted ? "lock" : glyph(c)} size={16} />{/snippet}
              {#snippet trailing()}
                {#if sorting}
                  <button class="iconbtn grip" aria-label={`Move #${c.name}`} use:dragsort={{ index: i, count: grp.channels.length, onMove: moveIn(grp) }}
                    ><Icon name="grip" size={18} /></button
                  >
                {/if}
              {/snippet}
            </ListRow>
          {:else}
            <p class="none">Empty</p>
          {/each}
        </div>
      {/if}
    </section>
  {:else}
    <p class="none">No channel matches “{q}”.</p>
  {/each}
  </div>
</RailShell>

<style>
  .bar {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    min-block-size: 48px;
  }
  .bar-s {
    flex: 1;
    min-inline-size: 0;
  }
  .bar-t {
    flex: 1;
    font-size: var(--fs-ui);
  }
  .bar-b,
  .grip {
    inline-size: 44px;
    block-size: 44px;
  }
  .grip {
    cursor: grab;
    color: var(--text-muted);
  }
  .groups {
    display: flex;
    flex-direction: column;
  }
  .grp + .grp {
    border-block-start: 1px solid var(--border);
  }
  .grp {
    display: flex;
    flex-direction: column;
    min-inline-size: 0;
  }
  .rows {
    display: flex;
    flex-direction: column;
    margin-inline: calc(-1 * var(--sp-3));
  }
  .rows :global(.k-row) {
    content-visibility: auto;
    contain-intrinsic-size: auto 48px;
  }
  .rows :global(.k-row.k-dragging) {
    position: relative;
    z-index: 3;
    background: var(--bg-elevated);
    box-shadow: var(--shadow-pop);
    content-visibility: visible;
  }
  .none {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    color: var(--text-faint);
    font-size: var(--fs-compact);
  }
</style>
