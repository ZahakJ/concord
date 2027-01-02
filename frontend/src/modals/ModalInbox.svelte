<script>
  // The activity inbox: everything that concerns you, in one calm list.
  //
  // Three kinds of thing land here — someone named you, someone replied to
  // something you wrote, and someone said one of your own alert words — and
  // the row says which in words. What still wants you is on top, grouped by
  // guild (or direct conversation) under the guild's name; what you have dealt
  // with is "Earlier", below. There are no filters: the list is short, what
  // matters leads it, and a row already says what kind of thing it is.
  //
  // "Since you were away" is part of that list. A guild you were away from
  // says so beside its name ("away 9h · 6 new · 1 mention"), what was aimed at
  // you there is the group's rows, and the channels with something new and
  // nothing aimed at you are one line of text under them. Nothing is shown
  // twice. Going somewhere from an away group ticks that item and keeps it;
  // the summary goes once everything on it has been visited, or when cleared.
  //
  // It is meant to be worked through. A row can be cleared without opening it
  // (swipe it aside on a phone; `e`, or the tick, on a desktop), answered in
  // place with a real reply (swipe the other way; `r`), or opened in its
  // conversation, and Back from there returns here, to the same row. j and k
  // walk the list.
  //
  // The look is type and alignment, no containers: no tabs, no chips, no
  // cards. The one colour is the accent, on what is unread.
  //
  // The whole list is a query over messages already on this device. Nothing
  // was recorded when they arrived, nothing is transmitted to build it, and
  // what is written down (the "I have looked" mark, the ids cleared one by
  // one) stays here. It runs again whenever a message arrives or a read mark
  // moves (refreshInbox), so there is nothing to refresh by hand.
  import { onMount, tick, untrack } from "svelte";
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import {
    S,
    markInboxRead,
    jumpToInboxEntry,
    faceFor,
    clockOpts,
    selectGuild,
    clearCatchUp,
    openCatchUpChannel,
    openCatchUpEntry,
    appLocale,
    clearInboxEntry,
    replyToInboxEntry,
    rememberInboxPlace,
    takeInboxPlace,
    toastError,
  } from "../lib/state.svelte.js";
  import { groupInbox, chipChannels, shortAway, humanAway, splitInbox, stepSelection, afterClear } from "../lib/digest.js";
  import { rowswipe } from "../lib/rowswipe.js";
  import { reducedMotion } from "../lib/motion.js";
  import { plural } from "../lib/plural.js";
  import { tooltip } from "../lib/tooltip.js";
  import { shortWhen } from "../lib/timestamp.js";
  import { govSentenceText } from "../lib/govlog.js";
  import { api } from "../lib/api.js";
  import { PERM, has } from "../lib/perms.js";

  let { onClose } = $props();

  // "inbox", or "moderation": the signed record, one quiet link away.
  let mode = $state("inbox");

  // Everything an organizer can act on already exists as a signed op — the
  // moderation log holds it. It was reachable only by remembering to open that
  // log, so "somebody was kicked", "a role changed", "a channel was deleted"
  // never reached the one place the app promises will tell you what concerns
  // you.
  //
  // Offered only to somebody who could have done it themselves: to everybody
  // else it is a list of decisions they cannot question and cannot undo, and
  // the log is already gated the same way. It is a link under the list and not
  // rows in it: a busy guild signs dozens of these a day, and they would bury
  // the three things that were actually said to you.
  const canModerate = (g) =>
    !!g &&
    g.kind !== "dm" &&
    (g.isOwner ||
      has(g.myPerms || 0, PERM.MANAGE_MEMBERS) ||
      has(g.myPerms || 0, PERM.MANAGE_ROLES) ||
      has(g.myPerms || 0, PERM.MANAGE_CHANNELS) ||
      has(g.myPerms || 0, PERM.MUTE_MEMBERS));
  const modGuilds = $derived(S.guilds.filter(canModerate));

  // The governance pass is its own query over its own store, so it runs only
  // when asked for — and bounded on both axes, because it is one round trip
  // per guild.
  const MOD_GUILDS = 8;
  const MOD_PER_GUILD = 25;
  let modEntries = $state([]);
  let modLoading = $state(false);
  $effect(() => {
    if (mode !== "moderation") return;
    const guilds = modGuilds.slice(0, MOD_GUILDS);
    let live = true;
    modLoading = true;
    Promise.all(
      guilds.map(async (g) => {
        try {
          const page = await api.governanceLog(g.id, 0, MOD_PER_GUILD);
          return (page?.entries || []).map((e) => ({ ...e, guildId: g.id, guildName: g.name }));
        } catch {
          // One guild that will not answer must not empty the whole list.
          return [];
        }
      }),
    ).then((pages) => {
      if (!live) return;
      modEntries = pages
        .flat()
        .sort((a, b) => (b.at || 0) - (a.at || 0))
        .slice(0, 50);
      modLoading = false;
    });
    return () => {
      live = false;
    };
  });

  // What still wants you, and what is history (lib/digest.js).
  const parts = $derived(splitInbox(S.inbox.entries));

  // One group per guild or direct conversation, each entry in exactly one.
  // A guild with an away summary and nothing aimed at you still has a group:
  // its header and its line of channels.
  const groups = $derived(
    groupInbox(parts.fresh, S.catchUps).map((g) => {
      const guild = S.guilds.find((x) => x.id === g.guildId) || null;
      const first = g.entries[0];
      const dm = first ? !!first.isDm : guild?.kind === "dm" || guild?.kind === "group";
      const c = g.catchUp;
      // A channel whose message is a row here, above or in Earlier, is not
      // also listed as a channel.
      const listed = new Set(S.inbox.entries.map((e) => e.messageId));
      return {
        ...g,
        guild,
        dm,
        name: dm ? dmTitle(guild, first) : guild?.name || first?.guildName || c?.guildName || "A conversation",
        seen: new Set(c?.seen || []),
        chans: c ? chipChannels(c.digest, listed) : [],
      };
    }),
  );

  // A DM's header has to name the person. The backend calls every DM guild
  // "Direct message" — that is the stored name, and it is the same for all of
  // them — so the resolved name comes from S.guilds (the sidebar shows it).
  function dmTitle(guild, e) {
    return dmName(guild?.name) || dmName(e?.guildName) || e?.senderName || e?.sender?.slice(0, 12) || "Direct message";
  }

  // The stored defaults are not names of anybody.
  function dmName(n) {
    return n && n !== "Direct message" && n !== "Group message" && n !== "New conversation" ? n : "";
  }

  // What the sender did, as the words between their name and the channel. A
  // glyph in front of the name had to be learned; a verb does not.
  function did(e) {
    const place = !e.isDm && e.channelName;
    if (e.reason === "reply") return place ? "replied to you in" : "replied to you";
    if (e.reason === "keyword") {
      const said = e.term ? `said “${e.term}”` : "said one of your alert words";
      return place ? `${said} in` : said;
    }
    if (e.reason === "event") return place ? "posted an event in" : "posted an event";
    const whom = e.term ? `@${e.term}` : "you";
    return place ? `mentioned ${whom} in` : `mentioned ${whom}`;
  }

  // An Earlier row has no group over it, so it names its guild itself.
  function whereOf(e) {
    if (e.isDm) return "";
    const g = S.guilds.find((x) => x.id === e.guildId);
    return g?.name || e.guildName || "";
  }

  // An event's snippet comes from the core as "Event: <title>" ("📅 <title>"
  // in entries stored by older builds); the row already says it is an event.
  const snippetOf = (e) => (e.snippet || "").replace(/^(?:Event: |📅 )/u, "");

  const fmtTime = (ms) => shortWhen(ms, clockOpts());
  const count = (n) => (n > 99 ? `${(99).toLocaleString(appLocale())}+` : n.toLocaleString(appLocale()));

  // ---- the place in the list -------------------------------------------------

  let listEl = $state(null);
  let sel = $state(""); // the selected row's message id (keyboard)

  // Every row in the order it is drawn: the groups', then Earlier's.
  const freshIds = $derived(groups.flatMap((g) => g.entries.map((e) => e.messageId)));
  const order = $derived([...freshIds, ...parts.earlier.map((e) => e.messageId)]);
  const byId = (id) => S.inbox.entries.find((e) => e.messageId === id) || null;
  const groupOf = (e) => groups.find((g) => g.entries.some((x) => x.messageId === e.messageId)) || null;

  // The element that scrolls: the list on a desktop, the page on a phone.
  function scroller() {
    for (let n = listEl; n && n !== document.body; n = n.parentElement) {
      if (/auto|scroll/.test(getComputedStyle(n).overflowY) && n.scrollHeight > n.clientHeight + 1) return n;
    }
    return listEl;
  }

  // Opening a row goes to the message; where the list was is remembered, so
  // Back returns to it (lib/state.svelte.js rememberInboxPlace).
  function open(e) {
    rememberInboxPlace(e.channelId, { scroll: scroller()?.scrollTop || 0, sel: e.messageId });
    const g = groupOf(e);
    if (g?.catchUp) openCatchUpEntry(g.guildId, e);
    else jumpToInboxEntry(e);
  }

  function openChannel(g, ch) {
    rememberInboxPlace(ch.id, { scroll: scroller()?.scrollTop || 0, sel });
    openCatchUpChannel(g.guildId, ch.id);
  }

  // Coming back: the row that was selected, and the scroll position. The
  // list is drawn at once from what was here before, and the query that runs
  // on opening lands a moment later and moves rows (what was just read goes
  // under Earlier), so the position is put back once more when it does,
  // unless the person has moved the list themselves by then.
  let returning = null; // { scroll }
  function restoreScroll() {
    if (!returning) return;
    const box = scroller();
    if (box) box.scrollTop = returning.scroll || 0;
  }
  onMount(() => {
    const place = takeInboxPlace();
    if (!place) return;
    sel = S.isMobile ? "" : place.sel || "";
    returning = { scroll: place.scroll || 0 };
    tick().then(() => requestAnimationFrame(restoreScroll));
    const stop = () => (returning = null);
    const t = setTimeout(stop, 4000);
    window.addEventListener("wheel", stop, { passive: true, once: true });
    window.addEventListener("touchstart", stop, { passive: true, once: true });
    window.addEventListener("keydown", stop, { once: true });
    return () => {
      clearTimeout(t);
      window.removeEventListener("wheel", stop);
      window.removeEventListener("touchstart", stop);
      window.removeEventListener("keydown", stop);
    };
  });
  $effect(() => {
    S.inbox.entries;
    if (untrack(() => returning)) tick().then(() => requestAnimationFrame(restoreScroll));
  });

  function select(id) {
    sel = id;
    if (!id) return;
    tick().then(() => listEl?.querySelector(`[data-id="${CSS.escape(id)}"]`)?.scrollIntoView({ block: "nearest" }));
  }

  // Clearing the selected row hands the selection to the row that was next,
  // so e, e, e works down the list.
  function clear(e) {
    if (!e?.unread) return;
    const next = sel === e.messageId ? afterClear(freshIds, e.messageId) : sel;
    if (reply?.id === e.messageId) reply = null;
    clearInboxEntry(e);
    if (sel === e.messageId) select(next);
  }

  // ---- reply in place ----------------------------------------------------------

  let reply = $state(null); // { id, text, busy }
  const canReply = (e) => e.reason !== "event";

  function startReply(e) {
    if (!canReply(e)) return;
    reply = { id: e.messageId, text: "", busy: false };
  }
  function focusOn(node) {
    node.focus({ preventScroll: true });
  }
  async function sendReply(ev, e) {
    ev?.preventDefault();
    if (!reply || reply.busy || !reply.text.trim()) return;
    reply.busy = true;
    try {
      await replyToInboxEntry(e, reply.text);
      reply = null;
    } catch (err) {
      if (reply) reply.busy = false;
      toastError(String(err?.message || err));
    }
  }
  function replyKey(ev) {
    if (ev.key === "Escape") {
      // The field's own Escape: it closes the reply and not the Inbox.
      ev.stopPropagation();
      ev.preventDefault();
      reply = null;
    }
  }

  // ---- keys ----------------------------------------------------------------------
  //
  // j / k move, Enter opens, e clears, r replies. Desktop only, only with the
  // list on screen, and never while typing.
  function onKey(ev) {
    if (S.isMobile || mode !== "inbox" || ev.defaultPrevented) return;
    if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const t = ev.target;
    if (t?.closest?.("input, textarea, select, [contenteditable]")) return;
    if (S.modal?.kind !== "inbox" || S.modalStack?.length) return;
    const k = ev.key.toLowerCase();
    const cur = byId(sel);
    if (k === "j" || k === "k") {
      ev.preventDefault();
      // The selection is the cursor now: a control that was holding focus
      // (the dialog focuses its first one) would wear a focus ring beside it.
      const held = document.activeElement;
      if (held instanceof HTMLElement && held.closest("[role='dialog']") && held.matches("button")) held.blur();
      select(stepSelection(order, sel, k === "j" ? 1 : -1));
    } else if (k === "enter") {
      // Enter on a control (Mark all read, a channel's name) is that control's.
      if (!cur || (t?.closest?.("button, a") && !t.closest(".row-main"))) return;
      ev.preventDefault();
      open(cur);
    } else if (k === "e") {
      if (!cur) return;
      ev.preventDefault();
      clear(cur);
    } else if (k === "r") {
      if (!cur) return;
      ev.preventDefault();
      startReply(cur);
    }
  }

  // ---- reaching zero ---------------------------------------------------------------
  //
  // A guild's group that empties leaves a tick and its name for a moment, then
  // closes; the whole list emptying draws the caught-up tick. Only for what
  // happens while you are looking, and not at all with reduced motion.
  const ZERO_MS = 400;
  let ghosts = $state([]); // { key, name, index }
  let arrive = $state(false);
  let before = null; // the groups last drawn: [{ key, name }]
  $effect(() => {
    const now = groups.map((g) => ({ key: g.key, name: g.name }));
    untrack(() => {
      if (before && !reducedMotion()) {
        before.forEach((p, i) => {
          if (now.some((n) => n.key === p.key) || ghosts.some((x) => x.key === p.key)) return;
          ghosts = [...ghosts, { key: p.key, name: p.name, index: i }];
          setTimeout(() => (ghosts = ghosts.filter((x) => x.key !== p.key)), ZERO_MS);
        });
        if (before.length && !now.length) {
          arrive = true;
          setTimeout(() => (arrive = false), ZERO_MS + 100);
        }
      }
      before = now;
    });
  });
  // The groups with a finished one's ghost standing where it was.
  const shown = $derived.by(() => {
    const out = groups.map((g) => ({ ...g, ghost: false }));
    for (const x of ghosts) {
      if (out.some((g) => g.key === x.key)) continue;
      out.splice(Math.min(x.index, out.length), 0, { key: x.key, name: x.name, ghost: true });
    }
    return out;
  });

  const caughtUp = $derived(!groups.length && S.inbox.entries.length > 0);

  // Moderation, a group per guild, newest first.
  const modGroups = $derived.by(() => {
    const by = new Map();
    for (const e of modEntries) {
      let g = by.get(e.guildId);
      if (!g) by.set(e.guildId, (g = { key: e.guildId, name: e.guildName || "A guild", entries: [] }));
      g.entries.push(e);
    }
    return [...by.values()];
  });

  // A governance row lands where it happened: the guild, and its own log, which
  // is where the signature and the verdict are.
  function openModEntry(e) {
    if (e.guildId) selectGuild(e.guildId);
    S.modal = { kind: "modLog" };
  }
