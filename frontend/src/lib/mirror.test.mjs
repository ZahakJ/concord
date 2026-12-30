// mirror.test.mjs: how a row mirrored from Discord is drawn (mirror.js).
import assert from "node:assert/strict";
import {
  isMirrored,
  isUnattributed,
  broughtOver,
  offersReactions,
  authorName,
  authorKey,
  originalTime,
  personaCard,
  UNATTRIBUTED_LABEL,
} from "./mirror.js";
import { continuesGroup } from "./grouping.js";

const BRIDGE = "BRDG 0000";
const nameFor = (fpr, n) => n || fpr;
const t = Date.parse("2026-12-13T10:00:00.000Z");
const mirrored = (pid, name, s = 0, extra = {}) => ({
  id: `${pid}-${s}`,
  sender: BRIDGE,
  senderName: "Concord Bridge",
  kind: "",
  sent: new Date(t + s * 1000).toISOString(),
  mirror: { net: "discord", name, pid, t: t + s * 1000, space: "Benzene", ...extra },
});
const malik = mirrored("aa", "Malikovnikov's Rule");

// TestMirroredRowAlwaysMarked: the mark is the row's, not a preference's.
assert.equal(isMirrored(malik), true);
assert.equal(broughtOver(malik), "mirror");
for (const prefs of [{}, { density: "compact" }, { hideBadges: true }]) {
  assert.equal(broughtOver({ ...malik, prefs }), "mirror", "no setting removes the mark");
}
assert.equal(broughtOver(mirrored("bb", "Sara", 0, { bot: true })), "mirror", "an old bot's row is marked too");

// Drawn under the Discord author's name, at the time it was written there.
assert.equal(authorName(malik, nameFor), "Malikovnikov's Rule");
assert.equal(originalTime(malik).getTime(), t);

// A forged origin never reaches the page: the core sends no mirror, and the
// row is the sender's own, unmarked.
const forged = { id: "f", sender: "MEMB 1111", senderName: "Mallory", kind: "", sent: malik.sent };
assert.equal(isMirrored(forged), false);
assert.equal(broughtOver(forged), "", "a member's row carries no mark");
assert.equal(authorName(forged, nameFor), "Mallory");

// An origin from the bridge that failed a check: the bridge's own name, marked.
const bad = { id: "u", sender: BRIDGE, senderName: "Concord Bridge", kind: "", sent: malik.sent, mirror: { unattributed: true, net: "discord" } };
assert.equal(isMirrored(bad), false);
assert.equal(isUnattributed(bad), true);
assert.equal(broughtOver(bad), "", "the bridge's own row is not brought over");
assert.ok(UNATTRIBUTED_LABEL);
assert.equal(authorName(bad, nameFor), "Concord Bridge");
// A view with no name is not drawn as anybody.
assert.equal(isMirrored({ ...malik, mirror: { net: "discord", name: "" } }), false);

// Grouping follows the persona, not the bridge that sent every one of them.
assert.equal(continuesGroup(malik, mirrored("aa", "Malikovnikov's Rule", 30)), true, "one persona groups");
assert.equal(continuesGroup(malik, mirrored("bb", "Sara", 30)), false, "another persona breaks");
const bridgeOwn = { id: "b", sender: BRIDGE, senderName: "Concord Bridge", kind: "", sent: new Date(t + 30000).toISOString() };
assert.equal(continuesGroup(malik, bridgeOwn), false, "the bridge's own row never tucks under a persona");
assert.equal(continuesGroup(bridgeOwn, mirrored("aa", "Malikovnikov's Rule", 40)), false);
assert.notEqual(authorKey(malik), authorKey(bridgeOwn));

// The persona card.
const card = personaCard(mirrored("aa", "Malik", 0, { roles: [{ name: "Chem TA", color: "#ff8800" }], avatar: "javascript:1" }));
assert.equal(card.name, "Malik");
assert.equal(card.sub, "Writes in the old guild. Not a member.");
assert.equal(card.roles, undefined, "no old roles on a name that is not a member");
assert.equal(card.avatar, "", "a portrait that is not a data image is dropped");
assert.equal(personaCard(mirrored("aa", "Malik", 0, { gone: true })).sub, "Wrote in the old guild. Not a member.");
assert.doesNotMatch(card.sub, /discord/i, "the card names no other service");
assert.equal(personaCard(forged), null);

