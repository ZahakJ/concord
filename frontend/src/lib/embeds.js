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

// ---- Instagram's embed page, cropped to its media ----
//
// Measured on the live /embed/ page (December 2026) at 280 and 340 px wide:
// a 54 px profile header, then the media box, the frame's width times the
// media's aspect (4:5 for a reel, a 9:16 reel letterboxed inside it), then
// "View more on Instagram", the actions, an optional likes line and the
// comment box: 130 px, or 154 with the likes line.
export const IG_HEADER = 54;
const IG_FOOT_MIN = 130;
const IG_FOOT_MAX = 154;
// Instagram's media aspects run from 1.91:1 to 4:5 (height over width).
const IG_ASPECT_MIN = 1 / 1.91;
const IG_ASPECT_MAX = 1.25;

// igMeasure reads the page height from the embed page's MEASURE message, or
// 0. The message is a JSON string; anything else is ignored.
export function igMeasure(data) {
  if (typeof data !== "string" || data.length > 4096) return 0;
  try {
    const m = JSON.parse(data);
    const h = m?.type === "MEASURE" ? Number(m.details?.height) : 0;
    return Number.isFinite(h) && h > 0 && h < 20000 ? h : 0;
  } catch {
    return 0;
  }
}

// igCrop is the window onto the media: { top, height } in px, or null when
// the page's height does not fit the layout above (Instagram changed it, or
// it has not reported), and the embed is then shown whole. A reel's media is
// 4:5; a post's is what the height leaves after the header and the longer
// footer, so a post without a likes line loses at most 24 px of its foot
// rather than showing Instagram's chrome.
export function igCrop(kind, width, measured) {
  if (!(width > 0) || !(measured > 0)) return null;
  const min = IG_HEADER + width * IG_ASPECT_MIN + IG_FOOT_MIN;
  if (measured < min) return null;
  if (kind === "reel") {
    const h = Math.round(width * IG_ASPECT_MAX);
    const foot = measured - IG_HEADER - h;
    return foot >= IG_FOOT_MIN - 2 && foot <= IG_FOOT_MAX + 40 ? { top: IG_HEADER, height: h } : null;
  }
  const h = measured - IG_HEADER - IG_FOOT_MAX;
  if (h < width * IG_ASPECT_MIN - 2 || h > width * IG_ASPECT_MAX + IG_FOOT_MAX - IG_FOOT_MIN + 2) return null;
  return { top: IG_HEADER, height: Math.round(Math.min(h, width * IG_ASPECT_MAX)) };
}

// How much wider than the box a reel's frame is drawn, so that the 9:16
// video inside its 4:5 media box fills the box's width: 1 / (5/4 * 9/16).
export const IG_REEL_WIDEN = 1 / (1.25 * (9 / 16));
