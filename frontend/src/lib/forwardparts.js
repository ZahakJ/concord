// forwardparts.js: what a forwarded message carries into its destination.
//
// An attachment token holds the key to its blob. Sending the token on as it
// was gave every member of the destination the key to a file kept for the
// conversation it came from: one forward of an E2EE DM's photo into a guild
// handed that guild the DM's key. So the words go on as text, and each
// picture and file goes again as a new upload under the destination's own
// keys (the media panel's forward already worked that way).
//
// A large file is not fetched whole to be sent again; it is named, not
// forwarded. Riders ([lp] link-preview and poster entries) carry keys too and
// are dropped: the destination's copy draws without them. Any other
// `[..](concord://kind/...)` token goes on only if its kind is one known to
// carry no key (KEYLESS); a token kind added later is dropped until it is
// listed, so a new rider cannot leak a key by default.
import { parseAttachTokens, parseFileTokens, stripAttachTokens } from "./attachments.js";
import { stripFallback } from "./largefile.js";

const RIDER_RE = /\[lp\]\(concord:\/\/lp\/v1\/[A-Za-z0-9_-]{1,1024}\)/g;
// Tokens that ride in message text and hold no key: the time a message
// expires or was written, drawings, sounds, embeds, polls, effects, events,
// games, announcements. Checked: none of their encoders take a key.
// [eph] goes on by choice: a disappearing message forwarded still disappears
// when its sender meant it to, not later because someone passed it along.
export const KEYLESS = new Set(["eph", "ts", "doodle", "sfx", "embed", "poll", "fx", "event", "game", "announce"]);
const TOKEN_RE = /!?\[[^\]\n]*\]\(concord:\/\/([a-z]+)\/[^)\s]*\)/g;

// forwardParts(content) → { text, images, files, large }
//   text    the message's words, every token taken out
//   images  parseAttachTokens entries, to fetch and send again
//   files   parseFileTokens v1 entries, to fetch and send again
//   large   names of v2 (large) files, left behind
export function forwardParts(content) {
  const c = String(content ?? "");
  // A link card's thumbnail is the card's, not a picture of its own: the
  // link stays in the words.
  const images = parseAttachTokens(c).filter((a) => !a.card);
  const all = parseFileTokens(c);
  const files = all.filter((f) => f.v === 1);
  const large = all.filter((f) => f.v !== 1).map((f) => f.name || "file");
  const tokens = parseAttachTokens(c).length || all.length;
  let text = tokens ? stripAttachTokens(stripFallback(c)) : c;
  if (text.includes("[lp](")) text = text.replace(RIDER_RE, "").trim();
  if (text.includes("](concord://"))
    text = text.replace(TOKEN_RE, (t, kind) => (KEYLESS.has(kind) ? t : "")).trim();
  return { text, images, files, large };
}

// forwardBody(attribution, parts): the text message that leads the forward.
export function forwardBody(attribution, { text, large }) {
  const left = large.map((n) => `[${n}: large file, not forwarded]`);
  return [`> ${attribution}`, text, ...left].filter(Boolean).join("\n");
}

// sendForward(api, src, dest, body, parts, prog): send one forward, the
// words first and then each picture and file again, under dest's keys.
// prog.done counts the parts already sent: a retry after a send that failed
// part way carries on from there instead of sending the words (and the
// pictures before the failure) a second time. Everything still to send is
// fetched before any of it goes, so a fetch that fails sends nothing more,
// and says which picture or file could not be had.
export async function sendForward(api, src, dest, body, { images, files }, prog = { done: 0 }) {
  const steps = [() => api.sendMessage(dest, body, "")];
  const fetchAll = [];
  images.forEach((a, i) => {
    let url;
    if (1 + i >= prog.done) fetchAll.push(async () => (url = await fetchOrSay(() => api.fetchAttachment(src, a.blobId, a.keys, a.subtype), "picture", a.name)));
    steps.push(() => api.sendAttachment(dest, url, a.w || 0, a.h || 0, "", !!a.spoiler, a.name || "", a.desc || "", "", ""));
  });
  files.forEach((f, i) => {
    let url;
    if (1 + images.length + i >= prog.done) fetchAll.push(async () => (url = await fetchOrSay(() => api.fetchFile(src, f.blobId, f.keys, f.mime), "file", f.name)));
    steps.push(() => api.sendFile(dest, url, f.name || "file", "", "", ""));
  });
  for (const fetch of fetchAll) await fetch();
  for (; prog.done < steps.length; prog.done++) await steps[prog.done]();
}

// A forward needs the picture's bytes, here or from someone holding them; a
// photo never opened, with nobody holding it online, cannot be had. Say so,
// rather than the fetch's own error.
async function fetchOrSay(fetch, what, name) {
  try {
    return await fetch();
  } catch (err) {
    const label = name ? `"${name}"` : `a ${what}`;
    throw new Error(`Couldn't forward ${label}: it isn't available right now. It may need someone who has it to come online. Try again later.`, { cause: err });
  }
}
