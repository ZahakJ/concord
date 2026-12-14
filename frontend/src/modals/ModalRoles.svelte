<script>
  // Define guild roles: name, color, and a set of permissions. Requires the
  // "Manage roles" permission (the backend re-checks and enforces rank rules).
  import { tick } from "svelte";
  import RailShell from "./RailShell.svelte";
  import ConfirmDialog from "./ConfirmDialog.svelte";
  import Icon from "../Icon.svelte";
  import { S, activeGuild, refreshRightPanel, flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { PERM, PERM_LIST, PERM_ALL, has } from "../lib/perms.js";
  import { ListRow, SearchField, StickyBar, EmptyState, WindowList, ReorderBar, NoResults, ToolButton } from "../lib/kit/index.js";
  import { dragsort } from "../lib/kit/dragsort.js";
  import { reorderPlan, movableRange } from "../lib/rolesort.js";

  let { onClose } = $props();

  let roles = $state([]);
  let loading = $state(true);
  let editing = $state(null); // { id, name, color, perms, position }
  let busy = $state(false);

  async function load() {
    loading = true;
    try {
      roles = (await api.roles(S.activeGuildId)) || [];
    } catch (err) {
      flash(err);
    } finally {
      loading = false;
    }
  }

  function newRole() {
    const topPos = roles.reduce((m, r) => Math.max(m, r.position), 0);
    editing = { id: "", name: "", color: "#5865f2", perms: 0, position: topPos + 1 };
  }
  function edit(r) {
    editing = { ...r };
  }
  // Back swaps the editor for the list, which takes the focused Back button
  // with it; land on the role you were editing rather than nowhere.
  async function backToList() {
    const id = editing?.id;
    editing = null;
    await tick();
    const row = id && document.querySelector(`.k-row[data-role-id="${CSS.escape(id)}"]`);
    (row || document.querySelector(".k-row[data-role-id]"))?.focus({ preventScroll: true });
  }
  // A role can only carry permissions its maker holds (the core refuses the
  // rest). Ticking one you lack used to look fine and save nothing.
  const mine = $derived(activeGuild()?.isOwner ? PERM_ALL : activeGuild()?.myPerms || 0);
  function togglePerm(bit) {
    editing.perms = has(editing.perms, bit) ? editing.perms & ~bit : editing.perms | bit;
  }

  async function save() {
    if (!editing.name.trim() || busy) return;
    busy = true;
    try {
      await api.upsertRole(
        S.activeGuildId,
        editing.id,
        editing.name.trim(),
        editing.color,
        editing.perms,
        editing.position,
      );
      await load();
      await refreshRightPanel();
      editing = null;
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  // Deleting a role strips its permissions from everyone who holds it, and
  // there is no undo. It used to fire on the first tap of a control that was
  // invisible on a phone (see .del below) — the two halves of one accident.
  // Rendered locally rather than through S.modal, which would REPLACE this
  // panel and drop the settings back-stack on cancel.
  let confirmDel = $state(null);

  async function del(r) {
    confirmDel = null;
    busy = true;
    try {
      await api.deleteRole(S.activeGuildId, r.id);
      await load();
      await refreshRightPanel();
      if (editing?.id === r.id) editing = null;
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  // The list: highest first, searchable, and in reorder mode draggable. A
  // move rewrites only the roles between the old and new place, reusing their
  // own position numbers (lib/rolesort.js), so rank is never crossed.
  const ordered = $derived([...roles].sort((a, b) => b.position - a.position));
  let q = $state("");
  const shown = $derived.by(() => {
    const t = q.trim().toLowerCase();
    return t ? ordered.filter((r) => r.name.toLowerCase().includes(t)) : ordered;
  });
  const holders = $derived.by(() => {
    const n = new Map();
    for (const m of S.members || []) for (const id of m.roleIds || []) n.set(id, (n.get(id) || 0) + 1);
    return n;
  });
  const canManage = $derived(!!activeGuild()?.isOwner || has(mine, PERM.MANAGE_ROLES));
  const myTop = $derived.by(() => {
    const me = (S.members || []).find((m) => m.fingerprint === S.identity?.fingerprint);
    return Math.max(0, ...(me?.roleIds || []).map((id) => roles.find((r) => r.id === id)?.position || 0));
  });
  let sorting = $state(false);
  const phone = $derived(S.isMobile);
  const isAdmin = (r) => (r.perms & PERM_ALL) === PERM_ALL;
  function startSort() {
    sorting = true;
    q = "";
  }
  // On a phone the page's one action is New role, in the PageBar, and
  // Reorder sits in its overflow; the desktop labels both in the bar.
  const pageMenu = $derived(!editing && phone && canManage && roles.length > 1 && !sorting ? [{ label: "Reorder roles", icon: "move", onClick: startSort }] : null);
  function canDrag(i) {
    return !!movableRange(ordered, i, { isOwner: !!activeGuild()?.isOwner, top: myTop });
  }
  async function moveRole(from, to) {
    const range = movableRange(ordered, from, { isOwner: !!activeGuild()?.isOwner, top: myTop });
    if (!range) return;
    to = Math.max(range[0], Math.min(range[1], to));
    const plan = reorderPlan(ordered, from, to);
    if (!plan.length) return;
    for (const { role, position } of plan) role.position = position;
    roles = [...roles];
    busy = true;
    try {
      for (const { role, position } of plan) await api.upsertRole(S.activeGuildId, role.id, role.name, role.color, role.perms, position);
      await refreshRightPanel();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
      await load();
    }
  }

  load();
</script>

{#snippet newAction()}
  <button class="iconbtn" aria-label="New role" title="New role" onclick={newRole}><Icon name="plus" size={20} /></button>
{/snippet}

<RailShell
  title={editing ? (editing.id ? editing.name || "Role" : "New role") : "Roles"}
  action={!editing && phone && canManage && !sorting ? newAction : undefined}
  menu={pageMenu}
  {onClose}
>
  {#if editing}
    <div class="editor">
      <div class="field">
        <span class="muted" id="role-name-lbl">Role name</span>
        <div class="name-row">
          <input type="color" bind:value={editing.color} aria-label="Role colour" title="Role colour" />
          <input
            bind:value={editing.name}
            maxlength="32"
            placeholder="e.g. Moderator"
            aria-labelledby="role-name-lbl"
          />
        </div>
      </div>
      <div class="field">
        <span class="muted">Permissions</span>
        <div class="perms">
          {#each PERM_LIST as p (p.bit)}
            {@const on = has(editing.perms, p.bit)}
            {@const locked = !on && !has(mine, p.bit)}
            <button
              type="button"
              class="perm"
              class:on
              role="checkbox"
              aria-checked={on}
              disabled={locked}
              onclick={() => togglePerm(p.bit)}
            >
              <span class="box" aria-hidden="true"><Icon name="check" size={12} /></span>
              <span class="perm-text">
                <strong>{p.label}</strong>
                <span class="muted tiny">{locked ? "You can only grant permissions you have" : p.hint}</span>
              </span>
            </button>
          {/each}
        </div>
      </div>
      {#if editing.id}
        <button class="ghost danger del-role" onclick={() => (confirmDel = editing)}><Icon name="trash" size={14} /> Delete role</button>
      {/if}
      <div class="actions">
        <button class="ghost" onclick={backToList}>Back</button>
        <button class="primary" onclick={save} disabled={!editing.name.trim() || busy}>Save role</button>
      </div>
    </div>
  {:else}
    {#if loading}
      <p class="muted empty">Loading…</p>
    {:else if !roles.length}
      <EmptyState icon="spark" headline="No roles yet">
        {#snippet actions()}
          {#if canManage}<button class="primary" onclick={newRole}><Icon name="plus" size={14} /> New role</button>{/if}
        {/snippet}
      </EmptyState>
    {:else}
      <div class="col">
        <StickyBar>
          {#if sorting}
            <ReorderBar what="roles" onDone={() => (sorting = false)} />
          {:else}
            <div class="bar">
              <div class="bar-s"><SearchField bind:value={q} label="Search roles" /></div>
              {#if !phone && canManage}
                {#if roles.length > 1}<ToolButton icon="move" label="Reorder" onclick={startSort} />{/if}
                <ToolButton icon="plus" label="New role" primary onclick={newRole} />
              {/if}
            </div>
          {/if}
        </StickyBar>
        {#if shown.length}
          <WindowList items={shown} key={(r) => r.id} height={() => (phone ? 48 : 40)} overscan={sorting ? 1e9 : 600} label="Roles, highest first" role="list">
            {#snippet row(r, i)}
              {@const n = holders.get(r.id) || 0}
              <ListRow
                class="k-compact"
                data-role-id={r.id}
                data-sort-row
                primary={r.name}
                meta={String(n)}
                metaFaint={!n}
                metaTitle={`${n || "No"} ${n === 1 ? "member" : "members"}`}
                chevron={!sorting}
                aria-label={sorting ? undefined : `Edit ${r.name}`}
                onTap={sorting ? undefined : () => edit(r)}
              >
                {#snippet leading()}<span class="swatch" style="background:{r.color || 'var(--text-faint)'}"></span>{/snippet}
                {#snippet trailing()}
                  {#if !sorting && isAdmin(r)}
                    <span class="admin" title="Every permission"><Icon name="shield" size={14} /></span>
                  {:else if sorting}
                    {#if canDrag(i)}
                      <button class="iconbtn grip" aria-label={`Move ${r.name}`} use:dragsort={{ index: i, count: shown.length, onMove: moveRole }}><Icon name="grip" size={18} /></button>
                    {:else}
                      <span class="locked" title="Ranks above yours"><Icon name="lock" size={14} /></span>
                    {/if}
                  {/if}
                {/snippet}
              </ListRow>
            {/snippet}
          </WindowList>
        {:else}
          <NoResults query={q} onClear={() => (q = "")} />
        {/if}
      </div>
    {/if}
  {/if}
</RailShell>

{#if confirmDel}
  <ConfirmDialog
    title="Delete role?"
    body="“{confirmDel.name}” is removed from everyone who has it, along with the permissions it granted. This can't be undone."
    confirmLabel="Delete role"
    onConfirm={() => del(confirmDel)}
    onClose={() => (confirmDel = null)}
  />
{/if}

<style>
  .empty {
    font-size: var(--fs-ui);
    padding: 6px 2px;
  }
  .col {
    display: flex;
    flex-direction: column;
    inline-size: 100%;
    max-inline-size: 640px;
  }
  .col :global(.k-row.k-dragging) {
    position: relative;
    z-index: 3;
    background: var(--bg-elevated);
    box-shadow: var(--shadow-pop);
  }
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
  .swatch {
    inline-size: 14px;
    block-size: 14px;
    margin-inline: 5px;
    border-radius: 50%;
  }
  .admin {
    display: grid;
    color: var(--text-muted);
  }
  .grip {
    inline-size: 44px;
    block-size: 44px;
    cursor: grab;
    color: var(--text-muted);
  }
  .grip:active {
    cursor: grabbing;
  }
  .locked {
    display: grid;
    inline-size: 44px;
    place-items: center;
    color: var(--text-faint);
  }
  .del-role {
    align-self: flex-start;
    color: var(--danger-text);
  }
  .editor {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 5px;
    text-align: left;
  }
  .name-row {
    display: flex;
    gap: var(--sp-2);
    align-items: center;
  }
  .name-row input[type="color"] {
    width: 38px;
    height: 34px;
    padding: 2px;
    flex-shrink: 0;
  }
  .name-row input:not([type="color"]) {
    flex: 1;
  }
  .perms {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .perm {
    display: flex;
    align-items: center;
    gap: 10px;
    background: var(--bg-3);
    border: 1px solid transparent;
    color: var(--text);
    text-align: left;
    padding: 8px 10px;
    border-radius: var(--radius-sm);
  }
  .perm:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }
  .perm.on {
    border-color: var(--accent);
    background: var(--accent-soft);
  }
  /* The unticked state has to be DRAWN. This row used to mark "on" with a ✓
     glyph in a 16px column and "off" with 16px of nothing, on a --bg-3 ground
     that reads as the dialog's own surface — so seven permissions looked like
     seven paragraphs, and the only way to learn they were controls was to
     click one. An empty box says "this is a thing you tick" before it says
     anything about its state. */
  .box {
    flex: none;
    display: grid;
    place-items: center;
    width: 18px;
    height: 18px;
    border-radius: 5px;
    background: var(--bg-1);
    border: 1.5px solid color-mix(in srgb, var(--border) 90%, var(--text-faint));
    color: transparent;
    transition:
      background var(--dur-quick) ease,
      border-color var(--dur-quick) ease,
      color var(--dur-quick) ease;
  }
  .perm.on .box {
    background: var(--accent);
    border-color: var(--accent);
    color: var(--accent-fg);
  }
  :global(:root:not([data-phone])) .perm:hover .box {
    border-color: var(--accent);
  }


  .perm-text {
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .tiny {
    font-size: var(--fs-small);
  }
</style>
