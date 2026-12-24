// The Social screen's plain logic. The feed itself is the core's: its order,
// who is in it and why a contact was not read (internal/app/page_feed.go).
// Nothing here sorts.

// The core's limits, in bytes of UTF-8 (internal/pages).
export const MAX_TEXT = 4000;
export const MAX_NAME = 64;
export const MAX_NOTE = 300;
export const MAX_PICTURES = 10;
// All of one post's pictures together, in characters of data URL: what the
// core takes, and under the cap on one request.
export const MAX_PICTURE_CHARS = 42 << 20;

export const bytesOf = (s) => new TextEncoder().encode(s || "").length;

export const postKey = (p) => `${p.author}/${p.id}`;

export const keysOf = (posts) => new Set(posts.map(postKey));

// visiblePosts holds back contacts' posts that arrived after the reader
// started reading, so the list does not move under them (WCAG 2.2.2): they
// wait behind a button. shown is what was on screen, null to show everything.
// This account's own posts always show, and what the core no longer returns
// is gone at once.
export function visiblePosts(posts, shown) {
  if (!shown) return { posts, held: 0 };
  const out = posts.filter((p) => !p.author || shown.has(postKey(p)));
  return { posts: out, held: posts.length - out.length };
}

export const postsBy = (posts, author) => posts.filter((p) => p.author === author);

const WHY = {
  "used-up": "Today's reading of this contact is used up. It starts again tomorrow.",
  reconnect: "Connect with them again by code to read their posts.",
  shut: "Their page no longer opens for you.",
  refused: "Their store refused to serve their page.",
  "bad-store": "Their store sent something that is not their page.",
  stale: "Their store only has an older copy of their page.",
  unreachable: "Their store did not answer. Showing what is already here.",
  "no-store": "They had no store yet when you connected.",
  waiting: "Not read yet.",
  failed: "Their page could not be read.",
};

export const whyLine = (why) => (why ? WHY[why] || WHY.failed : "");

export const nameOf = (person) => person?.name?.trim() || "No name yet";

// postTime is a post's time for a <time> element, "" when it is none a date
// can hold: a contact's post must not be able to stop the screen drawing.
export function postTime(at) {
  const d = new Date(Number(at) * 1000);
  return at > 0 && !Number.isNaN(d.getTime()) ? d.toISOString() : "";
}

// offlineNow: the core could not be reached, or not one of several contacts'
// stores answered it. What the browser thinks of its own network is not asked: the
// core does the fetching, and often from another machine.
export function offlineNow({ unreached, people }) {
  if (unreached) return true;
  const contacts = (people || []).filter((p) => p.id);
  // One contact's store being down says nothing of this device: it has its
  // own line (whyLine).
  return contacts.length > 1 && contacts.every((p) => p.why === "unreachable");
}

// postText keeps a post's words from becoming a picture: the message renderer
// draws an inline image written as ![image](data:…), and a picture here comes
// only from the core. A link to a chat message would be drawn as a button with
// nothing here to act on it, so it is broken the same way. Inside a code fence
// nothing is drawn, so it is left as written.
export function postText(text) {
  return String(text || "")
    .split("```")
    .map((part, i) => (i % 2 ? part : part.replaceAll("![image](", "![image] (").replaceAll("concord://msg/", "concord: //msg/")))
    .join("```");
}

// timeLeft is a code's remaining life in words, "" once it is over.
export function timeLeft(expires, now) {
  const s = Math.floor((expires - now) / 1000);
  if (s <= 0) return "";
  if (s < 3600) return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  const h = Math.ceil(s / 3600);
  return h === 1 ? "1 hour" : `${h} hours`;
}

// The two kinds of picture a page takes. Any other is drawn again as one.
export const pagePicture = (url) => /^data:image\/(png|jpeg);/.test(url);

// picturesFit: whether adding one more data URL stays within one post.
export function picturesFit(have, url) {
  if (have.length >= MAX_PICTURES) return "A post takes ten pictures at most.";
  if (have.reduce((n, p) => n + p.length, url.length) > MAX_PICTURE_CHARS)
    return "Those pictures are too large together.";
  return "";
}

// The words of the post being written, in the account's sealed page values.
export const DRAFT_KEY = "concord.social.draft";

export function keepDraft(store, text) {
  if (text) store.setItem(DRAFT_KEY, text);
  else store.removeItem(DRAFT_KEY);
}

// sendDraft posts what is written. The words and the pictures leave the draft
// only once the core has the post: a failure leaves both.
export async function sendDraft(draft, post, store) {
  const res = await post(draft.text, [...draft.shots]);
  draft.text = "";
  draft.shots = [];
  keepDraft(store, "");
  return res;
}
