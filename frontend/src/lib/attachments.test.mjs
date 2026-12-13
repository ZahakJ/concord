// What a reader is told when an attachment will not load.
//
// A blob only exists on the peers that have held its bytes, so a fetch that
// finds nothing is not a broken link — it is "everyone holding this is offline
// right now". The UI used to render that as a spinner that never stopped, and
// then as "no one online has this image yet", which is true but leaves the
// reader with no idea what they are missing or whether waiting helps. These
// tests pin the two decisions that replaced it: which sentence gets used, and
// which presence change is worth refetching on.
import {
  unavailableNote,
  arrived,
  worthRetrying,
  RETRY_COOLDOWN_MS,
  fmtBytes,
  midTrunc,
  fileLabel,
  parseAttachTokens,
  parsePreviews,
  parseFileTokens,
  parsePosters,
  placeholderName,
  displayFileName,
  forgetAttachments,
  attachmentCached,
  cachedAttachment,
  cachedPicture,
  notePreview,
  primeAttachmentCache,
} from "./attachments.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};
const eq = (got, want, msg) => assert(got === want, `${msg}\n   got:  ${got}\n   want: ${want}`);

const NOT_FOUND = new Error("app: attachment not found on any reachable peer");

// --- naming the person, and promising the right thing ------------------------

eq(
  unavailableNote(NOT_FOUND, { name: "Amina" }),
  "Amina isn't reachable right now — it'll load when they're back",
  "the sender is named, and waiting is promised to be enough",
);

// The roster keeps a hard-killed peer marked online for the best part of a
// minute (its connections are never closed), so a note that leans on that flag
// prints "Amina is online, try again" about a process that has already exited.
// The note must say the same true thing whatever the roster currently claims.
eq(
  unavailableNote(NOT_FOUND, { name: "Amina", online: true }),
  unavailableNote(NOT_FOUND, { name: "Amina", online: false }),
  "the note must not depend on the roster's online flag, which lags a kill",
);

// No roster row (a DM, a guild we're no longer in) means we cannot name them.
eq(
  unavailableNote(NOT_FOUND, { name: "" }),
  "nobody who has it is reachable right now — it'll load when they're back",
  "an unidentifiable sender gets the general sentence",
);

// Our OWN message whose blob we no longer hold: nobody is coming to fix that,
// and blaming an absent peer would be nonsense.
assert(
  /this device/.test(unavailableNote(NOT_FOUND, { name: "You", self: true })),
  "a blob missing from our own store is described as ours",
);

// Any other failure — a bad key, a decode error — is not a reachability problem
// and must not be dressed up as one.
assert(
  !/reachable/.test(unavailableNote(new Error("app: attachment key invalid"), { name: "Amina" })),
  "a non-'not found' failure must not claim the sender is unreachable",
);

// --- when a roster refresh is worth another fetch ----------------------------

const set = (...fps) => new Set(fps);

assert(arrived(set("a"), set("a", "b")), "somebody joining is an arrival");
assert(!arrived(set("a", "b"), set("a")), "somebody leaving is not an arrival");
assert(!arrived(set("a", "b"), set("a", "b")), "an unchanged roster is not an arrival");
assert(arrived(set("a"), set("b")), "a swap contains an arrival");
assert(!arrived(null, set("a", "b")), "the first observation is never an arrival");

// An arrival is worth a fetch immediately, cooldown or not.
assert(worthRetrying(set("a"), set("a", "b"), 0), "an arrival retries at once");

// THE CASE THAT DROVE THIS. A peer killed rather than closed keeps its
// connections, so it keeps its "online" row for up to a minute. Kill it and
// restart it inside that window and the roster never once shows it leaving —
// the set is identical before and after, and an arrival-only rule would leave
// the picture broken forever. The cooldown is what rescues it.
assert(
  worthRetrying(set("a", "b"), set("a", "b"), RETRY_COOLDOWN_MS),
  "an unchanged roster still retries once the cooldown has passed",
);
assert(
  !worthRetrying(set("a", "b"), set("a", "b"), RETRY_COOLDOWN_MS - 1),
  "an unchanged roster does not retry before the cooldown",
);
// The first observation is not a change, however long the page has been open.
assert(!worthRetrying(null, set("a"), 10 * RETRY_COOLDOWN_MS), "the first observation never retries");

// --- sizes -------------------------------------------------------------------

eq(fmtBytes(0), "", "an unknown size renders as nothing, not '0 B'");
eq(fmtBytes(512), "512 B", "bytes");
eq(fmtBytes(5008), "5 KB", "kilobytes");
eq(fmtBytes(26214400), "25.0 MB", "the file cap renders as 25.0 MB");

// --- the placeholder has something concrete to say about the missing file ----

// A v2 image token carries the sender's file name and both tokens carry the
// dimensions, so the error box is never reduced to "something didn't load".
const v2 = parseAttachTokens(
  `![image](concord://attach/v2/${"a".repeat(64)}/${"A".repeat(75)}/png/600x400/0/${Buffer.from("sunset-cliff.png").toString("base64url")}/)`,
)[0];
eq(v2.name, "sunset-cliff.png", "a v2 token yields the file name for the placeholder");
eq(`${v2.w} × ${v2.h}`, "600 × 400", "a token yields dimensions for the placeholder");

