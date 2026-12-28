// The Social screen's plain logic, its picture cache, and three things about
// the page that reading its source can hold: it sorts nothing, it shows
// nothing of Social while the switch is off, and a post's words stay words.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import {
  DRAFT_KEY,
  MAX_PICTURE_CHARS,
  bytesOf,
  keepDraft,
  keysOf,
  nameOf,
  offlineNow,
  pagePicture,
  picturesFit,
  postKey,
  postText,
  postTime,
  postsBy,
  sendDraft,
  LET_BACK,
  shutLost,
  shutNotices,
  shutState,
  shutStoreLine,
  shutWaiting,
  timeLeft,
  visiblePosts,
  whyLine,
  within,
} from "./social.js";
import { makePictures } from "./socialpics.js";
import { renderMarkdown } from "./markdown.js";

const src = (p) => readFileSync(new URL(`../${p}`, import.meta.url), "utf8");
const post = (author, id, at) => ({ author, id, at, text: id, pictures: [] });

test("the feed is shown in the core's order", () => {
  // Deliberately not in time order: whatever the core sends is what shows.
  const posts = [post("b", "1", 5), post("", "2", 900), post("a", "3", 1)];
  assert.deepEqual(visiblePosts(posts, null).posts, posts);
  assert.deepEqual(postsBy(posts, "a"), [posts[2]]);
  for (const f of ["lib/social.js", "modals/ModalSocial.svelte", "modals/SocialPost.svelte", "modals/SocialConnect.svelte"])
    assert.doesNotMatch(src(f), /\.sort\(|toSorted|\.reverse\(/, `${f} reorders`);
});

test("a contact's new post waits, ours and an erase do not", () => {
  const first = [post("a", "1", 1), post("", "2", 2)];
  const shown = keysOf(first);
  const next = [post("a", "9", 9), post("", "8", 8), first[0]];
  const v = visiblePosts(next, shown);
  assert.deepEqual(v.posts.map(postKey), ["/8", "a/1"]);
  assert.equal(v.held, 1);
  assert.equal(visiblePosts(next, null).held, 0);
  // Two authors may use one post id.
  assert.notEqual(postKey(post("a", "1", 0)), postKey(post("b", "1", 0)));
});

test("a failed post stays written; a sent one is cleared", async () => {
  const kept = new Map();
  const store = { setItem: (k, v) => kept.set(k, v), removeItem: (k) => kept.delete(k) };
  const draft = { text: "hello", shots: ["data:image/png;base64,AA=="] };
  keepDraft(store, draft.text);
  await assert.rejects(sendDraft(draft, async () => Promise.reject(new Error("no")), store), /no/);
  assert.deepEqual(draft, { text: "hello", shots: ["data:image/png;base64,AA=="] });
  assert.equal(kept.get(DRAFT_KEY), "hello");
  let sent;
  const res = await sendDraft(draft, async (...a) => ((sent = a), { id: "p1", unsent: true }), store);
  assert.deepEqual(sent, ["hello", ["data:image/png;base64,AA=="]]);
  assert.equal(res.unsent, true);
  assert.deepEqual(draft, { text: "", shots: [] });
  assert.equal(kept.has(DRAFT_KEY), false);
});

test("hostile words stay words", () => {
  const hostile = [
    "<img src=https://evil.example/x.png onerror=alert(1)>",
    "<script>alert(1)</script>",
    "![image](data:image/png;base64,iVBORw0KGgo=)",
    "[x](javascript:alert(1))",
    'https://a.example/"onmouseover="alert(1)',
    "> ![image](data:image/gif;base64,R0lGOD=)",
    "||![image](data:image/png;base64,AAAA)||",
  ];
  for (const text of hostile) {
    const html = renderMarkdown(postText(text));
    assert.doesNotMatch(html, /<(img|script|iframe|video|audio|object|style|link)\b/i, text);
    assert.doesNotMatch(html, /href="(?!https?:|mailto:)/i, text);
    assert.doesNotMatch(html, /<[^>]*\son\w+=/i, text);
  }
  // Without the guard the renderer does draw the inline picture.
  assert.match(renderMarkdown(hostile[2]), /<img/);
  // A control character inside a mark hides neither the mark nor a fence.
  for (let c = 0; c < 0x20; c++) {
    if (c === 9 || c === 10) continue;
    const ctl = String.fromCharCode(c);
    for (const text of [`![im${ctl}age](data:image/png;base64,AAAA)`, `![image]${ctl}(data:image/png;base64,AAAA)`, `\`${ctl}\`\` ![image](data:image/png;base64,AAAA) \`\`\` ![image](data:image/png;base64,AAAA)`, `concord:${ctl}//msg/abcd1234/efgh5678`])
      assert.doesNotMatch(renderMarkdown(postText(text)), /<img|msg-link/, `character ${c}`);
  }
  // In a fence nothing is drawn, so nothing is changed.
  assert.equal(postText("```\n![image](x)\n``` ![image](y)"), "```\n![image](x)\n``` ![image] (y)");
  assert.equal(postText(undefined), "");
});

test("every reason the core gives has its own words", () => {
  const go = readFileSync(new URL("../../../internal/app/page_feed.go", import.meta.url), "utf8");
  const codes = [...go.matchAll(/PageWhy\w+\s*=\s*"([a-z-]+)"/g)].map((m) => m[1]);
  assert.ok(codes.length >= 10, "the core's reasons were not found");
  const failed = whyLine("failed");
  for (const c of codes) {
    assert.ok(whyLine(c), c);
    if (c !== "failed") assert.notEqual(whyLine(c), failed, c);
  }
  assert.equal(whyLine(""), "");
  assert.equal(whyLine("something-new"), failed);
  assert.match(whyLine("used-up"), /used up/);
});

test("offline is the browser, the core out of reach, or every store silent", () => {
  const away = { id: "a", why: "unreachable" };
  const fine = { id: "b" };
  assert.equal(offlineNow({ unreached: true }), true);
  assert.equal(offlineNow({ people: [{ id: "" }, away, away] }), true);
  assert.equal(offlineNow({ people: [{ id: "" }, away] }), false, "one contact's store down is not this device offline");
  assert.equal(offlineNow({ people: [{ id: "" }, away, fine] }), false);
  assert.equal(offlineNow({ people: [{ id: "" }] }), false);
  // A shut-out contact is not read: neither an answer nor a silence.
  assert.equal(offlineNow({ people: [{ id: "" }, away, away, { id: "c", shut: true }] }), true);
  assert.equal(offlineNow({ people: [{ id: "" }, away, { id: "c", shut: true, why: "unreachable" }] }), false);
});

test("a shut-out not on every store is never worded as done", () => {
  const entry = { id: "a", out: true, done: false, lost: false, waiting: [] };
  assert.match(shutState(entry), /not finished/);
  assert.doesNotMatch(shutState(entry), /^Shut out/);
  assert.match(shutState({ ...entry, done: true }), /^Shut out\./);
  assert.match(shutState({ ...entry, done: true, waiting: [{}] }), /Not every device/);
  assert.match(shutState({ ...entry, done: true, unknown: true }), /Not every device/);
  assert.match(shutState({ ...entry, out: false }), /not finished/);
  assert.equal(shutState({ ...entry, out: false, done: true }), "");
  assert.equal(shutState({ ...entry, lost: true }), "");
  assert.equal(shutState(undefined), "");
  assert.match(shutStoreLine({ id: "12D3KooWabcdef", has: false }), /abcdef: not there yet/);
  assert.match(shutStoreLine({ id: "x", has: true }), /has the change/);
});

test("an undone act asks, and devices that have not heard are named", () => {
  assert.match(shutLost({ out: false }, "Sam").line, /^Sam is in again\. Shut them out again\?$/);
  assert.match(shutLost({ out: true }, "Sam").line, /shut out again\. Let them back in again\?$/);
  const w = (out, ...names) => shutWaiting({ out, waiting: names.map((name) => ({ name })) }, "Sam");
  assert.equal(w(true), "");
  assert.match(w(true, "Laptop"), /^Laptop has not confirmed shutting out Sam\..*may still open/);
  assert.match(w(false, "Laptop"), /^Laptop has not confirmed letting Sam back in\..*may not open/);
  assert.match(w(true, ""), /^Another device has not/);
  assert.match(w(true, "Laptop", ""), /^Laptop and another device have not/);
  assert.match(w(true, "", ""), /^2 other devices have not/);
  const quiet = { done: true, lost: false, waiting: [] };
  const loud = [{ ...quiet, done: false }, { ...quiet, lost: true }, { ...quiet, waiting: [{}] }];
  assert.deepEqual(shutNotices([quiet, ...loud]), loud);
  assert.deepEqual(shutNotices(null), []);
});

test("a held post goes only on a yes", () => {
  // Only the question's own button passes the third argument.
  assert.match(src("lib/api.js"), /socialPost: \(text, pictures, unheard = false\)/);
  assert.match(src("lib/api.js"), /socialEdit: \(id, text, unheard = false\)/);
  assert.match(src("modals/SocialComposer.svelte"), /onyes=\{\(\) => send\(null, true\)\}/);
  assert.match(src("modals/SocialPost.svelte"), /onyes=\{\(\) => save\(null, true\)\}/);
  assert.match(src("lib/api.js"), /socialSetCard: \(name, note, unheard = false\)/);
  assert.match(src("modals/SocialConnect.svelte"), /onyes=\{\(\) => saveCard\(null, true\)\}/);
  assert.equal(src("modals/SocialConnect.svelte").match(/saveCard\([^)]*true\)/g).length, 1);
});

test("letting back is asked wherever it is offered, in the same words", () => {
  assert.match(LET_BACK, /posts still on it from while they were shut out/);
  for (const f of ["modals/SocialShutContact.svelte", "modals/SocialShutNotices.svelte"]) assert.match(src(f), /<p>\{LET_BACK\}<\/p>/);
  // In a notice the call is behind the question, and only there.
  const notices = src("modals/SocialShutNotices.svelte");
  assert.equal(notices.match(/api\.socialLetBack/g).length, 1);
  const asked = notices.slice(notices.indexOf("{#if asking === e.id && e.out}"));
  assert.ok(asked.indexOf("api.socialLetBack") > 0 && asked.indexOf("api.socialLetBack") < asked.indexOf("{:else}"));
});

test("sizes, names and a code's time", () => {
  assert.equal(bytesOf("é€"), 5);
  assert.equal(nameOf({ name: "  " }), "No name yet");
  assert.equal(nameOf({ name: "Ana" }), "Ana");
  assert.equal(timeLeft(120_000, 1_000), "1:59");
  assert.equal(timeLeft(24 * 3600_000, 0), "24 hours");
  assert.equal(timeLeft(3600_000, 0), "1 hour");
  assert.equal(timeLeft(3599_000, 0), "59:59");
  assert.equal(timeLeft(90 * 60_000, 0), "2 hours");
  assert.equal(timeLeft(1000, 1000), "");
  assert.equal(picturesFit([], "data:x"), "");
  assert.match(picturesFit(Array(10).fill("x"), "y"), /ten/);
  assert.match(picturesFit(["x".repeat(8)], { length: MAX_PICTURE_CHARS }), /too large/);
});

function fakePictures(opts) {
  const made = [];
  const dropped = [];
  const asked = [];
  const pics = makePictures({
    makeURL: () => (made.push(`blob:${made.length}`), made.at(-1)),
    dropURL: (u) => dropped.push(u),
    ...opts,
  });
  const fetch = (name, type = "image/png") => () =>
    new Promise((resolve) => asked.push({ name, give: () => resolve({ type, data: btoa("12345678") }) }));
  return { pics, asked, fetch, dropped };
}
const settle = () => new Promise((r) => setTimeout(r));

test("pictures: two at a time, once each, none that nobody waits for", async () => {
  const { pics, asked, fetch } = fakePictures();
  const got = {};
  const want = (k) => pics.load(k, fetch(k), (u) => (got[k] = u));
  want("a");
  want("b");
  const leaveC = want("c");
  want("d");
  assert.deepEqual(asked.map((x) => x.name), ["a", "b"]);
  leaveC(); // gone before its turn: never asked for
  asked[0].give();
  await settle();
  assert.deepEqual(asked.map((x) => x.name), ["a", "b", "d"]);
  assert.equal(got.a, "blob:0");
  want("a"); // held: not asked again
  assert.equal(asked.length, 3);
});

test("pictures: only pictures, and a failure is asked again", async () => {
  const { pics, asked, fetch } = fakePictures();
  let out;
  pics.load("x", fetch("x", "text/html"), (u, err) => (out = [u, !!err]));
  asked[0].give();
  await settle();
  assert.deepEqual(out, ["", true]);
  pics.load("x", fetch("x"), (u) => (out = u));
  assert.equal(asked.length, 2);
});

test("pictures: the least used unshown ones go, and an erase drops its own", async () => {
  const { pics, asked, fetch, dropped } = fakePictures({ keepBytes: 10 });
  const leave = pics.load("/p1/0", fetch("1"), () => {});
  asked[0].give();
  await settle();
  leave();
  pics.load("/p2/0", fetch("2"), () => {});
  asked[1].give();
  await settle();
  assert.deepEqual(dropped, ["blob:0"], "over the bound, the unshown one goes and the shown one stays");
  pics.forget("/p2/");
  assert.deepEqual(dropped, ["blob:0", "blob:1"]);
});

test("a call the core never answers fails, in words", async () => {
  assert.equal(await within(Promise.resolve(3), 20), 3);
  await assert.rejects(within(Promise.reject(new Error("no")), 20), /^Error: no$/);
  await assert.rejects(within(new Promise(() => {}), 20), /did not answer/);
  const screen = src("modals/ModalSocial.svelte");
  for (const call of ["Feed", "FeedRefresh", "Stores"]) assert.doesNotMatch(screen, new RegExp(`await api\\.social${call}\\(`));
  assert.match(screen, /if \(stores !== null \|\| gone\) return;[\s\S]{0,80}setTimeout\(refresh, 5000\)/);
});

test("a post's time is one a date can hold, or none", () => {
  assert.equal(postTime(1_800_000_000), "2027-01-15T08:00:00.000Z");
  for (const at of [0, -5, 2 ** 50, NaN, undefined, "x"]) assert.equal(postTime(at), "", String(at));
  // Nothing else in the post turns its time into a date that can throw.
  assert.doesNotMatch(src("modals/SocialPost.svelte"), /toISOString/);
});

test("only the pictures a page takes are kept as they are", () => {
  assert.ok(pagePicture("data:image/png;base64,AA"));
  assert.ok(pagePicture("data:image/jpeg;base64,AA"));
  for (const u of ["data:image/gif;base64,AA", "data:image/webp;base64,AA", "data:text/html,x", "x data:image/png;"]) assert.ok(!pagePicture(u), u);
});

test("a chat message's link in a post is words, not a dead button", () => {
  assert.doesNotMatch(renderMarkdown(postText("see concord://msg/abcd1234/efgh5678")), /msg-link/);
  assert.match(renderMarkdown("see concord://msg/abcd1234/efgh5678"), /msg-link/, "the renderer still draws one");
});

test("pictures: one held is given at once, to every asker", async () => {
  const { pics, asked, fetch } = fakePictures();
  const got = [];
  pics.load("a", fetch("a"), (u) => got.push(["first", u]));
  pics.load("a", fetch("a"), (u) => got.push(["second", u]));
  asked[0].give();
  await settle();
  pics.load("a", fetch("a"), (u) => got.push(["third", u]));
  assert.deepEqual(got, [["first", "blob:0"], ["second", "blob:0"], ["third", "blob:0"]]);
  assert.equal(asked.length, 1);
});

test("pictures: one given up before its turn, and one forgotten, can be asked for again", async () => {
  const { pics, asked, fetch, dropped } = fakePictures({ atOnce: 1 });
  pics.load("a", fetch("a"), () => {});
  pics.load("b", fetch("b"), () => {})();
  let got = "";
  pics.load("b", fetch("b"), (u) => (got = u));
  asked[0].give();
  await settle();
  assert.deepEqual(asked.map((x) => x.name), ["a", "b"]);
  asked[1].give();
  await settle();
  assert.equal(got, "blob:1");
  pics.forget("a");
  assert.deepEqual(dropped, ["blob:0"]);
  pics.load("a", fetch("a"), () => {});
  assert.equal(asked.length, 3, "a forgotten picture is fetched again");
});

test("pictures: over the bound, one still shown stays", async () => {
  const { pics, asked, fetch, dropped } = fakePictures({ keepBytes: 10 });
  pics.load("a", fetch("a"), () => {});
  pics.load("b", fetch("b"), () => {});
  asked[0].give();
  asked[1].give();
  await settle();
  assert.deepEqual(dropped, []);
});

test("with the switch off there is nothing of Social to see", () => {
  // Every way in sits inside a block that only the switch opens.
  const blocks = (text) => {
    const out = [];
    for (let at = text.indexOf("{#if S.socialOn}"); at >= 0; at = text.indexOf("{#if S.socialOn}", at + 1)) {
      const tags = /\{#if |\{\/if\}/g;
      tags.lastIndex = at;
      let depth = 0;
      for (let m; (m = tags.exec(text)); ) {
        depth += m[0] === "{/if}" ? -1 : 1;
        if (!depth) {
          out.push([at, m.index]);
          break;
        }
      }
    }
    return out;
  };
  for (const f of ["MobileShell.svelte", "ChannelList.svelte", "GuildRail.svelte"]) {
    const text = src(f);
    const inside = blocks(text);
    const ways = [...text.matchAll(/openSocial\(\)|openTab\("social"\)/g)];
    assert.ok(ways.length > 0, `${f} has no way in`);
    for (const w of ways) assert.ok(inside.some(([a, b]) => w.index > a && w.index < b), `${f}: ${w[0]} is offered without the switch`);
  }
  assert.match(src("lib/state.svelte.js"), /socialOn: false/);
});
