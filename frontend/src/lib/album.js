// album.js — several attachments and their caption as one message
// (internal/app/album.go). The pure parts, so they can be tested.

// ALBUM_MAX is the most attachments one message holds: the core's
// maxAlbumParts, which a Go test holds this to. One body keeps at most 64
// blobs with it (store.BlobRefsPerBody); a part names at most two (a picture
// and its preview, a video and its poster), and four are left for the
// caption's link previews: (64 - 4) / 2.
export const ALBUM_MAX = 30;

// albumPart: the part a core refusal names ("… (album part 2)"), from 0, or
// -1 when it names none.
export function albumPart(err) {
  const m = String(err?.message ?? err ?? "").match(/\(album part (\d+)\)/);
  return m ? Number(m[1]) - 1 : -1;
}

// withoutPart: an album row's attachments and readied parts with part i left
// out, for "Send without it". null when nothing would be left to send.
export function withoutPart(atts, parts, i) {
  if (!Array.isArray(atts) || !(i >= 0) || i >= atts.length || atts.length < 2) return null;
  return {
    atts: atts.filter((_, j) => j !== i),
    parts: (parts || []).filter((_, j) => j !== i),
    dropped: atts[i],
  };
}
