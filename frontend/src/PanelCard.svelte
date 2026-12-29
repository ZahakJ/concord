<script>
  // PanelCard — a channel's status panel (docs/CHANNEL-PANELS.md §14). The
  // sticky panel under the channel header, the same panel inline in the feed
  // for an unpinned anchor, and on a phone a 44 px row that opens a sheet.
  //
  // It is drawn as a list, not as a box: a title, a line of words saying how
  // far along it is, and under them one rule whose segments are the statuses
  // in proportion. Groups and rows are type on the surface they sit on; an
  // item's status is a small drawn mark (PanelStatus). Nothing is a pill or a
  // card, and colour means status and nothing else.
  //
  // The layout follows the panel's own width (container queries), not the
  // window's: the same panel is a wide table pinned over a channel, a
  // two-line list in a narrow dashboard tile, and the phone's sheet.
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
  import { linkedPictures, shippedLine, countsTitle, LINK_LOOKBACK_PAGES, LINK_PAGE } from "./lib/panels.js";
  import { parseAttachTokens } from "./lib/attachments.js";
  import PanelStatus from "./PanelStatus.svelte";
  import Attachment from "./Attachment.svelte";
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import BottomSheet from "./BottomSheet.svelte";
  import WidgetGrid from "./WidgetGrid.svelte";

  // `tile` draws the card as one tile of a dashboard channel's grid
  // (DashboardView): on a desktop it is the inline card, expanded and without
  // the collapse chevron, filling its grid cell (class "tile"); on a phone it
  // is the 44 px row that opens the sheet, framed on all four sides. The grid
  // owns the cell's width and gaps; the card only fills what it is given.
  let { channelId, panelId, inline: inlineProp = false, tile = false, others = [], onSwitch = null, onMissing = null } = $props();
  const inline = $derived(inlineProp || (tile && !S.isMobile));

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
    if (!info?.canWrite || form || !takeFirstItem(panelId, inline, tile)) return;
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
    const x = Math.min(window.innerWidth - 356, Math.max(16, box.left + box.width - 380));
    // Room for the fields and, when the row links to a message, its pictures.
    const y = Math.max(16, Math.min(window.innerHeight - 480, box.bottom + 6));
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

  // The pictures behind the open row's link, when it points at a message
  // (lib/panels.js linkedPictures): the first one or two images that message
  // carries, read from this device's copy of it. Looked up when the detail
  // opens and again only if the row's link changes.
  let linked = $state(null); // null | { state, images, note, channelId, msg }
  const linkKey = $derived(detailRow ? `${rowKey(detailRow)}|${detailRow.item.l || ""}` : "");
  $effect(() => {
    linkKey;
    const link = untrack(() => (detailRow ? panelLink(detailRow.item.l) : null));
    linked = null;
    if (!link || link.kind !== "msg") return;
    let live = true;
    findLinked(link.channelId, link.messageId).then((v) => live && (linked = v));
    return () => {
      live = false;
    };
  });
  async function findLinked(chan, id) {
    const known = (S.guilds || []).some((g) => (g.channels || []).some((c) => c.id === chan));
    if (!known) return linkedPictures({ known: false });
    let msg = (S.messages || []).find((m) => m.id === id && m.channelId === chan) || null;
    try {
      if (!msg) {
        let page = (await api.messages(chan)) || [];
        msg = page.find((m) => m.id === id) || null;
        for (let i = 0; !msg && i < LINK_LOOKBACK_PAGES && page.length; i++) {
          const oldest = page.reduce((a, m) => (!a || m.sent < a ? m.sent : a), "");
          if (!oldest) break;
          page = (await api.messagesBefore(chan, oldest, LINK_PAGE)) || [];
          msg = page.find((m) => m.id === id) || null;
        }
      }
    } catch {
      // A channel that will not answer is a message this device does not have.
      msg = null;
    }
    const images = msg && !msg.deleted ? parseAttachTokens(msg.content || "") : [];
    return { ...linkedPictures({ known: true, found: !!msg, msg, images }), channelId: chan, msg };
  }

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

