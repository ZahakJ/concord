// Zero-dependency test for the markdown renderer (`npm test`). The renderer's
// safety rests on one invariant — user input is HTML-escaped before any tags
// are added — so this suite feeds it hostile input and asserts the output can
// only contain our whitelisted tags with safe attributes.
import { renderMarkdown, containsMention, emojiBudget, resetScreenEmoji, escapeHtml, MAX_MARKDOWN_CHARS, MAX_EMOJI_SRC_CHARS, MAX_SCREEN_EMOJI_CHARS } from "./markdown.js";
import { embedHtml, encodeEmbed, parseEmbed } from "./richembed.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};

// Unsafe = a real tag outside our whitelist, an event handler, or a non-https/
// non-image URI inside a real tag. Escaped text (&lt;script&gt;) is safe.
const ALLOWED =
  /^<\/?(strong|em|s|u|code|pre|a|img|ul|ol|li|blockquote|span|div|button|h[3-5])(\s|>|\/)/;
function unsafe(html) {
  for (const m of html.matchAll(/<[^>]*>/g)) {
    const tag = m[0];
    if (!ALLOWED.test(tag)) return `unexpected tag ${tag}`;
    if (/on[a-z]+\s*=/i.test(tag)) return `event handler in ${tag}`;
    if (/(href|src)\s*=\s*"(?!https?:|data:image\/)/i.test(tag)) return `bad uri in ${tag}`;
    // The only style we ever emit is a validated text colour; anything else in a
    // style attribute (url(), expression, extra declarations) is an injection.
    const st = /style\s*=\s*"([^"]*)"/i.exec(tag);
    if (st && !/^color:#[0-9a-fA-F]{3,6}$/.test(st[1])) return `bad style in ${tag}`;
  }
  return null;
}

const hostile = [
  "<script>alert(1)</script>",
  "<img src=x onerror=alert(1)>",
  "[x](javascript:alert(1))",
  "![image](javascript:alert(1))",
  "![image](data:text/html;base64,PHNjcmlwdD4=)",
  "`<b>`**<i>**",
  "> <script>x</script>",
  "- <svg onload=x>",
  "**<a href=x>**",
  "```\n</code></pre><script>x</script>\n```",
  '@euclid" onmouseover="alert(1)',
  // Colour syntax must never let a payload reach the inline style.
  "{red;background:url(//evil)|x}",
  "{#fff;position:fixed|x}",
  '{red|"><img src=x onerror=alert(1)>}',
  "{expression(alert(1))|x}",
  // The underscore emphasis pass runs over already-escaped text, like the rest.
  '_<img src=x onerror=alert(1)>_',
  "_`<b>`_",
  // The fence now emits a wrapper and a button around the code. Neither may be
  // reachable from inside the fence.
  '```\n</code></pre></div><button onclick=alert(1)>x</button>\n```',
  '```js"><button onclick=alert(1)>\ncode\n```',
];
for (const h of hostile) {
  const bad = unsafe(renderMarkdown(h, ["euclid"]));
  assert(!bad, `${bad} for input: ${h}`);
}

// Feature coverage.
let out = renderMarkdown("**b** *i* `c` https://x.dev");
assert(out.includes("<strong>b</strong>"), `bold: ${out}`);
assert(out.includes("<em>i</em>"), `italic: ${out}`);
assert(out.includes("<code>c</code>"), `code: ${out}`);
assert(out.includes('<a href="https://x.dev"'), `link: ${out}`);

// Both spellings of italic, and the boundaries that keep the underscore form
// from eating things that are not emphasis.
out = renderMarkdown("_i_ and *j*");
assert(out.includes("<em>i</em>") && out.includes("<em>j</em>"), `both italics: ${out}`);
assert(renderMarkdown("__u__") === "<u>u</u>", `underline still wins: ${renderMarkdown("__u__")}`);
assert(renderMarkdown("~~x~~") === "<s>x</s>", `strike: ${renderMarkdown("~~x~~")}`);
out = renderMarkdown("call read_file_sync now");
assert(!out.includes("<em>"), `snake_case is not emphasis: ${out}`);
out = renderMarkdown("`_x_`");
assert(out === "<code>_x_</code>", `code span is literal: ${out}`);
// A URL is parked for the emphasis passes: without that, the path here becomes
// <em> tags and the link that follows is built around the wreckage.
out = renderMarkdown("see https://ex.dev/_draft_/notes ok");
assert(out.includes('href="https://ex.dev/_draft_/notes"'), `url survives emphasis: ${out}`);
assert(!out.includes("<em>"), `no emphasis inside a url: ${out}`);
out = renderMarkdown("[the _plan_](https://ex.dev/a_b)");
assert(out.includes("<em>plan</em>"), `emphasis in link text still renders: ${out}`);
assert(out.includes('href="https://ex.dev/a_b"'), `masked href untouched: ${out}`);

