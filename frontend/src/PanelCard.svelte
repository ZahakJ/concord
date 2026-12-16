<script>
  // PanelCard — a channel's status panel (docs/CHANNEL-PANELS.md §14). The
  // sticky card under the channel header, the same card inline in the feed
  // for an unpinned anchor, and on a phone a 44 px row that opens a sheet.
  //
  // Everything shown is drawn as text from the core's cleaned view; no field
  // reaches a style, a class name or an attribute except the link, which is
  // only ever a message link or an https URL (lib/panels.js panelLink).
  import { onMount, onDestroy, untrack } from "svelte";
  import { flip } from "svelte/animate";
  import { crossfade, fade } from "svelte/transition";
  import { cubicOut } from "svelte/easing";
  import { api, on } from "./lib/api.js";
  import { S, memberByFpr, nameFor, jumpToMessage, toastError } from "./lib/state.svelte.js";
  import { acct } from "./lib/pagestore.js";
  import { groupItems, statusCounts, formatEta, panelLink, cleanText, STATUSES, STATUS_LABEL, ago, takeFirstItem, onFirstItem } from "./lib/panels.js";
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import BottomSheet from "./BottomSheet.svelte";

  let { channelId, panelId, inline = false, others = [], onSwitch = null, onMissing = null } = $props();

  let info = $state(null);
  let missing = $state(false);
  let sheet = $state(false);
  let menuOpen = $state(false);
  let showArchived = $state(false);
  let detail = $state(null); // { key, x, y } — the row whose detail is open
  let form = $state(null); // { mode: "add" | "edit", slot, item }
  let settings = $state(null); // { title, open, group, writers }
  let fresh = $state({}); // row key -> true while its wash fades
  let folded = $state({}); // group key -> folded
  let busy = $state(false);

  const reduced = typeof document !== "undefined" && document.documentElement.dataset.motion === "reduced";
  const moveMs = reduced ? 0 : 180;
  const [send, receive] = crossfade({ duration: moveMs, easing: cubicOut, fallback: (node) => fade(node, { duration: reduced ? 0 : 120 }) });

  const openKey = $derived(`panel-open:${channelId}`);
  const groupKey = $derived(`panel-group:${panelId}`);
  // Collapsed is the card's resting state after the first visit.
  let open = $state(true);
  let group = $state("");
  $effect(() => {
    const k = openKey;
    untrack(() => {
      const v = acct.getItem(k);
      open = inline ? true : v === null ? true : v === "1";
      if (!inline && v === null) acct.setItem(k, "0");
    });
  });
  $effect(() => {
    const k = groupKey;
    untrack(() => (group = acct.getItem(k) || ""));
  });
  const by = $derived(group || info?.group || "status");

  const rowKey = (r) => `${r.author}:${r.slot}`;
  let prev = new Map();

  async function load() {
    try {
      const next = await api.panel(channelId, panelId);
      const seen = new Map();
      const washed = {};
      for (const r of next.items || []) {
        const k = rowKey(r);
        const sig = JSON.stringify(r.item);
        seen.set(k, sig);
        if (prev.size && prev.get(k) !== sig && !reduced) washed[k] = true;
      }
      prev = seen;
      info = next;
      missing = false;
      if (Object.keys(washed).length) {
        fresh = { ...fresh, ...washed };
        setTimeout(() => {
          const f = { ...fresh };
          for (const k of Object.keys(washed)) delete f[k];
          fresh = f;
        }, 600);
      }
      // Just made from "New panel": open the add form for the first item, on
      // a phone inside the sheet.
      firstItem();
      if (folded.__init !== panelId) {
        const f = { __init: panelId, shipped: true };
        for (const g of groupItems(next.items, "release")) if (g.done) f[g.key] = true;
        folded = f;
      }
    } catch {
      missing = true;
      onMissing?.();
    }
  }

  function firstItem() {
    if (!info?.canWrite || form || !takeFirstItem(panelId, inline)) return;
    if (S.isMobile && !inline) sheet = true;
    startAdd();
    form.focus = true;
  }

  let off, offFirst;
  onMount(() => {
    off = on("panel", (e) => {
      if (e && e.panelId === panelId) load();
    });
    offFirst = onFirstItem((id) => id === panelId && firstItem());
  });
  onDestroy(() => {
    off?.();
    offFirst?.();
  });
  $effect(() => {
    panelId;
    channelId;
    untrack(load);
  });

  const items = $derived(info?.items || []);
  const groups = $derived(groupItems(items, by, showArchived));
  const counts = $derived(statusCounts(items));
  const archived = $derived(items.filter((r) => r.item.x).length);
  const stripSegs = $derived(STATUSES.map((s) => ({ s, n: counts[s] })).concat([{ s: "other", n: counts.other }]));
  const now = new Date();

  function toggleOpen() {
    if (S.isMobile && !inline) {
      sheet = true;
      return;
    }
    open = !open;
    acct.setItem(openKey, open ? "1" : "0");
  }
  function setGroup(g) {
    group = g;
    acct.setItem(groupKey, g);
  }
  function toggleFold(k) {
    folded = { ...folded, [k]: !folded[k] };
  }

  function ownerOf(o) {
    if (!o) return null;
    const m = memberByFpr(o);
    if (m) return { fpr: o, name: nameFor(o), member: m };
    return { fpr: "", name: o, member: null };
  }

  function follow(l, e) {
    const link = panelLink(l);
    if (!link) return;
    if (link.kind === "msg") {
      e?.preventDefault();
      sheet = false;
      jumpToMessage(link.channelId, link.messageId);
    }
  }

  function openDetail(r, e) {
    if (S.isMobile) {
      detail = { key: rowKey(r) };
      return;
    }
    const box = e.currentTarget.getBoundingClientRect();
    const x = Math.min(window.innerWidth - 336, Math.max(16, box.left + box.width - 360));
    const y = Math.min(window.innerHeight - 340, box.bottom + 6);
    detail = { key: rowKey(r), x, y };
  }
  const detailRow = $derived(detail ? items.find((r) => rowKey(r) === detail.key) : null);
  let versions = $state([]);
  $effect(() => {
    const r = detailRow;
    versions = [];
    if (r) {
      api
        .panelItemVersions(channelId, panelId, r.author, r.slot)
        .then((v) => (versions = v || []))
        .catch(() => {});
    }
  });

  const blank = () => ({ t: "", st: "asked", o: "", rel: "", eta: "", l: "", ord: 0 });
  function startAdd() {
    menuOpen = false;
    open = true;
    form = { mode: "add", slot: 0, item: blank() };
  }
  // Focus the title field when the form was opened for a new panel's first
  // item; a frame later, so the sheet or the expanding body is laid out.
  function grab(node, on) {
    if (on) requestAnimationFrame(() => node.focus({ preventScroll: true }));
  }
  function startEdit(r) {
    detail = null;
    form = { mode: "edit", slot: r.slot, item: { ...blank(), ...r.item } };
  }
  async function submit(e) {
    e?.preventDefault();
    const it = { ...form.item, t: cleanText(form.item.t, 120) };
    if (!it.t) return;
    busy = true;
    try {
      if (form.mode === "add") await api.panelAddItem(channelId, panelId, it);
      else await api.panelUpdateItem(channelId, panelId, form.slot, it);
      form = null;
      load();
    } catch (err) {
      toastError(String(err?.message || err));
    } finally {
      busy = false;
    }
  }
  async function clearOwn(r) {
    detail = null;
    try {
      await api.panelUpdateItem(channelId, panelId, r.slot, { t: "" });
      load();
    } catch (err) {
      toastError(String(err?.message || err));
    }
  }
  async function remove(r) {
    detail = null;
    try {
      await api.panelRemoveItem(channelId, panelId, r.author, r.slot);
      load();
    } catch (err) {
      toastError(String(err?.message || err));
    }
  }
  function startSettings() {
    menuOpen = false;
    settings = {
      title: info.title,
      open: info.open,
      group: info.group,
      writers: (info.writers || []).map((w) => ({ ...w })),
      pick: "",
    };
  }
  const candidates = $derived(
    settings ? (S.members || []).filter((m) => m.fingerprint !== info?.owner && !settings.writers.some((w) => w.fingerprint === m.fingerprint)) : [],
  );
  async function saveSettings(e) {
    e?.preventDefault();
    busy = true;
    try {
      await api.panelConfigure(channelId, panelId, {
        title: cleanText(settings.title, 60),
        open: settings.open,
        group: settings.group,
        writers: settings.writers.map((w) => ({ fingerprint: w.fingerprint, slots: Number(w.slots) || 64, name: w.name || "" })),
      });
      settings = null;
      load();
    } catch (err) {
      toastError(String(err?.message || err));
    } finally {
      busy = false;
    }
  }
  function onKey(e) {
    if (e.key === "Escape") {
      if (detail) detail = null;
      else if (menuOpen) menuOpen = false;
      else if (form) form = null;
      else if (settings) settings = null;
    }
  }
