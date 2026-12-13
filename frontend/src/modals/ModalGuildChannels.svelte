<script>
  // Guild settings › Channels: every channel in the guild, in the order the
  // sidebar draws them, under their categories. Each row says what the
  // channel is and who can see it, moves up and down within its category,
  // and opens the channel editor (ModalChannelSettings) — the same editor the
  // channel's own menu opens — on General or on Access. Deleting is in the
  // editor and on the row.
  //
  // Threads are left out: they belong to their forum, not to this list.
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import { S, activeGuild, refreshGuilds, flash, reorderChannel } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { PERM, has } from "../lib/perms.js";
  import { tooltip } from "../lib/tooltip.js";

  let { onClose } = $props();

  const g = $derived(activeGuild());
  const canManage = $derived(!!g && (g.isOwner || has(g.myPerms || 0, PERM.MANAGE_CHANNELS)));
  const accessOn = $derived(!!g?.channelAccess);

  const byPos = (a, b) => (a.position || 0) - (b.position || 0);
  const groups = $derived.by(() => {
    const chans = (g?.channels || []).filter((c) => !c.parent);
    const cats = [...(g?.categories || [])].sort(byPos);
    const out = [{ id: "", name: "No category", channels: chans.filter((c) => !c.category).sort(byPos) }];
    for (const cat of cats) out.push({ id: cat.id, name: cat.name, channels: chans.filter((c) => c.category === cat.id).sort(byPos) });
    return out.filter((grp) => grp.channels.length || grp.id);
  });

  const glyph = (c) => (c.type === "voice" ? "speaker" : c.type === "forum" ? "forum" : c.type === "announcement" ? "megaphone" : "hash");
  const accessLabel = (c) => (c.restricted ? (c.access ? c.access[0].toUpperCase() + c.access.slice(1) : "Restricted") : "Everyone");

  function edit(c, tab = "general") {
    S.modalStack = [...S.modalStack, S.modal];
    S.modal = { kind: "channelSettings", channel: c, tab, from: "guildChannels" };
  }
  async function move(c, grp, d) {
    const i = grp.channels.findIndex((x) => x.id === c.id);
    const j = i + d;
    if (j < 0 || j >= grp.channels.length) return;
    await reorderChannel(c, grp.id, j);
  }
  function remove(c) {
    const here = S.modal;
    const stack = S.modalStack;
    S.modalStack = [...stack, here];
    S.modal = {
      kind: "confirm",
      title: `Delete #${c.name}?`,
      body: "This removes the channel and its messages for everyone.",
      confirmLabel: "Delete",
      onConfirm: async () => {
        try {
          await api.deleteChannel(g.id, c.id);
          await refreshGuilds();
          flash(`#${c.name} deleted`, "success");
        } catch (err) {
          flash(err);
        }
        S.modalStack = stack;
        S.modal = here;
      },
    };
  }
  function addChannel() {
    S.modalStack = [];
    S.modal = { kind: "channel" };
  }
</script>

