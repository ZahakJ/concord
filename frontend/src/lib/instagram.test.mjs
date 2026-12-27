// The Instagram link parser (lib/embeds.js). Only a real post, reel or IGTV
// link on instagram.com becomes a player, and the frame's address is rebuilt
// from a checked id: nothing from the message reaches the iframe otherwise.
import assert from "node:assert/strict";
import { instagramPost, instagramID, igEmbed, igView, igCrop, igMeasure, IG_HEADER } from "./embeds.js";
import { cardLink, bodyLink, leadEmbed, placeLinkFirst } from "./linkcard.js";

const ok = [
  ["https://www.instagram.com/p/C0xFHGOrBN7/", "p", "C0xFHGOrBN7"],
  ["https://instagram.com/p/C0xFHGOrBN7", "p", "C0xFHGOrBN7"],
  ["https://www.instagram.com/reel/C0xFHGOrBN7/", "reel", "C0xFHGOrBN7"],
  ["https://www.instagram.com/reel/C0xFHGOrBN7/?igsh=MWQ1ZGUxMzBkMA==", "reel", "C0xFHGOrBN7"],
  ["https://www.instagram.com/p/C0x-FHG_rBN7/#frag", "p", "C0x-FHG_rBN7"],
  ["https://www.instagram.com/tv/B8gYw3mFkQx/", "p", "B8gYw3mFkQx"],
  ["http://WWW.INSTAGRAM.COM/reel/Abc12/", "reel", "Abc12"],
  ["https://www.instagram.com./p/C0xFHGOrBN7/", null, null], // trailing dot is not the host
];
for (const [url, kind, id] of ok) {
  const p = instagramPost(url);
  if (!kind) {
    assert.equal(p, null, url);
    continue;
  }
  assert.deepEqual(p, { kind, id }, url);
  assert.equal(instagramID(url), id);
}
assert.equal(igEmbed({ kind: "reel", id: "C0xFHGOrBN7" }), "https://www.instagram.com/reel/C0xFHGOrBN7/embed/");
assert.equal(igEmbed({ kind: "p", id: "C0xFHGOrBN7" }), "https://www.instagram.com/p/C0xFHGOrBN7/embed/");
assert.equal(igEmbed(instagramPost("https://instagram.com/tv/B8gYw3mFkQx")), "https://www.instagram.com/p/B8gYw3mFkQx/embed/");
assert.equal(igView({ kind: "reel", id: "C0xFHGOrBN7" }), "https://www.instagram.com/reel/C0xFHGOrBN7/");

const bad = [
  // Lookalike and foreign hosts.
  "https://instagram.com.evil.example/p/C0xFHGOrBN7/",
  "https://evil-instagram.com/p/C0xFHGOrBN7/",
  "https://www.instagram.co/p/C0xFHGOrBN7/",
  "https://instagr.am/p/C0xFHGOrBN7/",
  "https://m.instagram.com/p/C0xFHGOrBN7/",
  "https://l.instagram.com/?u=https%3A%2F%2Fevil.example",
  "https://evil.example/www.instagram.com/p/C0xFHGOrBN7/",
  "https://evil.example/?u=https://www.instagram.com/p/C0xFHGOrBN7/",
  "https://www.instagram.com@evil.example/p/C0xFHGOrBN7/",
  "https://user:pw@www.instagram.com/p/C0xFHGOrBN7/",
  "https://www.instagram.com:8443/p/C0xFHGOrBN7/",
  "https://www.іnstagram.com/p/C0xFHGOrBN7/", // Cyrillic і
  // Other schemes.
  "javascript://www.instagram.com/p/C0xFHGOrBN7/",
  "ftp://www.instagram.com/p/C0xFHGOrBN7/",
  "data:text/html,https://www.instagram.com/p/C0xFHGOrBN7/",
  // Other paths.
  "https://www.instagram.com/",
  "https://www.instagram.com/someuser/",
  "https://www.instagram.com/someuser/p/C0xFHGOrBN7/",
  "https://www.instagram.com/stories/someuser/3123456789/",
  "https://www.instagram.com/explore/tags/cats/",
  "https://www.instagram.com/reels/C0xFHGOrBN7/",
  "https://www.instagram.com/p/",
  "https://www.instagram.com/p/C0xFHGOrBN7/embed/",
  "https://www.instagram.com/p/C0xFHGOrBN7/c/123/",
  "https://www.instagram.com/P/C0xFHGOrBN7/",
  // Ids that are too short, too long, or carry anything but [A-Za-z0-9_-].
  "https://www.instagram.com/p/abcd/",
  `https://www.instagram.com/p/${"a".repeat(41)}/`,
  "https://www.instagram.com/p/C0x%2FFHG/",
  "https://www.instagram.com/p/C0x%22onload%3D/",
  "https://www.instagram.com/p/..%2F..%2Fevil/",
  "https://www.instagram.com/p/C0x.FHG/",
  "https://www.instagram.com/p/C0xFHG%0A/",
  "https://www.instagram.com/p/<script>/",
  "https://www.instagram.com/p/C0xFHGOrBN7\"onload=\"alert(1)/",
  "not a url",
  "",
];
for (const url of bad) {
  assert.equal(instagramPost(url), null, `rejected: ${url}`);
  assert.equal(instagramID(url), null, `rejected: ${url}`);
}
assert.equal(instagramPost(undefined), null);
assert.equal(instagramPost(null), null);

