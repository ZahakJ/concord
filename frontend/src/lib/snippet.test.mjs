// snippet.test.mjs — the flattening rule, without a browser.
//
// Run: node src/lib/snippet.test.mjs
//
// These are the same cases internal/app/snippet_test.go holds the Go half to.
// The two implementations exist because the inbox cuts its previews in Go
// before they reach the page and the reply strip cuts its own in the browser;
// they must agree, because an inbox row and a reply strip quoting the SAME
// message are read one after the other.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { plainSnippet, TOKEN_LABELS } from "./snippet.js";

const b64u = (s) => Buffer.from(s, "utf8").toString("base64url");
const hex64 = "a".repeat(64);
const key75 = "A".repeat(75);

const cases = [
  // The two halves of the snippet rule live in two languages and must agree;
  // these are the same rows internal/app/snippet_test.go asserts.
  ["an event announcement reads as its title, never its payload", "[event](concord://event/v1/eyJpZCI6ImUxIiwidGl0bGUiOiJPcGVuIGJ1aWxkIG5pZ2h0In0)", "\u{1F4C5} Open build night"],
  ["a truncated event token still falls back to a label", "[event](concord://event/v1/AAAA)", "\u{1F4C5} Event"],
  ["an image token never reaches the reader", `![image](concord://attach/v1/${hex64}/${key75}/png/800x600)`, "🖼 image"],
  [
    "an image with a caption shows the caption",
    `look at this ![image](concord://attach/v1/${hex64}/${key75}/png/800x600)`,
    "🖼 look at this",
  ],
  [
    "a half-cut token is still not a URI",
    "![image](concord://attach/v2/20ed697d4012474c24a40a5de4f800133abc/AAA/png/800/600/0//)",
    "🖼 image",
  ],
  ["a file token becomes a paperclip", `[file](concord://file/v1/${hex64}/${key75}/1234/dGV4dA/bmFtZQ)`, "📎 file"],
  ["inline code loses its backticks", "`rules.apply` returning null…", "rules.apply returning null…"],
  ["a guild invite is named, never its JSON", '{"op":"offered","what":"guild","guild":"Dar al-Hikma"}', "invite to Dar al-Hikma"],
  ["a join notice in the 1:1 is named too", '{"op":"joined","what":"meeting","guild":"Office hours"}', "joined Office hours"],
  ["bold and italics lose their markers", "the **whole** trick is *the fold*", "the whole trick is the fold"],
  ["a link keeps its label and says where it goes", "see [the spec](https://example.org/spec) first", "see the spec (example.org) first"],
  ["a disguised link shows its real domain", "log in: [paypal.com](https://evil.example/login)", "log in: paypal.com (evil.example)"],
  ["a link whose words are its address is the address", "[https://example.org](https://example.org)", "https://example.org"],
  [
    "a link card is its title and domain",
    `[Never Gonna Give You Up](https://www.youtube.com/watch?v=dQw4w9WgXcQ) · youtube.com\n![image](concord://attach/v2/${hex64}/${key75}/jpeg/480x270/2//${b64u("Rick Astley")})`,
    "🔗 Never Gonna Give You Up · youtube.com",
  ],
  [
    "a card under words leaves the words",
    "look at this https://example.org/a lol\n[A page](https://example.org/a) · example.org",
    "look at this https://example.org/a lol",
  ],
  ["a quote loses its angle", "> quoted line", "quoted line"],
  [
    "a fenced block is named, not flattened",
    "here it is in eleven lines:\n```js\nexport function fold(a, b) {\n  return a + b;\n}\n```",
    "here it is in eleven lines: 📄 code block",
  ],
  ["an unterminated fence is named too", "cut mid-payload:\n```js\nexport function fo", "cut mid-payload: 📄 code block"],
  [
    "a poll is its question",
    `[poll](concord://poll/v1/${b64u(JSON.stringify({ q: "Which surface next?", opts: ["a", "b"] }))})`,
    "📊 Which surface next?",
  ],
  ["a corrupt poll is still not base64", "[poll](concord://poll/v1/zzzz)", "📊 Poll"],
  ["a game is named", "[game](concord://game/v1/AQIDBAUGBwgJ)", TOKEN_LABELS.game],
  ["a doodle is named", "[doodle](concord://doodle/v1/AQIDBAUGBwgJ)", TOKEN_LABELS.doodle],
  ["a sound is named", "[sound](concord://sfx/v1/AQIDBAUGBwgJ)", TOKEN_LABELS.sound],
  [
    "an announcement is its body",
    `[announcement](concord://announce/v1/${b64u(JSON.stringify({ body: "**Doors** at seven", from: "general" }))})`,
    "📣 Doors at seven",
  ],
  ["a send effect is not the message", "[fx](concord://fx/v1/confetti) we shipped", "we shipped"],
  ["a disappearing timer is not the message", "[eph](concord://eph/v1/1234567890) burn after reading", "burn after reading"],
  ["a forward is the words it carries", "[fwd](concord://fwd/v1/eyJuIjoiQW1pbmEiLCJ0IjoxfQ)\nsee you at noon", "see you at noon"],
  ["snake_case survives", "call read_all_rows now", "call read_all_rows now"],
  ["newlines collapse", "one\n\ntwo\nthree", "one two three"],
  ["a spoiler stays covered", "a surprise: ||we end at the old boathouse|| see you", "a surprise: [spoiler] see you"],
];

