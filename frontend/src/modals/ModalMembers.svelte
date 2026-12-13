<script>
  // People → Members. The only way to act on a person used to be finding their
  // avatar in the right-hand sidebar. With three members that is fine; with
  // three hundred there was no search, no filter by role, no bulk assignment,
  // and no answer to "who holds Manage Messages?" short of opening every card.
  //
  // The table is the answer to both questions an organizer actually asks: WHO
  // IS HERE, and WHO CAN DO WHAT. Everything it does is a call the app already
  // made from somewhere else — the row overflow is the same shared moderation
  // menu the card's ⋯ and the member list's right-click render.
  import { mutedTitle } from "../lib/muteend.js";
  import RailShell from "./RailShell.svelte";
  import { humanError } from "../lib/errors.js";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import Select from "../Select.svelte";
  import {
    S,
    activeGuild,
    flash,
    refreshRightPanel,
    openContextMenu,
    openProfilePopover,
  } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { PERM, PERM_LIST, has } from "../lib/perms.js";
  import { moderationItems } from "../lib/moderation.svelte.js";
  import { longpress, haptic } from "../lib/touch.js";
  import { syncLayer } from "../lib/navstack.svelte.js";

  let { onClose } = $props();

  const g = $derived(activeGuild());
  const canAssign = $derived(!!g && (g.isOwner || has(g.myPerms || 0, PERM.MANAGE_ROLES)));

  let q = $state("");
  let sortKey = $state("name");
  let sortDir = $state(1);
  let roleFilter = $state(""); // "" all · a role id · "none" · a permission bit
  let picked = $state(new Set());
  let bulkRoleID = $state("");
  let busy = $state(false);

  const roles = $derived(S.roles || []);
  const roleName = (id) => roles.find((r) => r.id === id)?.name || "";

  // The fingerprint arrives space-grouped; this is the short form a moderator
  // reads aloud, and the whole string is what Copy puts on the clipboard.
  const shortFpr = (f) => (f || "").replace(/\s+/g, "").slice(0, 12).replace(/(.{4})/g, "$1 ").trim();

  const rows = $derived.by(() => {
    const needle = q.trim().toLowerCase();
    let out = (S.members || []).filter((m) => {
      if (needle) {
        const hay = `${m.name || ""} ${m.username || ""} ${m.fingerprint || ""}`.toLowerCase();
        if (!hay.includes(needle)) return false;
      }
      if (roleFilter === "none") return !(m.roleIds || []).length && !m.isOwner;
      if (roleFilter.startsWith("perm:")) {
        const bit = Number(roleFilter.slice(5));
        return m.isOwner || has(m.perms || 0, bit);
      }
      if (roleFilter) return (m.roleIds || []).includes(roleFilter);
      return true;
    });
    const rank = (m) => (m.isOwner ? 2 : m.isHeir ? 1 : 0);
    out = [...out].sort((a, b) => {
      let d = 0;
      if (sortKey === "name") d = (a.name || "").localeCompare(b.name || "");
      else if (sortKey === "roles") d = (a.roleIds || []).length - (b.roleIds || []).length;
      else if (sortKey === "rank") d = rank(a) - rank(b);
      else if (sortKey === "fpr") d = (a.fingerprint || "").localeCompare(b.fingerprint || "");
      return d * sortDir || (a.name || "").localeCompare(b.name || "");
    });
    return out;
  });

  function sortBy(k) {
    if (sortKey === k) sortDir = -sortDir;
    else ((sortKey = k), (sortDir = 1));
  }

  function toggle(fpr) {
    const next = new Set(picked);
    if (next.has(fpr)) next.delete(fpr);
    else next.add(fpr);
    picked = next;
  }
  function toggleAll() {
    picked = picked.size === rows.length ? new Set() : new Set(rows.map((m) => m.fingerprint));
  }

  // Bulk grant/revoke walks the same AssignRole the profile card calls, one op
  // per member. Sequential on purpose: each is a signed governance op with a
  // sequence number, and firing forty in parallel would make forty ops racing
  // for the same next Seq.
  async function bulkRole(roleID, add) {
    if (!roleID || !picked.size || busy) return;
    busy = true;
    let ok = 0;
    const failed = [];
    for (const fpr of picked) {
      try {
        await api.assignRole(S.activeGuildId, fpr, roleID, add);
        ok++;
      } catch (err) {
        failed.push(humanError(err));
      }
    }
    await refreshRightPanel();
    busy = false;
    picked = new Set();
    if (failed.length) flash(failed[0]);
    else flash(`${add ? "Gave" : "Took"} ${roleName(roleID)} ${add ? "to" : "from"} ${ok} member${ok === 1 ? "" : "s"}`, "success");
  }

  // ---- the phone's list ----
  // A phone gets a native list, not the table: one row per member, roles on
  // the secondary line, filter chips for the common filters. Selecting is a
  // mode, entered by a long-press, with an action bar in place of the search;
  // outside it a tap opens the member's actions and no checkbox is drawn.
  const phone = $derived(S.isMobile);
  const selecting = $derived(phone && picked.size > 0);
  syncLayer("members-select", () => selecting, () => (picked = new Set()));
  let pressedAt = 0;
  function longRow(m, el) {
    if (!canAssign) return rowMenu(el, m);
    pressedAt = Date.now();
    haptic("medium");
    toggle(m.fingerprint);
  }
  function tapRow(m, el) {
    // The click a lifted long-press synthesizes is not a second tap.
    if (Date.now() - pressedAt < 600) return;
    if (selecting) toggle(m.fingerprint);
    else rowMenu(el, m);
  }
  function roleMenu(el, add) {
    openContextMenu(
      { preventDefault() {}, stopPropagation() {} },
      roles.map((r) => ({ label: r.name, onClick: () => bulkRole(r.id, add) })),
      { title: add ? "Give role" : "Take role", anchorEl: el },
    );
  }
  const standing = (m) =>
    [
      m.isOwner && "Owner",
      m.isHeir && "Heir",
      m.pending && "Invited",
      m.mutedUntil > Date.now() / 1000 && "Muted",
    ].filter(Boolean);
  const secondLine = (m) => {
    const rs = (m.roleIds || []).map(roleName).filter(Boolean);
    if (rs.length) return rs.join(", ");
    return m.username && m.username !== m.name ? m.username : "";
  };
  const chips = $derived([
    { value: "", label: "Everyone", n: S.members.length },
    { value: "none", label: "No role" },
    ...roles.map((r) => ({ value: r.id, label: r.name, color: r.color })),
  ]);

  function rowMenu(el, m) {
    const items = moderationItems(m);
    const extra = [
      { label: "View profile", icon: "members", onClick: () => openProfilePopover(m.fingerprint, el) },
      {
        label: "Copy fingerprint",
        icon: "copy",
        onClick: () => {
          navigator.clipboard?.writeText(m.fingerprint);
          flash("Fingerprint copied", "success");
        },
      },
    ];
    const all = items.length
      ? [{ header: true, label: m.name || "Member" }, ...extra, { sep: true }, ...items]
      : [{ header: true, label: m.name || "Member" }, ...extra];
    // Anchor to the button's box, not a point on its corner: a zero-size
    // point at the right edge hung the menu into the dim and made the ⋯
    // look like it had opened the wrong thing.
    openContextMenu({ preventDefault() {}, stopPropagation() {} }, all, {
      title: m.name,
      anchorEl: el,
      align: "end",
      rowEl: el,
    });
  }
