// feedwalk.js: the list the chat's picture viewer walks (FeedViewer.svelte).
//
// The viewer opens on the pictures of one message, at once, from what the row
// already drew. The conversation's older and newer pictures join when the core
// has answered (api.mediaFind, then mediaPage and mediaNewer around it). The
// list runs oldest to newest, as the conversation does, and holds photos only:
// nobody should swipe into a clip that starts playing.

import { KIND_PHOTO, itemKey, needOlder } from "./gallery.js";

export const photosOf = (page) => (page?.items || []).filter((it) => it.kind === KIND_PHOTO);

// walkList puts the three parts together. `older` is newest first, as
// mediaPage gives it; `newer` is oldest first, as mediaNewer does.
export function walkList(older, item, newer) {
  return [...older].reverse().concat(item, newer);
}

// asNow brings items up to what has happened to their messages while the
// viewer was open. `changed` holds the picture tokens of a message's body as it
// is now, or null when it is gone (deleted, hidden, expired). The list goes
// through it at each change, and so does every page the core answers with: one
// read just before a change still has the picture as it was.
export function asNow(items, changed) {
  let same = true;
  const out = [];
  for (const it of items) {
    const now = changed.get(it.messageId);
    if (now === undefined) {
      out.push(it);
      continue;
    }
    const toks = (now || []).filter((t) => t.blobId === it.blobId);
    if (!toks.length) {
      same = false;
      continue;
    }
    const spoiler = toks.some((t) => t.spoiler);
    const { name, desc } = toks[0];
    if (spoiler === !!it.spoiler && name === (it.name || "") && desc === (it.desc || "")) {
      out.push(it);
      continue;
    }
    same = false;
    out.push({ ...it, spoiler, name, desc });
  }
  return same ? items : out;
}

// placeIn is where the picture on screen is in `list` now. When it has left
// (deleted, hidden, expired, edited out) its seat goes to the next older one,
// or to the oldest there is; -1 when nothing is left.
export function placeIn(list, cur) {
  const k = itemKey(cur);
  const i = list.findIndex((x) => itemKey(x) === k);
  if (i >= 0) return i;
  const t = Date.parse(cur.sent) || 0;
  for (let j = list.length - 1; j >= 0; j--) if ((Date.parse(list[j].sent) || 0) <= t) return j;
  return list.length ? 0 : -1;
}

// wants says which ends of the walk need their next page.
export function wants(at, count, olderNext, newerNext) {
  return { older: needOlder(count - 1 - at, count, olderNext), newer: needOlder(at, count, newerNext) };
}

// frameItem is a picture the row has drawn, in a gallery item's shape, for the
// time before the core has said which item it is. Its key is made of its blob:
// the row does not know the picture's position in the body.
export function frameItem(channelId, messageId, e) {
  const t = e.tok;
  return {
    messageId: messageId || "frame",
    ord: `b:${t.blobId}`,
    channelId,
    kind: KIND_PHOTO,
    blobId: t.blobId,
    keys: t.keys,
    subtype: t.subtype,
    w: t.w,
    h: t.h,
    name: t.name,
    desc: t.desc,
    spoiler: !!t.spoiler,
    sender: e.sender,
    sent: e.sent,
  };
}

// ---- the archive past the gallery's end ----
// On a device that did not import the archive, the gallery holds only the
// archive pages this device has read. The walk fetches the next older page
// when it reaches the oldest picture there is, one page at a time, and the
// counter says more exists while it does.

// archiveSources are the archive channels above this one that still have
// pages this device does not hold (chronicle is S.chronicle).
export function archiveSources(chronicle, channelId) {
  return (chronicle?.channels || []).filter((c) => c.mapped === channelId && c.chunks > (c.chunksCached || 0)).map((c) => c.id);
}

// archiveWants: fetch the next archive page now. Only at the oldest end, once
// the gallery has nothing older to page, and not while one is on its way or
// after the archive said it had no more ("done") or could not be reached
// ("away").
export function archiveWants(at, count, olderNext, sources, state) {
  return state === "" && sources.length > 0 && !olderNext && at >= 0 && wants(at, count, "more", "").older;
}

// edgeNote is the counter's words at the oldest picture while the archive
// has more than the walk holds.
export function edgeNote(at, sources, state) {
  if (at !== 0 || !sources.length || state === "done") return "";
  return state === "away" ? "More pictures exist, not loaded on this device" : "More pictures exist, loading…";
}

// olderThan is an archive cursor strictly older than nano, which has been
// through a JSON number and may have gained a few hundred nanoseconds.
export const olderThan = (nano) => Math.max(1, Number(nano) - 1000);
