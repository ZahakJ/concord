<script>
  // People (docs/MIGRATION-DISCORD.md 2.18; the design's 8.2 and 8.3): the
  // owner's page of every name in the history, and one name's sheet.
  //
  //   the mode       one sentence; its bold words are the control
  //   Waiting for you  requests, holders who left, the batch link, a fork,
  //                  a register the log does not match
  //   Everyone       every name with one right-hand word, searchable, a
  //                  window of rows drawn at a time (thousands of names)
  //   a name         one sentence of state and the acts it allows, History
  //
  // The core decides; this page only offers what the sentence allows, and
  // says the core's refusal when one comes back.
  import { tick, untrack } from "svelte";
  import RailShell from "./RailShell.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import EmptyState from "../EmptyState.svelte";
  import PeopleMirror from "./PeopleMirror.svelte";
  import PeopleGive from "./PeopleGive.svelte";
  import PeopleMember from "./PeopleMember.svelte";
  import { S, appLocale, dismissToast, flashSlot, refreshChronLinks, refreshChronicle, tintFor } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { codeMatch, parseMessageLink } from "../lib/chronlink.js";
  import * as P from "../lib/people.js";
  import * as H from "../lib/handinvite.js";
  import { plural } from "../lib/plural.js";
  import { humanError } from "../lib/errors.js";

  let { onClose } = $props();

  const gid = S.activeGuildId;
  // A member who is not the owner reads the same names, read-only, from what
  // the guild shares (PeopleMember.svelte): no requests, invites or register.
  const owner = !!S.guilds.find((g) => g.id === gid)?.isOwner;
  const locale = appLocale();
  const ROW = 44;

  let view = $state(null);
  let loadErr = $state("");
  let q = $state("");
  let open = $state(typeof S.modal?.author === "number" ? S.modal.author : -1);
  let selecting = $state(false);
  let picked = $state({});
  let portraits = $state({});
  let busy = $state(false);
  let actErr = $state("");
  let history = $state([]);
  let pasted = $state("");
  let msgLink = $state("");
  let unlinking = $state(false);
  let modeAsk = $state(false);
  // Personal links (PERSONAL-INVITES 13). A minted link is shown once, here,
  // and nowhere else: not in page storage, not in a log.
  let minted = $state(null); // { author, url, name, expires } on the sheet
  let allList = $state(null); // Invite all's answer, until the page closes
  let code = $state("");
  let renewing = $state(false);

  // How long the page took from asking to the first rows drawn, for the
  // performance check (scripts/e2e: People with 4,096 names).
  let t0 = performance.now();
  let offers = $state([]);
  async function load() {
    try {
      const [v, o] = await Promise.all([api.chroniclePeople(gid), api.chronicleOwnerOffers(gid).catch(() => [])]);
      view = v;
      offers = o || [];
      loadErr = "";
      await tick();
      requestAnimationFrame(() => {
        if (t0 >= 0) {
          const ms = Math.round(performance.now() - t0);
          globalThis.__peopleOpenMs = ms;
          t0 = -1;
        }
      });
    } catch (e) {
      loadErr = e?.message || String(e);
    }
  }
  $effect(() => {
    if (!S.chronicle) refreshChronicle(gid);
    if (owner) load();
  });

  // Bots are listed apart by the core; shown among the names only when the
  // owner asks, and always reachable by their sheet (a bot card's Manage).
  let showBots = $state(false);
  const names = $derived(showBots ? [...(view?.names || []), ...(view?.botNames || [])] : view?.names || []);
  const byAuthor = $derived(Object.fromEntries([...(view?.names || []), ...(view?.botNames || [])].map((r) => [r.author, r])));
  // Everyone, in the design's order: the owner's own first, then by how
  // much each name wrote, then by name.
  const ordered = $derived(
    [...names].sort((a, b) => (b.you ? 1 : 0) - (a.you ? 1 : 0) || (b.messages || 0) - (a.messages || 0) || a.name.localeCompare(b.name)),
  );
  const shown = $derived(q.trim() ? ordered.filter((r) => P.matches(r, q)) : ordered);
  const wait = $derived(P.waiting(names));
  const disagree = $derived(P.disagreeLine(view?.disagree));
  const fork = $derived(P.forkLine(view?.fork));
  const restored = $derived(view?.restored ? `An edition from an older Concord on one of your devices came without the register, at edition ${view.restored}. This device put it back.` : "");
  const row = $derived(open >= 0 ? byAuthor[open] || null : null);
  const sh = $derived(row ? P.sheet(row, locale, { ended: S.bridge?.policy?.state === "off" }) : null);
  const nPicked = $derived(Object.values(picked).filter(Boolean).length);

  // ---- the window of rows ----
  let listEl = $state(null);
  let win = $state({ from: 0, to: 40 });
  function scrollerOf(el) {
    for (let p = el?.parentElement; p; p = p.parentElement) {
      const o = getComputedStyle(p).overflowY;
      if (o === "auto" || o === "scroll") return p;
    }
    return document.scrollingElement;
  }
  $effect(() => {
    if (!listEl) return;
    const sc = scrollerOf(listEl);
    const n = shown.length;
    const update = () => {
      const top = listEl.getBoundingClientRect().top - sc.getBoundingClientRect().top + sc.scrollTop;
      win = P.windowOf({ scrollTop: sc.scrollTop, viewport: sc.clientHeight, top, rowH: ROW, n });
    };
    update();
    sc.addEventListener("scroll", update, { passive: true });
    const ro = new ResizeObserver(update);
    ro.observe(sc);
    return () => {
      sc.removeEventListener("scroll", update);
      ro.disconnect();
    };
  });
  const drawn = $derived(shown.slice(win.from, win.to));

  // Portraits for the rows drawn, and for Waiting and the sheet.
  let asking = new Set();
  $effect(() => {
    const want = [...drawn.map((r) => r.author), ...wait.asks.map((r) => r.author), ...wait.left.map((r) => r.author), ...(open >= 0 ? [open] : [])].filter(
      (a) => portraits[a] === undefined && !asking.has(a),
    );
    if (!want.length) return;
    const ids = want.slice(0, 256);
    ids.forEach((a) => asking.add(a));
    api
      .chroniclePortraits(gid, ids)
      .then((got) => {
        const next = { ...portraits };
        for (const a of ids) next[a] = got?.[a] || "";
        portraits = next;
      })
      .catch(() => {})
      .finally(() => ids.forEach((a) => asking.delete(a)));
  });

  // ---- the code in a direct message ----
  // One request, no mirror check: look in the direct messages with the asker
  // for a line carrying this request's code.
  let dmCheck = $state(null);
  // A plain key, so a reload of the names or of the guild list (presence,
  // renames) does not blank the line and fetch again.
  const dmAsk = $derived(row?.asks?.length === 1 && !row.asks[0].mine && !row.asks[0].checked ? row.asks[0] : null);
  const dmChan = $derived(dmAsk ? (S.guilds || []).find((x) => x.kind === "dm" && x.dmPeer === dmAsk.member)?.channels?.[0]?.id || "" : "");
  const dmKey = $derived(dmAsk ? `${dmAsk.member}|${dmAsk.code}|${dmChan}` : "");
  $effect(() => {
    const key = dmKey;
    if (!key) {
      dmCheck = null;
      return;
    }
    const a = untrack(() => dmAsk);
    const chan = untrack(() => dmChan);
    let live = true;
    const who = a.memberName || "the member";
    const base = { who, code: a.code, found: false, when: "" };
    if (!chan) {
      dmCheck = base;
      return;
    }
    api
      .messages(chan)
      .then((ms) => {
        if (!live) return;
        // A message the member sent and signed: not a system row, a deleted
        // one, or an unverified backfill.
        const hit = (ms || [])
          .filter((m) => m.sender === a.member && !m.kind && !m.deleted && !m.unverified && codeMatch(m.content || "", a.code) === "ok")
          .pop();
        dmCheck = hit
          ? { ...base, found: true, when: new Date(hit.sent).toLocaleString(locale, { day: "numeric", month: "long", hour: "numeric", minute: "2-digit" }) }
          : base;
      })
      .catch(() => live && (dmCheck = base));
    return () => (live = false);
  });

  // ---- a name's sheet ----
  $effect(() => {
    if (open < 0) return;
    history = [];
    api
      .chronicleNameHistory(gid, open)
      .then((h) => (history = h || []))
      .catch(() => (history = []));
  });
  // A sheet's acts answer in one toast slot, and the answer goes when the
  // sheet does: "deuterium is Bashir" used to sit over quinoline's sheet,
  // and then over the decline under it. The sheet itself says the outcome
  // (its sentence, and its History).
  let toast = 0;
  function said(msg) {
    toast = flashSlot("people", msg, "success");
  }
  function quiet() {
    if (toast) dismissToast(toast);
    toast = 0;
  }
  $effect(() => () => quiet());
  function openName(a) {
    if (selecting) {
      // Discord's deleted account stays held: it is not picked for a batch
      // (the core refuses a release that names it).
      if (byAuthor[a]?.deleted) return said(`${byAuthor[a].name} stays held: nobody is behind it.`);
      picked = { ...picked, [a]: !picked[a] };
      return;
    }
    quiet();
    open = a;
    pasted = "";
    msgLink = "";
    actErr = "";
    unlinking = false;
    minted = null;
    code = "";
    renewing = false;
  }
  function back() {
    quiet();
    open = -1;
    actErr = "";
    minted = null;
    code = "";
  }

  async function act(fn, done) {
    if (busy) return;
    busy = true;
    actErr = "";
    try {
      const res = await fn();
      await load();
      refreshChronLinks(gid).catch(() => {});
      if (done && !res?.quiet) said(done);
      if (open >= 0) history = (await api.chronicleNameHistory(gid, open).catch(() => history)) || [];
    } catch (e) {
      const msg = e?.message || String(e);
      // A refused invite carries the core's reason: said in words.
      const why = H.refusedCode(msg);
      actErr = why ? H.whyNot(why, row?.name || "") : humanError(msg);
    } finally {
      busy = false;
      unlinking = false;
    }
  }
  const hold = (r) => act(() => api.chronicleCustodyHold(gid, [r.author]), `${r.name} is held back`);
  const release = (r) => act(() => api.chronicleCustodyRelease(gid, [r.author]), `Members may ask for ${r.name}`);
  const link = (r, a, basis) =>
    act(
      () => api.chronicleLinkPick(gid, a.member, a.claimId, basis, basis === "post" ? pasted : "", basis === "post" ? msgLink : ""),
      a.mine ? `${r.name} is yours` : `${r.name} is ${a.memberName}`,
    );
  const decline = (r, a) => act(() => api.chronicleLinkDecline(gid, a.member, a.claimId), "Declined");
  const unlink = (r) =>
    r.basis === "invite" && r.invite?.member === r.member
      ? unlinkInvite(r)
      : act(() => api.chronicleLinkRemove(gid, r.author), `${r.name} is unlinked`);
  const pasteState = $derived(row?.asks?.length === 1 && pasted.trim() ? codeMatch(pasted, row.asks[0].code) : "");
  const linkState = $derived(msgLink.trim() ? parseMessageLink(msgLink) : null);

  // ---- personal links ----
  const guildName = $derived((S.guilds || []).find((g) => g.id === gid)?.name || "the guild");
  async function copy(text, what) {
    try {
      await navigator.clipboard.writeText(text);
      said(what);
    } catch {
      actErr = "Copying was refused; select the link and copy it yourself.";
    }
  }
  const inviteOne = (r) =>
    act(async () => {
      const [l] = await api.invitesMintFor(gid, r.author);
      minted = { author: r.author, url: l.url, name: l.name, expires: l.expires };
    });
  const newLink = (r, unlink) =>
    act(async () => {
      const l = await api.invitesNewLink(gid, r.author, unlink);
      minted = { author: r.author, url: l.url, name: l.name, expires: l.expires };
      renewing = false;
    });
  // A wrong code is counted by the core: the sheet reads it back either way,
  // so the tries left and Unlink and send a new link show at once.
  const checkCode = (r) =>
    act(async () => {
      try {
        await api.invitesConfirmCode(gid, r.invite.iid, r.invite.member, code);
      } catch (e) {
        await load();
        // A wrong code is said by the tries line under the box.
        if (/not the code/.test(e?.message || "")) return { quiet: true };
        throw new Error(humanError(e));
      }
      code = "";
    }, `${r.name}'s code matched`);
  const giveRole = (r, role) => act(() => api.assignRole(gid, r.invite.member, role.id, true), `${role.name} given`);
  const takeRole = (r, role) => act(() => api.assignRole(gid, r.invite.member, role.id, false), `${role.name} taken back`);
  // A link out and unused can be cancelled outright (it then stops working),
  // which is also what Give to… asks for when one is out.
  const cancelLink = (r) => act(() => api.invitesRevoke(gid, r.invite.iid, false), `The link for ${r.name} is cancelled`);
  const unlinkInvite = (r) => act(() => api.invitesRevoke(gid, r.invite.iid, false), `${r.name} is unlinked`);
  async function inviteAll() {
    await act(async () => {
      allList = await api.invitesMintAll(gid);
    });
  }
  const invitable = $derived(names.filter((r) => H.fresh(r)).length);

  // ---- the page's acts ----
  async function batch() {
    await act(async () => {
      const n = await api.chronicleLinkCheckedBatch(gid);
      said(`Linked ${plural(n, "name")}`);
    });
  }
  const settle = () => act(() => api.chronicleLinkSettle(gid), "Published the next edition");
  async function setMode(mode) {
    modeAsk = false;
    await act(() => api.chronicleCustodyMode(gid, mode), mode === "handed" ? "You hand out old messages" : "Members may ask");
  }
  const waitingOnOpen = $derived(names.filter((r) => !r.member && r.base === "open" && !r.explicit && r.asks?.length).reduce((n, r) => n + r.asks.length, 0));
  async function holdPicked(release) {
    const ids = Object.keys(picked).filter((k) => picked[k]).map(Number);
    if (!ids.length) return;
    await act(
      () => (release ? api.chronicleCustodyRelease(gid, ids) : api.chronicleCustodyHold(gid, ids)),
      release ? `Members may ask for ${plural(ids.length, "name")}` : `${plural(ids.length, "name")} held back`,
    );
    picked = {};
    selecting = false;
  }