// Colored text: named colors map to a fixed hex; #hex passes through; a bad
// name is left as literal text.
out = renderMarkdown("{red|hot} {#00ff00|lime} {bogus|plain}");
assert(out.includes('<span style="color:#e0555b">hot</span>'), `named color: ${out}`);
assert(out.includes('<span style="color:#00ff00">lime</span>'), `hex color: ${out}`);
assert(out.includes("{bogus|plain}"), `unknown color name stays literal: ${out}`);
assert(renderMarkdown("{red|**bold**}").includes("<strong>bold</strong>"), "nested md inside color");

out = renderMarkdown("```go\nx < y\n```");
// Code fences carry a language label (data-lang) when one is given.
assert(out.includes('<pre data-lang="go"><code>x &lt; y</code></pre>'), `fence: ${out}`);

out = renderMarkdown("- a\n- b\n1. c");
assert(out.includes("<ul><li>a</li><li>b</li></ul><ol><li>c</li></ol>"), `lists: ${out}`);

assert(renderMarkdown("> quoted").includes("<blockquote>quoted</blockquote>"), "quote");
// Forwarded messages render as an attribution blockquote followed by the body.
let fwd = renderMarkdown("> ↪ Forwarded from axioms #general\nthe *point* stands");
// The ↪ arrow is an emoji, so it renders as a Twemoji image (uniform sizing).
assert(
  fwd.includes('<blockquote><img class="emoji" draggable="false" src="/twemoji/21aa.svg" alt="\u21aa" /> Forwarded from axioms #general</blockquote>'),
  `forward attribution: ${fwd}`,
);
assert(fwd.includes("<em>point</em>"), `forward body renders markdown: ${fwd}`);
let mentionOut = renderMarkdown("hey @euclid look", ["euclid"]);
assert(mentionOut.includes('class="mention"'), "mention render (string form)");
assert(mentionOut.includes('data-mention="euclid"'), "mention carries data-mention");
assert(mentionOut.includes(">@euclid</span>"), "mention keeps @name text");
assert(
  renderMarkdown("yo @me", [{ name: "me", self: true }]).includes("mention-self"),
  "self mention gets self class",
);
assert(renderMarkdown("code `*not bold*` end").includes("<code>*not bold*</code>"), "code shields md");
assert(
  renderMarkdown("unclosed ```\nfence body").includes("<pre><code>fence body</code></pre>"),
  "unclosed fence runs to end",
);