let fails = 0;
for (const [name, input, want] of cases) {
  const got = plainSnippet(input);
  if (got !== want) {
    fails++;
    console.error(`FAIL ${name}\n  in   ${JSON.stringify(input)}\n  got  ${JSON.stringify(got)}\n  want ${JSON.stringify(want)}`);
  }
}
assert.equal(fails, 0, `${fails} snippet case(s) disagree with the Go half`);

// The cap trims and marks; it never cuts in the middle of a surrogate pair,
// because slicing a JS string by code unit can.
const long = "سلام ".repeat(80);
const capped = plainSnippet(long, 60);
assert.ok(capped.length <= 61, `cap overshot: ${capped.length}`);
assert.ok(capped.endsWith("…"), "capped text should end with an ellipsis");
assert.equal(plainSnippet("short", 60), "short");
assert.equal(plainSnippet("", 60), "");
assert.equal(plainSnippet(null, 60), "");

// The rule is only worth having if the surfaces that quote a message use it.
//
// They did not. previewText (attachments.js) knows about attachments and
// nothing else, so eight places that print a message somewhere it will never
// be rendered were printing the source of everything else: the OS notification
// body, the screen-reader announcement of a new message, the pinned strip, the
// forward and publish and saved-message previews. A disappearing message read
// aloud as "concord://eph/v1/1787946333 this one is not" is how that was
// found. This is the gate that keeps them on the rule.
const QUOTES_A_MESSAGE = [
  "src/lib/notify.js",
  "src/MessageList.svelte",
  "src/modals/ModalForward.svelte",
  "src/modals/ModalSaved.svelte",
  "src/modals/ModalPublish.svelte",
];
const root = new URL("../../", import.meta.url);
let leaks = 0;
for (const rel of QUOTES_A_MESSAGE) {
  const src = readFileSync(new URL(rel, root), "utf8");
  for (const line of src.split("\n")) {
    // A comment naming it is fine; a call is not.
    if (/(^|[^.\w])previewText\s*\(/.test(line) && !/^\s*(\/\/|\*)/.test(line)) {
      leaks++;
      console.error(`FAIL ${rel} quotes a message with previewText, not plainSnippet:\n  ${line.trim()}`);
    }
  }
}
assert.equal(leaks, 0, `${leaks} surface(s) quote a message without the snippet rule`);

console.log(`snippet.test.mjs: ${cases.length + 4} checks passed, ${QUOTES_A_MESSAGE.length} quoting surfaces on the rule`);