</script>

{#snippet face(r, size)}
  <Avatar name={r.name || "?"} image={portraits[r.author] || ""} color={tintFor(r.name || "?")} {size} />
{/snippet}

{#snippet sentence(parts)}
  {#each parts as p, i (i)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}
{/snippet}

{#if !owner}
  <PeopleMember {onClose} />
{:else}
<RailShell title="People" wide {onClose}>
  {#if !S.chronicle}
    <div class="empty-wrap"><EmptyState icon="members" headline="No history here" sub="Import the old guild's history first." /></div>
  {:else if loadErr}
    <p class="err" role="alert">{loadErr}</p>
  {:else if !view}
    <p class="faint">Reading the register…</p>
  {:else if row && sh}
    <!-- One name. -->
    <div class="sheet" data-testid="people-sheet">
      <button type="button" class="back link" onclick={back}><Icon name="back" size={12} /> All names</button>
      <div class="who">
        {@render face(row, 48)}
        <div class="col">
          <h3 class="nm">{row.name}</h3>
          <span class="faint">
            {row.messages ? plural(row.messages, "message").replace(String(row.messages), P.count(row.messages, locale)) : row.mirror ? "Writes in the old guild" : "In the history"}{row.twin ? " · looks the same as another name" : ""}
          </span>
        </div>
      </div>
      <p class="state" data-testid="people-state">{@render sentence(sh.parts)}</p>
      {#if dmCheck}
        <!-- Has the code come? Read from the direct messages with the asker,
             matched against this request's code (walkthrough 078). -->
        <p class="dmcheck" class:ok={dmCheck.found} data-testid="people-dm-check">
          {#if dmCheck.found}
            <Icon name="check" size={12} /> {dmCheck.who}'s code arrived in your direct messages{dmCheck.when ? `, ${dmCheck.when}` : ""}: <span class="mono">CONCORD-LINK {dmCheck.code}</span>, the code of this request.
          {:else}
            Not in your direct messages from {dmCheck.who} yet. It should read <span class="mono">CONCORD-LINK {dmCheck.code}</span>.
          {/if}
        </p>
      {/if}

      {#if row.invitable || row.invite}
        {@const inv = row.invite}
        <section class="pinv" data-testid="people-invite">
          {#if inv}<p class="pinv-line">{H.line(inv, row.name, locale)}</p>{/if}
          {#if minted && minted.author === row.author}
            <div class="linkbox" data-testid="people-invite-link">
              <span class="mono url">{minted.url}</span>
              <button type="button" class="text strong" onclick={() => copy(minted.url, "Link copied")} data-testid="people-invite-copy"
                ><Icon name="copy" size={12} /> Copy</button
              >
            </div>
            <p class="quiet-line">
              Send it to {minted.name} yourself, in a chat you know is theirs. When they join, ask them there for the four digits
              Concord shows them.
            </p>
          {:else if H.fresh(row)}
            <div class="acts">
              <button type="button" class="text strong" disabled={busy} onclick={() => inviteOne(row)} data-testid="people-invite-mint">Invite</button>
            </div>
            <p class="quiet-line">Makes a personal link that lets them join as {row.name}, with these messages theirs. You send it.</p>
          {:else if H.out(inv)}
            {#if renewing}
              <p class="confirm">
                The link already out stops working.
                <button type="button" class="text strong" disabled={busy} onclick={() => newLink(row, false)} data-testid="people-invite-renew-confirm">New link</button>
                <button type="button" class="text" onclick={() => (renewing = false)}>Keep</button>
              </p>
            {:else}
              <div class="acts">
                <button type="button" class="text" disabled={busy} onclick={() => (renewing = true)} data-testid="people-invite-renew">New link</button>
                <button type="button" class="text" disabled={busy} onclick={() => cancelLink(row)} data-testid="people-invite-cancel">Cancel the link</button>
              </div>
            {/if}
          {/if}
          {#if inv?.code}
            <form class="codebox" onsubmit={(e) => (e.preventDefault(), checkCode(row))}>
              <input
                type="text"
                inputmode="numeric"
                autocomplete="off"
                maxlength="7"
                bind:value={code}
                placeholder="0000"
                aria-label="The four digits {row.name} read out"
                data-testid="people-invite-code"
              />
              <button type="submit" class="text strong" disabled={busy || code.replace(/\D/g, "").length !== 4} data-testid="people-invite-check">Check</button>
            </form>
          {/if}
          {#if H.triesLine(inv)}<p class="note warn" data-testid="people-invite-tries">{H.triesLine(inv)}</p>{/if}
          {#if inv?.mismatch && ["linked", "joined"].includes(inv?.status) && !(minted && minted.author === row.author)}
            <div class="acts">
              <button type="button" class="text del" disabled={busy} onclick={() => newLink(row, true)} data-testid="people-invite-relink">Unlink and send a new link</button>
            </div>
          {/if}
          {#if inv?.granted?.length || inv?.waiting?.length}
            <div class="roles" data-testid="people-invite-roles">
              {#each inv.granted || [] as g (g.id)}
                <span class="role" class:power={g.power}>
                  <span class="dot" style={g.color ? `background:${g.color}` : ""}></span>{g.name}
                  {#if g.power}<span class="faint">· has a power now</span>
                    <button type="button" class="text" disabled={busy} onclick={() => takeRole(row, g)}>Take back</button>{/if}
                </span>
              {/each}
              {#each inv.waiting || [] as w (w.id)}
                <span class="role waiting">
                  <span class="dot" style={w.color ? `background:${w.color}` : ""}></span>{w.name}
                  <span class="faint">· waiting for you</span>
                  <button type="button" class="text strong" disabled={busy} onclick={() => giveRole(row, w)} data-testid="people-invite-give">Give</button>
                </span>
              {/each}
            </div>
            <p class="quiet-line">
              Roles they held in the old guild that open nothing were given on confirmation. Roles with a power, or that open a room, wait
              for you.
            </p>
          {/if}
        </section>
      {:else if !row.member && row.inviteWhyNot}
        <!-- Why Invite is not offered, in the core's reason (walkthrough of
             0.69.32: a refused invite pointed here and found nothing). -->
        <section class="pinv" data-testid="people-invite-why">
          <p class="pinv-line">{H.whyNot(row.inviteWhyNot, row.name)}</p>
          {#if row.inviteWhyNot === "noexport" || row.inviteWhyNot === "noserver"}<PeopleMirror part="export" onApplied={load} />{/if}
        </section>
      {/if}

      <PeopleGive
        {gid}
        {row}
        {offers}
        {busy}
        {act}
        onMinted={(l) => (minted = { author: row.author, url: l.url, name: l.name, expires: l.expires })}
      />

      {#if row.asks?.length > 1}
        <ul class="asks">
          {#each row.asks as a (a.member + a.claimId)}
            <li data-testid="people-ask">
              <span><strong>{a.mine ? "You" : a.memberName}</strong> <span class="faint">· {P.askLine(a, locale)}</span></span>
              {#if a.warnings?.length}<span class="faint">{a.warnings[0]}</span>{/if}
              <span class="acts">
                <button type="button" class="text strong" disabled={busy || !!a.warnings?.length} onclick={() => link(row, a, a.mine ? "self" : a.checked ? "bot" : "word")}
                  data-testid="people-link">{a.checked ? "Link" : "Link, I know it's them"}</button>
                <button type="button" class="text" disabled={busy} onclick={() => decline(row, a)}>Decline</button>
              </span>
            </li>
          {/each}
        </ul>
      {:else if sh.acts.length}
        {@const a = row.asks?.[0]}
        {#if a?.warnings?.length}<p class="faint">{a.warnings[0]}</p>{/if}
        <div class="acts">
          {#each sh.acts as k (k)}
            {#if (k === "hold" || k === "release") && !row.hasId}
              <!-- No id yet: the register cannot name it (the note on the list says so). -->
            {:else if k === "hold"}
              <button type="button" class="text strong" disabled={busy} onclick={() => hold(row)} data-testid="people-hold">Hold back</button>
            {:else if k === "release"}
              <button type="button" class="text strong" disabled={busy} onclick={() => release(row)} data-testid="people-release">Release</button>
            {:else if k === "link"}
              <button type="button" class="text strong" disabled={busy || !!a?.warnings?.length} onclick={() => link(row, a, "bot")} data-testid="people-link">Link</button>
            {:else if k === "linkWord"}
              <button type="button" class="text strong" disabled={busy || !!a?.warnings?.length || pasteState === "ok"} onclick={() => link(row, a, "word")} data-testid="people-link">Link, I know it's them</button>
            {:else if k === "decline"}
              <button type="button" class="text" disabled={busy} onclick={() => decline(row, a)} data-testid="people-decline">Decline</button>
            {:else if k === "self"}
              <button type="button" class="text strong" disabled={busy} onclick={() => link(row, a, "self")} data-testid="people-self">This is me</button>
            {:else if k === "unlink" && !unlinking}
              <button type="button" class="text del" disabled={busy} onclick={() => (unlinking = true)} data-testid="people-unlink">Unlink</button>
            {/if}
          {/each}
        </div>
        {#if !row.hasId}
          <!-- No Hold back or Release without an id: no caption for them. -->
        {:else if sh.acts.includes("hold")}
          <p class="quiet-line">Hold back keeps this name out of reach: nobody can ask for it until you release it.</p>
        {:else if sh.acts.includes("release")}
          <p class="quiet-line">Release lets members ask for this name again.</p>
        {/if}
        {#if sh.acts.includes("linkPost")}
          <div class="paste">
            <label for="people-paste" class="faint">
              Or paste the post {a.memberName} made in the old Discord guild. It carries <span class="mono">CONCORD-LINK {a.code}</span>{#if a.mapDiscordId}, and must come from the
                account the export recorded for {row.name}: the same account, not the same name{/if}.
            </label>
            <textarea id="people-paste" rows="2" bind:value={pasted} placeholder="CONCORD-LINK …"></textarea>
            {#if pasteState === "other"}<span class="faint">That is another request's code.</span>
            {:else if pasteState === "none"}<span class="faint">No code in that text.</span>{/if}
            {#if pasteState === "ok"}
              <input type="text" bind:value={msgLink} placeholder="The message link, for members to follow (optional)" aria-label="The message link" />
              {#if linkState && !linkState.ok}<span class="faint">That is not a message link.</span>{/if}
              <button type="button" class="text strong" disabled={busy || (linkState && !linkState.ok)} onclick={() => link(row, a, "post")} data-testid="people-link-post">
                Link: I saw that account post this
              </button>
            {/if}
          </div>
        {/if}
        {#if unlinking}
          <p class="confirm">
            Its messages go back to the old name. {row.you ? "" : `${row.memberName} is told, and can end it for good.`}
            <button type="button" class="text del" disabled={busy} onclick={() => unlink(row)} data-testid="people-unlink-confirm">Unlink</button>
            <button type="button" class="text" onclick={() => (unlinking = false)}>Keep</button>
          </p>
        {/if}
      {/if}
      {#if actErr}<p class="err" role="alert">{actErr}</p>{/if}

      <h4>History</h4>
      {#if history.length}
        <ol class="history" data-testid="people-history">
          {#each history as l, i (i)}<li>{P.historyLine(l, locale)}</li>{/each}
        </ol>
      {:else}
        <p class="faint">Nothing in the log yet.</p>
      {/if}
    </div>
  {:else}
    {@const m = P.modeSentence(view.mode)}
    <p class="mode" data-testid="people-mode">
      {m[0]}{m[1]}{m[2]}
      <button type="button" class="text" onclick={() => (modeAsk = !modeAsk)} aria-expanded={modeAsk} data-testid="people-mode-change">Change</button>
    </p>
    <p class="quiet-line">
      {view.mode === "handed"
        ? "Nobody can ask for an old name: you link each one yourself."
        : "A member can ask to be linked to an old name, and you say yes or no."}
    </p>
    {#if modeAsk}
      <p class="confirm">
        {#if view.mode === "handed"}
          Let members ask? Names you have not held back open to requests.
          <button type="button" class="text strong" disabled={busy} onclick={() => setMode("ask")}>Let them ask</button>
        {:else}
          Hand them out yourself? Nobody can ask for a name you have not released.{waitingOnOpen ? ` ${plural(waitingOnOpen, "request")} waiting will be declined.` : ""}
          <button type="button" class="text strong" disabled={busy} onclick={() => setMode("handed")} data-testid="people-handed">Hand them out myself</button>
        {/if}
        <button type="button" class="text" onclick={() => (modeAsk = false)}>Keep</button>
      </p>
    {/if}
    {#if actErr}<p class="err" role="alert">{actErr}</p>{/if}

    <PeopleMirror part="matches" onApplied={load} />

    {#if wait.asks.length || wait.left.length || view.checked || disagree || fork || restored}
      <h4>Waiting for you</h4>
      <ul class="rows" data-testid="people-waiting">
        {#each [...wait.asks, ...wait.left] as r (r.author)}
          <li>
            <button type="button" class="row" onclick={() => openName(r.author)} data-testid="people-wait-row">
              {@render face(r, 28)}
              <span class="line"><span class="nm">{r.name}</span> <span class="faint">· {P.waitLine(r)}</span></span>
            </button>
          </li>
        {/each}
      </ul>
      {#if view.checked}
        <button type="button" class="text strong" disabled={busy} onclick={batch} data-testid="people-batch">Link the {view.checked} the mirror checked</button>
      {/if}
      {#if disagree}
        <p class="note" data-testid="people-disagree">
          {disagree}
          {#if view.disagree?.some((d) => d.author === -2)}<button type="button" class="text strong" disabled={busy} onclick={settle}>Publish it again</button>{/if}
        </p>
      {/if}
      {#if restored}<p class="note" data-testid="people-restored">{restored}</p>{/if}
      {#if fork}
        <p class="note" data-testid="people-fork">
          {fork}
          {#if view.fork?.forked && view.fork?.standing}<button type="button" class="text strong" disabled={busy} onclick={settle}>Publish the next edition</button>{/if}
        </p>
      {/if}
    {/if}

    <div class="head">
      <h4>Everyone <span class="faint">{P.count(names.length, locale)}</span></h4>
      <input class="find" type="search" bind:value={q} placeholder="Find a name" aria-label="Find a name" />
      <button type="button" class="text" onclick={() => ((selecting = !selecting), (picked = {}))} data-testid="people-select"
        title="Pick several names to hold back or release together">{selecting ? "Done" : "Select"}</button>
    </div>
    {#if allList}
      <div class="all" data-testid="people-invite-all-list">
        <p class="quiet-line">
          {allList.lines.length
            ? `${plural(allList.lines.length, "link")} to send by hand. Copy each into a chat you know is that person's. They are shown only here, until you close People.`
            : "No new links: everyone who can be invited has one."}{allList.out ? ` ${plural(allList.out, "name")} already had a link out, left as it was.` : ""}
        </p>
        <ul class="rows">
          {#each allList.lines as l (l.iid)}
            <li class="all-row">
              <span class="nm">{l.name}</span>
              <span class="mono url faint">{l.url}</span>
              <button type="button" class="text strong" onclick={() => copy(H.message(l, guildName, locale), `Message for ${l.name} copied`)}
                ><Icon name="copy" size={12} /> Copy</button
              >
            </li>
          {/each}
        </ul>
        {#if allList.failed?.length}<p class="err">{allList.failed.join("; ")}</p>{/if}
        <button type="button" class="text" onclick={() => (allList = null)}>Done</button>
      </div>
    {:else if view.inviteWhyNot}
      <p class="note" data-testid="people-invite-blocked">{H.whyNobody(view.inviteWhyNot)}</p>
    {:else if invitable}
      <p class="note">
        {plural(invitable, "name")} can be sent a personal link.
        <button type="button" class="text strong" disabled={busy} onclick={inviteAll} data-testid="people-invite-all">Invite all</button>
      </p>
    {/if}
    {#if selecting}
      <p class="quiet-line">Pick names, then hold them back (nobody can ask for them) or release them together.</p>
    {/if}
    {#if view.bots}
      <p class="faint" data-testid="people-bots">
        {P.botsLine(view.bots, showBots)}
        <button type="button" class="text" onclick={() => (showBots = !showBots)} data-testid="people-bots-toggle">{showBots ? "Hide them" : "Show them"}</button>
      </p>
    {/if}
    {#if view.noIds && view.exportSearch === "found"}
      <p class="faint" data-testid="people-ids-pending">Holding names back opens with your first invite, which gives every name its id.</p>
    {:else if view.noIds}
      <p class="faint">{plural(view.noIds, "name")} {view.noIds === 1 ? "has" : "have"} no id yet, so {view.noIds === 1 ? "it" : "they"} cannot be held back or released.</p>
    {/if}
    <div class="cols" aria-hidden="true">
      <span class="c-name">Name</span>
      <span class="n">Messages</span>
      <span class="st">State</span>
      <span class="ph">Linked to</span>
    </div>
    <div class="list" bind:this={listEl} style:height="{shown.length * ROW}px" data-testid="people-list">
      {#each drawn as r, k (r.author)}
        <button type="button" class="row abs" class:sel={selecting && picked[r.author]} style:transform="translateY({(win.from + k) * ROW}px)"
          aria-pressed={selecting ? !!picked[r.author] : undefined} onclick={() => openName(r.author)} data-testid="people-row">
          {#if selecting}<span class="tick" aria-hidden="true">{#if picked[r.author]}<Icon name="check" size={14} />{/if}</span>{/if}
          {@render face(r, 28)}
          <span class="nm">{r.name}</span>
          <span class="n faint">{P.count(r.messages, locale)}</span>
          <span class="st faint" class:hot={r.invite?.code} title={P.phraseTip(r)}>{P.stateWord(r) || H.word(r.invite)}</span>
          <span class="ph faint" title={P.phraseTip(r)}>{P.linkedTo(r)}</span>
        </button>
      {/each}
    </div>
    {#if !shown.length}<p class="faint">No name holds “{q}”.</p>{/if}
    <PeopleMirror part="export" onApplied={load} />
    {#if selecting && nPicked}
      <div class="bar" data-testid="people-bar">
        <span>{plural(nPicked, "name")}</span>
        <button type="button" class="text strong" disabled={busy} onclick={() => holdPicked(false)}>Hold back</button>
        <button type="button" class="text strong" disabled={busy} onclick={() => holdPicked(true)}>Release</button>
        <button type="button" class="text" onclick={() => (picked = {})}>Clear</button>
      </div>
    {/if}
  {/if}
</RailShell>
{/if}

<style>
  .empty-wrap {
    flex: 1;
    display: grid;
    place-items: center;
    min-height: 220px;
  }
  h3,
  h4 {
    margin: 0;
  }
  h4 {
    margin-top: var(--sp-3);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-faint);
    letter-spacing: 0.01em;
  }
  .faint {
    color: var(--text-faint);
    font-size: var(--fs-small);
  }
  .err {
    margin: 0;
    color: var(--danger-text);
    font-size: var(--fs-small);
  }
  .quiet-line {
    margin: 0;
    color: var(--text-faint);
    font-size: var(--fs-small);
    line-height: 1.5;
  }
  .mode {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.55;
  }
  .word {
    all: unset;
    display: inline;
    min-height: 0;
    cursor: pointer;
    font-weight: 700;
    text-decoration: underline dotted;
    text-underline-offset: 3px;
  }
  .word:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .text {
    all: unset;
    cursor: pointer;
    font-size: var(--fs-ui);
    color: var(--text-muted);
    padding: 2px 0;
  }
  .text.strong {
    color: var(--accent-hover);
    font-weight: 600;
  }
  .text.del {
    color: var(--danger-text);
    font-weight: 600;
  }
  .text:hover:not(:disabled) {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  .text:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .text:focus-visible,
  .row:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 4px;
  }
  .confirm,
  .note {
    margin: 0;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-1) var(--sp-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
    line-height: 1.5;
  }
  .rows {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .row {
    all: unset;
    box-sizing: border-box;
    cursor: pointer;
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    height: 44px;
    padding: 0 var(--sp-2);
    border-radius: var(--radius-sm);
    min-width: 0;
  }
  .row:hover {
    background: var(--hover, color-mix(in srgb, var(--text) 5%, transparent));
  }
  .row.sel .nm {
    color: var(--accent-hover);
  }
  .line {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .nm {
    font-weight: 500;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .row .nm {
    flex: 1;
  }
  .line .nm {
    flex: none;
  }
  .n {
    font-variant-numeric: tabular-nums;
    flex: none;
    min-width: 5.5em;
    text-align: end;
  }
  /* A fixed column, so a long "amina.k on Discord" never pushes the
     numbers out of line; it gives way with an ellipsis. */
  .ph {
    flex: none;
    width: 9.5em;
    text-align: end;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .st {
    flex: none;
    min-width: 3.5em;
    text-align: end;
  }
  /* The column's name over its numbers, on every width. */
  .cols {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    padding: var(--sp-2) var(--sp-2) 0;
    font-size: var(--fs-tiny, 11px);
    color: var(--text-faint);
  }
  .cols .c-name {
    flex: 1;
    padding-left: calc(28px + var(--sp-3));
  }
  .tick {
    width: 16px;
    flex: none;
    display: grid;
    place-items: center;
    color: var(--accent-hover);
  }
  .head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    margin-top: var(--sp-3);
  }
  .head h4 {
    margin: 0;
    flex: 1;
  }
  .find {
    all: unset;
    box-sizing: border-box;
    width: min(220px, 45%);
    font-size: var(--fs-small);
    padding: 4px 0;
    border-bottom: 1px solid var(--hairline, var(--border));
  }
  .find:focus {
    border-bottom-color: var(--accent);
  }
  .list {
    position: relative;
    flex: none;
    contain: strict;
    width: 100%;
  }
  .row.abs {
    position: absolute;
    left: 0;
    top: 0;
    right: 0;
  }
  .bar {
    position: sticky;
    bottom: 0;
    display: flex;
    gap: var(--sp-4);
    align-items: baseline;
    padding: var(--sp-2) var(--sp-2);
    background: var(--bg-1, var(--bg));
    border-top: 1px solid var(--hairline, var(--border));
    font-size: var(--fs-small);
  }
  .bar span {
    flex: 1;
    color: var(--text-muted);
  }
  .sheet {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .back {
    align-self: flex-start;
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-small);
  }
  .who {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-width: 0;
  }
  .col {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .who .nm {
    font-size: var(--fs-title, 18px);
    font-weight: 650;
  }
  .state {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.55;
    white-space: pre-line;
  }
  .dmcheck {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .dmcheck.ok {
    color: var(--ok-text, var(--text));
  }
  .acts {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-4);
    align-items: baseline;
  }
  .asks {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .asks li {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .paste {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .paste textarea {
    resize: vertical;
    font-family: var(--font-mono, ui-monospace, monospace);
  }
  .mono {
    font-family: var(--font-mono, ui-monospace, monospace);
    white-space: nowrap;
  }
  .pinv {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3);
    border-radius: var(--radius-md, 10px);
    background: color-mix(in srgb, var(--accent) 6%, transparent);
    border: 1px solid color-mix(in srgb, var(--accent) 18%, transparent);
  }
  .pinv-line {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.5;
  }
  .linkbox,
  .all-row {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    min-width: 0;
  }
  .url {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-small);
  }
  .codebox {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .codebox input {
    width: 8.5ch;
    box-sizing: content-box;
    padding: 6px 10px;
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: 20px;
    letter-spacing: 0.2em;
    text-align: center;
  }
  .note.warn {
    color: var(--danger-text);
  }
  .roles {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
  .role {
    display: inline-flex;
    align-items: baseline;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    padding: 2px 8px;
    border-radius: 999px;
    border: 1px solid var(--hairline, var(--border));
  }
  .role .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--text-faint);
    align-self: center;
  }
  .role.waiting,
  .role.power {
    border-style: dashed;
  }
  .all {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3);
    border-radius: var(--radius-md, 10px);
    border: 1px solid var(--hairline, var(--border));
  }
  .all-row .nm {
    flex: none;
    width: 9em;
  }
  .st.hot {
    color: var(--accent-hover);
    font-weight: 600;
  }
  .history {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  @media (max-width: 620px) {
    .n {
      min-width: 4.5em;
    }
    .ph {
      width: 6.5em;
    }
    .find {
      width: 40%;
    }
  }
</style>
