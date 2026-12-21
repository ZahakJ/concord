// editbody.js — the words of a sent message, apart from what rides with them.
//
// A message body is words plus tokens: the picture or file it carries (and
// their preview riders), the disappearing timer, a time seal, a send effect,
// a link card. Editing on a phone happens in the composer, and the composer is
// a box for words: putting the base64 of a picture token in it is one stray
// keystroke from breaking the picture. So the edit takes the words out, and
// the save puts them back exactly where they were, with every token and every
// separator around them untouched.
import { cardEditSeed, cardEditSave } from "./linkcard.js";
import { FALLBACK_LINE } from "./largefile.js";
import { hasAttachment } from "./attachments.js";

// Any token the app writes: [kind](concord://…) or ![kind](concord://…).
const TOKEN = String.raw`!?\[[a-z]{1,16}\]\(concord:\/\/[^\s)]*\)`;
const FALLBACK = FALLBACK_LINE.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
// One unit of what sits before the words, or after them.
const LEAD_RE = new RegExp(`^(?:${TOKEN}|${FALLBACK}(?=\\n|$)|\\s+)`);
const TRAIL_RE = new RegExp(`(?:${TOKEN}|\\s+)$`);

// splitBody(content) -> { head, text, tail }, head + text + tail === content.
export function splitBody(content) {
  let rest = String(content || "");
  let head = "";
  for (let m; (m = LEAD_RE.exec(rest)) && m[0]; ) {
    head += m[0];
    rest = rest.slice(m[0].length);
  }
  let tail = "";
  for (let m; (m = TRAIL_RE.exec(rest)) && m[0]; ) {
    tail = m[0] + tail;
    rest = rest.slice(0, rest.length - m[0].length);
  }
  return { head, text: rest, tail };
}

// editSeed(content) -> what the composer shows ({text}) and what the save
// needs to rebuild the body around it.
// A message with a picture or a file has no link card (a caption under
// pictures gets none), and its picture's preview rider is one of the tokens
// kept, so the card's handling, which drops every rider, stays out of it.
export function editSeed(content) {
  const body = String(content || "");
  const card = hasAttachment(body) ? null : cardEditSeed(body);
  const parts = splitBody(card ? card.text : body);
  return { text: parts.text, head: parts.head, tail: parts.tail, card };
}

// editSave(edited, seed) -> the body to store, or "" when the edit leaves
// nothing worth keeping (the caller then offers to delete the message, as an
// emptied edit always has). Words emptied under a picture or a file leave the
// picture or the file: the edit was of the words.
export function editSave(edited, seed) {
  const text = String(edited || "").trim();
  if (!text) {
    const keep = (seed.head + seed.tail).trim();
    return hasAttachment(keep) ? keep : "";
  }
  // The words go back where they stood. A head that ran straight into the
  // words (a timer stamp does) still does; one that ended on a line break
  // keeps its break.
  const body = seed.head + text + seed.tail;
  return (seed.card ? cardEditSave(body, seed.card) : body).trim();
}
