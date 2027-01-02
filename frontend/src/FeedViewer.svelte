<script>
  // The chat's picture viewer. It opens at once on the pictures the row has
  // drawn, then asks the core where the picture sits in the conversation's
  // gallery and walks on from there, older one way and newer the other, a page
  // at a time (lib/feedwalk.js has the list's rules). One for the app, opened
  // through S.viewer by Attachment.svelte, so a row that leaves the feed's
  // window does not take the viewer with it.
  //
  // Only the conversation the picture was opened in is walked, and only what
  // this device holds. A picture whose bytes are not here is asked for when
  // the person reaches it, never ahead.
  import { onMount, untrack } from "svelte";
  import MediaViewer from "./MediaViewer.svelte";
  import { api, on, onStreamReopen } from "./lib/api.js";
  import { loadAttachment, cachedAttachment, parseAttachTokens, copyImageToClipboard, saveImageSrc, unavailableNote } from "./lib/attachments.js";
  import { dataUrlBytes } from "./lib/attachopts.js";
  import { PAGE, TAB_VISUAL, itemKey, liveItems, nextExpiry, unsignedItem } from "./lib/gallery.js";
  import { photosOf, walkList, asNow, placeIn, wants, frameItem, archiveSources, archiveWants, edgeNote, olderThan } from "./lib/feedwalk.js";
  import { frameEntry, whenLabel } from "./lib/viewerset.js";
  import { UNSIGNED_LABEL, UNSIGNED_TIP } from "./lib/unsigned.js";
  import { S, flash, openContextMenu, nameFor, fmtClock, jumpToMessage, jumpToArchived } from "./lib/state.svelte.js";
  import { humanError } from "./lib/errors.js";

  // Read once: the opener's request does not change while the viewer is open.
  const { channelId, messageId, archiveId, frames, at: startAt, walk } = untrack(() => S.viewer);
  const openedIn = S.activeChannelId;

  // ---- the message's own pictures ----
  // The element and what it registered, by blob. An entry counts only while
  // its frame is still in the feed (viewerset.js).
  const own = new Map();
  const first = [];
  for (const el of frames) {
    const e = frameEntry(el);
    if (!e) continue;
    own.set(e.tok.blobId, { el, thumb: e.src, uncovered: !!e.tok.spoiler && !e.covered });
    first.push(frameItem(channelId, messageId, e));
  }

  // ---- the walk ----
  let list = $state.raw(first);
  let cur = $state.raw(first[Math.min(startAt, first.length - 1)] || null);
  // What happened to messages here since the viewer opened (asNow).
  const changed = new Map();
  // Set once the core has placed the message: its id in the gallery (an
  // archived message has one of its own there).
  let homeId = $state("");
  let olderNext = $state("");
  let newerNext = $state("");
  let busy = $state(false);
  let paused = $state(false);
  let pauseTimer = 0;
  let closed = false;
  const RETRY_MS = 3000;

  const at = $derived(cur ? placeIn(list, cur) : -1);
  const item = $derived(list[at] || null);
  $effect(() => {
    if (item && item !== cur) cur = item;
    else if (!item) close();
  });

  async function locate() {
    if (!walk || !cur || !(messageId || archiveId)) return;
    try {
      const place = await api.mediaFind(channelId, messageId, archiveId, cur.blobId);
      if (closed || !place?.item) return;
      const [o, n] = await Promise.all([
        api.mediaPage(channelId, TAB_VISUAL, place.cursor, PAGE),
        api.mediaNewer(channelId, TAB_VISUAL, place.cursor, PAGE),
      ]);
      if (closed) return;
      const id = place.item.messageId;
      const whole = asNow(walkList(photosOf(o), place.item, photosOf(n)), changed);
      // The person may have stepped on meanwhile: stay on that picture.
      const here = whole.find((it) => it.messageId === id && it.blobId === cur.blobId);
      if (!here) return;
      homeId = id;
      cur = here;
      list = whole;
      olderNext = o?.next || "";
      newerNext = n?.next || "";
    } catch {
      /* the message's own pictures stay; the next opening asks again */
    }
  }

  async function more(older) {
    busy = true;
    try {
      if (older) {
        const p = await api.mediaPage(channelId, TAB_VISUAL, olderNext, PAGE);
        if (closed) return;
        list = asNow(photosOf(p), changed).reverse().concat(list);
        olderNext = p?.next || "";
      } else {
        const p = await api.mediaNewer(channelId, TAB_VISUAL, newerNext, PAGE);
        if (closed) return;
        list = list.concat(asNow(photosOf(p), changed));
        newerNext = p?.next || "";
      }
    } catch {
      paused = true;
      pauseTimer = setTimeout(() => (paused = false), RETRY_MS);
    } finally {
      busy = false;
    }
  }
  $effect(() => {
    if (busy || paused || at < 0) return;
    const w = wants(at, list.length, olderNext, newerNext);
    if (w.older || w.newer) untrack(() => more(w.older));
    else if (homeId && archiveWants(at, list.length, olderNext, archiveLeft, archiveState)) untrack(moreArchive);
  });

  // ---- past the gallery's end: the archive pages not on this device ----
  // Read when the viewer opens; a source leaves once the archive says it has
  // nothing older. One page per step, and only at the oldest end.
  const archiveGuild = untrack(() => S.activeGuildId);
  let archiveLeft = $state.raw(untrack(() => (S.activeChannelId === channelId ? archiveSources(S.chronicle, channelId) : [])));
  let archiveState = $state(""); // "" | "loading" | "away" | "done"
  const archiveBefore = new Map(); // source -> cursor
  const nanoOf = (it) => (it?.nano ? Number(it.nano) : (Date.parse(it?.sent) || 0) * 1e6);
  async function moreArchive() {
    const src = archiveLeft[0];
    if (!src || !list.length) return;
    busy = true;
    archiveState = "loading";
    try {
      const before = archiveBefore.get(src) || olderThan(nanoOf(list[0]));
      const page = await api.chronicleMessages(archiveGuild, src, before, 100, true);
      if (closed) return;
      const msgs = page?.messages || [];
      if (!msgs.length) {
        if (page?.unavailable) {
          archiveState = "away"; // nobody connected holds the page
          return;
        }
        archiveLeft = archiveLeft.slice(1);
        archiveState = archiveLeft.length ? "" : "done";
        return;
      }
      archiveBefore.set(src, olderThan(msgs[0].nano));
      // The page is held now, so the gallery has it: page on from the oldest
      // picture in the walk.
      const o = list[0];
      const at0 = await api.mediaFind(channelId, o.archived ? "" : o.messageId, o.archived ? o.archiveId : "", o.blobId);
      if (closed) return;
      if (at0?.cursor) {
        const p = await api.mediaPage(channelId, TAB_VISUAL, at0.cursor, PAGE);
        if (closed) return;
        const old = new Set(list.map(itemKey));
        list = asNow(photosOf(p), changed)
          .filter((it) => !old.has(itemKey(it)))
          .reverse()
          .concat(list);
        olderNext = p?.next || "";
      }
      archiveState = page?.unavailable ? "away" : "";
    } catch {
      archiveState = "away";
    } finally {
      busy = false;
    }
  }
  const edge = $derived(edgeNote(at, archiveLeft, archiveState));

  // ---- staying true while open ----
  let nowSec = $state(Math.floor(Date.now() / 1000));
  $effect(() => {
    const due = nextExpiry(list, nowSec);
    if (!due) return;
    const t = setTimeout(() => {
      nowSec = Math.floor(Date.now() / 1000);
      list = liveItems(list, nowSec);
    }, Math.min(2 ** 31 - 1, Math.max(0, due * 1000 - Date.now()) + 50));
    return () => clearTimeout(t);
  });
  function change(id, body) {
    changed.set(id, body === null ? null : parseAttachTokens(body));
    list = asNow(list, changed);
  }
  onMount(() => {
    locate();
    const offMsg = on("message", (m) => {
      if (!m || m.channelId !== channelId) return;
      if (m.deleted || m.expired) change(m.id, null);
      // Edited or not: a relayed copy can be replaced by the author's own.
      else if (changed.get(m.id) !== null) change(m.id, m.content || "");
    });
    const offHide = on("message-hidden", (h) => {
      if (!h || h.channelId !== channelId) return;
      if (h.hidden) change(h.messageId, null);
      else changed.delete(h.messageId);
    });
    // Events were lost: a delete or a cover may be among them, and what is
    // drawn here can no longer be trusted.
    const offLost = on("events-lost", () => close());
    const offReopen = onStreamReopen(() => close());
    return () => {
      closed = true;
      offMsg?.();
      offHide?.();
      offLost?.();
      offReopen?.();
      clearTimeout(pauseTimer);
      S.viewer = null; // the app locked or went away around it
    };
  });
  // Another conversation came up behind it (a notification's tap).
  $effect(() => {
    if (S.activeChannelId !== openedIn) close();
  });

  // ---- the picture on screen ----
  // Of the opened message: still as the row gave it, or by either of its ids.
  const isOwn = (it) => String(it.ord).startsWith("b:") || it.messageId === (homeId || messageId);
  const mine = $derived(item && isOwn(item) ? own.get(item.blobId) : undefined);
  const live = () => (mine ? frameEntry(mine.el) : undefined);
  // The same key before and after the core's answer, so the picture on screen
  // is not built again when the list around it arrives.
  const key = $derived(!item ? "" : mine ? `own:${item.blobId}` : itemKey(item));
  let full = $state.raw({ key: "", src: "", err: "" });
  let revealed = $state(new Set());
  // Uncovered in the row counts here too. A picture the sender covers while the
  // viewer is open was never uncovered by the person.
  const covered = $derived(!!item?.spoiler && !revealed.has(key) && !mine?.uncovered);
  $effect(() => {
    const k = key;
    if (!k) return;
    const it = untrack(() => item);
    loadAttachment(channelId, { blobId: it.blobId, keys: it.keys, subtype: it.subtype }).then(
      async (src) => {
        try {
          const im = new Image();
          im.src = src;
          await im.decode(); // a preview on screen never blinks out
        } catch {
          // Shown anyway; the browser decodes it when it paints.
        }
        if (key === k) full = { key: k, src, err: "" };
      },
      (e) => {
        if (key === k) full = { key: k, src: "", err: String(e?.message || e) };
      },
    );
  });
  const src = $derived((full.key === key && full.src) || (mine ? mine.thumb : cachedAttachment(item?.blobId)) || "");

  // "2 of 4" inside a message of several; between messages the name and the
  // time below the picture say where one is.
  // At the oldest picture, while the archive has more, the end says so.
  const place = $derived.by(() => {
    if (!item) return "";
    const set = list.filter((it) => it.messageId === item.messageId);
    const own = set.length > 1 ? `${set.indexOf(item) + 1} of ${set.length}` : "";
    return [own, edge].filter(Boolean).join(" · ");
  });

  const view = $derived(
    item && {
      key,
      kind: "image",
      src,
      err: !src && full.key === key && full.err ? unavailableNote(full.err) : "",
      w: item.w,
      h: item.h,
      name: item.name,
      desc: item.desc,
      size: src ? dataUrlBytes(src) : 0,
      sender: item.sender || item.senderName ? nameFor(item.sender, item.senderName) : "",
      when: item.sent ? whenLabel(item.sent, fmtClock) : "",
      spoiler: covered,
      unsigned: !mine && unsignedItem(item, S.identity?.fingerprint),
    },
  );

  // ---- actions ----
  // The full picture, whatever is drawn now.
  const whole = () => loadAttachment(channelId, { blobId: item.blobId, keys: item.keys, subtype: item.subtype });
  async function save() {
    const it = item;
    const how = await saveImageSrc(await whole().catch(() => src), it.name || `concord-${it.blobId.slice(0, 8)}.${it.subtype || "png"}`);
    if (how === "gallery") flash("Saved to your gallery", "success");
    else if (!how) flash("Couldn't save that image");
  }
  async function copy() {
    try {
      await copyImageToClipboard(await whole().catch(() => src));
      flash("Image copied", "success");
    } catch (e) {
      flash(`Couldn't copy image: ${humanError(e)}`, "error");
    }
  }
  function goTo() {
    const it = item;
    close(false);
    if (it.archived) jumpToArchived(it.channelId, it.archiveId, it.nano);
    else jumpToMessage(it.channelId, it.messageId);
  }
  // A picture of the opened message keeps the row's own menu (Edit meme, Make
  // a meme) while the row is there.
  function menu(e) {
    const f = live();
    if (f) return f.menu(e);
    openContextMenu(e, [
      { label: "Go to message", icon: "bubble", onClick: goTo },
      src && { label: "Save", icon: "download", onClick: save },
      src && { label: "Copy image", icon: "copy", onClick: copy },
    ]);
  }
  function reveal() {
    live()?.reveal();
    revealed = new Set([...revealed, key]);
  }

  // The thumbnail to close into: the message's own, or the one the feed is
  // drawing of the picture the walk ended on.
  function origin() {
    if (mine) return mine.el.isConnected ? mine.el : null;
    if (!item || item.archived) return null;
    const row = document.querySelector(`.msg[data-msg-id="${CSS.escape(item.messageId)}"]`);
    return [...(row?.querySelectorAll(".frame.done") || [])].find((el) => frameEntry(el)?.tok.blobId === item.blobId) || null;
  }
  // Focus goes back to the picture the viewer ended on, else to the one it
  // was opened from.
  function close(refocus = true) {
    if (closed) return;
    closed = true;
    const to = refocus ? origin() || frames[startAt] : null;
    S.viewer = null;
    if (to?.isConnected) to.focus({ preventScroll: true });
  }
</script>

{#if view}
  <MediaViewer
    item={view}
    index={at}
    count={list.length}
    {place}
    {origin}
    onStep={list.length > 1
      ? (d) => {
          // Another step back at the oldest picture asks the archive again:
          // the member who holds the page may be back by now.
          if (d < 0 && at === 0 && archiveState === "away") archiveState = "";
          cur = list[Math.max(0, Math.min(list.length - 1, at + d))];
        }
      : null}
    onClose={() => close()}
    onGoto={mine ? null : goTo}
    onSave={save}
    onCopy={copy}
    onMenu={menu}
    onReveal={reveal}
    unsignedLabel={UNSIGNED_LABEL}
    unsignedTip={UNSIGNED_TIP}
  />
{/if}
