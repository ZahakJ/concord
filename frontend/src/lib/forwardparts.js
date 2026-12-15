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
// are dropped: the destination's copy draws without them.
import { parseAttachTokens, parseFileTokens, stripAttachTokens } from "./attachments.js";
import { stripFallback } from "./largefile.js";

const RIDER_RE = /\[lp\]\(concord:\/\/lp\/v1\/[A-Za-z0-9_-]{1,1024}\)/g;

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
  return { text, images, files, large };
}

// forwardBody(attribution, parts): the text message that leads the forward.
export function forwardBody(attribution, { text, large }) {
  const left = large.map((n) => `[${n}: large file, not forwarded]`);
  return [`> ${attribution}`, text, ...left].filter(Boolean).join("\n");
}
