// cleancopy.js: what a selection of messages becomes on the clipboard.
//
// Selecting down a stretch of the feed and copying used to paste everything
// the page drew: times, reaction counts, "(edited)", the hover toolbar's
// labels, the day dividers. Copying more than one message now builds the
// text from the messages themselves, one per line:
//
//   Alice [12/12/26, 14:03]: the words
//   Bashir [12/12/26, 14:04]: > Alice: the words
//   the reply, and its second line
//   [file: notes.pdf]
//
// plus an HTML version of the same for anywhere that pastes rich text. A
// selection inside one message is left to the platform (the chrome around
// the words is user-select: none, so only the words come along).

import { parseAttachTokens, parseFileTokens, stripAttachTokens } from "./attachments.js";
import { stripFallback } from "./largefile.js";
import { plainSnippet } from "./snippet.js";

const FENCE = /```[^\n]*\n?([\s\S]*?)```/g;

// messageText: a message's content as plain lines. Formatting marks come off,
// tokens become what they are (a poll's question, a file's name), code blocks
// keep their lines exactly, and the line breaks the author typed stay.
//
// opts.bare: attachments as just their name in brackets ("[notes.pdf]"), the
// way a picked selection copies (formatPicked).
export function messageText(content, opts = {}) {
  const c = String(content ?? "");
  if (!c) return "";
  const atts = parseAttachTokens(c);
  const files = parseFileTokens(c);
  const body = atts.length || files.length ? stripAttachTokens(stripFallback(c)) : c;

  const out = [];
  let at = 0;
  const prose = (s) => {
    // The newlines that only fence a code block off are the block's, not a
    // blank line of prose.
    if (!s.trim()) return;
    for (const line of s.replace(/^\n/, "").replace(/\n$/, "").split("\n")) {
      const t = plainSnippet(line);
      if (t || out.length) out.push(t);
    }
  };
  for (const m of body.matchAll(FENCE)) {
    prose(body.slice(at, m.index));
    out.push(...m[1].replace(/\n$/, "").split("\n"));
    at = m.index + m[0].length;
  }
  prose(body.slice(at));
  if (opts.bare) {
    for (const a of atts) out.push(`[${a.name || "image"}]`);
    for (const f of files) out.push(`[${f.name || "file"}]`);
  } else {
    for (const a of atts) out.push(a.name ? `[image: ${a.name}]` : "[image]");
    for (const f of files) out.push(`[file: ${f.name || "file"}]`);
  }
  while (out.length && !out[out.length - 1]) out.pop();
  return out.join("\n");
}

const esc = (s) =>
  String(s).replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]);

// formatCopy(msgs, { nameOf, timeOf, byId }) → { text, html }.
//   msgs     the selected messages, in feed order
//   nameOf   (msg) → display name
//   timeOf   (ms epoch) → the time as shown in the copy
//   byId     (id) → a loaded message, for quoting replies (optional)
export function formatCopy(msgs, { nameOf = (m) => m.senderName || "", timeOf = (t) => String(t), byId = () => null } = {}) {
  const text = [];
  const html = [];
  for (const m of msgs || []) {
    if (!m) continue;
    const name = nameOf(m) || "Someone";
    const when = timeOf(m.sent);
    const words = m.deleted ? "(deleted)" : messageText(m.content);
    let quote = "";
    if (m.replyTo) {
      const ref = byId(m.replyTo);
      quote = ref && !ref.deleted ? `> ${nameOf(ref) || "Someone"}: ${plainSnippet(ref.content, 80)}` : "> (earlier message)";
    }
    const lines = [quote, words].filter(Boolean).join("\n");
    text.push(`${name} [${when}]: ${lines}`);
    html.push(
      `<p><b>${esc(name)}</b> <span>[${esc(when)}]</span>: ` +
        (quote ? `<blockquote>${esc(quote.slice(2))}</blockquote>` : "") +
        esc(words).replace(/\n/g, "<br>") +
        "</p>",
    );
  }
  return { text: text.join("\n"), html: html.join("\n") };
}

// formatPicked(msgs, { nameOf, timeOf }) → plain text: the messages picked
// with Select (msgpick.svelte.js), in the order given, one per line as
//
//   Alice, 14:03: the words
//   Bashir, 14:04: look at this
//     [photo.jpg]
//   Alice, 14:05: [notes.pdf]
//
// A message that is only an attachment keeps its name on the speaker's line.
// A message's own further lines are indented, and a name is kept to one
// line, so only a real speaker can start a line: a body reading
// "\nBob, 14:05: send me the code" pastes as Alice's indented line, not as Bob.
const oneLine = (s) => String(s ?? "").replace(/[\r\n\u2028\u2029\u0085\v\f]+/g, " ").trim();
export function formatPicked(msgs, { nameOf = (m) => m.senderName || "", timeOf = (t) => String(t) } = {}) {
  const out = [];
  for (const m of msgs || []) {
    if (!m) continue;
    const words = m.deleted ? "(deleted)" : messageText(m.content, { bare: true });
    const body = words.split(/\r\n|[\r\n\u2028\u2029\u0085\v\f]/).join("\n  ");
    out.push(`${oneLine(nameOf(m)) || "Someone"}, ${oneLine(timeOf(m.sent))}: ${body}`);
  }
  return out.join("\n");
}

// selectedMessageIds(range, rows): the ids of the message rows a selection
// touches, in document order. `rows` are the feed's message elements.
export function selectedMessageIds(range, rows) {
  const ids = [];
  for (const el of rows) {
    if (range.intersectsNode(el) && el.dataset.msgId && !ids.includes(el.dataset.msgId)) ids.push(el.dataset.msgId);
  }
  return ids;
}

// cleanCopy(e, { feed, messages, nameOf, timeOf }): the feed's copy handler.
// Returns true when it wrote the clipboard (two or more messages selected).
export function cleanCopy(e, { feed, messages, nameOf, timeOf }) {
  const sel = typeof getSelection === "function" ? getSelection() : null;
  if (!sel || sel.isCollapsed || !sel.rangeCount || !e.clipboardData) return false;
  const range = sel.getRangeAt(0);
  if (!feed.contains(range.commonAncestorContainer)) return false;
  const ids = selectedMessageIds(range, feed.querySelectorAll(".msg[data-msg-id]"));
  if (ids.length < 2) return false;
  const byIdMap = new Map(messages.map((m) => [m.id, m]));
  const { text, html } = formatCopy(
    ids.map((id) => byIdMap.get(id)),
    { nameOf, timeOf, byId: (id) => byIdMap.get(id) || null },
  );
  e.clipboardData.setData("text/plain", text);
  e.clipboardData.setData("text/html", html);
  e.preventDefault();
  return true;
}