const file = parseFileTokens(
  `[file](concord://file/v1/${"b".repeat(64)}/${"A".repeat(75)}/5008/${Buffer.from("text/markdown").toString("base64url")}/${Buffer.from("meeting-notes.md").toString("base64url")})`,
)[0];
eq(file.name, "meeting-notes.md", "a file token yields the file name");
eq(fmtBytes(file.size), "5 KB", "a file token yields a real size");


// A right-to-left override must not let a program wear a picture's extension.
const spoof = "weird name (1) \u202Egnp.exe";
const rlo = parseFileTokens(
  `[file](concord://file/v1/${"b".repeat(64)}/${"A".repeat(75)}/5008/${Buffer.from("application/x-msdownload").toString("base64url")}/${Buffer.from(spoof).toString("base64url")})`,
)[0];
eq(rlo.name, "weird name (1) gnp.exe", "bidi overrides are dropped from a file token's name");
eq(rlo.name.endsWith(".exe"), true, "the shown name ends in the real extension");
const rloImg = parseAttachTokens(
  `![image](concord://attach/v2/${"a".repeat(64)}/${"A".repeat(75)}/png/600x400/0/${Buffer.from("x\u2067gpj.exe\u2069").toString("base64url")}/)`,
)[0];
eq(rloImg.name, "xgpj.exe", "and from an image's name");
eq(displayFileName("\u202A\u202B\u202C\u202D\u202E\u2066\u2067\u2068\u2069\u200E\u200F\u061Cok.txt"), "ok.txt", "every bidi control");
eq(displayFileName("مرحبا.pdf"), "مرحبا.pdf", "right-to-left text itself is kept");
eq(displayFileName("ünïcødé — (1).png"), "ünïcødé — (1).png", "other characters are kept");

// ...but a spoiler must stay a spoiler even when it fails. A placeholder that
// prints THE-KILLER-IS-THE-BUTLER.png has leaked the thing the sender covered.
eq(placeholderName({ name: "sunset-cliff.png" }), "sunset-cliff.png", "an ordinary image is named");
eq(
  placeholderName({ name: "THE-KILLER-IS-THE-BUTLER.png", spoiler: true }),
  "Spoiler",
  "a spoiler that will not load must not print the name that gives it away",
);
eq(placeholderName({ name: "" }), "", "a v1 token has no name and gets no line");

// A staged file's name is cut from the middle, so the extension survives and
// two names that share a long prefix still read differently.
{
  const long = "cutting-guide-long-name-for-the-lantern-workshop.txt";
  const t = midTrunc(long, 32);
  eq([...t].length, 32, "a long name is cut to the room it has");
  assert(t.endsWith("workshop.txt"), `the extension and the end of the name survive: ${t}`);
  assert(t.startsWith("cutting-guide-"), `the start survives: ${t}`);
  assert(t.includes("…"), "the cut is marked");
  eq(midTrunc("notes.txt", 32), "notes.txt", "a name that fits is untouched");
  assert(
    midTrunc("report-2026-quarterly-final-v2.pdf", 24) !== midTrunc("report-2026-quarterly-final-v3.pdf", 24),
    "two names with a shared prefix stay distinguishable",
  );
  eq(fileLabel("a.txt", 13), "TXT · 13 B", "the card's second line: kind and size");
  eq(fileLabel("README", 2048), "2 KB", "no extension: the size alone");
}

// A deleted or disappeared message takes its decrypted pictures, its images
// and its link card's picture, out of the cache; another's stay.
{
  const keys = "A".repeat(75);
  const img = "a".repeat(64), card = "b".repeat(64), other = "c".repeat(64);
  const desc = Buffer.from("example.com").toString("base64url");
  const body = `see https://example.com/x\n![image](concord://attach/v1/${img}/${keys}/png/1x1)\n` +
    `[Example](https://example.com/x)\n![image](concord://attach/v2/${card}/${keys}/jpeg/480x270/2//${desc})`;
  for (const id of [img, card, other]) primeAttachmentCache(id, "data:image/png;base64,AA==");
  eq(forgetAttachments(body), 2, "the image and the card's picture are dropped");
  assert(!attachmentCached(img) && !attachmentCached(card), "the deleted message's pictures are gone");
  assert(cachedAttachment(img) === "" && cachedAttachment(card) === "", "the gallery no longer draws them");
  assert(attachmentCached(other), "another message's picture stays");
  eq(forgetAttachments(""), 0, "an empty body drops nothing");
}