</script>

<svelte:window onkeydown={onKey} />

<Modal title="Inbox" {onClose} size="l" action={mode === "inbox" && S.inbox.entries.length ? markAll : undefined}>
  <div class="inboxbody">
    {#if mode === "moderation"}
      <button class="textbtn back" onclick={() => (mode = "inbox")}><Icon name="back" size={12} /> Inbox</button>
      {#if modLoading && !modEntries.length}
        <p class="note">Reading the signed record…</p>
      {:else if !modEntries.length}
        <div class="empty">
          <h4>No moderation yet</h4>
          <p>Nothing has been moderated in the guilds you can act in.</p>
        </div>
      {:else}
        <div class="list scroll-fade" data-list="moderation">
          {#each modGroups as g (g.key)}
            <section class="group" aria-label={g.name}>
              <header class="ghead"><strong class="gname">{g.name}</strong><span class="gmeta">signed moderation record</span></header>
              {#each g.entries as e, i (i)}
                {@const face = faceFor(e.signer, e.signerName)}
                <div class="item">
                  <div class="row-in">
                    <button class="row-main" onclick={() => openModEntry(e)}>
                      <Avatar name={face.name} emoji={face.emoji} color={face.color} image={face.image} size={32} />
                      <span class="col">
                        <span class="line"><strong class="who">{face.name}</strong></span>
                        <span class="text">{govSentenceText(e)}</span>
                      </span>
                      <span class="side"><span class="when">{fmtTime(e.at)}</span></span>
                    </button>
                  </div>
                </div>
              {/each}
            </section>
          {/each}
        </div>
      {/if}
    {:else if S.inbox.loading && !S.inbox.entries.length && !groups.length}
      <p class="note">Looking through what you missed…</p>
    {:else if !S.inbox.entries.length && !groups.length}
      <div class="empty">
        <h4>Nothing is waiting for you</h4>
        <p>When someone names you, replies to something you wrote, or says one of your alert words, it lands here, from every guild and direct message.</p>
        <button class="textbtn link" onclick={() => (S.modal = { kind: "notifications" })}>Set up alert words</button>
        {#if modGuilds.length}<button class="textbtn link" onclick={() => (mode = "moderation")}>Recent moderation</button>{/if}
      </div>
    {:else}
      <div class="list scroll-fade" data-list="inbox" bind:this={listEl}>
        {#if S.catchUps.length > 1}
          <div class="awaybar">
            <span>Since you were away, in {plural(S.catchUps.length, "guild")}</span>
            <button class="textbtn" onclick={() => clearCatchUp()}>Clear all</button>
          </div>
        {/if}
        {#each shown as g (g.key)}
          {#if g.ghost}
            <div class="gone" aria-hidden="true">
              <svg class="tick" viewBox="0 0 16 16" width="14" height="14"><path d="M3 8.5 6.5 12 13 4.5" /></svg>
              <span>{g.name}</span>
            </div>
          {:else}
            <section class="group" class:away={!!g.catchUp} aria-label={g.name} data-guild={g.guildId || undefined}>
              {@render ghead(g)}
              {#each g.entries as e (e.messageId)}{@render row(e, false)}{/each}
              {#if g.chans.length}
                <p class="also" class:alone={!g.entries.length}>
                  <span class="also-lead">{g.entries.length ? "Also new in" : "New in"}</span>
                  {#each g.chans as ch, i (ch.id)}
                    {@const done = g.seen.has(`c:${ch.id}`)}
                    <button class="ch" class:done onclick={() => openChannel(g, ch)} title={ch.name}>
                      {#if done}<Icon name="check" size={10} />{/if}<span class="cname">#{ch.name}</span>
                      <span class="cnum">({count(ch.count)})</span>{#if done}<span class="sr-only">(visited)</span>{/if}</button
                    >{#if i < g.chans.length - 1}<span class="sep" aria-hidden="true">,</span>{/if}
                  {/each}
                </p>
              {/if}
            </section>
          {/if}
        {/each}
        {#if caughtUp}
          <p class="caught" class:arrive role="status">
            <svg class="tick" viewBox="0 0 16 16" width="15" height="15" aria-hidden="true"><path d="M3 8.5 6.5 12 13 4.5" /></svg>
            <span>You're all caught up</span>
          </p>
        {/if}
        {#if parts.earlier.length}
          <section class="earlier" aria-label="Earlier">
            <h4 class="label">Earlier</h4>
            {#each parts.earlier as e (e.messageId)}{@render row(e, true)}{/each}
          </section>
        {/if}
        {#if modGuilds.length}
          <button class="textbtn link foot" onclick={() => (mode = "moderation")}>Recent moderation</button>
        {/if}
        <!-- How to work through it, said once, quietly, while there is
             something to work through. -->
        {#if freshIds.length}
          <p class="hint">
            {#if S.isMobile}Swipe a row left to clear it, right to reply.{:else}<kbd>j</kbd> <kbd>k</kbd> move · <kbd>Enter</kbd> opens · <kbd>e</kbd> clears · <kbd>r</kbd> replies{/if}
          </p>
        {/if}
      </div>
    {/if}
  </div>
</Modal>

<!-- A group's header: whose it is, and for a guild you were away from, what
     you came back to. Text; the guild's own icon when it has one. -->
{#snippet ghead(g)}
  {@const c = g.catchUp}
  {@const d = c?.digest}
  <header class="ghead">
    {#if g.guild?.icon && !g.dm}<img class="gicon" src={g.guild.icon} alt="" />{/if}
    <strong class="gname">{g.name}</strong>
    {#if d}
      <span class="gmeta" title={`You were away for ${humanAway(d.awayMs)}`}>
        away {shortAway(d.awayMs)} · {count(d.total)} new{#if d.mentions}{" "}· <b>{plural(d.mentions, "mention")}</b>{/if}
      </span>
    {:else if g.dm}
      <span class="gmeta">direct message</span>
    {/if}
    {#if c}
      <button class="textbtn clear" aria-label={`Clear ${g.name} from the summary`} use:tooltip={"Clear the away summary"} onclick={() => clearCatchUp(g.guildId)}>
        Clear
      </button>
    {/if}
  </header>
{/snippet}

<!-- ONE row, in both halves of the list. `earlier` rows name their guild, as
     they have no header over them. -->
{#snippet row(e, earlier)}
  {@const face = faceFor(e.sender, e.senderName)}
  {@const where = earlier ? whereOf(e) : ""}
  <!-- faceFor, not memberByFpr: this list is cross-guild by definition and the
       roster is the one guild you happen to be standing in. -->
  <div
    class="item"
    class:unread={e.unread}
    class:sel={sel === e.messageId}
    data-id={e.messageId}
    use:rowswipe={{
      clear: S.isMobile && e.unread,
      onClear: () => clear(e),
      onReply: S.isMobile && canReply(e) ? () => startReply(e) : null,
      slide: ".row-in",
    }}
  >
    <span class="cue cue-clear" aria-hidden="true">Clear <Icon name="check" size={13} /></span>
    <span class="cue cue-reply" aria-hidden="true"><Icon name="reply" size={13} /> Reply</span>
    <div class="row-in">
      <button class="row-main" onclick={() => open(e)}>
        <Avatar name={face.name} emoji={face.emoji} color={face.color} image={face.image} size={32} />
        <span class="col">
          <span class="line">
            <strong class="who">{face.name}</strong>
            <span class="did">
              {did(e)}
              {#if !e.isDm && e.channelName}<span class="chan">#{e.channelName}</span>{/if}{#if where}{" "}<span class="where">· {where}</span>{/if}
            </span>
          </span>
          <span class="text">{snippetOf(e)}</span>
        </span>
        <span class="side">
          <span class="when">{fmtTime(e.at)}</span>
          {#if e.unread}
            <span class="dot" aria-hidden="true"></span>
            <span class="sr-only">(unread)</span>
          {/if}
        </span>
      </button>
      {#if !S.isMobile}
        <span class="acts">
          {#if canReply(e)}
            <button class="act" aria-label={`Reply to ${face.name}`} use:tooltip={"Reply · R"} onclick={() => startReply(e)}><Icon name="reply" size={14} /></button>
          {/if}
          {#if e.unread}
            <button class="act" aria-label="Clear" use:tooltip={"Clear · E"} onclick={() => clear(e)}><Icon name="check" size={14} /></button>
          {/if}
        </span>
      {/if}
    </div>
    {#if reply?.id === e.messageId}
      <form
        class="reply"
        data-noswipe
        onsubmit={(ev) => sendReply(ev, e)}
        use:rowswipe={{ clear: S.isMobile, onClear: () => (reply = null), fields: true }}
      >
        <div class="reply-in">
          <input
            aria-label={`Reply to ${face.name}`}
            placeholder={`Reply to ${face.name}`}
            maxlength="4000"
            autocomplete="off"
            enterkeyhint="send"
            bind:value={reply.text}
            onkeydown={replyKey}
            use:focusOn
          />
          <button type="submit" class="textbtn send" disabled={reply.busy || !reply.text.trim()}>Send</button>
        </div>
      </form>
    {/if}
  </div>
{/snippet}

<!-- The one action on the whole list, in the title row. With a list on screen
     it is present whether or not there is anything to clear, and disabled when
     there is not: a control that appears as the count crosses zero moves what
     is beside it. An empty inbox has nothing to mark and does not offer it. -->
{#snippet markAll()}
  <button class="textbtn markall" disabled={!S.inbox.unread} onclick={markInboxRead}>Mark all read</button>
{/snippet}

<style>
  .inboxbody {
    display: flex;
    flex-direction: column;
    min-height: min(420px, calc(56 * var(--vh)));
  }
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .inboxbody {
      min-height: calc(60 * var(--dvh));
    }
  }
  .note {
    margin: 0;
    padding: var(--sp-3) 0;
    font-size: var(--fs-ui);
    color: var(--text-muted);
  }
  .list {
    max-height: calc(60 * var(--vh));
    overflow-y: auto;
    /* Room for the selection mark in the gutter. */
    margin-inline: calc(-1 * var(--sp-3));
    padding-inline: var(--sp-3);
    padding-bottom: var(--sp-5);
  }
  /* One scroller per sheet: a list that scrolls inside a sheet that scrolls
     makes the sheet feel arbitrarily sticky under a thumb. The fade goes with
     the scroller. */
  @media (pointer: coarse), (max-width: 768px) {
    .list {
      max-height: none;
      overflow: visible;
      -webkit-mask-image: none;
      mask-image: none;
    }
  }

  /* Every action in the Inbox is text: no ground, no outline, at rest or under
     the pointer. Hover takes the ink up a step. */
  .textbtn {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 5px;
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
  }
  .textbtn:disabled {
    opacity: 0.45;
  }
  @media (pointer: fine) {
    .textbtn:hover:not(:disabled) {
      background: none;
      color: var(--text);
    }
  }
  .textbtn.link {
    color: var(--accent-hover);
    font-size: var(--fs-ui);
  }
  .markall {
    margin-inline-end: var(--sp-3);
  }
  .back {
    align-self: flex-start;
    margin-bottom: var(--sp-3);
  }
  .foot {
    margin-top: var(--sp-5);
  }
  /* A finger gets the height; the text does not move. */
  @media (pointer: coarse), (max-width: 768px) {
    .textbtn {
      min-height: 32px;
    }
    .markall {
      margin-inline-end: var(--sp-4);
    }
    .empty .textbtn + .textbtn {
      margin-top: calc(-1 * var(--sp-2));
    }
  }

  .awaybar {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-2);
    margin-bottom: var(--sp-4);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }

  /* Groups are set apart by space and by their heading's weight. */
  .group + .group,
  .gone + .group,
  .group + .gone {
    margin-top: var(--sp-5);
  }
  .ghead {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
    padding-bottom: var(--sp-1);
  }
  .gicon {
    align-self: center;
    flex: none;
    width: 18px;
    height: 18px;
    border-radius: 5px;
    object-fit: cover;
  }
  .gname {
    flex: 0 1 auto;
    min-width: 0;
    font-family: var(--display-font);
    font-size: var(--fs-body);
    font-weight: 600;
    letter-spacing: -0.01em;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    unicode-bidi: plaintext;
  }
  .gmeta {
    flex: 1 1 0;
    min-width: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .gmeta b {
    font-weight: 600;
    color: var(--text);
  }
  .clear {
    margin-inline-start: auto;
  }

  .label {
    margin: var(--sp-5) 0 var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .earlier:first-child .label {
    margin-top: 0;
  }

  /* ONE row. Unread is the name and the snippet in full ink, the time in the
     accent and a dot under it; read is the same row in quieter ink. */
  .item {
    position: relative;
    touch-action: pan-y;
  }
  .row-in {
    position: relative;
    display: flex;
    align-items: flex-start;
    background: var(--bg-elevated);
  }
  .row-main {
    flex: 1 1 auto;
    width: 100%;
    display: flex;
    align-items: flex-start;
    gap: var(--sp-3);
    min-width: 0;
    min-height: 0;
    padding: var(--sp-2) 0;
    border: 0;
    border-radius: 0;
    background: none;
    color: var(--text);
    text-align: start;
    font-weight: 400;
  }
  /* The selected row: a mark at the leading edge, in the gutter. */
  .item.sel::before {
    content: "";
    position: absolute;
    z-index: 1;
    inset-block: var(--sp-2);
    inset-inline-start: calc(-1 * var(--sp-3) + 2px);
    width: 2px;
    border-radius: 1px;
    background: var(--accent);
  }
  .col {
    min-width: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .line {
    display: flex;
    align-items: baseline;
    gap: 5px;
    min-width: 0;
    font-size: var(--fs-ui);
  }
  .who {
    flex: 0 1 auto;
    min-width: 0;
    font-weight: 500;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    unicode-bidi: plaintext;
  }
  .item.unread .who {
    font-weight: 650;
  }
  /* "mentioned you in #general": what happened and where, in one phrase that
     gives way before the name does. */
  .did {
    flex: 1 1 0;
    min-width: 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .chan {
    font-weight: 500;
    color: var(--text);
    unicode-bidi: plaintext;
  }
  .item:not(.unread) .chan {
    color: var(--text-muted);
  }
  /* The preview is one message's worth of somebody else's text, so it is
     clamped from three directions: two lines, hidden overflow, and a break
     rule that applies to an unbroken run with no spaces in it. */
  .text {
    font-size: var(--fs-ui);
    color: var(--text-muted);
    line-height: 1.45;
    min-width: 0;
    overflow-wrap: anywhere;
    overflow: hidden;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    unicode-bidi: plaintext;
  }
  .item.unread .text {
    color: var(--text);
  }
  .side {
    flex: none;
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 7px;
    padding-top: 1px;
  }
  .when {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .item.unread .when {
    color: var(--accent-hover);
    font-weight: 600;
  }
  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--accent);
  }

  /* Reply and clear, for a pointer: two glyphs that take the time's place on
     the row under the pointer or the selection. No ground under them. */
  .acts {
    position: absolute;
    inset-block-start: var(--sp-2);
    inset-inline-end: 0;
    display: none;
    gap: var(--sp-3);
  }
  .act {
    display: grid;
    place-items: center;
    min-width: 0;
    min-height: 0;
    width: 20px;
    height: 20px;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    color: var(--text-muted);
  }
  .act:hover {
    background: none;
    color: var(--text);
  }
  @media (pointer: fine) {
    .item:hover .acts,
    .item:focus-within .acts,
    .item.sel .acts {
      display: flex;
    }
    .item:hover .side,
    .item:focus-within .side,
    .item.sel .side {
      visibility: hidden;
    }
  }

  /* The swipe's one cue: a word that comes up behind the row as it is pulled,
     and takes the accent once letting go would act. */
  .cue {
    position: absolute;
    inset-block: 0;
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
    pointer-events: none;
    opacity: 0;
  }
  .item:global([data-swiping]) .cue-clear,
  .item:global([data-swipe]) .cue-clear {
    inset-inline-end: 0;
    opacity: var(--swipe, 0);
  }
  .item:global([data-swiping]) .cue-reply,
  .item:global([data-swipe]) .cue-reply {
    inset-inline-start: 0;
    opacity: var(--swipe-reply, 0);
  }
  .item:global([data-swipe="armed"]) .cue-clear,
  .item:global([data-swipe="gone"]) .cue-clear,
  .item:global([data-swipe="reply"]) .cue-reply {
    color: var(--accent-hover);
  }

  /* Reply in place: one line under the row, in line with its text. A rule
     under the field, and nothing around it. */
  .reply {
    padding-block: 0 var(--sp-2);
    padding-inline: calc(32px + var(--sp-3)) 0;
    touch-action: pan-y;
    animation: reply-in var(--dur-move) var(--ease-out);
  }
  @keyframes reply-in {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
  }
  .reply-in {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
  }
  .reply-in:focus-within {
    border-bottom-color: var(--accent);
  }
  .reply input {
    flex: 1;
    min-width: 0;
    height: 32px;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    box-shadow: none;
    outline: none;
    color: var(--text);
    font-size: var(--fs-ui);
  }
  .send {
    color: var(--accent-hover);
    font-weight: 600;
  }
  @media (pointer: coarse), (max-width: 768px) {
    .reply input {
      height: 40px;
      /* 16px keeps iOS from zooming the page on focus. */
      font-size: 16px;
    }
  }

  /* Where else the unread is: one line of text, in line with the rows' text. */
  .also {
    margin: 0;
    padding-block: var(--sp-1) 0;
    padding-inline: calc(32px + var(--sp-3)) 0;
    font-size: var(--fs-small);
    line-height: 1.7;
    color: var(--text-muted);
  }
  .also.alone {
    padding-inline: 0;
  }
  .ch {
    display: inline;
    min-width: 0;
    min-height: 0;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    box-shadow: none;
    color: var(--text-muted);
    font: inherit;
    white-space: nowrap;
  }
  .ch:hover {
    background: none;
  }
  .cname {
    color: var(--text);
    font-weight: 500;
    unicode-bidi: plaintext;
  }
  @media (pointer: fine) {
    .ch:hover .cname {
      text-decoration: underline;
      text-underline-offset: 2px;
    }
  }
  .cnum {
    font-variant-numeric: tabular-nums;
  }
  /* Visited: a tick, and the name steps back. */
  .ch.done .cname {
    color: var(--text-muted);
    font-weight: 400;
  }
  .ch :global(svg) {
    display: inline;
    vertical-align: -1px;
    margin-inline-end: 3px;
  }
  .sep {
    margin-inline-end: 0.3em;
  }

  /* Caught up: a tick and a sentence. */
  .caught {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: 0;
    padding: var(--sp-1) 0;
    font-size: var(--fs-ui);
    font-weight: 500;
    color: var(--text);
  }
  .tick {
    flex: none;
    fill: none;
    stroke: var(--accent);
    stroke-width: 1.8;
    stroke-linecap: round;
    stroke-linejoin: round;
  }
  .tick path {
    stroke-dasharray: 16;
    stroke-dashoffset: 0;
  }
  /* The whole list reaching zero: the tick is drawn and settles from a little
     large, and the words follow it in. 400ms, once. */
  .caught.arrive .tick {
    animation: tick-settle 400ms var(--ease-spring) both;
  }
  .caught.arrive .tick path {
    animation: tick-draw 300ms var(--ease-out) both;
  }
  .caught.arrive span {
    animation: words-in 300ms var(--ease-out) 100ms both;
  }
  @keyframes tick-draw {
    from {
      stroke-dashoffset: 16;
    }
  }
  @keyframes tick-settle {
    from {
      transform: scale(1.7);
    }
  }
  @keyframes words-in {
    from {
      opacity: 0;
      transform: translateX(-6px);
    }
  }
  /* A guild's group reaching zero: its name with a tick drawn beside it, then
     the line closes. 400ms in all. */
  .gone {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    overflow: hidden;
    font-family: var(--display-font);
    font-size: var(--fs-body);
    font-weight: 600;
    color: var(--text-muted);
    animation: gone-out 400ms var(--ease-out) both;
  }
  .gone .tick path {
    animation: tick-draw 200ms var(--ease-out) both;
  }
  @keyframes gone-out {
    0% {
      max-height: 28px;
      opacity: 1;
    }
    60% {
      max-height: 28px;
      opacity: 1;
    }
    100% {
      max-height: 0;
      opacity: 0;
    }
  }
  :global(:root[data-motion="reduced"]) .caught.arrive .tick,
  :global(:root[data-motion="reduced"]) .caught.arrive .tick path,
  :global(:root[data-motion="reduced"]) .caught.arrive span,
  :global(:root[data-motion="reduced"]) .gone,
  :global(:root[data-motion="reduced"]) .gone .tick path,
  :global(:root[data-motion="reduced"]) .reply {
    animation: none;
  }

  .hint {
    margin: var(--sp-5) 0 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .hint kbd {
    font: inherit;
    font-weight: 600;
    color: var(--text);
    padding: 0;
    border: 0;
    background: none;
    box-shadow: none;
  }

  /* Nothing at all: a sentence and what to do about it. */
  .empty {
    max-width: 440px;
    padding: var(--sp-2) 0;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-2);
  }
  .empty h4 {
    margin: 0;
    font-family: var(--display-font);
    font-size: var(--fs-title);
    font-weight: 600;
    letter-spacing: -0.015em;
    color: var(--text);
  }
  .empty p {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-ui);
    line-height: 1.55;
    color: var(--text-muted);
  }
</style>