// Custom emoji: :name: in the map renders as an <img>; unknown names stay text.
const cmap = { partyblob: "data:image/png;base64,AAAA" };
out = renderMarkdown("hi :partyblob: and :unknown:", [], cmap);
assert(out.includes('<img class="cemoji" src="data:image/png;base64,AAAA"'), `custom emoji img: ${out}`);
assert(out.includes(":unknown:"), "unknown emoji left as literal text");
// A custom-emoji image src can't be a vector for injection (name charset only).
assert(!/<img[^>]*src="(?!data:image\/)/.test(out), "no non-image emoji src");
// Defense in depth: even a malformed emoji URL that reaches the renderer must be
// escaped so it can't break out of the src attribute and inject an event handler.
const evil = { evilblob: 'data:image/png;base64,A" onerror="alert(1)' };
out = renderMarkdown("boom :evilblob:", [], evil);
assert(!out.includes('onerror="alert(1)"'), `emoji src must be escaped: ${out}`);
assert(out === "boom :evilblob:", `an image that is not a base64 picture is not drawn: ${out}`);
// The tag is written before the link passes: a web address for an image had a
// link written into its src, and the address's own text read as attributes.
out = renderMarkdown("hi :web:", [], { web: "https://x.example/onerror=alert(1)//" });
assert(!out.includes("<img") && !out.includes("<a "), `an emoji image is never a web address: ${out}`);

assert(containsMention("yo @euclid", ["euclid"]), "containsMention positive");
assert(!containsMention("yo @euclidian", ["euclid"]), "containsMention word boundary");

// ---- @mentions, @roles and #channels ----

// A shorter name must not match INSIDE the span a longer one just produced.
// Before mentions were stashed, "@Ann Lee" came back with a nested "@Ann"
// mention whose click target was the wrong person.
out = renderMarkdown("hi @Ann Lee and @Ann", [{ name: "Ann Lee" }, { name: "Ann" }]);
assert(
  out === 'hi <span class="mention" data-mention="Ann Lee">@Ann Lee</span> and <span class="mention" data-mention="Ann">@Ann</span>',
  `longest name wins and never nests: ${out}`,
);
// The same guarantee for a URL that happens to contain an @name.
out = renderMarkdown("see https://x.com/@Ann", [{ name: "Ann" }]);
assert(!out.includes("mention"), `a mention must not be made inside an href: ${out}`);

const refs = {
  roles: [{ name: "movie-night", color: "#ff8800", self: true }, { name: "plain" }],
  channels: [{ id: "ch_1", name: "general" }],
};
out = renderMarkdown("@movie-night in #general", [], null, refs);
assert(out.includes('data-role="movie-night"'), `role mention rendered: ${out}`);
assert(out.includes('style="color:#ff8800"'), "a role's colour tints its pill");
assert(out.includes("mention-self"), "a role you hold is marked self");
// The channel id, not its name — so a rename doesn't break the link.
assert(out.includes('data-channel="ch_1"'), `channel ref carries the id: ${out}`);
assert(out.includes(">#general<"), "channel ref shows the name");

// A person beats a role of the same name: a ping aimed at one person must
// never quietly widen into a broadcast.
out = renderMarkdown("@dave", [{ name: "dave" }], null, { roles: [{ name: "dave" }] });
assert(out.includes('data-mention="dave"') && !out.includes("data-role"), `people win ties: ${out}`);

// A role colour is the one user-supplied string near a style attribute, so it
// goes through the same strict hex gate the rest of the file relies on.
out = renderMarkdown("@bad", [], null, { roles: [{ name: "bad", color: 'red;background:url(x)"' }] });
assert(!out.includes("style="), `a non-hex role colour is dropped, not emitted: ${out}`);

// A role name with regex metacharacters must be matched literally, not compiled.
out = renderMarkdown("@a.b", [], null, { roles: [{ name: "a.b" }] });
assert(out.includes('data-role="a.b"'), `role names are regex-escaped: ${out}`);
assert(!renderMarkdown("@axb", [], null, { roles: [{ name: "a.b" }] }).includes("data-role"), "the dot is literal");

// Unknown names stay plain text — nothing invents a reference.
out = renderMarkdown("@nobody #nowhere", [], null, refs);
assert(!out.includes("mention"), `unknown @ and # stay text: ${out}`);

// A markdown header must not be eaten by the #channel pass.
out = renderMarkdown("# general", [], null, refs);
assert(out.includes("md-h") && !out.includes("mention-channel"), `headers still render: ${out}`);

// Skin-tone helpers (picker): modifier appended, VS16 dropped on toned forms,
// and the reverse name lookup survives both directions.
const { applyTone, emojiName, TONABLE, EMOJI } = await import("./emoji.js");
assert(applyTone("👍", "\u{1F3FE}") === "👍🏾", "applyTone appends modifier");
assert(applyTone("✌️", "\u{1F3FB}") === "✌🏻", "applyTone drops VS16 on toned form");
assert(applyTone("✌️", "") === "✌️", "empty tone is a no-op");
assert(emojiName("👍🏾") === "thumbsup", "emojiName strips tone");
assert(emojiName("✌🏻") === "v", "emojiName restores VS16 base");
assert(emojiName(EMOJI.fire) === "fire", "emojiName direct hit");
assert([...TONABLE].every((n) => EMOJI[n]), "every TONABLE name exists in EMOJI");


// ---- links that end where they should --------------------------------------
// <https://x.org> is the standard way to write a bare link; the brackets are
// punctuation and must not end up inside the href.
out = renderMarkdown("and <https://example.org>");
assert(out.includes('href="https://example.org"') && !out.includes("&gt;\""), `autolink brackets dropped: ${out}`);
assert(!/&lt;<a/.test(out) && !/<\/a>&gt;/.test(out), `autolink brackets not shown: ${out}`);
out = renderMarkdown("src=https://x.com></iframe>");
assert(out.includes('href="https://x.com"'), `a link stops at an escaped >: ${out}`);
assert(!unsafe(out), `still inert: ${out}`);
out = renderMarkdown('see https://x.org/a"onmouseover="alert(1)');
assert(out.includes('href="https://x.org/a"') && !unsafe(out), `a link stops at a quote: ${out}`);
// The sentence's punctuation is not part of the address.
out = renderMarkdown("go to https://example.org/path.");
assert(out.includes('href="https://example.org/path"') && out.endsWith("</a>."), `trailing period left out: ${out}`);
out = renderMarkdown("(see https://en.wikipedia.org/wiki/Foo_(bar)) ok");
assert(out.includes('href="https://en.wikipedia.org/wiki/Foo_(bar)"'), `balanced brackets kept: ${out}`);
out = renderMarkdown("(https://x.org)");
assert(out.includes('href="https://x.org"') && out.endsWith("</a>)"), `an enclosing bracket is not part of it: ${out}`);
// Bare www. addresses link, with https.
out = renderMarkdown("Visit www.example.org.");
assert(out.includes('href="https://www.example.org"') && out.includes(">www.example.org</a>."), `www. links: ${out}`);
assert(!renderMarkdown("wwwx.org and www.a").includes("<a "), "not every www is a link");
assert(!unsafe(renderMarkdown('www.x.org/"><img src=x onerror=alert(1)>')), "www links stay inert");
assert(!unsafe(renderMarkdown("www.javascript:alert(1)")), "no scheme smuggled into a www link");

// ---- backslash escapes -----------------------------------------------------
out = renderMarkdown("\\*escaped\\*");
assert(out === "*escaped*", `\\* is a literal asterisk: ${out}`);
out = renderMarkdown("\\_\\_init\\_\\_ and __init__");
assert(out.startsWith("__init__ and <u>init</u>"), `escaped underscores stay: ${out}`);
assert(renderMarkdown("\\# not a header") === "# not a header", "an escaped # is not a header");
assert(renderMarkdown("a \\\\ b") === "a \\ b", "a doubled backslash is one backslash");
assert(renderMarkdown("C:\\Users\\me") === "C:\\Users\\me", "a backslash before a letter is just a backslash");
out = renderMarkdown("`\\*code\\*`");
assert(out === "<code>\\*code\\*</code>", `no escapes inside code: ${out}`);
assert(!unsafe(renderMarkdown("\\<script>alert(1)\\</script>")), "an escaped < stays escaped");
out = renderMarkdown("\\<b\\>");
assert(out === "&lt;b&gt;", `escaped angle brackets: ${out}`);
out = renderMarkdown("\\@everyone \\#general", ["everyone"], null, { channels: [{ name: "general", id: "c1" }] });
assert(!out.includes("mention"), `escaped @ and # are text: ${out}`);

// ---- the shrug -------------------------------------------------------------
out = renderMarkdown("hi ¯\\_(ツ)_/¯");
assert(out === "hi ¯\\_(ツ)_/¯", `the shrug keeps its arms: ${out}`);
out = renderMarkdown("¯\\_(ツ)_/¯ and _this_");
assert(out === "¯\\_(ツ)_/¯ and <em>this</em>", `and emphasis still works beside it: ${out}`);

// ---- emphasis inside emphasis ----------------------------------------------
out = renderMarkdown("**bold *nested italic* bold**");
assert(out === "<strong>bold <em>nested italic</em> bold</strong>", `italic inside bold: ${out}`);
out = renderMarkdown("***bold italic***");
assert(out === "<strong><em>bold italic</em></strong>", `triple stars: ${out}`);
out = renderMarkdown("**a** and **b**");
assert(out === "<strong>a</strong> and <strong>b</strong>", `two bold runs stay apart: ${out}`);
out = renderMarkdown("unclosed **bold mixed ~~strike* end");
assert(!/<strong>|<s>/.test(out) && !unsafe(out), `unbalanced markers stay literal: ${out}`);
assert(!unsafe(renderMarkdown("**<img src=x onerror=alert(1)> *x* **")), "nested emphasis stays inert");

// ---- nested lists ----------------------------------------------------------
out = renderMarkdown("- bullet a\n- bullet b\n  - nested c\n- d");
assert(
  out === "<ul><li>bullet a</li><li>bullet b<ul><li>nested c</li></ul></li><li>d</li></ul>",
  `an indented item nests: ${out}`,
);
out = renderMarkdown("1. one\n2. two\n   - sub\n3. three");
assert(out === "<ol><li>one</li><li>two<ul><li>sub</li></ul></li><li>three</li></ol>", `bullets under a number: ${out}`);
out = renderMarkdown("- a\n    - deep\n  - mid\n- top");
assert(out === "<ul><li>a<ul><li>deep</li><li>mid</li></ul></li><li>top</li></ul>", `loose indents: ${out}`);
assert(renderMarkdown("  - a\n- b") === "<ul><li>a</li><li>b</li></ul>", "an indented first item is still one list");
assert(renderMarkdown("- a\n1. b") === "<ul><li>a</li></ul><ol><li>b</li></ol>", "a different kind starts a new list");
assert(renderMarkdown("- a\ntext") === "<ul><li>a</li></ul>text", "text after a list closes it");
assert(!unsafe(renderMarkdown("- a\n  - <svg onload=x>\n    - <script>")), "nested items are escaped");


// ---- message links ---------------------------------------------------------
out = renderMarkdown("see concord://msg/abcd1234/ef567890 ok", [], null, { channels: [{ id: "abcd1234", name: "gen<eral" }] });
assert(out.includes('class="msg-link"') && out.includes('data-jump-channel="abcd1234"') && out.includes('data-jump-msg="ef567890"'), `a message link becomes a jump chip: ${out}`);
assert(out.includes("message in #gen&lt;eral"), `the chip names the channel, escaped: ${out}`);
assert(renderMarkdown("concord://msg/aaaa1111/bbbb2222").includes("linked message"), "an unknown channel still gets a chip");
assert(!renderMarkdown('concord://msg/x"><img src=x onerror=1>/y').includes("msg-link"), "nothing outside the id alphabet becomes a chip");
assert(!unsafe(renderMarkdown('concord://msg/abcd1234/ef567890"onclick="alert(1)')), "a chip stays inert");

// ---- masked links say where they go -----------------------------------------
// Hand-typed "[paypal.com](https://evil.example)" used to render as a link whose
// whole face was "paypal.com". Words that name another site are not a link's
// face; any other words get the real registrable domain beside them.
out = renderMarkdown("[paypal.com](https://evil.example/login)");
assert(!/<a [^>]*>paypal\.com<\/a>/.test(out), `a phish's words are not the link: ${out}`);
assert(out.startsWith("paypal.com ") && out.includes('<a href="https://evil.example/login"') && out.includes(">https://evil.example/login</a>"), `the real address is the link: ${out}`);
out = renderMarkdown("[Docs](https://youtube.com.evil.example/x)");
assert(out.includes(">Docs</a>") && out.includes('<span class="link-dom" dir="ltr">evil.example</span>'), `the domain chip is the real one: ${out}`);
out = renderMarkdown("[youtube.com](https://www.youtube.com/watch?v=x)");
assert(out.includes(">youtube.com</a>") && out.includes(">youtube.com</span>"), `same-site words keep their link: ${out}`);
out = renderMarkdown("[https://example.org](https://example.org)");
assert(!out.includes("link-dom"), `a link that is its own address needs no chip: ${out}`);
out = renderMarkdown("[\\*paypal.com\\*](https://evil.example)");
assert(!/<a [^>]*>[^<]*paypal/.test(out), `escapes do not smuggle a phish past the rule: ${out}`);
out = renderMarkdown("[**paypal.com**](https://evil.example)");
assert(!/<a [^>]*><strong>paypal/.test(out), `emphasis does not smuggle a phish past the rule: ${out}`);
assert(!unsafe(renderMarkdown('[x"><img src=x onerror=1>](https://evil.example)')), "the chip path stays inert");
assert(!/<a [^>]*"\s+on/.test(renderMarkdown('[a](https://e.example/"onmouseover="alert(1))')), "a quote in the URL cannot open an attribute");

// Invisible and look-alike characters do not get another site's name past the
// rule (link-cards review LC-03).
for (const t of ["paypal.com\u200b", "pay\u00adpal.com", "paypal\u2060.com", "paypal\u3002com", "ｐａｙｐａｌ．ｃｏｍ", "www\u200b.paypal.com"]) {
  out = renderMarkdown(`[${t}](https://evil.example/login)`);
  assert(!/<a [^>]*>[^<]*pay/.test(out) && out.includes(">https://evil.example/login</a>"), `${JSON.stringify(t)} is not the link's face: ${out}`);
}

// A card's own link inside the words above it is printed short, as its domain
// (review LC-13); other links are untouched.
const YTU = "https://www.youtube.com/watch?v=dQw4w9WgXcQ";
out = renderMarkdown(`this one ${YTU} honestly, and https://example.org`, [], null, null, { cardUrl: YTU });
assert(out.includes(`<a href="${YTU}" class="link-short" dir="ltr" target="_blank" rel="noopener noreferrer">youtube.com</a> honestly`), `card link short: ${out}`);
assert(out.includes(">https://example.org</a>"), `other links stay whole: ${out}`);
assert(renderMarkdown(`this one ${YTU} honestly`).includes(`>${YTU}</a>`), "without a card the URL is whole");

// The marks renderInline sets aside its own work with are not taken from the
// text: a few hundred of them grew one message to more than a browser holds.
{
  const code = "\x000\x00".repeat(40);
  const link = "\x010\x01".repeat(40);
  out = renderMarkdown(`\`${"&".repeat(140)}\` [${code}](https://a.example) ${link}`);
  assert(out.length < 5000, `marks in the text are not filled in: ${out.length} characters`);
}
for (const n of [0, 1, 2, 3]) {
  const mark = String.fromCharCode(n);
  out = renderMarkdown(`a ${mark}0${mark} b`);
  assert(out === "a 0 b", `a mark with nothing behind it: ${JSON.stringify(out)}`);
}
assert(renderMarkdown("a\tb").includes("a\tb"), "a tab stays");

// Quotes within quotes stop somewhere, on one line or on many.
for (const deep of [">>>".repeat(6000) + "a", ">>> a\n".repeat(3000)]) {
  out = renderMarkdown(deep);
  let open = 0;
  let deepest = 0;
  for (const t of out.match(/<\/?blockquote>/g)) deepest = Math.max(deepest, (open += t[1] === "/" ? -1 : 1));
  assert(deepest <= 9, `quotes to the end nest a few deep at most: ${deepest}`);
}
assert(renderMarkdown(">>> a\n>>> b").match(/<blockquote>/g).length === 2, "a quote within a quote still shows");

// What one message may cost its reader. The core takes a body of up to a
// megabyte, so each of these is a message anyone in the chat can send.
{
  // Past the limit a body is shown as typed.
  out = renderMarkdown("☺".repeat(MAX_MARKDOWN_CHARS + 1));
  assert(!out.includes("<img") && out.length === MAX_MARKDOWN_CHARS + 1, `a body past the limit is not drawn: ${out.length}`);
  out = renderMarkdown("<b>**x**</b>\n".repeat(MAX_MARKDOWN_CHARS / 10));
  assert(!out.includes("<") && out.startsWith("&lt;b&gt;**x**"), "and is escaped all the same");
  assert(renderMarkdown("```".repeat(MAX_MARKDOWN_CHARS)).indexOf("<") < 0, "fences past the limit open no blocks");
  // At the limit it is drawn in full.
  out = renderMarkdown("**b** ".repeat(MAX_MARKDOWN_CHARS / 6));
  assert(out.match(/<strong>/g).length === Math.floor(MAX_MARKDOWN_CHARS / 6), "a body at the limit is drawn");
  // A picture carried in the body is not what the limit counts.
  out = renderMarkdown(`![image](data:image/png;base64,${"A".repeat(3 * MAX_MARKDOWN_CHARS)}) **b**`);
  assert(out.includes('<img class="attachment"') && out.includes("<strong>b</strong>"), "an inline picture does not use the limit up");

  // Under the limit, every line of it is read in time that grows with its
  // length and not with the square of it. Each of these took one to fourteen
  // seconds at this size; the bound is far above what they take now.
  const crowd = Array.from({ length: 1000 }, (_, i) => ({ name: `member_${i}_name` }));
  const n = MAX_MARKDOWN_CHARS - 100;
  for (const [what, body, names] of [
    ["closing brackets after an address", `https://a.example/${")".repeat(n)}`],
    ["closing brackets after a www address", `www.a.example/${")".repeat(n)}`],
    ["an address of ten thousand labels", `[x](https://${"a.".repeat(n / 2)}com/)`],
    ["a link text of ten thousand labels", `[https://${"a.".repeat(n / 2)}com](https://b.example)`],
    ["empty lines in a guild of a thousand", "\n".repeat(n), crowd],
    ["a lone @ on every line in a guild of a thousand", "@\n".repeat(n / 2), crowd],
  ]) {
    const t0 = performance.now();
    renderMarkdown(body, names || []);
    const ms = performance.now() - t0;
    assert(ms < 600, `${what}: ${ms.toFixed(0)}ms`);
  }
  // The same passes still give the same answers.
  out = renderMarkdown("see (https://en.wikipedia.org/wiki/Foo_(bar)), and https://a.example/x)). ok");
  assert(out.includes('href="https://en.wikipedia.org/wiki/Foo_(bar)"'), `a bracket the address opened stays: ${out}`);
  assert(out.includes('href="https://a.example/x"') && out.includes("</a>)). ok"), `brackets it did not open go: ${out}`);
  // An address in single quotes: the quote is the sentence's, whole, and no ";" is left behind.
  out = renderMarkdown("see 'https://example.org/a' ok, and 'https://b.example'.");
  assert(out === 'see &#39;<a href="https://example.org/a" target="_blank" rel="noopener noreferrer">https://example.org/a</a>&#39; ok, and &#39;<a href="https://b.example" target="_blank" rel="noopener noreferrer">https://b.example</a>&#39;.', `an address in single quotes: ${out}`);
  out = renderMarkdown("https://a.example/?x=1&y=2& then https://en.wikipedia.org/wiki/Bailey's; (www.a.example/it's')");
  assert(out.includes('href="https://a.example/?x=1&amp;y=2&amp;"') && out.includes("</a> then "), `an address ending in "&" keeps it: ${out}`);
  assert(out.includes('href="https://en.wikipedia.org/wiki/Bailey&#39;s"') && out.includes("Bailey&#39;s</a>; ("), `an apostrophe inside an address stays: ${out}`);
  assert(out.includes('href="https://www.a.example/it&#39;s"') && out.endsWith("</a>&#39;)"), `and a www address the same: ${out}`);
  out = renderMarkdown("[[[a [wiki](https://en.wikipedia.org/wiki/Foo_\\(bar\\)) [b](https://a.example ] [c](https://c.example/)");
  assert(out.includes('<a href="https://en.wikipedia.org/wiki/Foo_(bar)"') && out.includes(">[[a [wiki</a>"), `the text opens at the first bracket: ${out}`);
  assert(out.includes('<a href="https://c.example/" target="_blank" rel="noopener noreferrer">c</a>'), `a link after one that never closed: ${out}`);
  assert(renderMarkdown("[a]\n(https://a.example)").indexOf("<a href") > 3, "a link does not cross a line");
}

// An href holds the address that was typed and nothing this file wrote.
out = renderMarkdown("[x](https://a.example/`c`) [y](https://a.example/concord://msg/aaaa/bbbb) [z](https://a.example/\"*b*\")");
assert(!/href="[^"]*[<\x00-\x08]/.test(out), `no tag and no mark inside an href: ${out}`);
// A message link is not link text, and leaves no mark behind in it.
out = renderMarkdown("[see concord://msg/aaaa/bbbb](https://a.example)");
assert(!/[\x00-\x08]/.test(out) && out.includes('class="msg-link"'), `a held span inside link text: ${JSON.stringify(out)}`);
// A site named in a code span is named all the same.
for (const face of ["`paypal.com`", "paypal.`com`", "`paypal`.com"]) {
  out = renderMarkdown(`[${face}](https://evil.example/login)`);
  assert(/^[^<]*(<code>[^<]*<\/code>[^<]*)+ <a href="https:\/\/evil\.example\/login"[^>]*>https:\/\/evil\.example\/login<\/a>$/.test(out), `a code span is not a way round the address check: ${out}`);
}

// A "#" this file wrote is not a channel's.
out = renderMarkdown("don't {#abc|hi} #39 #abc", [], null, { channels: [{ id: "c1", name: "39" }, { id: "c2", name: "abc" }] });
assert(out.startsWith('don&#39;t <span style="color:#abc">hi</span> '), `an apostrophe and a colour stay whole: ${out}`);
assert(out.includes('data-channel="c1">#39</span>') && out.includes('data-channel="c2">#abc</span>'), `the channels themselves still link: ${out}`);
// A name that is empty once escaped stands nowhere.
out = renderMarkdown("mail me @ noon, issue # 5", [{ name: "\x01" }], null, { roles: [{ name: "\x02" }], channels: [{ id: "c1", name: "\x03" }] });
assert(out === "mail me @ noon, issue # 5", `a name of control characters: ${out}`);
// A mention glued behind another is not one, the way it is not one to
// containsMention: what is drawn as a mention is what pinged.
for (const body of ["@Ann Lee@Ann", "@Ann@Ann Lee", "@Ann Lee@Ann Lee"]) {
  out = renderMarkdown(body, ["Ann", "Ann Lee"]);
  assert(out.match(/class="mention"/g).length === 1 && out.startsWith('<span class="mention"'), `${body}: ${out}`);
}
assert(containsMention("@Bob@Ann", ["Bob"]) && !containsMention("@Bob@Ann", ["Ann"]), "containsMention draws the same edge");
out = renderMarkdown("@Bob@Ann and @Ann@Bob", ["Ann", "Bob"]);
assert(out === '<span class="mention" data-mention="Bob">@Bob</span>@Ann and <span class="mention" data-mention="Ann">@Ann</span>@Bob', `whichever name is the longer: ${out}`);
out = renderMarkdown("@Ann Lee, @Ann and @Annabel", ["Ann", "Ann Lee"]);
assert(out.includes('data-mention="Ann Lee">@Ann Lee</span>, <span class="mention" data-mention="Ann">@Ann</span> and @Annabel'), `the longest name first, a longer word not at all: ${out}`);

// Custom emoji pictures: the image is written out whole at every use, so what
// one message may spend on them is bounded, however many calls draw it.
{
  const pic = (n) => "data:image/gif;base64," + "A".repeat(n - 22);
  const drawn = (html) => html.split('<img class="cemoji"').length - 1;
  resetScreenEmoji();
  const big = { ab: pic(256 << 10) }; // the largest the core stores (internal/app/emoji.go maxEmojiBytes)
  const FIT = MAX_EMOJI_SRC_CHARS / (256 << 10); // how many of those one message may draw
  // One call: the picture is drawn while the budget lasts and the name is shown as typed after.
  out = renderMarkdown(":ab:".repeat(5000), [], big);
  assert(drawn(out) === FIT && out.endsWith(":ab:") && out.length < MAX_EMOJI_SRC_CHARS + MAX_MARKDOWN_CHARS + 1000, `a message of one large emoji: ${drawn(out)} drawn, ${out.length} characters`);
  // The pictures the app makes itself (ModalEmoji: 64x64 png, a few KB) are far inside it.
  const small = { ab: pic(8000) };
  out = renderMarkdown(Array(27).fill(":ab:").join(" "), [], small);
  assert(drawn(out) === 27, `an emoji-only message of 27 small emoji is drawn whole: ${drawn(out)}`);
  // A smaller picture is still drawn after a larger one no longer fits.
  out = renderMarkdown(":ab: ".repeat(FIT - 1) + ":big: :sm:", [], { ab: pic(256 << 10), big: pic((256 << 10) + 1), sm: pic(1000) });
  assert(drawn(out) === FIT && out.includes(":big:") && out.includes('alt=":sm:"'), "what does not fit is skipped, what fits after it is drawn");
  // A budget handed in is shared by every call it is handed to, and a call given none has its own.
  const budget = emojiBudget();
  out = renderMarkdown(":ab:".repeat(FIT), [], big, null, { emojiBudget: budget });
  assert(drawn(out) === FIT && budget.left === 0, `the largest use the budget up: ${budget.left} left`);
  out = renderMarkdown("hi :ab:", [], big, null, { emojiBudget: budget });
  assert(out === "hi :ab:", `a spent budget draws nothing more: ${out.slice(0, 80)}`);
  assert(drawn(renderMarkdown("hi :ab:", [], big)) === 1, "a call given no budget has a whole one");
  assert(emojiBudget(1e12).left === MAX_EMOJI_SRC_CHARS && emojiBudget(-5).left === -5 && emojiBudget("x").left === MAX_EMOJI_SRC_CHARS, "a budget is never more than the limit");
  assert(drawn(renderMarkdown(":ab:", [], big, null, { emojiBudget: { left: "lots" } })) === 1, "a budget that is not one is not used");
  // An image that fails the shape check is charged for all the same: it was read whole at every use.
  const bad = { ab: pic((256 << 10) - 1) + "!" };
  const t0 = performance.now();
  out = renderMarkdown(":ab:".repeat(5000), [], bad);
  const ms = performance.now() - t0;
  assert(out === ":ab:".repeat(5000) && ms < 300, `an image that is not one, used 5000 times: ${ms.toFixed(0)}ms`);

  // A card (EmbedView) is eighteen calls. All of them, and the body above them, draw on one budget.
  const e8 = ":ab:".repeat(8);
  const token = encodeEmbed({ title: e8, desc: e8, fields: Array.from({ length: 8 }, () => ({ name: e8, value: e8 })) });
  const card = parseEmbed(`${e8} ${token}`);
  assert(card && card.fields.length === 8, "the card parses");
  const total = (h) => h.title.length + h.desc.length + h.fields.reduce((n, f) => n + f.name.length + f.value.length, 0);
  let h = embedHtml(card, [], big);
  assert(drawn(h.title) === FIT && drawn(h.desc) === 0 && total(h) < MAX_EMOJI_SRC_CHARS + 2000, `a card spends one budget, not one for each part: ${total(h)} characters`);
  const row = emojiBudget();
  const body = renderMarkdown(e8, [], big, null, { emojiBudget: row });
  h = embedHtml(card, [], big, null, row.left);
  assert(drawn(body) === FIT && total(h) < 2000 && h.fields[7].value === e8, `the card has what the body left: ${body.length + total(h)} characters for the row`);
  // Inside the budget a card reads as it always did: each part what renderMarkdown makes of it.
  const refs = { roles: [{ name: "mods", color: "#e0555b" }], channels: [{ id: "c1", name: "general" }] };
  const plain = { title: "**Release** :ab:", desc: "see #general, @mods and @Ann\n- one\n- two", fields: [{ name: "when", value: "*9pm* :ab:" }, { name: "", value: "x" }, { name: "only a name", value: "" }] };
  h = embedHtml(plain, ["Ann"], small, refs);
  assert(h.title === renderMarkdown(plain.title, ["Ann"], small, refs) && h.desc === renderMarkdown(plain.desc, ["Ann"], small, refs), "a card's title and description are drawn as before");
  assert(h.fields.length === 3 && h.fields.every((f, i) => f.name === (plain.fields[i].name ? renderMarkdown(plain.fields[i].name, ["Ann"], small, refs) : "") && f.value === (plain.fields[i].value ? renderMarkdown(plain.fields[i].value, ["Ann"], small, refs) : "")), "and each field, an empty part as nothing, in its own place");
  h = embedHtml({ title: "t" }, [], null);
  assert(h.title === "t" && h.desc === "" && h.fields.length === 0, "a card of a title alone");

  // An inline picture is not free: each counts a hundred characters toward the limit.
  const img = "![image](data:image/png;base64,AAAA)";
  out = renderMarkdown(img.repeat(200) + "x".repeat(MAX_MARKDOWN_CHARS - 200 * 100));
  assert(out.split('<img class="attachment"').length - 1 === 200, "two hundred pictures and the text beside them are drawn");
  out = renderMarkdown(img.repeat(MAX_MARKDOWN_CHARS / 100 + 1) + "x".repeat(MAX_MARKDOWN_CHARS));
  assert(!out.includes("<img"), "a body of more pictures than the limit holds is shown as typed");
}

// Text that is not a string (an announcement token's note may be anything) is
// drawn as the string it makes, not thrown on.
assert(renderMarkdown(5) === "5" && renderMarkdown(null) === "" && renderMarkdown(undefined) === "", "a number or nothing for a body");
assert(renderMarkdown({ a: 1 }) === "[object Object]" && renderMarkdown(["**a**"]) === "<strong>a</strong>", "an object or a list for a body");

// A screen of rows that each spend their whole emoji budget is bounded too:
// what one burst of drawing may write as custom emoji images, all rows
// together. Past it :name: is shown as typed.
{
  resetScreenEmoji();
  const pic = "data:image/gif;base64," + "A".repeat((256 << 10) - 22);
  let total = 0;
  for (let row = 0; row < 40; row++) total += renderMarkdown(":ab: :ab: :ab:", [], { ab: pic }).length;
  assert(total < MAX_SCREEN_EMOJI_CHARS + 40 * 200, `forty rows of the largest emoji: ${total} characters`);
  resetScreenEmoji();
  assert(renderMarkdown(":ab:", [], { ab: pic }).includes("<img"), "a fresh burst draws again");
}

// The hard bounds: whatever the rules make of a body, past the HTML ceiling or
// the time budget, or on a throw, it is shown as typed and nothing is lost.
{
  const plain = "**a** <b> \x00 & done";
  // A table whose names throw stands for any bug in a pass: the body is still shown.
  const bad = [{ get name() { throw new Error("boom"); } }];
  out = renderMarkdown(plain, bad);
  assert(out === escapeHtml(plain), `a throw in a pass falls back to the plain body: ${out}`);
}

// A name matched inside one of this file's tags wrote a span into an
// attribute: every tag is held before the mention passes.
out = renderMarkdown("{#abc|hi} ||@color|| :ab:", ["color"], { ab: "data:image/png;base64,AAAA" }, { channels: [{ id: "c2", name: "abc" }], roles: [{ name: "ab" }] });
assert(!/<[^>]*<span/.test(out) && out.includes('<span style="color:#abc">hi</span>'), `no span inside a tag: ${out}`);

// A sticker named like a web address arrives with its colons and dots escaped
// (chronimport.StickerLine): it reads as the name and is not a link.
for (const [src, text] of [
  ["[sticker: https\\://evil\\.example/x]", "[sticker: https://evil.example/x]"],
  ["[sticker: www\\.evil\\.example]", "[sticker: www.evil.example]"],
]) {
  const html = renderMarkdown(src);
  assert(!html.includes("<a") && html === text, `sticker name as text: ${html}`);
}

if (failures) {
  console.error(`${failures} failure(s)`);
  process.exit(1);
}
console.log("markdown: all tests pass");
