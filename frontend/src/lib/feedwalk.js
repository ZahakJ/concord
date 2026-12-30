// feedwalk.js: the list the chat's picture viewer walks (FeedViewer.svelte).
//
// The viewer opens on the pictures of one message, at once, from what the row
// already drew. The conversation's older and newer pictures join when the core
// has answered (api.mediaFind, then mediaPage and mediaNewer around it). The
// list runs oldest to newest, as the conversation does, and holds photos only:
// nobody should swipe into a clip that starts playing.

import { KIND_PHOTO, itemKey, needOlder } from "./gallery.js";
import { parseAttachTokens } from "./attachments.js";

export const photosOf = (page) => (page?.items || []).filter((it) => it.kind === KIND_PHOTO);

// walkList puts the three parts together. `older` is newest first, as
// mediaPage gives it; `newer` is oldest first, as mediaNewer does.
export function walkList(older, item, newer) {
  return [...older].reverse().concat(item, newer);
}

// asNow brings items up to what has happened to their messages while the
// viewer was open. `changed` holds a message's body as last edited, or null
// when it is gone (deleted, hidden, expired). The list goes through it at each
// change, and so does every page the core answers with: one read just before a
// change still has the picture as it was.
export function asNow(items, changed) {
  let same = true;
  const out = [];
  for (const it of items) {
    const body = changed.get(it.messageId);
    if (body === undefined) {
      out.push(it);
      continue;
    }
    const toks = parseAttachTokens(body || "").filter((t) => t.blobId === it.blobId);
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
