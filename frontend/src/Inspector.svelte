<script>
  // The inspector: the people, pins, files and threads of the conversation
  // beside it. One surface with underline tabs; the Members view is the member
  // list (MemberPanel), the others are read off what this device already holds.
  //
  // Docked (there is room beside the conversation) it is a flat column on the
  // sidebar's ground; as an overlay it is a lifted, shadowed panel that starts
  // below the conversation header, so the header and its toggle stay reachable.
  // The shell decides which (it owns the width test) and passes `docked`.
  import Icon from "./Icon.svelte";
  import Avatar from "./Avatar.svelte";
  import Tabs from "./Tabs.svelte";
  import MemberPanel from "./MemberPanel.svelte";
  import MediaGallery from "./MediaGallery.svelte";
  import {
    S,
    activeGuild,
    memberByFpr,
    nameFor,
    fmtClock as fmtTime,
    jumpToMessage,
    jumpToChannel,
    archiveChannel,
    tintFor,
    flash,
    archiveFace,
    appLocale,
  } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { PERM, has } from "./lib/perms.js";
  import { plainSnippet } from "./lib/snippet.js";
  import { tooltip } from "./lib/tooltip.js";
  import { insp } from "./lib/inspector.svelte.js";
  import { isPanelAnchor } from "./lib/panels.js";
  import { drawnName, isMirrored } from "./lib/mirror.js";
  import { BYLINE_ARCHIVE, BYLINE_MIRROR } from "./lib/provenance.js";

  let { docked = true, onClose = () => {} } = $props();

  const g = $derived(activeGuild());
  // A pinned panel anchor is the channel's panel, already on screen: it is
  // not in the Pins tab or its count (MessageList keeps the same rule).
  const pinned = $derived(S.messages.filter((m) => m.pinned && !m.deleted && !isPanelAnchor(m)));
  // The archive's pins: what the source community had pinned in the channel
  // whose history sits under this one. Read-only; nobody here pinned them.
  let arcPins = $state([]);
  $effect(() => {
    const gid = S.activeGuildId;
    const arc = archiveChannel();
    const want = tab === "pins" && gid && arc;
    arcPins = [];
    if (!want) return;
    let live = true;
    api.chroniclePins(gid, arc.id).then((rows) => {
      if (live) arcPins = rows || [];
    }).catch(() => {});
    return () => (live = false);
  });
  function arcDate(nano) {
    return new Date(Math.floor(nano / 1e6)).toLocaleDateString(appLocale(), { year: "numeric", month: "short", day: "numeric" });
  }
  function jumpToArchived(id) {
    const el = document.querySelector(`[data-arc-id="${CSS.escape(id || "")}"]`);
    if (!el) {
      flash("Scroll up in the channel to reach that message", "info");
      return;
    }
    el.scrollIntoView({ block: "center", behavior: "smooth" });
    el.classList.add("arc-flash");
    setTimeout(() => el.classList.remove("arc-flash"), 1600);
  }
  const canPin = $derived(!!g?.kind || has(g?.myPerms || 0, PERM.MANAGE_MESSAGES));
  // Threads: the channels parented to this one, most recent first.
  const threads = $derived(
    (g?.channels || []).filter((c) => c.parent && c.parent === S.activeChannelId),
  );

  // In a DM the inspector is the conversation's media and nothing else: two
  // people need no member list, and DM pins have their own popover.
  const dm = $derived(g?.kind === "dm");
  const tabs = $derived(
    dm
      ? [{ id: "media", label: "Media" }]
      : [
          { id: "members", label: "Members" },
          { id: "pins", label: "Pins", count: pinned.length + arcPins.length || undefined },
          { id: "media", label: "Media" },
          { id: "threads", label: "Threads", count: threads.length || undefined },
        ],
  );
  const tab = $derived(dm ? "media" : insp.tab);

  function onKey(e) {
    if (e.key === "Escape" && !docked) {
      e.stopPropagation();
      onClose();
    }
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<aside class="insp" class:docked class:overlay={!docked} aria-label="Inspector" onkeydown={onKey}>
  <div class="insp-head">
    <Tabs label="Inspector" value={tab} onChange={(id) => (insp.tab = id)} {tabs} idPrefix="insp" />
    <!-- On a phone the inspector is a pushed page and its Back bar closes it. -->
    {#if !S.isMobile}
    <button type="button" class="insp-x" use:tooltip={"Close · Ctrl+U"} aria-label="Close the inspector" onclick={onClose}>
      <Icon name="close" size={16} />
    </button>
    {/if}
  </div>
  <div class="insp-body" role="tabpanel" id="insp-{tab}" aria-labelledby="insp-tab-{tab}">
    {#if tab === "members"}
      <MemberPanel embedded />
    {:else if tab === "pins"}
      {#each pinned as m (m.id)}
        {@const mem = isMirrored(m) ? (m.mirror.link?.look ? memberByFpr(m.mirror.link.member) : null) : memberByFpr(m.sender)}
        <div class="row">
          <button type="button" class="row-main" onclick={() => jumpToMessage(m.channelId, m.id)}>
            <Avatar name={drawnName(m, nameFor)} emoji={mem?.emoji} color={mem?.color} image={mem?.avatar || (isMirrored(m) ? m.mirror.avatar || "" : "")} size={28} />
            <span class="row-text">
              <span class="row-title">{drawnName(m, nameFor)}{#if isMirrored(m)} <span class="row-meta" data-testid="byline">· {BYLINE_MIRROR}</span>{/if} <span class="row-meta">{fmtTime(m.sent)}</span></span>
              <span class="row-sub">{plainSnippet(m.content, 160) || "Attachment"}</span>
            </span>
          </button>
          {#if canPin}
            <button type="button" class="row-act" use:tooltip={"Unpin"} aria-label="Unpin message" onclick={() => api.pinMessage(m.channelId, m.id)}>
              <Icon name="close" size={14} />
            </button>
          {/if}
        </div>
      {:else}
        {#if !arcPins.length}
        <p class="empty">
          <strong>No pinned messages yet</strong>
          {canPin ? "Pin a message from its ⋯ menu and it shows up here for everyone." : "People who can manage messages can pin one, and it shows up here for everyone."}
        </p>
        {/if}
      {/each}
      {#if arcPins.length}
        <div class="arc-pins-head">Pinned before the move</div>
        {#each arcPins as m, i (m.id || i)}
          {@const pf = archiveFace(m.authorIx ?? -1, m.author, m.avatar)}
          <div class="row arc-pin-row">
            <button type="button" class="row-main" onclick={() => jumpToArchived(m.id)}>
              <Avatar name={pf.name || "?"} image={pf.image} color={pf.color} size={28} />
              <span class="row-text">
                <span class="row-title"><span class:quiet={!pf.live}>{pf.name}</span> <span class="row-meta" data-testid="byline">· {BYLINE_ARCHIVE}</span> <span class="row-meta">{arcDate(m.nano)}</span></span>
                <span class="row-sub">{plainSnippet(m.content, 160) || "Attachment"}</span>
              </span>
            </button>
          </div>
        {/each}
      {/if}
    {:else if tab === "media"}
      {#key S.activeChannelId}
        <!-- On a phone the inspector is a page over the conversation: going to
             a message closes it so the message is what you see. -->
        <MediaGallery channelId={S.activeChannelId} onGoto={() => S.isMobile && onClose()} />
      {/key}
    {:else}
      {#each threads as t (t.id)}
        <button type="button" class="row row-main" onclick={() => jumpToChannel(t.id)}>
          <span class="file-ic"><Icon name="forum" size={16} /></span>
          <span class="row-text">
            <span class="row-title"><bdi>{t.name}</bdi></span>
          </span>
        </button>
      {:else}
        <p class="empty">
          <strong>No threads yet</strong>
          Start one from a message's toolbar and it is listed here.
        </p>
      {/each}
    {/if}
  </div>
</aside>

<style>
  .insp {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    height: 100%;
    background: var(--bg-1);
    border-left: 1px solid var(--hairline);
    animation: insp-fade var(--dur-enter) var(--ease-out);
  }
  /* Overlay: lifted and shadowed over the conversation, below its header. */
  .insp.overlay {
    background: var(--bg-elevated);
    border-left: 1px solid var(--border);
    box-shadow: var(--shadow-pop);
    animation: insp-slide var(--dur-enter) var(--ease-out);
  }
  @keyframes insp-fade {
    from {
      opacity: 0;
    }
  }
  @keyframes insp-slide {
    from {
      opacity: 0;
      transform: translateX(12px);
    }
  }
  .insp-head {
    display: flex;
    align-items: flex-end;
    gap: var(--sp-2);
    min-height: var(--header-h);
    padding: 0 8px 0 12px;
    border-bottom: 1px solid var(--border);
    box-sizing: border-box;
  }
  .insp-head :global(.tabs) {
    flex: 1;
    min-width: 0;
    gap: var(--sp-1);
    box-shadow: none;
  }
  .insp-x {
    align-self: center;
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    flex: none;
    border-radius: var(--radius-sm);
    color: var(--text-muted);
  }
  .insp-x:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  .insp-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
  }
  .insp-body > :global(.panel) {
    flex: 1;
    min-height: 0;
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: 0 8px;
    border-radius: var(--radius-sm);
  }
  .insp-body > .row:first-child,
  .insp-body > .row-main:first-child {
    margin-top: var(--sp-3);
  }
  .row-main {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 6px 8px;
    border-radius: var(--radius-sm);
    text-align: start;
    color: var(--text);
  }
  .row-main:hover,
  .row:hover {
    background: color-mix(in srgb, var(--bg-3) 60%, transparent);
  }
  .row-text {
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  .row-title {
    font-size: var(--fs-ui);
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .row-meta,
  .row-sub {
    font-size: var(--fs-small);
    color: var(--text-muted);
    font-weight: 400;
  }
  .row-sub {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .row-title .quiet {
    color: var(--text-muted);
  }
  .row-meta {
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .row-act {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    flex: none;
    border-radius: var(--radius-sm);
    color: var(--text-muted);
  }
  .row-act:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  .file-ic {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    flex: none;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .arc-pins-head {
    margin: var(--sp-3) var(--sp-2) var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .empty {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    margin: 16px 20px;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .empty strong {
    font-family: var(--display-font);
    font-size: var(--fs-title);
    font-weight: 600;
    color: var(--text);
  }
  @media (pointer: coarse) {
    .row-main {
      min-height: 44px;
    }
  }
</style>