<RailShell title="Channels" {onClose}>
  <div class="intro">
    <p>Every channel in <strong>{g?.name}</strong>, in sidebar order. Open one to change its name, topic, category or who can see it.</p>
    {#if canManage}
      <button class="ghost add" onclick={addChannel}><Icon name="plus" size={14} /> New channel</button>
    {/if}
  </div>

  {#each groups as grp (grp.id)}
    <section class="grp" aria-label={grp.name}>
      <h3 class="cat">{grp.name}</h3>
      {#if !grp.channels.length}
        <p class="empty-cat">No channels in this category.</p>
      {/if}
      <ul class="rows">
        {#each grp.channels as c, i (c.id)}
          <li class="row" data-channel={c.name}>
            <button class="main" onclick={() => edit(c)} aria-label={`Edit #${c.name}`}>
              <span class="glyph"><Icon name={glyph(c)} size={15} /></span>
              <span class="text">
                <span class="name">{c.name}</span>
                {#if c.topic}<span class="topic">{c.topic}</span>{/if}
              </span>
            </button>
            {#if accessOn || c.restricted}
              <button
                class="access"
                class:restricted={c.restricted}
                use:tooltip={`Who can see #${c.name}`}
                aria-label={`Who can see #${c.name}: ${accessLabel(c)}`}
                onclick={() => edit(c, "access")}
              >
                <Icon name={c.restricted ? "lock" : "globe"} size={11} />
                <span class="access-text">{accessLabel(c)}</span>
              </button>
            {/if}
            {#if canManage}
              <span class="tools">
                <button class="iconbtn" aria-label={`Move #${c.name} up`} disabled={i === 0} use:tooltip={"Move up"} onclick={() => move(c, grp, -1)}>
                  <span class="up"><Icon name="chevron" size={14} /></span>
                </button>
                <button
                  class="iconbtn"
                  aria-label={`Move #${c.name} down`}
                  disabled={i === grp.channels.length - 1}
                  use:tooltip={"Move down"}
                  onclick={() => move(c, grp, 1)}
                >
                  <span class="down"><Icon name="chevron" size={14} /></span>
                </button>
                <button class="iconbtn danger-ic" aria-label={`Delete #${c.name}`} use:tooltip={"Delete"} onclick={() => remove(c)}>
                  <Icon name="trash" size={14} />
                </button>
              </span>
            {/if}
          </li>
        {/each}
      </ul>
    </section>
  {/each}
</RailShell>

<style>
  .intro {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding-bottom: var(--sp-2);
  }
  .intro p {
    flex: 1;
    margin: 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .intro strong {
    color: var(--text);
    font-weight: 600;
  }
  .add {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .grp {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding-top: var(--sp-3);
  }
  .cat {
    margin: 0;
    padding: 0 var(--sp-2);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .empty-cat {
    margin: 0;
    padding: var(--sp-1) var(--sp-2);
    font-size: var(--fs-small);
    color: var(--text-faint, var(--text-muted));
  }
  .rows {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    border: 1px solid var(--hairline);
    border-radius: var(--radius-md);
    overflow: hidden;
  }
  .rows:empty {
    display: none;
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: 52px;
    padding: 0 var(--sp-2) 0 0;
    background: color-mix(in srgb, var(--text) 2%, transparent);
  }
  .row + .row {
    border-top: 1px solid var(--hairline);
  }
  .row:hover {
    background: color-mix(in srgb, var(--text) 5%, transparent);
  }
  .main {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    align-self: stretch;
    padding: 0 var(--sp-3);
    border: 0;
    border-radius: 0;
    background: transparent;
    color: var(--text);
    font-weight: 400;
    text-align: start;
    cursor: pointer;
  }
  .glyph {
    flex: none;
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: var(--radius-sm, 6px);
    color: var(--text-muted);
    background: color-mix(in srgb, var(--text) 7%, transparent);
  }
  .text {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .name {
    font-size: var(--fs-ui);
    font-weight: 500;
  }
  .topic {
    font-size: var(--fs-small);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .access {
    flex: 0 1 auto;
    min-width: 0;
    max-width: 220px;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    height: 22px;
    padding: 0 9px 0 7px;
    border: 1px solid var(--hairline);
    border-radius: 999px;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-small);
    font-weight: 500;
    cursor: pointer;
  }
  .access.restricted {
    color: var(--text);
    border-color: color-mix(in srgb, var(--accent) 35%, var(--hairline));
    background: color-mix(in srgb, var(--accent) 8%, transparent);
  }
  .access.restricted :global(svg) {
    color: var(--accent);
  }
  .access :global(svg) {
    flex: none;
  }
  .access-text {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .tools {
    flex: none;
    display: flex;
    align-items: center;
    gap: 2px;
  }
  .up,
  .down {
    display: inline-flex;
  }
  .up {
    transform: rotate(-90deg);
  }
  .down {
    transform: rotate(90deg);
  }
  .danger-ic:hover {
    color: var(--danger-text, var(--danger));
  }
</style>