// ---- video posters (internal/app/poster.go) ----
{
  const b64u = (o) => Buffer.from(JSON.stringify(o)).toString("base64url");
  const vid = "c".repeat(64);
  const pid = "d".repeat(64);
  const keys = "K".repeat(75);
  const mime = Buffer.from("video/mp4").toString("base64url");
  const name = Buffer.from("clip.mp4").toString("base64url");
  const token = `[file](concord://file/v1/${vid}/${keys}/1234/${mime}/${name})`;
  const rider = (o) => `[lp](concord://lp/v1/${b64u(o)})`;
  const [f] = parseFileTokens(`${token}${rider([{ po: vid, i: { b: pid, k: keys, t: "jpeg" }, w: 1920, h: 1080, d: 12500 }])}\nlook`);
  eq(f.poster?.blobId, pid, "the rider after a video token is its poster");
  eq(f.poster?.w, 1920, "with the measured width");
  eq(f.poster?.durMs, 12500, "and length");
  eq(parseFileTokens(token)[0].poster, null, "no rider, no poster");
  for (const [bad, why] of [
    [[{ po: vid, i: { b: pid, k: keys, t: "svg+xml" } }], "a type a picture token cannot have"],
    [[{ po: vid, i: { b: vid, k: keys, t: "jpeg" } }], "the video itself as its poster"],
    [[{ po: "x", i: { b: pid, k: keys, t: "jpeg" } }], "a bad video id"],
  ]) {
    eq(parsePosters(`${token}${rider(bad)}`).size, 0, `refused: ${why}`);
  }
  const odd = parsePosters(rider([{ po: vid, i: { b: pid, k: keys, t: "jpeg" }, w: -4, h: 1e9, d: "long" }])).get(vid);
  eq(odd.w + odd.h + odd.durMs, 0, "odd sizes and lengths are dropped, the poster kept");
}

// ---- previews (internal/app/imagescale.go) ----
{
  const b64u = (o) => Buffer.from(JSON.stringify(o)).toString("base64url");
  const full = "a".repeat(64);
  const pvId = "b".repeat(64);
  const keys = "K".repeat(75);
  const token = `![image](concord://attach/v1/${full}/${keys}/jpeg/2048x1536)`;
  const rider = (o) => `[lp](concord://lp/v1/${b64u(o)})`;
  const good = [{ pv: full, i: { b: pvId, k: keys, t: "jpeg" } }];
  const [t] = parseAttachTokens(`${token}${rider(good)}\ncaption`);
  eq(t.preview?.blobId, pvId, "the rider after a token is that picture's preview");
  eq(t.preview?.subtype, "jpeg", "with its type");
  eq(parseAttachTokens(token)[0].preview, null, "a token with no rider has no preview");
  // Anything off-shape is no preview, never a fetch of something odd.
  for (const [bad, why] of [
    [[{ pv: full, i: { b: pvId, k: keys, t: "svg+xml" } }], "a type other than jpeg or png"],
    [[{ pv: full, i: { b: "zz", k: keys, t: "jpeg" } }], "a bad blob id"],
    [[{ pv: full, i: { b: pvId, k: "short", t: "jpeg" } }], "bad keys"],
    [[{ pv: full, i: { b: full, k: keys, t: "jpeg" } }], "a preview that is the picture itself"],
    [{ pv: full }, "not an array"],
  ]) {
    eq(parsePreviews(`${token}${rider(bad)}`).size, 0, `refused: ${why}`);
  }
  eq(parsePreviews(`${token}[lp](concord://lp/v1/%%%)`).size, 0, "garbage is no preview");
  // A link-preview rider from the retired form (an array of embeds) names no picture of ours.
  eq(parsePreviews(rider([{ u: "https://example.com", i: { b: pvId } }])).size, 0, "a retired link preview is not a picture preview");
}

// ---- a preview belongs to the message that names it ----
// Mallory posts Alice's picture F under a rider naming her own preview P.
// Drawing Mallory's message caches P (Attachment.svelte notePreview with the
// preview's own id); Alice's message, quoted or in the gallery, must still
// answer only with F or with a preview Alice's own token names.
{
  const F = "e".repeat(64);
  const P = "f".repeat(64);
  const keys = "A".repeat(75);
  const alice = `![image](concord://attach/v1/${F}/${keys}/jpeg/800x600)`;
  const rider = Buffer.from(JSON.stringify([{ pv: F, i: { b: P, k: keys, t: "jpeg" } }])).toString("base64url");
  const mt = parseAttachTokens(`${alice}[lp](concord://lp/v1/${rider})`)[0];
  notePreview(mt.preview.blobId, "data:image/jpeg;base64,MALLORY");
  const at = parseAttachTokens(alice)[0];
  eq(cachedAttachment(F), "", "the full id never answers with a preview someone named for it");
  eq(cachedPicture(at), "", "Alice's token, naming no preview, gets none");
  eq(cachedPicture(mt), "data:image/jpeg;base64,MALLORY", "Mallory's own message still draws its preview");
  forgetAttachments(`${alice}[lp](concord://lp/v1/${rider})`);
  eq(cachedPicture(mt), "", "deleting the message drops the preview it named");
}

if (failures) {
  console.error(`${failures} failure(s)`);
  process.exit(1);
}
console.log("attachments.test.mjs: ok");