</script>

<svelte:window onkeydown={onKey} />

{#snippet strip(wide)}
  <span class="strip" class:wide aria-hidden="true">
    {#each stripSegs as g (g.s)}
      {#if g.n > 0}<i class="seg s-{g.s}" style:flex-grow={g.n}></i>{/if}
    {/each}
    {#if counts.total === 0}<i class="seg s-empty" style:flex-grow="1"></i>{/if}
  </span>
{/snippet}

{#snippet countsLine()}
  <span class="counts" title="Asked · Building · Review · Shipped">
    {counts.asked} · {counts.building} · {counts.review} · {counts.shipped}{#if counts.other} · {counts.other}{/if}
  </span>
{/snippet}

{#snippet toggle()}
  <span class="seg-ctl" role="group" aria-label="Group by">
    <button class:on={by === "status"} onclick={() => setGroup("status")}>Status</button>
    <button class:on={by === "release"} onclick={() => setGroup("release")}>Release</button>
  </span>
{/snippet}

{#snippet ownerCell(o)}
  {@const ow = ownerOf(o)}
  {#if ow}
    <span class="owner">
      {#if ow.member}<Avatar name={ow.name} emoji={ow.member.emoji} color={ow.member.color} image={ow.member.avatar} size={16} />{/if}
      <span class="ell">{ow.name}</span>
    </span>
  {:else}
    <span class="owner"></span>
  {/if}
{/snippet}

{#snippet itemForm()}
  <form class="form" onsubmit={submit}>
    <input class="f-title" placeholder="What is being built" maxlength="120" bind:value={form.item.t} use:grab={form.focus} />
    <select bind:value={form.item.st} aria-label="Status">
      {#each STATUSES as s (s)}<option value={s}>{STATUS_LABEL[s]}</option>{/each}
    </select>
    <input placeholder="Owner" maxlength="40" bind:value={form.item.o} aria-label="Owner" />
    <input class="mono" placeholder="Release" maxlength="24" bind:value={form.item.rel} aria-label="Target release" />
    <input class="mono" type="date" bind:value={form.item.eta} aria-label="ETA" />
    <input class="f-link" placeholder="https:// or a message link" maxlength="300" bind:value={form.item.l} aria-label="Link" />
    <span class="f-actions">
      <button type="button" class="ghost" onclick={() => (form = null)}>Cancel</button>
      <button type="submit" class="primary" disabled={busy || !form.item.t.trim()}>{form.mode === "add" ? "Add" : "Save"}</button>
    </span>
  </form>
{/snippet}

{#snippet rows(phone)}
  {#if !info}
    {#each [0, 1, 2] as i (i)}<div class="row skel" style:opacity="0.4"><i></i><b></b></div>{/each}
  {:else if items.length === 0 && !form}
    <div class="empty">
      Nothing tracked yet
      {#if info.canWrite}<button class="link-btn" onclick={startAdd}><Icon name="plus" size={13} /> Add item</button>{/if}
    </div>
  {:else}
    {#each groups as g (g.key)}
      <section class="group">
        <button class="g-head" onclick={() => toggleFold(g.key)} aria-expanded={!folded[g.key]}>
          {#if g.status}<i class="dot s-{g.status}"></i>{/if}
          <span class="g-label">{g.label}</span>
          <span class="g-n">{g.rows.length}</span>
          <span class="g-chev" class:shut={folded[g.key]}><Icon name="chevron" size={12} /></span>
        </button>
        {#if !folded[g.key]}
          {#each g.rows as r (rowKey(r))}
            {@const eta = formatEta(r.item.eta, r.item.st, now)}
            {@const link = panelLink(r.item.l)}
            <div class="row" class:phone class:fresh={fresh[rowKey(r)]} class:done={r.item.st === "shipped"} animate:flip={{ duration: moveMs }} in:receive={{ key: rowKey(r) }} out:send={{ key: rowKey(r) }}>
              <button class="row-hit" onclick={(e) => openDetail(r, e)} aria-label={r.item.t}>
                <i class="dot s-{STATUSES.includes(r.item.st) ? r.item.st : 'other'}"></i>
                {#if phone}
                  <span class="two">
                    <span class="t ell">{r.item.t}</span>
                    <span class="sub ell">
                      {#if r.item.o}{ownerOf(r.item.o)?.name}{/if}{#if r.item.rel}<span class="mid">·</span><span class="chip">{by === "release" ? STATUS_LABEL[r.item.st] || r.item.st : r.item.rel}</span>{/if}{#if eta.text}<span class="mid">·</span><span class="mono" class:late={eta.late}>{eta.text}</span>{/if}
                    </span>
                  </span>
                {:else}
                  <span class="t ell">{r.item.t}</span>
                  {@render ownerCell(r.item.o)}
                  {#if by === "release"}
                    <span class="chip st s-{STATUSES.includes(r.item.st) ? r.item.st : 'other'}">{STATUS_LABEL[r.item.st] || r.item.st || "—"}</span>
                  {:else if r.item.rel}
                    <span class="chip">{r.item.rel}</span>
                  {:else}
                    <span></span>
                  {/if}
                  <span class="eta mono" class:late={eta.late}>{eta.text}</span>
                {/if}
              </button>
              {#if !phone}
                {#if link?.kind === "url"}
                  <a class="go" href={link.href} target="_blank" rel="noopener noreferrer" title="Open link"><Icon name="link" size={14} /></a>
                {:else if link}
                  <a class="go" href="#{r.item.l}" onclick={(e) => follow(r.item.l, e)} title="Go to message"><Icon name="reply" size={14} /></a>
                {:else}
                  <span></span>
                {/if}
              {/if}
            </div>
          {/each}
        {/if}
      </section>
    {/each}
    {#if archived && !showArchived}
      <button class="link-btn archived" onclick={() => (showArchived = true)}>Show {archived} archived</button>
    {/if}
  {/if}
  {#if form}{@render itemForm()}{:else if info?.canWrite && items.length > 0}
    <button class="add-row" onclick={startAdd}><Icon name="plus" size={13} /> Add item</button>
  {/if}
{/snippet}

{#snippet detailBody(r)}
  {@const eta = formatEta(r.item.eta, r.item.st, now)}
  {@const link = panelLink(r.item.l)}
  <div class="d-title">{r.item.t}</div>
  <dl class="d-grid">
    <dt>Status</dt>
    <dd><i class="dot s-{STATUSES.includes(r.item.st) ? r.item.st : 'other'}"></i>{STATUS_LABEL[r.item.st] || r.item.st || "—"}</dd>
    <dt>Owner</dt>
    <dd>{@render ownerCell(r.item.o)}</dd>
    <dt>Release</dt>
    <dd class="mono">{r.item.rel || "Unscheduled"}</dd>
    <dt>ETA</dt>
    <dd class="mono" class:late={eta.late}>{r.item.eta || "—"}</dd>
    {#if link}
      <dt>Link</dt>
      <dd class="ell">
        {#if link.kind === "url"}<a href={link.href} target="_blank" rel="noopener noreferrer">{link.href}</a>{:else}<a href="#{r.item.l}" onclick={(e) => { detail = null; follow(r.item.l, e); }}>Go to message</a>{/if}
      </dd>
    {/if}
    <dt>Written by</dt>
    <dd class="ell">{nameFor(r.authorFpr)} <span class="muted mono">· {ago(r.at)}</span></dd>
  </dl>
  {#if versions.length}
    <div class="d-vers">
      <div class="d-cap">Earlier</div>
      {#each versions.slice().reverse() as v, i (i)}
        <div class="d-ver"><span class="ell">{v.item.t}</span><span class="mono muted">{STATUS_LABEL[v.item.st] || v.item.st} · {ago(v.at)}</span></div>
      {/each}
    </div>
  {/if}
  {#if r.mine || (info?.canRemove && !r.mine)}
    <div class="d-actions">
      {#if r.mine}
        <button class="ghost" onclick={() => clearOwn(r)}><Icon name="trash" size={13} /> Delete</button>
        <button class="primary" onclick={() => startEdit(r)}><Icon name="edit" size={13} /> Edit</button>
      {:else}
        <button class="ghost danger" onclick={() => remove(r)}><Icon name="close" size={13} /> Remove</button>
      {/if}
    </div>
  {/if}
{/snippet}

{#snippet settingsForm()}
  <form class="settings" onsubmit={saveSettings}>
    <label><span>Title</span><input maxlength="60" bind:value={settings.title} /></label>
    <label class="check"><input type="checkbox" bind:checked={settings.open} /><span>Any member may add items</span></label>
    <div class="s-writers">
      <span class="s-cap">Writers</span>
      {#each settings.writers as w, i (w.fingerprint)}
        <div class="s-w">
          <span class="ell">{w.name || nameFor(w.fingerprint)}</span>
          <input class="mono" type="number" min="1" max="256" bind:value={w.slots} aria-label="Slots" />
          <button type="button" class="icon-btn" title="Unlist" onclick={() => (settings.writers = settings.writers.filter((_, j) => j !== i))}><Icon name="close" size={12} /></button>
        </div>
      {/each}
      {#if candidates.length}
        <select
          bind:value={settings.pick}
          onchange={() => {
            const m = candidates.find((c) => c.fingerprint === settings.pick);
            if (m) settings.writers = [...settings.writers, { fingerprint: m.fingerprint, slots: 64, name: m.name }];
            settings.pick = "";
          }}
        >
          <option value="">Add a writer…</option>
          {#each candidates as m (m.fingerprint)}<option value={m.fingerprint}>{m.name}</option>{/each}
        </select>
      {/if}
    </div>
    <span class="f-actions">
      <button type="button" class="ghost" onclick={() => (settings = null)}>Cancel</button>
      <button type="submit" class="primary" disabled={busy}>Save</button>
    </span>
  </form>
{/snippet}

{#if !missing}
  <div class="card" class:inline class:phone={S.isMobile && !inline} class:open={open && !(S.isMobile && !inline)} role="region" aria-label="Panel {info?.title || ''}">
    <div class="head">
      <button class="h-main" onclick={toggleOpen} aria-expanded={open}>
        <span class="glyph"><Icon name="list" size={16} /></span>
        <span class="title ell">{info?.title || "Panel"}</span>
        {@render strip(S.isMobile && !inline)}
        {#if S.isMobile && !inline}<span class="counts">{counts.total}</span>{:else}{@render countsLine()}{/if}
      </button>
      {#if !(S.isMobile && !inline)}
        {#if others.length > 1}
          <select class="switch" aria-label="Panel" value={panelId} onchange={(e) => onSwitch?.(e.currentTarget.value)}>
            {#each others as o (o.id)}<option value={o.id}>{o.title || "Panel"}</option>{/each}
          </select>
        {/if}
        {@render toggle()}
        <span class="menu-wrap">
          <button class="icon-btn" aria-label="Panel menu" onclick={() => (menuOpen = !menuOpen)}><Icon name="dots" size={15} /></button>
          {#if menuOpen}
            <div class="menu" role="menu" transition:fade={{ duration: reduced ? 0 : 100 }}>
              {#if info?.canWrite}<button role="menuitem" onclick={startAdd}><Icon name="plus" size={13} /> Add item</button>{/if}
              <button role="menuitem" onclick={() => { showArchived = !showArchived; menuOpen = false; }}><Icon name="eye" size={13} /> {showArchived ? "Hide archived" : "Show archived"}</button>
              {#if info?.mine}<button role="menuitem" onclick={startSettings}><Icon name="gear" size={13} /> Settings</button>{/if}
            </div>
          {/if}
        </span>
        {#if !inline}
          <button class="icon-btn chev" class:shut={!open} aria-label={open ? "Collapse" : "Expand"} onclick={toggleOpen}><Icon name="chevron" size={14} /></button>
        {/if}
      {:else}
        <span class="chev"><Icon name="chevron" size={14} /></span>
      {/if}
    </div>
    {#if open && !(S.isMobile && !inline)}
      <div class="body">
        {#if settings}{@render settingsForm()}{:else}{@render rows(S.isMobile)}{/if}
      </div>
    {/if}
  </div>
{/if}

{#if sheet}
  <BottomSheet title={info?.title || "Panel"} maxHeight="calc(70 * var(--dvh))" onClose={() => { sheet = false; detail = null; form = null; }}>
    <div class="sheet">
      <div class="sheet-top">{@render toggle()}{#if info?.canWrite && !form}<button class="icon-btn" aria-label="Add item" onclick={startAdd}><Icon name="plus" size={16} /></button>{/if}</div>
      {#if detailRow}
        <div class="sheet-detail">
          <button class="link-btn" onclick={() => (detail = null)}><Icon name="back" size={13} /> All items</button>
          {@render detailBody(detailRow)}
        </div>
      {:else}
        {@render rows(true)}
      {/if}
    </div>
  </BottomSheet>
{/if}

{#if detailRow && !S.isMobile}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div class="scrim" onclick={() => (detail = null)}></div>
  <div class="pop" style:left="{detail.x}px" style:top="{detail.y}px" role="dialog" aria-label={detailRow.item.t} transition:fade={{ duration: reduced ? 0 : 120 }}>
    {@render detailBody(detailRow)}
  </div>
{/if}

<style>
  .card {
    position: relative;
    margin: var(--sp-2) var(--sp-3) var(--sp-1);
    background: var(--bg-2);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-rest);
    flex: none;
    min-width: 0;
  }
  .card.inline {
    margin: 6px 0 2px;
    max-width: 560px;
    box-shadow: none;
  }
  .card.phone {
    margin: 0;
    border-radius: var(--radius-md);
    border-left: 0;
    border-right: 0;
    box-shadow: none;
  }
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    height: 40px;
    padding: 0 var(--sp-2) 0 var(--sp-3);
  }
  .phone .head {
    height: 44px;
    padding: 0 var(--sp-3);
  }
  .h-main {
    display: flex;
    align-items: center;
    gap: 10px;
    flex: 1;
    min-width: 0;
    height: 100%;
    background: none;
    border: 0;
    padding: 0;
    color: inherit;
    cursor: pointer;
    text-align: start;
  }
  .glyph {
    color: var(--text-muted);
    display: inline-flex;
    flex: none;
  }
  .title {
    font-family: var(--display-font);
    font-size: 14px;
    font-weight: 600;
    color: var(--text);
    flex: 0 1 auto;
    min-width: 0;
  }
  .strip {
    display: flex;
    gap: 1px;
    width: 120px;
    height: 4px;
    flex: none;
    border-radius: var(--radius-pill);
    overflow: hidden;
    background: var(--bg-2);
  }
  .strip.wide {
    flex: 1 1 auto;
    min-width: 72px;
    width: auto;
  }
  .seg {
    display: block;
    flex-basis: 0;
    min-width: 2px;
  }
  .s-asked {
    background: var(--border-strong);
  }
  .s-building {
    background: var(--warn);
  }
  .s-review {
    background: var(--aurora-2);
  }
  .s-shipped {
    background: var(--accent);
  }
  .s-other {
    background: var(--text-muted);
  }
  .s-empty {
    background: var(--bg-3);
  }
  .counts {
    font-family: var(--mono-font);
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    flex: none;
  }
  .seg-ctl {
    display: inline-flex;
    height: 24px;
    padding: 2px;
    gap: 2px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    flex: none;
  }
  .seg-ctl button {
    border: 0;
    background: none;
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    padding: 0 var(--sp-2);
    border-radius: calc(var(--radius-sm) - 2px);
    cursor: pointer;
  }
  .seg-ctl button.on {
    background: var(--bg-2);
    color: var(--text);
    box-shadow: 0 0 0 1px var(--hairline);
  }
  .switch {
    max-width: 140px;
    height: 24px;
    font-size: var(--fs-small);
    background: var(--bg-3);
    color: var(--text);
    border: 0;
    border-radius: var(--radius-sm);
  }
  .icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    border: 0;
    background: none;
    color: var(--text-muted);
    border-radius: var(--radius-sm);
    cursor: pointer;
    flex: none;
    padding: 0;
  }
  .icon-btn :global(svg),
  .glyph :global(svg),
  .g-chev :global(svg),
  .go :global(svg),
  .link-btn :global(svg),
  .add-row :global(svg),
  .menu button :global(svg) {
    flex: none;
  }
  .icon-btn:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  .chev :global(svg),
  .g-chev :global(svg) {
    transition: transform var(--dur-move) var(--ease-out);
  }
  .chev :global(svg),
  .g-chev :global(svg) {
    transform: rotate(90deg);
  }
  .chev.shut :global(svg),
  .g-chev.shut :global(svg) {
    transform: rotate(0deg);
  }
  .phone .chev {
    color: var(--text-muted);
    display: inline-flex;
  }
  .phone .chev :global(svg) {
    transform: rotate(-90deg);
  }
  .menu-wrap {
    position: relative;
  }
  .menu {
    position: absolute;
    right: 0;
    top: 30px;
    z-index: 30;
    min-width: 168px;
    padding: var(--sp-1);
    background: var(--bg-2);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-rest);
  }
  .menu button {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    padding: 7px 10px;
    border: 0;
    background: none;
    color: var(--text);
    font-size: var(--fs-ui);
    border-radius: var(--radius-sm);
    cursor: pointer;
    text-align: start;
  }
  .menu button:hover {
    background: var(--bg-3);
  }
  .body {
    max-height: 46vh;
    overflow-y: auto;
    padding: 0 6px 6px;
    border-top: 1px solid var(--hairline);
    mask-image: linear-gradient(to bottom, #000 calc(100% - 16px), transparent);
    animation: open var(--dur-move) var(--ease-out);
  }
  .inline .body {
    max-height: none;
    mask-image: none;
  }
  @keyframes open {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
  }
  .group + .group {
    margin-top: 2px;
  }
  .g-head {
    position: sticky;
    top: 0;
    z-index: 1;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    height: 28px;
    padding: 0 var(--sp-2);
    background: var(--bg-2);
    border: 0;
    color: var(--text-muted);
    cursor: pointer;
  }
  .g-label {
    font-size: var(--fs-small);
    font-weight: 600;
  }
  .g-n {
    font-family: var(--mono-font);
    font-size: var(--fs-micro);
    font-variant-numeric: tabular-nums;
  }
  .g-chev {
    margin-inline-start: auto;
    display: inline-flex;
  }
  .dot {
    display: inline-block;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex: none;
  }
  .row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 24px;
    align-items: center;
    border-radius: var(--radius-sm);
    position: relative;
  }
  .row:hover {
    background: var(--bg-3);
  }
  .row.fresh {
    animation: wash 600ms ease-out;
  }
  @keyframes wash {
    from {
      background: var(--accent-soft);
    }
  }
  .row-hit {
    display: grid;
    grid-template-columns: 20px minmax(0, 1fr) 88px 72px 64px;
    gap: var(--sp-2);
    align-items: center;
    height: 32px;
    padding: 0 0 0 var(--sp-2);
    border: 0;
    background: none;
    color: inherit;
    text-align: start;
    cursor: pointer;
    min-width: 0;
  }
  .row .row-hit > .dot {
    width: 8px;
    height: 8px;
    justify-self: center;
  }
  .row .s-building {
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--warn) 30%, transparent);
    animation: breathe 2.4s ease-in-out infinite;
  }
  @keyframes breathe {
    50% {
      box-shadow: 0 0 0 3px color-mix(in srgb, var(--warn) 12%, transparent);
    }
  }
  .t {
    font-size: var(--fs-ui);
    color: var(--text);
  }
  .done .t {
    color: var(--text-muted);
  }
  .owner {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .chip {
    justify-self: start;
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    height: 18px;
    line-height: 18px;
    padding: 0 6px;
    font-family: var(--mono-font);
    font-size: var(--fs-micro);
    color: var(--text-muted);
    background: var(--bg-3);
    border-radius: var(--radius-sm);
  }
  .chip.st {
    font-family: inherit;
    background: none;
    padding: 0;
  }
  .chip.st.s-building {
    color: var(--warn-text);
  }
  .chip.st.s-review {
    color: var(--aurora-2);
  }
  .chip.st.s-shipped {
    color: var(--accent);
  }
  .chip.st.s-asked,
  .chip.st.s-other {
    color: var(--text-muted);
  }
  .chip.st[class*="s-"] {
    background: none;
    box-shadow: none;
    animation: none;
  }
  .eta {
    white-space: nowrap;
    font-size: var(--fs-small);
    text-align: end;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .late {
    color: var(--warn-text);
  }
  .go {
    display: inline-flex;
    justify-content: center;
    color: var(--text-muted);
    opacity: 0.6;
  }
  .row:hover .go,
  .go:focus-visible {
    opacity: 1;
    color: var(--text);
  }
  .mono {
    font-family: var(--mono-font);
  }
  .muted {
    color: var(--text-muted);
  }
  .ell {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
  .skel {
    height: 32px;
    display: flex;
    gap: 10px;
    align-items: center;
    padding: 0 10px;
  }
  .skel i {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--bg-3);
  }
  .skel b {
    height: 10px;
    width: 46%;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
  }
  .empty {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    padding: 10px 10px var(--sp-1);
    color: var(--text-muted);
    font-size: var(--fs-ui);
  }
  .link-btn,
  .add-row {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    border: 0;
    background: none;
    color: var(--text-muted);
    font-size: var(--fs-compact);
    cursor: pointer;
    padding: var(--sp-1) 6px;
    border-radius: var(--radius-sm);
  }
  .add-row {
    width: 100%;
    height: 30px;
    padding: 0 10px;
  }
  .link-btn:hover,
  .add-row:hover {
    color: var(--text);
    background: var(--bg-3);
  }
  .archived {
    margin: 2px var(--sp-1);
  }
  .form {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 104px 104px 80px 128px;
    gap: 6px;
    padding: var(--sp-2) 6px var(--sp-1);
  }
  .form input,
  .form select,
  .settings input,
  .settings select {
    height: 28px;
    min-width: 0;
    padding: 0 var(--sp-2);
    font-size: var(--fs-compact);
    color: var(--text);
    background: var(--bg-3);
    border: 1px solid transparent;
    border-radius: var(--radius-sm);
  }
  .form input:focus,
  .form select:focus,
  .settings input:focus {
    outline: none;
    border-color: var(--accent);
  }
  .f-link {
    grid-column: 1 / 4;
  }
  .f-actions {
    grid-column: 4 / -1;
    display: flex;
    justify-content: flex-end;
    gap: 6px;
  }
  .ghost,
  .primary {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 28px;
    padding: 0 var(--sp-3);
    font-size: var(--fs-compact);
    border-radius: var(--radius-sm);
    cursor: pointer;
    border: 1px solid var(--hairline);
    background: none;
    color: var(--text);
  }
  .primary {
    background: var(--accent);
    border-color: transparent;
    color: var(--on-accent, #fff);
  }
  .primary:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .danger {
    color: var(--danger);
  }
  .scrim {
    position: fixed;
    inset: 0;
    z-index: 60;
  }
  .pop {
    position: fixed;
    z-index: 61;
    width: 320px;
    padding: 14px;
    background: var(--bg-2);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-rest), 0 12px 32px rgb(0 0 0 / 0.18);
  }
  .pop .form {
    grid-template-columns: 1fr 1fr;
    padding: 10px 0 0;
  }
  .pop .form .f-title,
  .pop .form .f-link {
    grid-column: 1 / -1;
  }
  .pop .form .f-actions {
    grid-column: 1 / -1;
  }
  .d-title {
    font-family: var(--display-font);
    font-size: 15px;
    font-weight: 600;
    line-height: 1.35;
    margin-bottom: 10px;
    overflow-wrap: anywhere;
  }
  .d-grid {
    display: grid;
    grid-template-columns: 84px minmax(0, 1fr);
    row-gap: 6px;
    margin: 0;
    font-size: var(--fs-compact);
  }
  .d-grid dt {
    color: var(--text-muted);
    font-size: var(--fs-micro);
    align-self: center;
  }
  .d-grid dd {
    margin: 0;
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }
  .d-grid a {
    color: var(--accent);
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .d-vers {
    margin-top: var(--sp-3);
    padding-top: 10px;
    border-top: 1px solid var(--hairline);
  }
  .d-cap,
  .s-cap {
    font-size: var(--fs-micro);
    color: var(--text-muted);
    margin-bottom: 6px;
  }
  .d-ver {
    display: flex;
    justify-content: space-between;
    gap: 10px;
    font-size: var(--fs-small);
    padding: 2px 0;
  }
  .d-actions {
    display: flex;
    justify-content: flex-end;
    gap: 6px;
    margin-top: 14px;
  }
  .settings {
    display: grid;
    gap: 10px;
    padding: var(--sp-3) var(--sp-2) 6px;
    max-width: 420px;
  }
  .settings label {
    display: grid;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .settings label.check {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    color: var(--text);
  }
  .s-w {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 72px 26px;
    gap: 6px;
    align-items: center;
    font-size: var(--fs-ui);
    padding: 2px 0;
  }
  /* Phone: the sheet's list. */
  .sheet {
    padding: 0 var(--sp-1) var(--sp-3);
  }
  .sheet-top {
    position: sticky;
    top: 0;
    z-index: 2;
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--sp-1) var(--sp-1) var(--sp-2);
    background: var(--bg-2);
  }
  .sheet .seg-ctl {
    height: 32px;
  }
  .sheet .seg-ctl button {
    font-size: var(--fs-ui);
    padding: 0 14px;
  }
  .sheet .g-head {
    height: 32px;
  }
  .row.phone {
    grid-template-columns: minmax(0, 1fr);
  }
  .row.phone .row-hit {
    grid-template-columns: 20px minmax(0, 1fr);
    height: 52px;
    min-height: 44px;
  }
  .two {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .row.phone .t {
    font-size: 15px;
  }
  .sub {
    font-size: var(--fs-small);
    color: var(--text-muted);
    display: flex;
    align-items: center;
    gap: 6px;
  }
  .mid {
    opacity: 0.6;
  }
  .sheet .chip {
    height: 16px;
    line-height: 16px;
  }
  .sheet .form {
    grid-template-columns: 1fr 1fr;
  }
  .sheet .form .f-title,
  .sheet .form .f-link,
  .sheet .form .f-actions {
    grid-column: 1 / -1;
  }
  .sheet .form input,
  .sheet .form select {
    height: 40px;
    font-size: 15px;
  }
  .sheet-detail {
    padding: var(--sp-1) var(--sp-2);
  }
  .sheet-detail .d-actions button {
    height: 40px;
  }
  :global(:root[data-motion="reduced"]) .row .s-building,
  :global(:root[data-motion="reduced"]) .row.fresh,
  :global(:root[data-motion="reduced"]) .body {
    animation: none;
  }
</style>