</script>

<RailShell title="Members" wide {onClose}>
  {#if selecting}
    <!-- The contextual action bar: it stands where the search was. -->
    <div class="cab" role="toolbar" aria-label="Selection">
      <button class="cab-x" aria-label="Leave select mode" onclick={() => (picked = new Set())}>
        <Icon name="close" size={18} />
      </button>
      <strong class="cab-n">{picked.size} selected</strong>
      <button class="cab-b" onclick={toggleAll}>{picked.size === rows.length ? "None" : "All"}</button>
      <button class="cab-b" disabled={busy || !roles.length} onclick={(e) => roleMenu(e.currentTarget, true)}>Give role</button>
      <button class="cab-b" disabled={busy || !roles.length} onclick={(e) => roleMenu(e.currentTarget, false)}>Take role</button>
    </div>
  {:else if phone}
    <label class="search">
      <Icon name="search" size={16} />
      <input bind:value={q} placeholder="Search members" aria-label="Search members" data-no-initial-focus />
    </label>
  {:else}
  <div class="bar">
    <label class="search">
      <Icon name="search" size={14} />
      <input
        bind:value={q}
        placeholder="Search name or fingerprint"
        aria-label="Search members"
        data-no-initial-focus
      />
    </label>
    <div class="filt">
      <Select
        label="Filter members"
        value={roleFilter}
        onPick={(v) => (roleFilter = v)}
        options={[
          { value: "", label: `Everyone (${S.members.length})` },
          { value: "none", label: "No role" },
          ...roles.map((r) => ({ value: r.id, label: r.name })),
          ...PERM_LIST.map((p) => ({ value: `perm:${p.bit}`, label: `Can ${p.label.toLowerCase()}` })),
        ]}
      />
    </div>
  </div>

  {/if}
  {#if phone}
  <!-- Kept under the action bar too, so the sheet does not jump. -->
    <div class="chips" role="radiogroup" aria-label="Filter members">
      {#each chips as c (c.value)}
        <button class="chip" role="radio" aria-checked={roleFilter === c.value} onclick={() => (roleFilter = c.value)}>
          {#if c.color}<span class="chip-dot" style="--rc:{c.color}"></span>{/if}
          {c.label}{#if c.n != null}<span class="chip-n">{c.n}</span>{/if}
        </button>
      {/each}
    </div>
  {/if}

  {#if canAssign && picked.size > 0 && !phone}
    <!-- The bulk bar only exists while a selection does; a permanently parked
         row of disabled controls reads as broken. -->
    <div class="bulk" role="group" aria-label="Bulk role actions">
      <strong>{picked.size} selected</strong>
      <Select
        label="Role to grant or revoke"
        placeholder="Choose a role…"
        value={bulkRoleID}
        onPick={(v) => (bulkRoleID = v)}
        options={[{ value: "", label: "Choose a role…" }, ...roles.map((r) => ({ value: r.id, label: r.name }))]}
      />
      <button class="primary" disabled={busy || !bulkRoleID} onclick={() => bulkRole(bulkRoleID, true)}>
        Grant
      </button>
      <button class="ghost" disabled={busy || !bulkRoleID} onclick={() => bulkRole(bulkRoleID, false)}>
        Revoke
      </button>
      <button class="ghost" onclick={() => (picked = new Set())}>Clear</button>
    </div>
  {/if}

  {#if !rows.length}
    <p class="muted empty">
      {q.trim() || roleFilter ? "Nobody here matches that." : "Nobody else is in this guild yet."}
    </p>
  {:else if phone}
    <div class="m-list" role="list">
      {#each rows as m (m.fingerprint)}
        {@const two = secondLine(m)}
        {@const tags = standing(m)}
        <div
          class="m-row"
          class:sel={picked.has(m.fingerprint)}
          role="listitem"
          data-menu-row
          use:longpress={{ handler: (e) => longRow(m, e?.target?.closest?.(".m-row")) }}
          onclick={(e) => tapRow(m, e.currentTarget)}
          onkeydown={(e) => (e.key === "Enter" || e.key === " ") && (e.preventDefault(), tapRow(m, e.currentTarget))}
          tabindex="0"
        >
          {#if selecting}
            <span class="m-check" role="checkbox" aria-checked={picked.has(m.fingerprint)} aria-label={`Select ${m.name || "member"}`}>
              {#if picked.has(m.fingerprint)}<Icon name="check" size={16} />{/if}
            </span>
          {:else}
            <Avatar name={m.name || m.fingerprint} image={m.avatar} emoji={m.emoji} color={m.color} size={40} />
          {/if}
          <span class="m-txt">
            <span class="m-1">{m.name || "Unknown"}</span>
            {#if two}<span class="m-2">{two}</span>{/if}
          </span>
          {#if tags.length}<span class="m-meta" title={tags.includes("Muted") ? mutedTitle(m.mutedUntil) : undefined}>{tags.join(" · ")}</span>{/if}
        </div>
      {/each}
    </div>
    {#if rows.length !== S.members.length}<p class="muted foot">{rows.length} of {S.members.length}</p>{/if}
  {:else}
    <div class="tbl-wrap">
      <table class="tbl">
        <thead>
          <tr>
            {#if canAssign}
              <th class="pick">
                <input
                  type="checkbox"
                  checked={picked.size === rows.length && rows.length > 0}
                  onchange={toggleAll}
                  aria-label="Select every listed member"
                />
              </th>
            {/if}
            <th><button class="sortbtn" onclick={() => sortBy("name")}>Name{sortKey === "name" ? (sortDir > 0 ? " ↑" : " ↓") : ""}</button></th>
            <th><button class="sortbtn" onclick={() => sortBy("roles")}>Roles{sortKey === "roles" ? (sortDir > 0 ? " ↑" : " ↓") : ""}</button></th>
            <th><button class="sortbtn" onclick={() => sortBy("rank")}>Standing{sortKey === "rank" ? (sortDir > 0 ? " ↑" : " ↓") : ""}</button></th>
            <th class="fpr"><button class="sortbtn" onclick={() => sortBy("fpr")}>Fingerprint{sortKey === "fpr" ? (sortDir > 0 ? " ↑" : " ↓") : ""}</button></th>
            <th class="act">Actions</th>
          </tr>
        </thead>
        <tbody>
          {#each rows as m (m.fingerprint)}
            <tr class:sel={picked.has(m.fingerprint)} data-menu-row>
              {#if canAssign}
                <td class="pick">
                  <input
                    type="checkbox"
                    checked={picked.has(m.fingerprint)}
                    onchange={() => toggle(m.fingerprint)}
                    aria-label={`Select ${m.name || "member"}`}
                  />
                </td>
              {/if}
              <td class="who">
                <span class="who-in">
                  <Avatar name={m.name || m.fingerprint} image={m.avatar} emoji={m.emoji} color={m.color} size={24} />
                  <span class="nm">
                    <span class="n1">{m.name || "Unknown"}</span>
                    {#if m.username && m.username !== m.name}
                      <span class="n2">{m.username}</span>
                    {/if}
                  </span>
                </span>
              </td>
              <td class="roles">
                {#if m.roleIds?.length}
                  {#each m.roleIds as rid (rid)}
                    {@const r = roles.find((x) => x.id === rid)}
                    {#if r}
                      <span class="pill" style="--rc:{r.color || 'var(--accent)'}">{r.name}</span>
                    {/if}
                  {/each}
                {:else}
                  <span class="none">—</span>
                {/if}
              </td>
              <td class="rank">
                {#if m.isOwner}<span class="badge owner">Owner</span>{/if}
                {#if m.isHeir}<span class="badge heir">Heir</span>{/if}
                {#if m.pending}<span class="badge">Invited</span>{/if}
                {#if m.mutedUntil > Date.now() / 1000}<span class="badge muted-b" title={mutedTitle(m.mutedUntil)}>Muted</span>{/if}
              </td>
              <td class="fpr">
                <button
                  class="fprbtn"
                  title="Copy the full fingerprint"
                  onclick={() => {
                    navigator.clipboard?.writeText(m.fingerprint);
                    flash("Fingerprint copied", "success");
                  }}
                >
                  {shortFpr(m.fingerprint)}… <Icon name="copy" size={11} />
                </button>
              </td>
              <td class="act">
                <button
                  class="dots"
                  aria-label={`Actions for ${m.name || "member"}`}
                  onclick={(e) => rowMenu(e.currentTarget, m)}
                >
                  <Icon name="dots" size={15} />
                </button>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if rows.length !== S.members.length}<p class="muted foot">{rows.length} of {S.members.length} shown</p>{/if}
  {/if}
</RailShell>

<style>
  .bar {
    display: flex;
    gap: var(--sp-2);
    align-items: center;
  }
  /* Fixed, not content-sized: a picker that resizes the search box beside it
     every time you change the filter is a moving target. */
  .filt {
    flex: none;
    width: 172px;
  }
  /* Same species as the filter beside it (Select's .pick) and as every other
     field: a recessed well, quiet hairline. The inner <input> must not wear
     the global 3px accent halo — that halo plus this label's own border was
     a selected-looking ring around the search the moment the dialog opened
     (Modal focuses the first field). */
  .search {
    flex: 1;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: 32px;
    padding: 0 12px;
    background: var(--bg-input);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    color: var(--text-faint);
    transition:
      border-color var(--dur-standard) ease,
      background var(--dur-standard) ease;
  }
  .search:focus-within {
    border-color: var(--accent-hover);
  }
  .search input {
    flex: 1;
    width: auto;
    min-width: 0;
    border: 0;
    background: transparent;
    box-shadow: none;
    padding: 7px 0;
  }
  .search input:focus,
  .search input:focus-visible {
    outline: none;
    border: 0;
    box-shadow: none;
    background: transparent;
  }
  .bulk {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
    padding: 8px 10px;
    background: var(--bg-3);
    border-radius: var(--radius-sm);
    font-size: var(--fs-small);
  }
  /* The role picker in the bulk bar is one control among four in a tight row;
     it takes the width it needs and no more. */
  .bulk :global(.menu-root) {
    min-width: 160px;
  }
  .bulk button {
    padding: 5px 11px;
    font-size: var(--fs-small);
  }
  /* The scroller is the WRAPPER, not the table: `overflow` on a flex child
     zeroes its automatic minimum size, which is how a table inside a sheet
     collapsed to an 8px sliver once before.
     It is also the query CONTAINER. Six columns wanted 489px and the box gave
     them 416, so 73px was off the right edge with no scrollbar drawn to say so
     — and what was off the edge was the ⋯ carrying Make admin / Mute / Kick /
     Ban, which is the entire reason a moderator opens this screen. A viewport
     media query is the wrong instrument (it cannot see the rail beside it, or
     the app's own zoom); the wrapper measures itself. */
  .tbl-wrap {
    flex: none;
    overflow-x: auto;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    container-type: inline-size;
    container-name: memtbl;
  }
  /* Fingerprint gives way first, and it is the right one to lose: it is key
     material a moderator READS, and this table exists to ACT. It is still one
     click away on the row's own menu (Copy fingerprint) and on the profile
     card. Actions never gives way — it pins to the right edge instead. */
  @container memtbl (max-width: 560px) {
    .fpr {
      display: none;
    }
  }
  /* On a phone the table becomes a list: name and standing on one line, the
     role chips under them, the ⋯ pinned to the trailing edge. Nothing scrolls
     sideways and nothing is cut off. */
  @container memtbl (max-width: 460px) {
    thead {
      display: none;
    }
    table,
    tbody {
      display: block;
    }
    tbody tr {
      display: grid;
      grid-template-columns: auto minmax(0, 1fr) auto;
      grid-template-areas: "pick who act" "pick roles act" "pick rank act";
      align-items: center;
      column-gap: var(--sp-2);
      padding: var(--sp-2) var(--sp-3);
      border-bottom: 1px solid var(--hairline);
    }
    tbody tr:last-child {
      border-bottom: 0;
    }
    tbody td {
      display: block;
      padding: 0;
      border: 0;
    }
    td.pick {
      grid-area: pick;
    }
    td.who {
      grid-area: who;
    }
    td.roles {
      grid-area: roles;
    }
    td.rank {
      grid-area: rank;
    }
    td.rank:empty {
      display: none;
    }
    td.act {
      grid-area: act;
    }
  }
  @media (max-width: 768px) {
    .bar {
      flex-wrap: wrap;
    }
    .search,
    .filt {
      flex: 1 1 100%;
      width: 100%;
    }
  }
  table {
    width: 100%;
    border-collapse: collapse;
    font-size: var(--fs-small);
  }
  th {
    text-align: left;
    font-weight: 600;
    color: var(--text-muted);
    background: var(--bg-2);
    white-space: nowrap;
  }
  th,
  td {
    padding: 7px 10px;
    border-bottom: 1px solid color-mix(in srgb, var(--border) 55%, transparent);
    vertical-align: middle;
  }
  tbody tr:last-child td {
    border-bottom: 0;
  }
  tbody tr:hover {
    background: var(--bg-2);
  }
  tbody tr.sel {
    background: var(--accent-soft);
  }
  .sortbtn {
    background: none;
    border: 0;
    padding: 0;
    font: inherit;
    color: inherit;
    font-weight: 600;
  }
  .sortbtn:hover {
    color: var(--text);
  }
  .pick {
    width: 30px;
  }
  /* The cell stays a table cell — a flex td leaves the table's row model,
     drawing its own divider at its own height (about 10px above the row's)
     and ignoring the row's vertical centring. The flex lives inside it. */
  .who-in {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-width: 0;
  }
  .nm {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .n1 {
    font-size: var(--fs-ui);
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .n2 {
    color: var(--text-faint);
  }
  .roles {
    max-width: 260px;
  }
  .pill {
    display: inline-block;
    margin: 1px 3px 1px 0;
    padding: 2px 7px;
    border-radius: 999px;
    font-size: var(--fs-small);
    /* A quiet chip in ink; the role's colour is a dot, so a dark role colour
       never decides whether the name can be read. */
    color: var(--text);
    border: none;
    background: var(--bg-3);
  }
  .pill::before {
    content: "";
    display: inline-block;
    width: 6px;
    height: 6px;
    margin-right: 5px;
    border-radius: 50%;
    background: var(--rc);
    vertical-align: 1px;
  }
  .none {
    color: var(--text-faint);
  }
  .badge {
    display: inline-block;
    margin-right: var(--sp-1);
    padding: 1px 6px;
    border-radius: var(--radius-sm);
    font-size: var(--fs-small);
    background: var(--bg-3);
    color: var(--text-muted);
    white-space: nowrap;
  }
  .badge.owner {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
    color: var(--accent-hover);
  }
  .badge.heir {
    background: color-mix(in srgb, var(--warn) 20%, transparent);
    color: var(--warn-text);
  }
  .badge.muted-b {
    background: color-mix(in srgb, var(--danger) 16%, transparent);
    color: var(--danger-text);
  }
  td.fpr {
    white-space: nowrap;
  }
  .fprbtn {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    white-space: nowrap;
    background: none;
    border: 0;
    padding: 0;
    font-family: var(--font-mono, monospace);
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .fprbtn:hover {
    color: var(--text);
  }
  /* Pinned to the right edge so that whatever else scrolls, the thing you came
     to press is on screen. The row's own tint is translucent (accent-soft is a
     color-mix into transparent), so it is painted as a layer OVER the dialog's
     opaque ground rather than as a background colour — otherwise a scrolled
     name would read straight through the pinned cell. */
  .act {
    width: 52px;
    text-align: right;
    position: sticky;
    right: 0;
    background-color: var(--bg-elevated);
    background-image: linear-gradient(var(--rowbg, transparent), var(--rowbg, transparent));
    border-left: 1px solid color-mix(in srgb, var(--border) 55%, transparent);
  }
  th.act {
    background-color: var(--bg-2);
    background-image: none;
    text-align: right;
  }
  tbody tr {
    --rowbg: transparent;
  }
  tbody tr:hover {
    --rowbg: var(--bg-2);
  }
  tbody tr.sel {
    --rowbg: var(--accent-soft);
  }
  /* A visible affordance, not a hover reveal: the row's only way to act on a
     person must not be invisible until a pointer finds it (and a finger never
     hovers). */
  .dots {
    width: 32px;
    height: 32px;
    display: inline-grid;
    place-items: center;
    background: transparent;
    border: none;
    color: var(--text-muted);
    border-radius: 50%;
  }
  .dots:hover,
  :global(tr[data-menu-target]) .dots {
    background: var(--bg-3);
    color: var(--text);
  }
  .foot {
    font-size: var(--fs-small);
    line-height: 1.5;
    margin: 0;
  }
  .empty {
    text-align: center;
    padding: var(--sp-5) 0;
  }

  /* ---- the phone's list (S.isMobile only) ---- */
  .chips {
    display: flex;
    gap: var(--sp-2);
    overflow-x: auto;
    scrollbar-width: none;
    margin: 0 calc(-1 * var(--sp-1));
    padding: 0 var(--sp-1);
  }
  .chips::-webkit-scrollbar {
    display: none;
  }
  .chip {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: 32px;
    padding: 0 var(--sp-3);
    border-radius: var(--radius-pill, 999px);
    border: 1px solid var(--border-strong);
    background: transparent;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    font-weight: 500;
    white-space: nowrap;
  }
  .chip[aria-checked="true"] {
    border-color: transparent;
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .chip-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--rc);
  }
  .chip-n {
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .chip[aria-checked="true"] .chip-n {
    color: inherit;
  }
  .m-list {
    display: flex;
    flex-direction: column;
    margin: 0 calc(-1 * var(--sp-3));
  }
  .m-row {
    position: relative;
    display: flex;
    align-items: center;
    gap: var(--sp-4);
    min-height: 56px;
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    cursor: pointer;
    -webkit-tap-highlight-color: transparent;
    transition: background var(--dur-quick) ease;
  }
  .m-row:active,
  .m-row:global(.lp-press) {
    background: var(--bg-hover);
  }
  .m-row.sel {
    background: var(--accent-soft);
  }
  .m-check {
    flex: none;
    width: 40px;
    height: 40px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    border: 2px solid var(--border-strong);
    color: var(--accent-fg);
  }
  .m-row.sel .m-check {
    border-color: transparent;
    background: var(--accent);
  }
  .m-txt {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .m-1 {
    font-size: var(--fs-ui);
    font-weight: 500;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .m-2 {
    font-size: var(--fs-compact);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .m-meta {
    flex: none;
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .cab {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    min-height: 48px;
    margin: 0 calc(-1 * var(--sp-2));
    padding: 0 var(--sp-1);
    border-radius: var(--radius-md);
    background: var(--accent-soft);
  }
  .cab-x {
    width: 44px;
    height: 44px;
    display: grid;
    place-items: center;
    background: none;
    border: 0;
    color: var(--text);
  }
  .cab-n {
    flex: 1;
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .cab-b {
    min-height: 40px;
    padding: 0 var(--sp-2);
    background: none;
    border: 0;
    color: var(--accent-hover);
    font-weight: 600;
    font-size: var(--fs-compact);
  }
  .cab-b:disabled {
    color: var(--text-faint);
  }
</style>