<!-- The rule under the header: the statuses, in proportion. -->
{#snippet strip()}
  <span class="strip" aria-hidden="true">
    {#each stripSegs as g (g.s)}
      {#if g.n > 0}<i class="seg s-{g.s}" style:flex-grow={g.n}></i>{/if}
    {/each}
    {#if counts.total === 0}<i class="seg s-empty" style:flex-grow="1"></i>{/if}
  </span>
{/snippet}

{#snippet countsLine()}
  <span class="counts" title={countsTitle(counts)}>{info ? shippedLine(counts) : ""}</span>
{/snippet}

{#snippet toggle()}
  <span class="by" role="group" aria-label="Group by">
    <button class:on={by === "status"} aria-pressed={by === "status"} onclick={() => setGroup("status")}>Status</button>
    <button class:on={by === "release"} aria-pressed={by === "release"} onclick={() => setGroup("release")}>Release</button>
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
    <span class="owner none"></span>
  {/if}
{/snippet}

{#snippet itemForm()}
  <form class="form" onsubmit={submit}>
    <input class="f-title" placeholder="What is being built" maxlength="120" bind:value={form.item.t} use:grab={form.focus} />
    <div class="f-status" role="radiogroup" aria-label="Status">
      {#each STATUSES as s (s)}
        <button type="button" role="radio" aria-checked={form.item.st === s} class:on={form.item.st === s} onclick={() => (form.item.st = s)}>
          <PanelStatus st={s} size={13} />{STATUS_LABEL[s]}
        </button>
      {/each}
    </div>
    <label class="f-field"><span>Owner</span><input maxlength="40" bind:value={form.item.o} /></label>
    <label class="f-field"><span>Release</span><input class="mono" maxlength="24" bind:value={form.item.rel} aria-label="Target release" /></label>
    <label class="f-field"><span>ETA</span><input type="date" bind:value={form.item.eta} /></label>
    <label class="f-field f-link"><span>Link</span><input placeholder="https:// or a message link" maxlength="300" bind:value={form.item.l} /></label>
    <span class="f-actions">
      <button type="button" class="pact" onclick={() => (form = null)}>Cancel</button>
      <button type="submit" class="pact go" disabled={busy || !form.item.t.trim()}>{form.mode === "add" ? "Add" : "Save"}</button>
    </span>
  </form>
{/snippet}

{#snippet rows(phone)}
  {#if !info}
    {#each [0, 1, 2] as i (i)}<div class="row skel" style:opacity="0.4"><i></i><b></b></div>{/each}
  {:else if items.length === 0 && !form}
    <div class="empty">
      <span>Nothing tracked yet.</span>
      {#if info.canWrite}<button class="pact go link-btn" onclick={startAdd}><Icon name="plus" size={12} /> Add item</button>{/if}
    </div>
  {:else}
    {#each groups as g (g.key)}
      <section class="group">
        <button class="g-head" onclick={() => toggleFold(g.key)} aria-expanded={!folded[g.key]}>
          {#if g.status}<PanelStatus st={g.status} size={12} />{/if}
          <span class="g-label" class:mono={!g.status && g.key !== "~"}>{g.label}</span>
          <span class="g-n">{g.rows.length}</span>
          <span class="g-chev" class:shut={folded[g.key]}><Icon name="chevron" size={11} /></span>
        </button>
        {#if !folded[g.key]}
          {#each g.rows as r (rowKey(r))}
            {@const eta = formatEta(r.item.eta, r.item.st, now)}
            {@const link = panelLink(r.item.l)}
            <div class="row" class:phone class:fresh={fresh[rowKey(r)]} class:done={r.item.st === "shipped"} animate:flip={{ duration: moveMs }} in:receive={{ key: rowKey(r) }} out:send={{ key: rowKey(r) }}>
              <button class="row-hit" onclick={(e) => openDetail(r, e)} aria-label={r.item.t}>
                <PanelStatus st={r.item.st} />
                <span class="t ell">{r.item.t}</span>
                <span class="meta">
                  {@render ownerCell(r.item.o)}
                  {#if by === "release"}
                    <span class="rel st s-{STATUSES.includes(r.item.st) ? r.item.st : 'other'}">{STATUS_LABEL[r.item.st] || r.item.st || ""}</span>
                  {:else}
                    <span class="rel mono" class:none={!r.item.rel}>{r.item.rel}</span>
                  {/if}
                  <span class="eta" class:late={eta.late} class:none={!eta.text}>{eta.text}</span>
                </span>
              </button>
              {#if link?.kind === "url"}
                <a class="go" href={link.href} target="_blank" rel="noopener noreferrer" title="Open link"><Icon name="link" size={13} /></a>
              {:else if link}
                <a class="go" href="#{r.item.l}" onclick={(e) => follow(r.item.l, e)} title="Go to message"><Icon name="reply" size={13} /></a>
              {:else}
                <span class="go none"></span>
              {/if}
            </div>
          {/each}
        {/if}
      </section>
    {/each}
    {#if archived && !showArchived}
      <button class="pact link-btn archived" onclick={() => (showArchived = true)}>Show {archived} archived</button>
    {/if}
  {/if}
  {#if form}{@render itemForm()}{:else if info?.canWrite && items.length > 0}
    <button class="pact add-row" onclick={startAdd}><Icon name="plus" size={12} /> Add item</button>
  {/if}
{/snippet}

{#snippet detailBody(r)}
  {@const eta = formatEta(r.item.eta, r.item.st, now)}
  {@const link = panelLink(r.item.l)}
  <div class="d-title">{r.item.t}</div>
  <!-- The pictures of the message the row links to, in the flow and without a
       frame; a tap opens the app's image viewer. A message this device does
       not have, or one that was deleted, is a quiet sentence. -->
  {#if linked?.state === "pictures"}
    <div class="d-pics" class:one={linked.images.length === 1} aria-label="Pictures from the linked message">
      {#each linked.images as tok (tok.blobId)}
        <div class="d-pic">
          <Attachment channelId={linked.channelId} {tok} messageId={linked.msg.id} sender={linked.msg.sender} sent={linked.msg.sent} tile walk={false} />
        </div>
      {/each}
    </div>
  {:else if linked?.note}
    <p class="d-note">{linked.note}</p>
  {/if}
  <dl class="d-grid">
    <dt>Status</dt>
    <dd><PanelStatus st={r.item.st} size={13} />{STATUS_LABEL[r.item.st] || r.item.st || "None"}</dd>
    <dt>Owner</dt>
    <dd>{@render ownerCell(r.item.o)}</dd>
    <dt>Release</dt>
    <dd class="mono">{r.item.rel || "Unscheduled"}</dd>
    <dt>ETA</dt>
    <dd class:late={eta.late}>{r.item.eta || "None"}</dd>
    {#if link}
      <dt>Link</dt>
      <dd class="ell">
        {#if link.kind === "url"}<a href={link.href} target="_blank" rel="noopener noreferrer">{link.href}</a>{:else}<a href="#{r.item.l}" onclick={(e) => { detail = null; follow(r.item.l, e); }}>Go to message</a>{/if}
      </dd>
    {/if}
    <dt>Written by</dt>
    <dd class="ell">{nameFor(r.authorFpr)} <span class="muted">· {ago(r.at)}</span></dd>
  </dl>
  {#if versions.length}
    <div class="d-vers">
      <div class="d-cap">Earlier</div>
      {#each versions.slice().reverse() as v, i (i)}
        <div class="d-ver"><span class="ell">{v.item.t}</span><span class="muted">{STATUS_LABEL[v.item.st] || v.item.st} · {ago(v.at)}</span></div>
      {/each}
    </div>
  {/if}
  {#if r.mine || (info?.canRemove && !r.mine)}
    <div class="d-actions">
      {#if r.mine}
        <button class="pact" onclick={() => clearOwn(r)}>Delete</button>
        <button class="pact go" onclick={() => startEdit(r)}>Edit</button>
      {:else}
        <button class="pact danger" onclick={() => remove(r)}>Remove</button>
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
      <button type="button" class="pact" onclick={() => (settings = null)}>Cancel</button>
      <button type="submit" class="pact go" disabled={busy}>Save</button>
    </span>
  </form>
{/snippet}

{#if !missing}
  <div class="card" class:inline class:tile class:phone={S.isMobile && !inline} class:open={open && !(S.isMobile && !inline)} role="region" aria-label="Panel {info?.title || ''}">
    <div class="head">
      <button class="h-main" onclick={toggleOpen} aria-expanded={open}>
        <span class="title ell">{info?.title || "Panel"}</span>
        {@render countsLine()}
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
              <button role="menuitem" class="m-by" onclick={() => { setGroup(by === "status" ? "release" : "status"); menuOpen = false; }}><Icon name="list" size={13} /> Group by {by === "status" ? "release" : "status"}</button>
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
    {@render strip()}
    {#if open && !(S.isMobile && !inline)}
      <div class="body">
        {#if settings}{@render settingsForm()}{:else if info?.widgets?.length}<WidgetGrid widgets={info.widgets} gid={panelId} />{:else}{@render rows(S.isMobile)}{/if}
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
          <button class="pact link-btn" onclick={() => (detail = null)}><Icon name="back" size={12} /> All items</button>
          {@render detailBody(detailRow)}
        </div>
      {:else if info?.widgets?.length}
        <WidgetGrid widgets={info.widgets} gid="{panelId}-s" />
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
  /* A list on the surface it sits on. The pinned panel is a band under the
     channel header, closed by one hairline; inline and in a tile it is the
     same list with nothing around it. Its own width decides the layout. */
  .card {
    position: relative;
    container: panel / inline-size;
    padding: 0 var(--sp-4);
    border-bottom: 1px solid var(--hairline);
    flex: none;
    min-width: 0;
  }
  .card.inline {
    width: 100%;
    max-width: 560px;
    margin: 6px 0 2px;
    padding: 0;
    border-bottom: 0;
  }
  .card.phone {
    padding: 0 var(--sp-3);
  }
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    height: 44px;
  }
  .h-main {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    flex: 1;
    min-width: 0;
    background: none;
    border: 0;
    border-radius: 0;
    padding: 0;
    color: inherit;
    cursor: pointer;
    text-align: start;
  }
  .title {
    font-family: var(--display-font);
    font-size: 15px;
    font-weight: 600;
    letter-spacing: -0.01em;
    color: var(--text);
    flex: 0 1 auto;
    min-width: 0;
  }
  .counts {
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    flex: none;
  }
  /* The rule under the header is the progress: one 2px line across the
     panel, its segments the statuses in proportion. */
  .strip {
    display: flex;
    gap: 2px;
    height: 2px;
  }
  .seg {
    display: block;
    flex-basis: 0;
    min-width: 3px;
    border-radius: 1px;
  }
  .seg.s-asked {
    background: var(--border-strong);
  }
  .seg.s-building {
    background: var(--warn);
  }
  .seg.s-review {
    background: var(--aurora-2);
  }
  .seg.s-shipped {
    background: var(--accent);
  }
  .seg.s-other {
    background: var(--text-muted);
  }
  .seg.s-empty {
    background: var(--hairline);
  }
  /* Group by: two words; the one in force is in full ink. */
  .by {
    display: inline-flex;
    gap: var(--sp-3);
    flex: none;
  }
  .by button,
  .pact {
    min-width: 0;
    min-height: 0;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    box-shadow: none;
    color: var(--text-muted);
    font-size: var(--fs-small);
    font-weight: 500;
    cursor: pointer;
  }
  .by button.on {
    color: var(--text);
    font-weight: 600;
  }
  .by button:hover,
  .pact:hover:not(:disabled) {
    background: none;
    color: var(--text);
  }
  /* A text action. `go` is the one that commits; `danger` the one that
     removes somebody else's row. */
  .pact {
    display: inline-flex;
    align-items: center;
    gap: 5px;
  }
  .pact.go {
    color: var(--accent-hover);
    font-weight: 600;
  }
  .pact.go:hover:not(:disabled) {
    color: var(--accent-hover);
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  .pact.danger {
    color: var(--danger-text);
  }
  .pact:disabled {
    opacity: 0.45;
    cursor: default;
  }
  .switch {
    max-width: 140px;
    height: 24px;
    padding: 0;
    font-size: var(--fs-small);
    background: none;
    color: var(--text-muted);
    border: 0;
  }
  .icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    min-width: 0;
    min-height: 0;
    border: 0;
    border-radius: 0;
    background: none;
    color: var(--text-muted);
    cursor: pointer;
    flex: none;
    padding: 0;
  }
  .icon-btn :global(svg),
  .g-chev :global(svg),
  .go :global(svg),
  .pact :global(svg),
  .menu button :global(svg) {
    flex: none;
  }
  .icon-btn:hover {
    background: none;
    color: var(--text);
  }
  .chev :global(svg),
  .g-chev :global(svg) {
    transition: transform var(--dur-move) var(--ease-out);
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
    display: inline-flex;
  }
  /* The menu floats over the feed, so it is the one thing here that is a
     surface. */
  .menu {
    position: absolute;
    right: 0;
    top: 28px;
    z-index: 30;
    min-width: 176px;
    padding: var(--sp-1);
    background: var(--bg-elevated);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-pop);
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
  /* "Group by" lives in the header while there is room for it, and in the
     menu when there is not. */
  .m-by {
    display: none;
  }
  @container panel (max-width: 520px) {
    .head > .by {
      display: none;
    }
    .menu .m-by {
      display: flex;
    }
  }
  .body {
    max-height: calc(46 * var(--vh));
    overflow-y: auto;
    padding: var(--sp-2) 0 var(--sp-3);
    mask-image: linear-gradient(to bottom, #000 calc(100% - 16px), transparent);
    animation: open var(--dur-move) var(--ease-out);
  }
  .inline .body {
    max-height: none;
    mask-image: none;
  }
  /* A grid tile: the inline card filling its cell. Its body takes the
     cell's height and scrolls past a tile's worth of rows, with the fade. */
  .card.tile {
    margin: 0;
    max-width: none;
  }
  .card.tile:not(.phone) {
    height: 100%;
    display: flex;
    flex-direction: column;
  }
  .card.tile.phone {
    border-radius: var(--radius-md);
  }
  .tile .body {
    flex: 1 1 auto;
    max-height: 420px;
    mask-image: linear-gradient(to bottom, #000 calc(100% - 16px), transparent);
  }
  @keyframes open {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
  }
  .group + .group {
    margin-top: var(--sp-2);
  }
  /* A group's heading: its mark, its name, how many. Type, and the fold. */
  .g-head {
    position: sticky;
    top: 0;
    z-index: 1;
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    height: 28px;
    min-height: 0;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: var(--panel-ground, var(--bg));
    color: var(--text-muted);
    cursor: pointer;
  }
  .g-label {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text);
  }
  .g-n {
    font-size: var(--fs-small);
    font-variant-numeric: tabular-nums;
  }
  .g-chev {
    display: inline-flex;
    opacity: 0;
    transition: opacity var(--dur-quick) ease;
  }
  .g-head:hover .g-chev,
  .g-head:focus-visible .g-chev,
  .g-chev.shut {
    opacity: 1;
  }
  /* A row is one line: mark, title, then who, which release and when, each
     in its own column so the eye can run down any of them. */
  .row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 24px;
    align-items: center;
    gap: 0;
    position: relative;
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
    grid-template-columns: 20px minmax(0, 1fr) 132px 72px 64px;
    column-gap: var(--sp-3);
    align-items: center;
    min-height: 32px;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    color: inherit;
    text-align: start;
    cursor: pointer;
    min-width: 0;
  }
  .row-hit:hover {
    background: none;
  }
  .meta {
    display: contents;
  }
  .t {
    font-size: var(--fs-ui);
    color: var(--text);
  }
  .done .t {
    color: var(--text-muted);
  }
  .row-hit:hover .t {
    text-decoration: underline;
    text-decoration-color: var(--border-strong);
    text-underline-offset: 3px;
  }
  .owner {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .rel {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .rel.mono {
    font-size: var(--fs-tiny);
  }
  .rel.st.s-building {
    color: var(--warn-text);
  }
  .rel.st.s-review {
    color: var(--aurora-2);
  }
  .rel.st.s-shipped {
    color: var(--accent-hover);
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
    justify-content: flex-end;
    color: var(--text-muted);
  }
  .row:hover .go,
  .go:focus-visible {
    color: var(--text);
  }
  /* Narrow (a dashboard tile, the phone's sheet, a split window): the title
     keeps the line and the rest goes under it. */
  @container panel (max-width: 520px) {
    .row-hit {
      grid-template-columns: 20px minmax(0, 1fr);
      row-gap: 1px;
      padding: 6px 0;
    }
    .row-hit > :global(.pstat) {
      align-self: start;
      margin-top: 2px;
    }
    .meta {
      grid-column: 2;
      display: flex;
      align-items: center;
      gap: var(--sp-3);
      min-width: 0;
    }
    .meta .none {
      display: none;
    }
    .eta {
      text-align: start;
    }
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
  }
  .skel i {
    width: 12px;
    height: 12px;
    border-radius: 50%;
    background: var(--bg-3);
  }
  .skel b {
    height: 8px;
    width: 46%;
    border-radius: 4px;
    background: var(--bg-3);
  }
  .empty {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    padding: var(--sp-1) 0;
    color: var(--text-muted);
    font-size: var(--fs-ui);
  }
  .add-row {
    margin-top: var(--sp-2);
    height: 28px;
  }
  .archived {
    margin-top: var(--sp-2);
  }
  /* Add and edit: the row being written, as fields on rules. No boxes; the
     rule under a field takes the accent while it has the caret. */
  .form {
    display: grid;
    grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) minmax(0, 1fr) minmax(0, 2fr);
    column-gap: var(--sp-4);
    row-gap: var(--sp-3);
    padding: var(--sp-3) 0 var(--sp-1);
  }
  .form input,
  .settings input,
  .settings select {
    width: 100%;
    height: 28px;
    min-width: 0;
    padding: 0;
    font-size: var(--fs-ui);
    color: var(--text);
    background: none;
    border: 0;
    border-bottom: 1px solid var(--border);
    border-radius: 0;
    box-shadow: none;
    outline: none;
  }
  .form input:focus,
  .settings input:focus,
  .settings select:focus {
    border-bottom-color: var(--accent);
    box-shadow: none;
  }
  .f-title {
    grid-column: 1 / -1;
    height: 32px !important;
    font-size: 15px !important;
    font-weight: 500;
  }
  .f-status {
    grid-column: 1 / -1;
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-4);
  }
  .f-status button {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    min-height: 0;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    color: var(--text-muted);
    font-size: var(--fs-ui);
    cursor: pointer;
  }
  .f-status button:hover {
    background: none;
    color: var(--text);
  }
  .f-status button.on {
    color: var(--text);
    font-weight: 600;
  }
  .f-status button:not(.on) :global(.pstat) {
    opacity: 0.55;
  }
  .f-field {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .f-field > span,
  .settings label > span,
  .s-cap,
  .d-cap {
    font-size: var(--fs-micro);
    color: var(--text-muted);
  }
  .f-actions {
    grid-column: 1 / -1;
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-4);
  }
  .f-actions .pact {
    font-size: var(--fs-ui);
  }
  @container panel (max-width: 520px) {
    .form {
      grid-template-columns: 1fr 1fr;
    }
    .f-link {
      grid-column: 1 / -1;
    }
  }
  /* The detail floats beside its row on a desktop, so it is a surface; what
     is in it is the same flat type. */
  .scrim {
    position: fixed;
    inset: 0;
    z-index: 60;
  }
  .pop {
    position: fixed;
    z-index: 61;
    width: 340px;
    max-height: calc(100 * var(--vh) - 32px);
    overflow-y: auto;
    padding: var(--sp-4);
    background: var(--bg-elevated);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-pop);
  }
  .d-title {
    font-family: var(--display-font);
    font-size: 16px;
    font-weight: 600;
    letter-spacing: -0.01em;
    line-height: 1.3;
    margin-bottom: var(--sp-3);
    overflow-wrap: anywhere;
  }
  /* The linked message's pictures: in the flow, no frame, side by side when
     there are two. */
  .d-pics {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: var(--sp-2);
    margin-bottom: var(--sp-3);
  }
  .d-pics.one {
    grid-template-columns: 1fr;
  }
  .d-pic {
    position: relative;
    aspect-ratio: 4 / 3;
    min-width: 0;
    overflow: hidden;
    border-radius: var(--radius-sm);
  }
  .d-pics.one .d-pic {
    aspect-ratio: 16 / 10;
  }
  .d-pic :global(.frame) {
    width: 100%;
    height: 100%;
  }
  .d-note {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .d-grid {
    display: grid;
    grid-template-columns: 84px minmax(0, 1fr);
    row-gap: 7px;
    margin: 0;
    font-size: var(--fs-ui);
  }
  .d-grid dt {
    color: var(--text-muted);
    font-size: var(--fs-small);
    align-self: center;
  }
  .d-grid dd {
    margin: 0;
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }
  .d-grid dd .owner {
    font-size: var(--fs-ui);
    color: var(--text);
  }
  .d-grid a {
    color: var(--accent-hover);
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .d-vers {
    margin-top: var(--sp-4);
  }
  .d-cap,
  .s-cap {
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
    gap: var(--sp-4);
    margin-top: var(--sp-4);
  }
  .d-actions .pact {
    font-size: var(--fs-ui);
  }
  .settings {
    display: grid;
    gap: var(--sp-3);
    padding: var(--sp-3) 0 6px;
    max-width: 420px;
  }
  .settings label {
    display: grid;
    gap: 2px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .settings label.check {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    color: var(--text);
  }
  .settings label.check input {
    width: auto;
    height: auto;
    border: 0;
  }
  .settings label.check > span {
    font-size: var(--fs-ui);
    color: var(--text);
  }
  .s-w {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 72px 24px;
    gap: var(--sp-2);
    align-items: center;
    font-size: var(--fs-ui);
    padding: 2px 0;
  }
  /* Phone: the sheet's list. The sheet is a container of its own, so the rows
     take their two-line form from its width like anywhere else. */
  .sheet {
    container: panel / inline-size;
    --panel-ground: var(--bg-2);
    padding: 0 var(--sp-2) var(--sp-3);
  }
  .sheet-top {
    position: sticky;
    top: 0;
    z-index: 2;
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--sp-1) 0 var(--sp-2);
    background: var(--bg-2);
  }
  .sheet .by button {
    font-size: var(--fs-ui);
  }
  .sheet .g-head {
    height: 32px;
  }
  .sheet .t {
    font-size: 15px;
  }
  .sheet .row-hit {
    min-height: 48px;
  }
  .sheet .form input {
    height: 40px;
    font-size: 16px;
  }
  .sheet .f-status {
    justify-content: space-between;
    gap: 0 var(--sp-2);
  }
  .sheet .f-status button {
    min-height: 40px;
    font-size: 14px;
  }
  .sheet .f-actions .pact,
  .sheet .d-actions .pact {
    min-height: 40px;
    font-size: 15px;
  }
  .sheet-detail {
    padding: var(--sp-1) 0;
  }
  .sheet-detail > .pact {
    margin-bottom: var(--sp-3);
  }
  :global(:root[data-motion="reduced"]) .row.fresh,
  :global(:root[data-motion="reduced"]) .body {
    animation: none;
  }
</style>
