// embeds.js — link detection for native embeds. YouTube is handled entirely
// client-side (URLs are REBUILT from the validated video ID, so the raw
// user-supplied URL never reaches an attribute). Link preview cards are not
// fetched here or anywhere on the receiving side: the sender embeds them in the
// message (lib/linkembed.js).

const LINK_RE = /https?:\/\/[^\s<]+/g;

// extractLinks pulls up to `max` http(s) links from PLAIN message content,
// ignoring anything inside code fences or inline code.
export function extractLinks(content, max = 2) {
  const scrubbed = content
    .split("```")
    .filter((_, i) => i % 2 === 0)
    .join(" ")
    .replace(/`[^`]*`/g, " ");
  const out = [];
  for (const m of scrubbed.matchAll(LINK_RE)) {
    // Trim common trailing punctuation that rides along in prose.
    out.push(m[0].replace(/[).,;!?]+$/, ""));
    if (out.length >= max) break;
  }
  return out;
}

// youtubeID returns the validated 11-char video ID, or null.
export function youtubeID(url) {
  const m =
    /(?:youtube\.com\/(?:watch\?[^#\s]*v=|shorts\/|embed\/)|youtu\.be\/)([A-Za-z0-9_-]{11})(?![A-Za-z0-9_-])/.exec(
      url,
    );
  return m ? m[1] : null;
}

export const ytThumb = (id) => `https://i.ytimg.com/vi/${id}/hqdefault.jpg`;
// Opened by our own link outside the player (the player's frame may not open windows): through launchIntent on
// Android, a new tab elsewhere.
export const ytWatch = (id) => `https://www.youtube.com/watch?v=${id}`;
export const ytEmbed = (id) => `https://www.youtube-nocookie.com/embed/${id}?autoplay=1`;

// instagramPost returns { kind, id } for a link to one Instagram post, reel or
// IGTV video, or null. The URL is parsed, not pattern-matched: the host must be
// instagram.com itself (or www.), with no user, password or port; the path
// must be exactly /p/<id>, /reel/<id> or /tv/<id> with an optional trailing
// slash. A share link's ?igsh= query and any #fragment are ignored, since the
// player URL is rebuilt from the id alone (igEmbed).
const IG_ID_RE = /^[A-Za-z0-9_-]{5,40}$/;
export function instagramPost(url) {
  let u;
  try {
    u = new URL(url);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" && u.protocol !== "http:") return null;
  if (u.username || u.password || u.port) return null;
  const host = u.hostname.toLowerCase();
  if (host !== "instagram.com" && host !== "www.instagram.com") return null;
  const m = /^\/(p|reel|tv)\/([^/]+)\/?$/.exec(u.pathname);
  if (!m || !IG_ID_RE.test(m[2])) return null;
  // An IGTV video is a post: its player lives under /p/.
  return { kind: m[1] === "reel" ? "reel" : "p", id: m[2] };
}

// instagramID is the post's id, or null: the test the composer and the outbox
// share with youtubeID.
export const instagramID = (url) => instagramPost(url)?.id || null;
// Both builders check the id again, so nothing but a checked id can reach the
// frame's address whoever calls them.
function igPath(post) {
  if (typeof post?.id !== "string" || !IG_ID_RE.test(post.id)) throw new Error("embeds: not an Instagram id");
  return `https://www.instagram.com/${post.kind === "reel" ? "reel" : "p"}/${post.id}/`;
}
export const igEmbed = (post) => `${igPath(post)}embed/`;
// Opened by our own link outside the player, like ytWatch.
export const igView = (post) => igPath(post);
// The origin the player's messages come from.
export const IG_ORIGIN = "https://www.instagram.com";
