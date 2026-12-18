import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// The page carries a CSP that allows no inline script and no eval, and holds
// none itself: a script injected into the DOM has nowhere to run from.
const html = readFileSync(new URL("../../index.html", import.meta.url), "utf8");
const m = /http-equiv="Content-Security-Policy"\s+content="([^"]+)"/.exec(html);
assert.ok(m, "index.html has a CSP");
const csp = Object.fromEntries(m[1].split(";").map((d) => d.trim().split(/\s+/)).map(([k, ...v]) => [k, v]));
assert.deepEqual(csp["script-src"], ["'self'"], "scripts only from this origin");
assert.ok(!m[1].includes("unsafe-eval"), "no eval");
assert.deepEqual(csp["object-src"], ["'none'"]);
for (const [, attrs, body] of html.matchAll(/<script([^>]*)>([\s\S]*?)<\/script>/g)) {
  assert.ok(/\ssrc=/.test(attrs) && !body.trim(), `an inline script: <script${attrs}>${body.slice(0, 40)}`);
}
assert.ok(!/\son[a-z]+=/i.test(html.replace(/<!--[\s\S]*?-->/g, "")), "no inline event handlers");
// Media may come from the core's read endpoint (internal/app/largefile.go):
// the page's own origin on the desktop, the mobile core's loopback port on a
// phone. Loopback on any port, and nothing wider: no scheme-only source, no
// wildcard host, no other address.
assert.deepEqual(
  [...csp["media-src"]].sort(),
  ["'self'", "blob:", "data:", "http://127.0.0.1:*"].sort(),
  "media from this origin, data/blob URLs and the core's loopback port only",
);
// Frames: the two click-to-play players and nothing else. Instagram's frame
// is only ever www.instagram.com/{p,reel}/<id>/embed/ (lib/embeds.js igEmbed).
assert.deepEqual(
  [...csp["frame-src"]].sort(),
  ["https://www.instagram.com", "https://www.youtube-nocookie.com"],
  "frames from YouTube's privacy-enhanced player and Instagram's embed only",
);
assert.ok(!(csp["img-src"] || []).some((s) => /instagram|cdninstagram|fbcdn/.test(s)), "no picture is loaded from Meta by the app itself");
// Game box art: exactly the Steam hosts validGameCover admits (service.go),
// and nothing wider. Missing, every cover was blocked and the collection showed
// generated tiles with "Game box art" on; the switch in Privacy & safety is
// what keeps them from loading while it is off.
const goSrc = readFileSync(new URL("../../../internal/app/service.go", import.meta.url), "utf8");
const gate = goSrc.slice(goSrc.indexOf("func validGameCover"));
const coverHosts = [...gate.slice(0, gate.indexOf("\n}\n")).matchAll(/"(https:\/\/[^/"]+)\/"/g)].map((x) => x[1]).sort();
assert.ok(coverHosts.length >= 4, "found validGameCover's hosts");
assert.deepEqual(
  (csp["img-src"] || []).filter((s) => /steam/.test(s)).sort(),
  coverHosts,
  "img-src admits the game-cover hosts and no other Steam host",
);
assert.ok(!(csp["img-src"] || []).some((s) => s.includes("*") || s === "https:"), "no wildcard image source");
console.log("csp: ok");