// The builders refuse anything but a checked id, whoever calls them.
for (const id of ["", "x", "../../evil", "a/b", "C0x\"><script>", "a".repeat(41), undefined]) {
  assert.throws(() => igEmbed({ kind: "p", id }), /not an Instagram id/, String(id));
  assert.throws(() => igView({ kind: "reel", id }), /not an Instagram id/, String(id));
}

// No send-time preview: an Instagram link never gets a card, so the sender's
// device fetches nothing from Meta. The composer and the outbox still see it
// as the message's link, to place its player above or below the words.
const IG = "https://www.instagram.com/reel/C0xFHGOrBN7/";
assert.equal(cardLink(`look ${IG}`), "", "no card for an Instagram link");
assert.equal(cardLink(IG), "");
assert.equal(bodyLink(`look ${IG}`), IG);
assert.equal(cardLink("look https://example.com/a"), "https://example.com/a", "other links still get cards");
assert.equal(cardLink("https://instagram.com.evil.example/p/C0xFHGOrBN7/"), "https://instagram.com.evil.example/p/C0xFHGOrBN7/", "a lookalike is just a page");
// Placed above the words, the player is drawn first.
const above = placeLinkFirst(`the reel ${IG}`, IG);
assert.equal(above, `${IG}\nthe reel`);
assert.deepEqual(leadEmbed(above), { url: IG, rest: "the reel" });
assert.equal(leadEmbed("https://www.instagram.com/someuser/\nwords"), null, "a profile link is not a player");

// The crop, against heights measured on the live embed page.
assert.equal(igMeasure(JSON.stringify({ type: "MEASURE", details: { height: 633 } })), 633);
assert.equal(igMeasure(JSON.stringify({ type: "LOADING", details: {} })), 0);
assert.equal(igMeasure({ type: "MEASURE", details: { height: 633 } }), 0, "only the page's JSON string");
assert.equal(igMeasure("not json"), 0);
// A reel at 340 and 280 wide: 54 + 425 + 154, 54 + 350 + 154.
assert.deepEqual(igCrop("reel", 340, 633), { top: IG_HEADER, height: 425 });
assert.deepEqual(igCrop("reel", 280, 558), { top: IG_HEADER, height: 350 });
// A reel with no likes line: 54 + 425 + 130.
assert.deepEqual(igCrop("reel", 340, 609), { top: IG_HEADER, height: 425 });
// A square post with the likes line, and a landscape one (1.91:1).
assert.deepEqual(igCrop("p", 340, 54 + 340 + 154), { top: IG_HEADER, height: 340 });
assert.deepEqual(igCrop("p", 340, 54 + 178 + 154), { top: IG_HEADER, height: 178 });
// Never taller than 4:5, and nothing of Instagram's chrome below.
assert.ok(igCrop("p", 340, 54 + 425 + 130).height <= 425);
// A height that fits no known layout, or none yet: the embed is shown whole.
assert.equal(igCrop("reel", 340, 600), null, "the old stub's 600: too short for a 4:5 reel and its footer");
assert.equal(igCrop("reel", 340, 0), null);
assert.equal(igCrop("p", 340, 120), null);
assert.equal(igCrop("reel", 0, 633), null);

console.log(`instagram: ${ok.length + bad.length} links checked`);