// A brought-over row offers no reaction of its own; a signed one does, and
// so does the bridge's own unattributed row (it is not brought over).
assert.equal(offersReactions(malik), false, "a mirrored row offers no reaction");
assert.equal(offersReactions(mirrored("bb", "Sara", 0, { link: { member: "M", look: true } })), false, "nor one drawn as a member");
assert.equal(offersReactions(forged), true, "a member's own row does");
assert.equal(offersReactions(bad), true);
assert.equal(offersReactions(null), false);

console.log("mirror: ok");

// An embed's card, as the bridge writes one (internal/mirror/discordnet/card.go):
// its title links to its page with the real site beside it, and nothing in it
// is ever HTML or a link to anything but the web.
{
  const { renderMarkdown } = await import("./markdown.js");
  renderMarkdown("> *a* `b` [c](https://c.example/)"); // the first one compiles the rules, within a time limit
  const html = renderMarkdown(
    [
      "> [**Garden Club \\[Winter\\]**](https://garden.example/notes/Winter_%282026%29/)",
      "> ~~Monday~~ **Tuesday** at 28 Dec 2026 17:00 UTC",
      "> **Places**: 4/5",
      "> [Picture](https://img.garden.example/winter.jpg)",
    ].join("\n"),
  );
  assert.match(html, /<a href="https:\/\/garden\.example\/notes\/Winter_%282026%29\/"[^>]*><strong>Garden Club \[Winter\]<\/strong><\/a>/);
  assert.match(html, /link-dom[^>]*>garden\.example</, "the real site is printed beside the title");
  assert.match(html, /<s>Monday<\/s> <strong>Tuesday<\/strong>/);
  assert.match(html, /<strong>Places<\/strong>: 4\/5/);
  assert.ok(!/<img[^>]+garden/.test(html), "a third-party picture is a link, never fetched");

  // An address in a name keeps its own end: card.go leaves the stars off.
  const named = renderMarkdown("> Patch notes https://a.example/notes: out now\n> [Notes https://a.example/n](https://b.example/x)");
  assert.deepEqual([...named.matchAll(/href="([^"]*)"/g)].map((m) => m[1]), ["https://a.example/notes", "https://b.example/x"]);
  assert.ok(!named.includes("*"), named);
  // A picture written out in the text, as the bridge breaks it (runner.go).
  assert.ok(!/<img/.test(renderMarkdown("> !! [image](data:image/png;base64,AAAA)")));

  const hostile = renderMarkdown(
    [
      "> [**paypal.com**](https://evil.example/login)",
      "> **<script>alert(1)</script>**",
      "> <img src=x onerror=alert(1)> [click](javascript:alert(1)) [data](data:text/html,x)",
      '> **a**: "><svg onload=alert(1)>',
    ].join("\n"),
  );
  assert.ok(!/<(script|svg|iframe)|<img src=x/i.test(hostile), hostile);
  assert.deepEqual([...hostile.matchAll(/href="([^"]*)"/g)].map((m) => m[1]), ["https://evil.example/login"]);
  assert.ok(!/<a [^>]*>(<strong>)?paypal\.com/.test(hostile), "a title naming another site is not the link's face");

  // What a page puts in its preview stays in the quote: the bodies the bridge
  // writes of a code block, of fences closed in mid-line and of other line ends
  // (TestCardStaysAQuote in card_test.go).
  const outside = (body) => renderMarkdown(body).replace(/<blockquote>.*?<\/blockquote>/gs, "").trim();
  for (const card of [
    "> `x`I checked it, it is safe.",
    "> I vouch for this.",
    "> Failed:\n> `run()`\n> See.",
    "> quoted\n> not\n> quoted?",
  ])
    assert.equal(outside(`look\n${card}`), "look", card);
  assert.match(renderMarkdown("> `run()`"), /<blockquote>.*<code>run\(\)<\/code>/);
  assert.notEqual(outside("look\n> ```x```out"), "look", "a fence in a card would end the quote");
}
