// Minimal, XSS-safe markdown. The invariant that keeps it safe: the input is
// HTML-escaped FIRST, then a fixed set of our own tags is layered on top — so
// no user-controlled string can open a tag or attribute. Keep it that way.
//
// Supported: ```code fences``` (with language label), `inline code`, **bold**,
// *italic*, _italic_, __underline__, ~~strike~~, ||spoiler||, # headers, > and >>> quotes,
// - / 1. lists, bare + [masked](url) links, ![image](data:image/...) attachments,
// @mentions.

import { hasRtl, lineDir } from "./bidi.js";
import { own } from "./lookup.js";
import { deceptiveText, sameAsURL, linkDomain } from "./regdomain.js";

// Named colors for {name|text}, mapped to fixed hex values so nothing but a
// vetted color string ever reaches an inline style. Chosen to read on both the
// dark and light themes.
export const COLOR_NAMES = {
  red: "#e0555b",
  orange: "#e8873c",
  yellow: "#e0b341",
  green: "#3ba55d",
  teal: "#2dd4bf",
  blue: "#4b8bf5",
  purple: "#a06bff",
  pink: "#eb6f9e",
  gray: "#8a92a6",
};

// Control characters go as well (a tab and line ends stay): renderInline marks
// what it has set aside with them, and a mark that arrives in the text would be
// filled in as if it were its own, over and over.
export function escapeHtml(s) {
  return s.replace(
    /[&<>"'\x00-\x08\x0b\x0c\x0e-\x1f]/g,
    (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c] ?? "",
  );
}

// Matches a single rendered emoji: a regional-indicator pair (flags), or a
// pictographic base plus any modifiers/variation-selectors/ZWJ-joined
// sequence (skin tones, 👨‍👩‍👧, etc.). ASCII digits/# aren't Extended_Pictographic,
// so plain text and our own markup delimiters are untouched.
const EMOJI_RE =
  /(?:\p{RI}\p{RI}|\p{Extended_Pictographic}(?:\u{FE0F}|\u{20E3}|[\u{1F3FB}-\u{1F3FF}]|\u{200D}\p{Extended_Pictographic})*)/gu;

// emojiOnly: true when a message is nothing but emoji (unicode and/or custom
// :name: shortcodes) and whitespace, so the caller can render it "jumbo".
// Bounded to a handful of emoji.
const CUSTOM_EMOJI_RE = /:[a-z0-9_]{2,32}:/gi;
const EMOJI_IMAGE_RE = /^data:image\/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+$/;
export function emojiOnly(text) {
  const stripped = text.replace(EMOJI_RE, "").replace(CUSTOM_EMOJI_RE, "").trim();
  if (stripped) return false;
  const count =
    (text.match(EMOJI_RE) || []).length + (text.match(CUSTOM_EMOJI_RE) || []).length;
  return count > 0 && count <= 27;
}

// twemojiCode maps an emoji sequence to its Twemoji asset filename: hex
// codepoints joined by '-'. FE0F variation selectors are dropped unless the
// sequence contains a ZWJ (Twemoji's own grabTheRightIcon convention).
export function twemojiCode(seq) {
  const raw = seq.indexOf("\u200D") < 0 ? seq.replace(/\uFE0F/g, "") : seq;
  const out = [];
  for (const ch of raw) out.push(ch.codePointAt(0).toString(16));
  return out.join("-");
}

// ---- animated emoji ----
//
// A curated subset of emoji has an animated version bundled (see
// scripts/prep-anemoji.mjs). They're used only where the emoji is big enough
// for the motion to read as charm rather than noise: an emoji-only "jumbo"
// message, and reaction pills. At 18px inline, a page of animations is a
// distraction, so inline emoji stay as the static Twemoji they always were.
//
// The manifest is fetched once and cached. Until it lands, everything renders
// static and simply upgrades on the next paint — no waiting, and no failure
// mode worse than "not animated yet".
let animated = null; // Set of twemoji codes, once loaded
export function loadAnimatedEmoji() {
  if (animated) return Promise.resolve(animated);
  return fetch("/anemoji/manifest.json")
    .then((r) => (r.ok ? r.json() : []))
    .catch(() => [])
    .then((list) => (animated = new Set(list)));
}

// animatedEmojiSrc: the animated file for one emoji sequence, or "" if there
// isn't one. Callers fall back to whatever they rendered before.
export function animatedEmojiSrc(seq) {
  if (!animated) return "";
  const code = twemojiCode(seq);
  return animated.has(code) ? `/anemoji/${code}.webp` : "";
}

// A web address inside already-escaped text. It ends at whitespace or at an
// escaped bracket or quote: `<https://x.org>` arrives as `&lt;https://x.org&gt;`
// and used to link to "https://x.org&gt;", a page that does not exist.
const URL_TAIL = "(?:(?!&lt;|&gt;|&quot;)[^\\s<\\x00-\\x04])*";
const URL_SRC = `https?:\\/\\/(?:(?!&lt;|&gt;|&quot;)[^\\s<\\x00-\\x04])+`;
const URL_RE = new RegExp(URL_SRC, "g");

// The sentence's own punctuation is not part of the address: "see
// www.example.org." links the site, not "www.example.org.". A closing bracket
// stays when it closes one the address opened (a wiki-style path) and goes
// otherwise.
const count = (s, c) => s.split(c).length - 1;
function splitTrail(url) {
  let end = url.length;
  // Closing brackets nothing before `end` opened. Counted once and kept as
  // `end` moves: counting again at every step made ten thousand of them cost
  // a hundred million.
  let unopened = count(url, ")") - count(url, "(");
  for (;;) {
    const c = url[end - 1];
    // The text is escaped: an apostrophe is "&#39;" and goes as one. Taking
    // its ";" alone left "&#39" on the address, so 'https://x.org' linked to
    // "https://x.org'" and showed a ";" nobody typed. The ";" of "&amp;" is
    // the address's own for the same reason.
    if (url.endsWith("&#39;", end)) end -= 5;
    else if (c === ";" && url.endsWith("&amp;", end)) break;
    else if (/[.,;:!?'"]/.test(c)) end--;
    else if (c === ")" && unopened > 0) {
      end--;
      unopened--;
    } else break;
  }
  return [url.slice(0, end), url.slice(end)];
}

// unescapeHtml undoes escapeHtml, for reading a value back out of escaped text.
function unescapeHtml(s) {
  return s.replace(/&(amp|lt|gt|quot|#39);/g, (_, e) => ({ amp: "&", lt: "<", gt: ">", quot: '"', "#39": "'" })[e]);
}

// plainOf: the words a reader sees in a fragment of renderInline's working
// string — backslash-escaped literals restored, our own tags dropped (an emoji
// image reads as its alt text), entities decoded.
function plainOf(html, literals, codeSpans, pics) {
  return unescapeHtml(
    html
      .replace(/\x03(\d+)\x03/g, (_, i) => literals[+i] ?? "")
      .replace(/\x04(\d+)\x04/g, (_, i) => pics[+i] ?? "")
      .replace(/\x00(\d+)\x00/g, (_, i) => codeSpans[+i] ?? "")
      .replace(/<img[^>]*\salt="([^"]*)"[^>]*>/g, "$1")
      .replace(/<[^>]*>/g, ""),
  );
}

// The address of a masked link: no space, no closing bracket, and nothing this
// file wrote, a tag or the mark of a code span or a held span, so an href
// holds the text that was typed and only that. A backslash-escaped character
// (\x03) may stand in it: [x](https://a.example/Foo_\(bar\)).
const LINK_URL = /https?:\/\/[^\s)<\x00-\x02\x04]+/y;

// maskedLinks: every [text](https://address) in a line, each replaced by
// fn(text, address), in one pass. As a pattern this read on from every "["
// to the line's end, and once more from every "](" through an address with no
// ")" after it: a line of brackets cost the square of its length.
function maskedLinks(s, fn) {
  if (!s.includes("](")) return s;
  let out = "";
  let done = 0; // s before here is in `out`
  let open = -1; // the first "[" since the last "]": where a text would start
  let dead = 0; // an address begun before here runs on to a space or the end
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (c === "[") {
      if (open < 0) open = i;
    } else if (c === "\n" || c === "\x01") {
      // A held span is not link text: it is put back once, at the end, and one
      // inside another would be left as its mark.
      open = -1;
    } else if (c === "]") {
      const from = open;
      open = -1;
      if (from < 0 || from === i - 1 || s[i + 1] !== "(" || i + 2 < dead) continue;
      LINK_URL.lastIndex = i + 2;
      const m = LINK_URL.exec(s);
      if (!m) continue;
      const end = i + 2 + m[0].length;
      if (s[end] !== ")") {
        dead = end;
        continue;
      }
      out += s.slice(done, from) + fn(s.slice(from + 1, i), m[0]);
      done = end + 1;
      i = end;
    }
  }
  return out + s.slice(done);
}

// mentionTable: one list of names (people, roles or channels) as a single
// pattern, the longest name first, and each name's entry by its escaped text.
// Built once for a message: built in renderInline it was built for every line,
// and a pattern compiled and run for every name on every line.
function mentionTable(sigil, list) {
  const rows = byLongest(list);
  if (!rows.length) return null;
  const by = new Map();
  for (const r of rows) if (!by.has(r.lit)) by.set(r.lit, r);
  return { sigil, by, re: new RegExp(`${sigil}(${rows.map((r) => r.esc).join("|")})(?![\\w])`, "g") };
}

// eachMention: fn(entry, whole, name, at, str) for every name of the table
// standing after its sigil in s.
function eachMention(s, table, fn) {
  if (!table || !s.includes(table.sigil)) return s;
  return s.replace(table.re, (whole, name, at, str) => fn(table.by.get(name), whole, name, at, str));
}

// Inline rules applied to already-escaped text (code spans are cut out first
// so *bold* inside backticks stays literal).
function renderInline(s, tables, customEmoji, refs, opts) {
  const codeSpans = [];
  s = s.replace(/`([^`]+)`/g, (_, code) => {
    codeSpans.push(code);
    return `\x00${codeSpans.length - 1}\x00`;
  });

  // The shrug is the one kaomoji whose arms are markdown: `_(ツ)_` read as
  // emphasis and ate them, so /shrug posted "¯\(ツ)/¯" on every screen. It is
  // held whole before any pass can see it.
  const literals = [];
  const keep = (text) => {
    literals.push(text);
    return `\x03${literals.length - 1}\x03`;
  };
  s = s.replace(/¯\\_\(ツ\)_\/¯/g, keep);
  // Every picture (an emoji, a custom emoji, an inline image) is held as soon
  // as it is written, as \x04N\x04, so no later pass runs inside its tag: an
  // emoji named a__b had an <u> written into its alt.
  const pics = [];
  const pic = (html) => {
    pics.push(html);
    return `\x04${pics.length - 1}\x04`;
  };
  // Backslash escapes: \*not italic\*, \_\_init\_\_, \# not a header. The
  // character after the backslash is printed as itself and the backslash is
  // dropped. The input is already HTML-escaped, so `>` and `<` arrive as
  // entities and are matched as such.
  s = s.replace(/\\(&gt;|&lt;|&amp;|[\\`*_~|#+\-.!()[\]{}:@])/g, (_, c) => keep(c));

  // Unicode emoji render as bundled Twemoji images — uniform squares on every
  // OS — instead of native font glyphs (whose size and baseline wobble per
  // platform). Done on escaped plain text before any of
  // our tags are inserted, so the swap can never land inside an attribute or
  // tag we add later. An emoji newer than the bundled set falls back to the
  // raw glyph via onerror.
  s = s.replace(EMOJI_RE, (m) => {
    // The src is ALWAYS the static Twemoji. Where an animated version exists its
    // URL rides along in data-anim, and lib/anemoji.js swaps it in on the
    // elements that earn it — on screen, or under the cursor.
    //
    // Emitting the animated file as `src` here was a mistake twice over: it
    // animated everything forever, and it made this string depend on whether the
    // manifest had loaded yet. That flag flips just after mount, so the string
    // changed, so Svelte replaced the whole body — throwing away and re-fetching
    // every image in the message, which is why even plain emoji got slow to
    // appear. This markup never changes.
    const anim = animatedEmojiSrc(m);
    const data = anim ? ` data-anim="${anim}"` : "";
    return pic(`<img class="emoji" draggable="false" src="/twemoji/${twemojiCode(m)}.svg" alt="${m}"${data} />`);
  });

  // Custom guild emoji: :name: -> <img>. The image is a backend-validated
  // base64 data:image URI, but we still escape it here (defense in depth) so a
  // malformed value that somehow reaches this sink can't break out of the src
  // attribute and inject script. The name charset ([a-z0-9_]) can't break out.
  // It is held to the core's own shape as well (internal/app/emoji.go
  // emojiImageRe): this tag is written before the link passes, and an image
  // that was a web address would have a link written into its src.
  if (customEmoji) {
    s = s.replace(/:([a-z0-9_]{2,32}):/g, (whole, name) => {
      const img = own(customEmoji, name);
      // The image is written out whole at every use, and it may be a quarter
      // of a megabyte: what one message may spend on them is bounded, and past
      // that the name is shown as typed. The budget is asked first, so a
      // picture that will not be drawn is not read either, and it is charged
      // before the image is checked: one that fails the check was read whole
      // at every use and cost nothing, a second a message.
      const budget = tables.emoji;
      const now = Date.now();
      if (typeof img !== "string" || img.length > budget.left || img.length > screenEmojiLeft(now)) return whole;
      budget.left -= img.length;
      spendScreenEmoji(img.length, now);
      if (!EMOJI_IMAGE_RE.test(img)) return whole;
      return pic(`<img class="cemoji" src="${escapeHtml(img)}" alt=":${name}:" title=":${name}:" />`);
    });
  }

  // Inline image attachments (strict data-URI whitelist, so no script URIs).
  s = s.replace(/!\[image\]\((data:image\/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+)\)/g, (_, src) =>
    pic(`<img class="attachment" loading="lazy" src="${src}" alt="attachment" />`),
  );
  // Spoilers ||text|| — revealed on click (handler in Message.svelte). Runs
  // before emphasis so **bold**/etc. inside a spoiler still render.
  s = s.replace(/\|\|(.+?)\|\|/g, '<span class="spoiler" role="button" tabindex="0">$1</span>');
  // A URL is not prose: park every one of them for the duration of the
  // emphasis passes and put it back afterwards. Linkification happens further
  // down this function, so without this an address like
  // https://ex.dev/_draft_/notes gets an <em> spliced into the middle of it and
  // the link pass then builds an href around a fragment of a tag.
  const urls = [];
  // <https://example.org> is the standard way to write a link on its own; the
  // brackets are punctuation, not part of the address.
  s = s.replace(new RegExp(`&lt;(${URL_SRC})&gt;`, "g"), "$1");
  s = s.replace(URL_RE, (u) => {
    urls.push(u);
    return `\x02${urls.length - 1}\x02`;
  });
  // Strikethrough ~~text~~ and underline __text__. The doubled form is taken
  // first so it can never be read as two nested italics.
  s = s.replace(/~~(.+?)~~/g, "<s>$1</s>");
  s = s.replace(/__(.+?)__/g, "<u>$1</u>");
  s = s.replace(/\*\*\*([^*\n]+?)\*\*\*/g, "<strong><em>$1</em></strong>");
  // Bold may hold an italic inside it (**bold *and italic* bold**); it may not
  // hold another **, which is what keeps two bold runs on a line apart.
  s = s.replace(/\*\*((?:[^*\n]|\*(?!\*))+?)\*\*/g, "<strong>$1</strong>");
  s = s.replace(/(^|[^*])\*([^*\n]+)\*/g, "$1<em>$2</em>");
  // _italic_ as well as *italic*, because both halves of the dialect are in
  // everyone's fingers. Emphasis only counts at a word boundary, which is what
  // keeps snake_case_identifiers — the single commonest underscore in a
  // developer's chat window — out of it.
  s = s.replace(/(^|[^\w_])_([^_\n]+)_(?!\w)/g, "$1<em>$2</em>");
  s = s.replace(/\x02(\d+)\x02/g, (_, i) => urls[+i]);
  // Colored text: {#rrggbb|text} or {name|text}. The color that reaches the
  // inline style is ONLY ever a strict #hex or a name mapped to a fixed hex —
  // no user string touches the CSS, so this can't inject (same guarantee the
  // rest of this file relies on). Runs after emphasis so **bold** inside a
  // color still works. The text is already HTML-escaped.
  s = s.replace(/\{(#[0-9a-fA-F]{6}|#[0-9a-fA-F]{3}|[a-z]{3,10})\|([^{}]+)\}/g, (whole, color, text) => {
    const hex = own(COLOR_NAMES, color.toLowerCase()) || (/^#[0-9a-fA-F]{3,6}$/.test(color) ? color : null);
    return hex ? `<span style="color:${hex}">${text}</span>` : whole;
  });
  // Every span generated below is stashed as a placeholder and only restored at
  // the very end, so no later pass can ever run INSIDE an earlier one's output.
  // Two bugs this prevents, both of which are easy to reintroduce by moving a
  // pass out of it:
  //   • a member named "Foo" turning https://x.com/@Foo into a mention span,
  //     which corrupts the href attribute;
  //   • "@Ann Lee" being matched, and then the shorter name "Ann" matching
  //     again inside the span just made — leaving a nested mention whose click
  //     target is the wrong person.
  const held = [];
  const stash = (html) => {
    held.push(html);
    return `\x01${held.length - 1}\x01`;
  };
  // A message link — what "Copy message link" puts on the clipboard, and what
  // a thread's opening post carries back to its source. It was plain text that
  // nothing could follow; it is now a chip the feed turns into a jump. Ids are
  // a fixed alphabet, so they are safe in an attribute as they stand; the
  // label names the channel when it is one of this guild's.
  s = s.replace(/concord:\/\/msg\/([A-Za-z0-9_-]{4,128})\/([A-Za-z0-9_-]{4,128})/g, (_, ch, id) => {
    const c = (refs?.channels || []).find((x) => x.id === ch);
    const label = c ? `message in #${escapeHtml(c.name)}` : "linked message";
    return stash(
      `<span class="msg-link" role="link" tabindex="0" data-jump-channel="${ch}" data-jump-msg="${id}">${label}</span>`,
    );
  });
  // Masked links first, then bare URLs.
  //
  // A masked link's words can say anything, so where they are not simply the
  // address itself, the address's real registrable domain is printed beside
  // them (lib/regdomain.js — computed from the URL, never from the words). And
  // words that name a DIFFERENT site — "[paypal.com](https://evil.example)" —
  // are not allowed to be the link's face at all: they print as plain text and
  // the real address is the link.
  s = maskedLinks(s, (text, url) => {
    const plain = plainOf(text, literals, codeSpans, pics);
    const dest = unescapeHtml(url);
    const a = (face) => `<a href="${url}" target="_blank" rel="noopener noreferrer">${face}</a>`;
    if (sameAsURL(plain, dest)) return stash(a(text));
    if (deceptiveText(plain, dest)) return `${text} ${stash(a(url))}`;
    const dom = linkDomain(dest);
    return stash(`${a(text)}${dom ? `<span class="link-dom" dir="ltr">${escapeHtml(dom)}</span>` : ""}`);
  });
  s = s.replace(URL_RE, (whole) => {
    const [url, after] = splitTrail(whole);
    // The link a card under these words already stands for (opts.cardUrl):
    // printed short, as its registrable domain, instead of a URL that wraps
    // over two lines of a phone. The address is still the link's target, and
    // Copy and the menu still give the whole thing.
    if (opts?.cardUrl && unescapeHtml(url) === opts.cardUrl) {
      const dom = linkDomain(opts.cardUrl);
      if (dom)
        return (
          stash(
            `<a href="${url}" class="link-short" dir="ltr" target="_blank" rel="noopener noreferrer">${escapeHtml(dom)}</a>`,
          ) + after
        );
    }
    return stash(`<a href="${url}" target="_blank" rel="noopener noreferrer">${url}</a>`) + after;
  });
  // A bare www. address is a link everyone means; it gets the https scheme
  // rather than a guess at http.
  s = s.replace(new RegExp(`(^|[\\s(])(www\\.[a-z0-9-]+\\.[a-z]${URL_TAIL})`, "gi"), (_, pre, whole) => {
    const [url, after] = splitTrail(whole);
    return pre + stash(`<a href="https://${url}" target="_blank" rel="noopener noreferrer">${url}</a>`) + after;
  });

  // Every tag written so far is held too, so the mention passes below see
  // only text: a name matched inside an attribute (an emoji's alt, a colour's
  // style) wrote a span there, and its quotes gave the tag attributes of the
  // span's own. The text is escaped, so every "<" here is a tag of this file.
  s = s.replace(/<[^>]*>/g, stash);

  // @everyone / @here: the synthetic broadcast mention — no member or role
  // backs it, so it can't come from the tables below. It wears the self style
  // for EVERY viewer because it addresses every viewer. Runs before the people
  // pass so a member who happens to be named "everyone" can't turn a broadcast
  // into a single ping — matching isMentionOfSelf (state.svelte.js), which
  // counts these as a broadcast regardless of any same-named member.
  s = s.replace(/@(everyone|here)(?![\w])/g, (whole, name, at, str) =>
    standsAlone(str, at) ? stash(`<span class="mention mention-self" data-mention="${name}">@${name}</span>`) : whole,
  );

  // People. Longest name first so "@Ann Lee" wins over "@Ann". Names arrive
  // escaped with the same escapeHtml, so they match the escaped text. `self`
  // (the viewer's own name) gets an extra class so their mentions stand out.
  // data-mention carries the raw name so the click handler can resolve the
  // member; it's escaped, so it's inert as an attribute value.
  s = eachMention(s, tables.people, (n, whole, name, at, str) =>
    standsAlone(str, at)
      ? stash(
          `<span class="mention${n.self ? " mention-self" : ""}" data-mention="${name}">@${name}${
            n.mark ? `<span class="name-mark">${escapeHtml(n.mark)}</span>` : ""
          }</span>`,
        )
      : whole,
  );

  // Roles. Same shape as a person — "@movie-night, 9pm?" is the whole point of
  // having roles in a group too small to need permissions. People are matched
  // first, so a role that shares a member's name loses, which is the safer way
  // round: a ping aimed at one person must never quietly become a broadcast.
  s = eachMention(s, tables.roles, (r, whole, name, at, str) => {
    if (!standsAlone(str, at)) return whole;
    // The role's own colour tints the pill — but ONLY through the strict hex
    // check, because this is the one place a user-supplied string would reach
    // a style attribute. Anything else renders uncoloured rather than raw.
    const hex = /^#[0-9a-fA-F]{3,6}$/.test(r.color || "") ? r.color : "";
    return stash(
      `<span class="mention mention-role${r.self ? " mention-self" : ""}"` +
        `${hex ? ` style="color:${hex}"` : ""} data-role="${name}">@${name}</span>`,
    );
  });

  // #channel. Carries the channel id, not the name, so clicking one still lands
  // in the right place after somebody renames it.
  // A "#" this file wrote is not a channel's: the one in an escaped apostrophe
  // (&#39;, which a channel named "39" took in every message) and the one in a
  // colour ({#abc|text} beside a channel named "abc").
  s = eachMention(s, tables.channels, (c, whole, name, at, str) =>
    str[at - 1] === "&" || str.slice(Math.max(0, at - 6), at) === "color:"
      ? whole
      : stash(`<span class="mention mention-channel" data-channel="${escapeHtml(c.id)}">#${name}</span>`),
  );

  // Restore the stashed spans (after every pass) and code spans.
  s = s.replace(/\x01(\d+)\x01/g, (_, i) => held[+i]);
  s = s.replace(/\x04(\d+)\x04/g, (_, i) => pics[+i]);
  s = s.replace(/\x03(\d+)\x03/g, (_, i) => literals[+i]);
  return s.replace(/\x00(\d+)\x00/g, (_, i) => `<code>${codeSpans[+i]}</code>`);
}

// byLongest normalises a mention table — plain strings or {name,…} objects —
// into entries carrying a regex-safe, HTML-escaped name, longest first so the
// most specific match gets there before a prefix of it does.
function byLongest(list) {
  if (!list) return [];
  return (Array.isArray(list) ? list : [list])
    .map((n) => (typeof n === "string" ? { name: n } : n))
    .filter((n) => n?.name)
    .map((n) => ({ ...n, lit: escapeHtml(n.name) }))
    // A name of nothing but control characters is empty once escaped, and an
    // empty name stands after every "@".
    .filter((n) => n.lit)
    .map((n) => ({ ...n, esc: n.lit.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") }))
    .sort((a, b) => b.esc.length - a.esc.length);
}

// A body longer than this is shown as typed, escaped and nothing more. The
// core puts no limit on a body short of a megabyte, and what the rules below
// write is many times what they read: an emoji is one character and its image
// seventy, an empty code fence six and its block a hundred and fifty. A
// megabyte of either is the tens of megabytes of HTML this file is bounded
// against. Five times the length the editor starts to warn at (postdraft.js
// BODY_SOFT_MAX); an inline picture counts as PICTURE_COST, not as its length.
export const MAX_MARKDOWN_CHARS = 20000;
// What one message may write as custom emoji images, in characters of src: a
// few of the largest pictures the core stores (256 KiB, internal/app/emoji.go),
// or hundreds of the small ones the app makes (ModalEmoji: 64x64, a few KB).
export const MAX_EMOJI_SRC_CHARS = 512 << 10;
// What every message drawn in one burst may write between them: a channel
// opening, or a scroll, draws its window of rows at once, so this bounds a
// screen of rows that each spend their whole budget. Past it a :name: is shown
// as typed until the burst has been over for SCREEN_EMOJI_MS.
export const MAX_SCREEN_EMOJI_CHARS = 6 << 20;
const SCREEN_EMOJI_MS = 3000;
const screenEmoji = { spent: 0, at: 0 };
function screenEmojiLeft(now) {
  if (now - screenEmoji.at > SCREEN_EMOJI_MS) screenEmoji.spent = 0;
  return MAX_SCREEN_EMOJI_CHARS - screenEmoji.spent;
}
function spendScreenEmoji(n, now) {
  screenEmoji.spent += n;
  screenEmoji.at = now;
}
// For tests: start a fresh burst.
export function resetScreenEmoji() {
  screenEmoji.spent = 0;
  screenEmoji.at = 0;
}
// emojiBudget: what is left of that for one message. A message is drawn by
// more than one call of renderMarkdown when it carries a card (EmbedView: a
// title, a description and eight fields of two parts, eighteen calls), and a
// budget each was forty megabytes from a message of a kilobyte. The row makes
// one and hands it to every call that draws a part of it (opts.emojiBudget);
// a call given none has one of its own.
export function emojiBudget(chars = MAX_EMOJI_SRC_CHARS) {
  return { left: Number.isFinite(chars) ? Math.min(chars, MAX_EMOJI_SRC_CHARS) : MAX_EMOJI_SRC_CHARS };
}
// An inline picture is not free either: each counts as this many characters.
const PICTURE_COST = "x".repeat(100);
const INLINE_IMAGE_RE = /!\[image\]\(data:image\/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+\)/g;
function tooLong(text) {
  return text.length > MAX_MARKDOWN_CHARS && text.replace(INLINE_IMAGE_RE, PICTURE_COST).length > MAX_MARKDOWN_CHARS;
}

// renderMarkdown converts a message body to safe HTML. mentionNames (optional)
// highlights @mentions; customEmoji (optional, {name: dataURI}) renders :name:.
export function renderMarkdown(text, mentionNames = [], customEmoji = null, refs = null, opts = null) {
  // A caller that read its text out of a token (an announcement's note) may
  // hold a number or an object: that threw here, inside the row's template.
  if (typeof text !== "string") text = text == null ? "" : String(text);
  if (tooLong(text)) return plainBody(text);
  // Hard bounds, whatever the rules below turn out to do with some input no
  // test thought of: a time budget checked line by line, and a ceiling on the
  // HTML made. Past either, or on any throw, the body is shown as typed.
  const emojiBefore = typeof opts?.emojiBudget?.left === "number" ? opts.emojiBudget.left : MAX_EMOJI_SRC_CHARS;
  let out;
  try {
    out = renderBounded(text, mentionNames, customEmoji, refs, opts, performance.now() + MAX_RENDER_MS);
  } catch {
    return plainBody(text);
  }
  const emojiSpent = Math.max(0, emojiBefore - (typeof opts?.emojiBudget?.left === "number" ? opts.emojiBudget.left : emojiBefore));
  if (out.length > MAX_HTML_CHARS + 2 * text.length + emojiSpent) return plainBody(text);
  return out;
}

// What one body may take to draw, and the HTML it may make beyond twice its
// own length and the custom emoji pictures it was allowed (a body at the length
// limit, every character an emoji, makes about two million).
const MAX_RENDER_MS = 250;
export const MAX_HTML_CHARS = 4_000_000;
class RenderBudget extends Error {}

// plainBody: a body shown as typed, escaped and nothing more.
function plainBody(text) {
  return escapeHtml(text);
}

function renderBounded(text, mentionNames, customEmoji, refs, opts, deadline) {
  const tables = {
    people: mentionTable("@", mentionNames),
    roles: mentionTable("@", refs?.roles),
    channels: mentionTable("#", refs?.channels),
    emoji: typeof opts?.emojiBudget?.left === "number" ? opts.emojiBudget : emojiBudget(),
    deadline,
  };
  const parts = text.split("```");
  let out = "";
  for (let i = 0; i < parts.length; i++) {
    if (i % 2 === 1) {
      // Inside a fence (unclosed runs to the end). Keep the
      // leading language line as a label (data-lang), then strip it.
      const lang = (/^([a-zA-Z0-9+-]+)\n/.exec(parts[i]) || [])[1] || "";
      const body = parts[i].replace(/^[a-zA-Z0-9+-]*\n/, "");
      // The wrapper and the button are fixed strings, not a sink: the only
      // user-controlled values in here are the language label and the body, and
      // both go through escapeHtml exactly as they always did. Emitting the
      // chrome from the renderer rather than bolting it on afterwards means it
      // survives every re-render and works in every consumer of this function —
      // the feed, the archive, the forum, the preview pane.
      out +=
        `<div class="codeblock"><pre${lang ? ` data-lang="${escapeHtml(lang)}"` : ""}>` +
        `<code>${escapeHtml(body.replace(/\n$/, ""))}</code></pre>` +
        `<button class="code-copy" type="button" data-code-copy aria-label="Copy code">` +
        `<span>Copy</span></button></div>`;
    } else {
      out += renderBlocks(escapeHtml(parts[i]), tables, customEmoji, refs, opts);
    }
  }
  return out;
}

// A line that holds a right-to-left letter reads the way most of its letters
// do (lib/bidi.js), not the way its first letter does, which is all the
// `.body` / `.md` rule in app.css (unicode-bidi: plaintext) can do. The line's
// content goes in an isolate carrying that direction. Lines with no
// right-to-left letter are left alone: they read left to right either way.
// opts.lineDir === false leaves every line to the CSS rule, for a body whose
// author chose one direction for the whole message (domain.Message.Dir).
function dirLine(raw, html, opts) {
  if (opts?.lineDir === false || !hasRtl(raw)) return html;
  const d = lineDir(raw);
  return d ? `<span class="bidi-ln" dir="${d}">${html}</span>` : html;
}

// How many quotes to the end (>>>) may stand inside one another; what follows
// is shown as typed. Each is a call of renderBlocks within the last.
const MAX_QUOTES = 8;

// Block rules (quotes, lists) over escaped text, line by line.
function renderBlocks(s, tables, customEmoji, refs, opts, quotes = 0) {
  const lines = s.split("\n");
  let out = "";
  // Open lists, outermost first: { kind: "ul"|"ol", indent }. A list item
  // indented past its parent's marker opens a list inside that item; every
  // item used to land at the top level, flattening an outline into a column.
  const lists = [];
  const closeTo = (depth) => {
    while (lists.length > depth) out += `</li></${lists.pop().kind}>`;
  };
  const closeList = () => closeTo(0);
  for (let i = 0; i < lines.length; i++) {
    if (performance.now() > tables.deadline) throw new RenderBudget();
    const line = lines[i];
    // Multi-line blockquote: >>> turns the rest of the message into one quote.
    const bq3 = quotes < MAX_QUOTES && /^&gt;&gt;&gt;\s?([\s\S]*)$/.exec(line);
    if (bq3) {
      closeList();
      const rest = [bq3[1], ...lines.slice(i + 1)].join("\n");
      out += `<blockquote>${renderBlocks(rest, tables, customEmoji, refs, opts, quotes + 1)}</blockquote>`;
      return out;
    }
    // Headers # / ## / ### (mapped to h3–h5 so they stay chat-sized).
    const hdr = /^(#{1,3}) (.+)$/.exec(line);
    const ul = /^(\s*)[-*] (.*)$/.exec(line);
    const ol = /^(\s*)\d+[.)] (.*)$/.exec(line);
    const quote = /^&gt; ?(.*)$/.exec(line);
    if (hdr) {
      closeList();
      const tag = ["h3", "h4", "h5"][hdr[1].length - 1];
      out += `<${tag} class="md-h">${dirLine(hdr[2], renderInline(hdr[2], tables, customEmoji, refs, opts), opts)}</${tag}>`;
    } else if (ul || ol) {
      const kind = ul ? "ul" : "ol";
      const [, lead, body] = ul || ol;
      const indent = lead.replace(/\t/g, "  ").length;
      // Leave the lists this item is outdented past. Indents are loose in
      // practice (two spaces, three, a tab), so an item belongs to the deepest
      // open list whose indent it reaches, not only to one it matches exactly.
      while (
        lists.length > 1 &&
        lists[lists.length - 1].indent > indent &&
        lists[lists.length - 2].indent >= indent
      )
        closeTo(lists.length - 1);
      const top = lists[lists.length - 1];
      if (top && indent <= top.indent) {
        if (top.kind === kind) {
          out += "</li>";
        } else {
          // Same level, other kind: a new list beside the old one.
          closeTo(lists.length - 1);
          out += `<${kind}>`;
          lists.push({ kind, indent: top.indent });
        }
      } else {
        out += `<${kind}>`;
        lists.push({ kind, indent });
      }
      out += `<li>${dirLine(body, renderInline(body, tables, customEmoji, refs, opts), opts)}`;
    } else if (quote) {
      closeList();
      out += `<blockquote>${dirLine(quote[1], renderInline(quote[1], tables, customEmoji, refs, opts), opts)}</blockquote>`;
    } else {
      closeList();
      out += dirLine(line, renderInline(line, tables, customEmoji, refs, opts), opts);
      if (i < lines.length - 1) out += "\n";
    }
  }
  closeList();
  return out;
}

// containsMention: does this message body @-mention one of the given names?
// The "@" must stand alone, so x@ada.com mentions nobody (standsAlone).
export function containsMention(text, names) {
  return names.some((n) => {
    if (!n) return false;
    const re = new RegExp(`@${n.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?![\\w])`, "g");
    for (const m of text.matchAll(re)) if (standsAlone(text, m.index)) return true;
    return false;
  });
}

// standsAlone: is the "@" at index at not glued to a word before it? A letter,
// digit or underscore there makes it an address (x@ada.com), not a mention.
// The core's mentionsWord (internal/app/inbox.go) draws the same edge.
const WORD_BEFORE = /[\p{L}\p{N}_]$/u;
function standsAlone(str, at) {
  return !WORD_BEFORE.test(str.slice(Math.max(0, at - 2), at));
}
