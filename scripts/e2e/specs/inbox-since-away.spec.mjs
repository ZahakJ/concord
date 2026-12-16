// The Inbox is one calm list that is meant to be worked through.
//
// What still wants you is on top, grouped by guild; what you have dealt with
// is "Earlier". "Since you were away" is part of that list: a guild you were
// away from says so beside its name, what was aimed at you is the group's
// rows, and the unread channels with nothing aimed at you are one line of
// text. Going somewhere ticks that item and keeps it; the summary goes once
// everything on it has been visited, or when it is cleared.
//
// Proved here: nothing is listed twice; there are no tabs, no chips and no
// Refresh; the list updates by itself; a row can be cleared (a key, or a
// swipe on a phone), answered in place with a real reply, and opened, with
// Back returning to the same place in the list; and the two "reached zero"
// moments play, except under reduced motion.
import { test, sleep } from "../harness.mjs";

const HOUR = 3600_000;
const GUILD = "The Foundry";

// Bashir last read every channel of the guild six hours ago. Since then Alice
// wrote in three of them and named him in #forge (and `extra` more times in
// #lounge, newest last). Returns his page, open on #general.
async function awayFromGuild({ world, waitFor, step }, { open = {}, extra = 0 } = {}) {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: GUILD, members: [alice, bashir], channels: ["forge", "lounge"] });
  const general = g.allChannels.find((c) => c.name === "general").id;
  const { forge, lounge } = g.channels;

  step("Bashir read the whole guild six hours ago");
  const then = Date.now() - 6 * HOUR;
  for (const c of g.allChannels) await bashir.rpc("MarkRead", c.id, then);

  step("and since then Alice has been busy");
  await alice.send(general, "morning all");
  const mention = await alice.send(forge, "@Bashir the forge is lit, come and look");
  await alice.send(forge, "second pour, cleaner");
  await alice.send(lounge, "kettle is on");
  const more = [];
  for (let i = 1; i <= extra; i++) more.push(await alice.send(lounge, `@Bashir note ${String(i).padStart(2, "0")} from the lounge`));
  for (const [ch, t] of [[general, "morning all"], [forge, "second pour"], [lounge, extra ? `note ${String(extra).padStart(2, "0")}` : "kettle is on"]]) {
    await bashir.waitForMessage(ch, (m) => m.content.includes(t));
  }
  await waitFor(async () => ((await bashir.rpc("Inbox", [], 0, 50, false))?.entries || []).length >= 1 + extra, {
    timeout: 30000,
    message: "the mentions to reach Bashir's inbox",
  });

  // The page keeps its own copy of the marks and starts from it, so it is
  // written as a page closed six hours ago would have left it.
  const iso = new Date(then).toISOString();
  const marks = Object.fromEntries(g.allChannels.map((c) => [c.id, iso]));
  await bashir.rpc("WritePageValues", { "concord.lastRead": JSON.stringify(marks) }, []);
  const b = await bashir.open(open);
  if (!b.isPhone) {
    await waitFor(async () => (await b.composer().getAttribute("placeholder"))?.includes("general"), {
      message: "the app to land in #general",
    });
  }
  b.fixture = { alice, bashir, g, general, forge, lounge, mention, more };
  return b;
}

const list = (b) => b.dialog().locator('[data-list="inbox"]');
// The guild's group in the list; `.away` while its summary is live.
const group = (b) => b.dialog().getByRole("region", { name: GUILD });
const awayGroup = (b) => b.dialog().locator("section.group.away");
const earlier = (b) => b.dialog().getByRole("region", { name: "Earlier" });
const chan = (b, name) => group(b).locator(".also .ch").filter({ hasText: `#${name}` });
const rowOf = (b, text) => b.dialog().locator(".item").filter({ hasText: text });
const hit = (b) => rowOf(b, "the forge is lit");
const hasClass = async (loc, c) => new RegExp(`\\b${c}\\b`).test((await loc.getAttribute("class")) || "");
const selected = (b) => b.dialog().locator(".item.sel");

async function openInbox(b) {
  await b.closeModals();
  await b.phoneHome();
  await b.page.getByRole("button", { name: /^Inbox/ }).first().click();
  await b.dialog().waitFor({ timeout: 10000 });
}

async function landedIn(b, waitFor, name) {
  await waitFor(async () => (await b.composer().getAttribute("placeholder"))?.includes(name), {
    message: `the composer to target #${name}`,
  });
}

// Nothing is listed twice: one group for the guild, one row for the mention.
async function assertNoDuplicates(b, assert) {
  assert.ok((await group(b).count()) <= 1, "at most one group for the guild");
  assert.equal(await b.dialog().getByText("the forge is lit").count(), 1, "the mention is listed once");
}

// The look the owner asked for, as far as a test can hold it: no tabs or
// segmented control, no Refresh, and every control in the list drawn as text:
// no ground, no border, no rounded box.
async function assertCalm(b, assert) {
  assert.equal(await b.dialog().getByRole("radiogroup").count(), 0, "no segmented control");
  assert.equal(await b.dialog().getByRole("tablist").count(), 0, "no tabs");
  assert.equal(await b.dialog().getByRole("button", { name: /refresh/i }).count(), 0, "no Refresh button");
  const boxed = await b.dialog().evaluate((dlg) => {
    const bad = [];
    const clear = (c) => !c || c === "transparent" || /rgba\(\s*\d+,\s*\d+,\s*\d+,\s*0\s*\)/.test(c);
    for (const el of dlg.querySelectorAll(".inboxbody button, .markall, .ghead, .group, .item, .row-in, .also, .caught")) {
      const cs = getComputedStyle(el);
      const isRowGround = el.classList.contains("row-in"); // the row's own ground, the dialog's colour, so a swipe covers the cue
      const framed = ["Top", "Right", "Bottom", "Left"].some((s) => parseFloat(cs[`border${s}Width`]) > 0 && cs[`border${s}Style`] !== "none");
      if (framed || (!isRowGround && !clear(cs.backgroundColor)) || cs.boxShadow !== "none") {
        bad.push(`${el.className}: bg ${cs.backgroundColor}, border ${cs.borderTopWidth}, shadow ${cs.boxShadow}`);
      }
    }
    return bad;
  });
  assert.deepEqual(boxed, [], "nothing in the list is a pill or a box");
  const side = await b.page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  assert.ok(side <= 0, "the page does not scroll sideways");
}

// Records, from now on, whether the two "reached zero" moments were drawn.
async function watchZero(b) {
  await b.page.evaluate(() => {
    window.__zero = { ghost: 0, arrive: 0 };
    const look = (n) => {
      if (!(n instanceof Element)) return;
      if (n.matches(".gone") || n.querySelector(".gone")) window.__zero.ghost++;
      if (n.matches(".caught.arrive") || n.querySelector(".caught.arrive")) window.__zero.arrive++;
    };
    new MutationObserver((ms) => {
      for (const m of ms) {
        m.addedNodes.forEach(look);
        if (m.type === "attributes") look(m.target);
      }
    }).observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class"] });
  });
}
const zero = (b) => b.page.evaluate(() => window.__zero);

// A finger dragged from the middle of `locator` by `dx` px, over CDP so the
// page gets real touch (and pointer) events. `hold` stops before lifting, to
// look at the row mid-swipe.
async function swipe(b, locator, dx, { steps = 8, hold = false, at = 0.5 } = {}) {
  const box = await locator.boundingBox();
  if (!box) throw new Error("swipe: the target has no box");
  const x = box.x + box.width * at;
  const y = box.y + Math.min(24, box.height / 2);
  b.cdp ||= await b.ctx.newCDPSession(b.page);
  await b.cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
  for (let i = 1; i <= steps; i++) {
    await b.cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x: x + (dx * i) / steps, y }] });
    await sleep(16);
  }
  const lift = async () => {
    // A finger that rests before lifting: the release is judged on distance.
    await sleep(120);
    await b.cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  };
  if (hold) return lift;
  await lift();
}

test("the Inbox's away summary stays while you visit what it lists, and goes once all of it is visited", async (t) => {
  const { assert, step, waitFor } = t;
  const b = await awayFromGuild(t);
  const { alice } = b.fixture;

  step("the Inbox opens with the guild as one group: its name and summary, the mention as a row, the rest as a line of text");
  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  await hit(b).waitFor({ timeout: 20000 });
  assert.match((await group(b).locator(".gmeta").innerText()).trim(), /^away 6h · 4 new · 1 mention$/, "the header carries the summary");
  assert.match((await group(b).locator(".also").innerText()).replace(/\s+/g, " ").trim(), /^Also new in #(general|lounge) \(1\), ?#(general|lounge) \(1\)$/, "the other channels are one line of text");
  assert.equal(await chan(b, "forge").count(), 0, "a channel whose mention is a row is not also listed");
  assert.match(await hit(b).innerText(), /Alice\s+mentioned you in\s+#forge/, "the row says who, what and where");
  assert.ok(await hasClass(hit(b), "unread"), "and is unread");
  await assertNoDuplicates(b, assert);
  await assertCalm(b, assert);
  assert.equal(await b.page.getByRole("button", { name: "Mark all read" }).count(), 1, "one Mark all read");

  step("a channel's name takes him to #lounge; Back returns to the Inbox, and #lounge is ticked");
  await chan(b, "lounge").click();
  await landedIn(b, waitFor, "lounge");
  await b.waitForMessage("kettle is on");
  await b.page.keyboard.press("Alt+ArrowLeft");
  await awayGroup(b).waitFor({ timeout: 10000 });
  assert.ok(await hasClass(chan(b, "lounge"), "done"), "#lounge is marked visited");
  assert.ok(!(await hasClass(chan(b, "general"), "done")), "#general is not");

  step("the mention lands on the message in #forge; read now, it is under Earlier and the summary is still there");
  await hit(b).locator(".row-main").click();
  await landedIn(b, waitFor, "forge");
  await b.waitForMessage("the forge is lit");
  await openInbox(b);
  await earlier(b).locator(".item").filter({ hasText: "the forge is lit" }).waitFor({ timeout: 15000 });
  assert.equal(await awayGroup(b).count(), 1, "the summary stays for what is left");
  assert.ok(await hasClass(chan(b, "lounge"), "done"), "and #lounge still is ticked");
  await assertNoDuplicates(b, assert);

  step("the last one, #general, and the summary is gone by itself; the mention stays in the list");
  await chan(b, "general").click();
  await landedIn(b, waitFor, "general");
  await openInbox(b);
  await awayGroup(b).waitFor({ state: "detached", timeout: 10000 });
  await b.dialog().getByText("You're all caught up").waitFor({ timeout: 10000 });
  await assertNoDuplicates(b, assert);
  await assertCalm(b, assert);
  assert.equal(await b.dialog().getByRole("button", { name: "Recent moderation" }).count(), 0, "no moderation link for a member");

  step("the guild's owner reaches the moderation record from a link, and comes back");
  const a = await alice.open();
  await openInbox(a);
  await a.dialog().getByRole("button", { name: "Recent moderation" }).click();
  await a.dialog().getByRole("button", { name: "Inbox" }).waitFor({ timeout: 10000 });
  await a.dialog().locator('[data-list="moderation"] .item, .empty').first().waitFor({ timeout: 15000 });
  await a.dialog().getByRole("button", { name: "Inbox" }).click();
  await a.dialog().getByRole("button", { name: "Recent moderation" }).waitFor({ timeout: 10000 });
  assert.deepEqual(b.errors, [], "no page errors");
});

test("the Inbox by keyboard: j and k move, e clears, r replies in place, Enter opens and Back returns to the same row", async (t) => {
  const { assert, step, waitFor } = t;
  const b = await awayFromGuild(t, { extra: 12 });
  const { alice, bashir, lounge, more } = b.fixture;

  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  await rowOf(b, "note 12").waitFor({ timeout: 20000 });
  const fresh = () => group(b).locator(".item.unread");
  assert.equal(await fresh().count(), 13, "thirteen things aimed at him");

  step("j selects the first row, j the next, k goes back");
  await b.page.keyboard.press("j");
  assert.match(await selected(b).innerText(), /note 12/, "j takes the newest");
  await b.page.keyboard.press("j");
  assert.match(await selected(b).innerText(), /note 11/, "j moves down");
  await b.page.keyboard.press("k");
  assert.match(await selected(b).innerText(), /note 12/, "k moves up");
  assert.equal(await selected(b).count(), 1, "one row is selected");

  step("e clears it: it is under Earlier, read, and the selection is on the next row");
  await b.page.keyboard.press("e");
  await earlier(b).locator(".item").filter({ hasText: "note 12" }).waitFor({ timeout: 10000 });
  assert.equal(await fresh().count(), 12, "one fewer to deal with");
  assert.match(await selected(b).innerText(), /note 11/, "the selection moved to the next row");
  assert.equal(await b.dialog().getByText("note 12 from").count(), 1, "the cleared row is listed once");

  step("r opens a reply under the row; Escape closes the reply and not the Inbox");
  await b.page.keyboard.press("r");
  const field = b.dialog().getByRole("textbox", { name: "Reply to Alice" });
  await field.waitFor({ timeout: 10000 });
  await waitFor(() => field.evaluate((el) => el === document.activeElement), { message: "the reply field to take focus" });
  await b.page.keyboard.press("Escape");
  await field.waitFor({ state: "detached", timeout: 10000 });
  assert.equal(await list(b).count(), 1, "the Inbox is still open");

  step("r again, a line, Enter: it is sent as a real reply to that message, and the row is cleared");
  await b.page.keyboard.press("r");
  await field.waitFor({ timeout: 10000 });
  await waitFor(() => field.evaluate((el) => el === document.activeElement), { message: "the reply field to take focus" });
  await b.page.keyboard.type("on my way, save me a cup");
  await b.page.keyboard.press("Enter");
  const sent = await alice.waitForMessage(lounge, (m) => m.content === "on my way, save me a cup");
  assert.equal(sent.replyTo, more[10].id, "a reply to the message the row was about");
  assert.equal(sent.sender, bashir.fingerprint, "from Bashir");
  await earlier(b).locator(".item").filter({ hasText: "note 11" }).waitFor({ timeout: 10000 });
  await field.waitFor({ state: "detached", timeout: 10000 });
  assert.equal(await fresh().count(), 11, "answering it dealt with it");

  step("a new mention arrives while the Inbox is open, and appears without anything being pressed");
  await alice.send(lounge, "@Bashir tea is ready when you are");
  await rowOf(b, "tea is ready").waitFor({ timeout: 20000 });
  assert.ok(await hasClass(rowOf(b, "tea is ready"), "unread"), "unread");
  assert.equal((await fresh().allInnerTexts()).findIndex((x) => x.includes("tea is ready")), 0, "and first");

  step("well down the list, Enter opens the row in its conversation; Back returns to the same row at the same scroll");
  for (let i = 0; i < 9; i++) await b.page.keyboard.press("j");
  const was = (await selected(b).innerText()).match(/note \d+/)?.[0];
  assert.ok(was, "a row far down is selected");
  const scrollTop = () => list(b).evaluate((el) => el.scrollTop);
  const before = await scrollTop();
  assert.ok(before > 0, `the list has scrolled (${before})`);
  await b.page.keyboard.press("Enter");
  await landedIn(b, waitFor, "lounge");
  await b.waitForMessage(`@Bashir ${was} from the lounge`);
  await b.page.keyboard.press("Alt+ArrowLeft");
  await list(b).waitFor({ timeout: 10000 });
  await waitFor(async () => Math.abs((await scrollTop()) - before) <= 2, { message: `the list to be back at ${before}` });
  assert.match(await selected(b).innerText(), new RegExp(was), "the same row is selected");
  assert.deepEqual(b.errors, [], "no page errors");
});

test("reaching zero: a guild's group and then the whole Inbox, each with its moment", async (t) => {
  const { assert, step } = t;
  const b = await awayFromGuild(t);

  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  await hit(b).waitFor({ timeout: 20000 });
  await watchZero(b);

  step("the mention is cleared from its row; the guild still has its summary");
  await hit(b).hover();
  await hit(b).getByRole("button", { name: "Clear", exact: true }).click();
  await earlier(b).locator(".item").filter({ hasText: "the forge is lit" }).waitFor({ timeout: 10000 });
  assert.equal(await awayGroup(b).count(), 1, "the summary is still there");
  assert.deepEqual(await zero(b), { ghost: 0, arrive: 0 }, "nothing has reached zero yet");

  step("clearing the summary empties the guild and the Inbox: both moments play, and are over inside half a second");
  await group(b).getByRole("button", { name: `Clear ${GUILD} from the summary` }).click();
  await awayGroup(b).waitFor({ state: "detached", timeout: 10000 });
  await b.dialog().getByText("You're all caught up").waitFor({ timeout: 10000 });
  const z = await zero(b);
  assert.ok(z.ghost >= 1, "the guild's group left its tick");
  assert.ok(z.arrive >= 1, "the caught-up tick was drawn");
  await sleep(700);
  assert.equal(await b.dialog().locator(".gone").count(), 0, "the group's moment is over");
  assert.equal(await b.dialog().locator(".caught.arrive").count(), 0, "and the Inbox's");
  const longest = await b.dialog().evaluate((el) => Math.max(0, ...el.getAnimations({ subtree: true }).map((a) => a.effect?.getComputedTiming().endTime || 0)));
  assert.ok(longest <= 400, `nothing in the Inbox animates for more than 400ms (${longest})`);

  step("it stays cleared across going somewhere and opening the Inbox again");
  await b.closeModals();
  await b.openChannel("lounge");
  await b.waitForMessage("kettle is on");
  await openInbox(b);
  await earlier(b).locator(".item").filter({ hasText: "the forge is lit" }).waitFor({ timeout: 10000 });
  assert.equal(await awayGroup(b).count(), 0, "not back");
  assert.deepEqual(b.errors, [], "no page errors");
});

test("reduced motion: reaching zero draws nothing that moves", async (t) => {
  const { assert, step } = t;
  const b = await awayFromGuild(t, { open: { reducedMotion: true } });

  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  await hit(b).waitFor({ timeout: 20000 });
  assert.equal(await b.page.evaluate(() => document.documentElement.dataset.motion), "reduced", "the app is in reduced motion");
  await watchZero(b);

  step("the row and then the summary are cleared");
  await b.page.keyboard.press("j");
  await b.page.keyboard.press("e");
  await earlier(b).locator(".item").filter({ hasText: "the forge is lit" }).waitFor({ timeout: 10000 });
  await group(b).getByRole("button", { name: `Clear ${GUILD} from the summary` }).click();
  await awayGroup(b).waitFor({ state: "detached", timeout: 10000 });
  await b.dialog().getByText("You're all caught up").waitFor({ timeout: 10000 });
  assert.deepEqual(await zero(b), { ghost: 0, arrive: 0 }, "neither moment was drawn");
  // Keyframe animations: a colour easing on a control that just went disabled is a transition, and stays.
  const running = await b.dialog().evaluate((el) => el.getAnimations({ subtree: true }).filter((a) => a.animationName).map((a) => a.animationName));
  assert.deepEqual(running, [], "and nothing in the Inbox is animating");
  assert.deepEqual(b.errors, [], "no page errors");
});

test("on a phone: swipe a row aside to clear it, the other way to reply, and Back returns to the Inbox tab where it was", async (t) => {
  const { assert, step, waitFor } = t;
  const b = await awayFromGuild(t, { open: { viewport: "phone" }, extra: 12 });
  const { alice, bashir, lounge, more } = b.fixture;

  step("the Inbox tab: the same one list");
  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  await rowOf(b, "note 12").waitFor({ timeout: 20000 });
  await assertNoDuplicates(b, assert);
  await assertCalm(b, assert);
  const fresh = () => group(b).locator(".item.unread");
  assert.equal(await fresh().count(), 13, "thirteen things aimed at him");

  step("a short swipe springs back and clears nothing");
  await swipe(b, rowOf(b, "note 12"), -40);
  await sleep(400);
  assert.equal(await fresh().count(), 13, "still thirteen");
  assert.equal(await rowOf(b, "note 12").locator(".row-in").evaluate((el) => getComputedStyle(el).transform), "none", "the row is back in place");

  step("a long swipe: the row follows the finger and says Clear, then leaves; it is under Earlier, read");
  const lift = await swipe(b, rowOf(b, "note 12"), -200, { hold: true });
  const mid = await rowOf(b, "note 12").evaluate((el) => ({
    armed: el.dataset.swipe,
    x: new DOMMatrix(getComputedStyle(el.querySelector(".row-in")).transform).m41,
    cue: Number(getComputedStyle(el.querySelector(".cue-clear")).opacity),
  }));
  assert.equal(mid.armed, "armed", "past the threshold it is armed");
  assert.ok(mid.x <= -190, `the row moved with the finger (${mid.x})`);
  assert.ok(mid.cue > 0.9, "the cue is showing");
  await lift();
  await earlier(b).locator(".item").filter({ hasText: "note 12" }).waitFor({ timeout: 10000 });
  assert.equal(await fresh().count(), 12, "one fewer");
  assert.equal(await b.dialog().getByText("note 12 from").count(), 1, "listed once");

  step("a swipe the other way opens a reply under the row; a swipe on the reply puts it away");
  await swipe(b, rowOf(b, "note 11"), 140);
  const field = b.dialog().getByRole("textbox", { name: "Reply to Alice" });
  await field.waitFor({ timeout: 10000 });
  assert.equal(await fresh().count(), 12, "opening a reply clears nothing");
  await swipe(b, b.dialog().locator("form.reply"), -220);
  await field.waitFor({ state: "detached", timeout: 10000 });

  step("again, and this time it is sent: a real reply to that message");
  await swipe(b, rowOf(b, "note 11"), 140);
  await field.waitFor({ timeout: 10000 });
  await field.fill("on my way, save me a cup");
  await b.dialog().getByRole("button", { name: "Send" }).tap();
  const sent = await alice.waitForMessage(lounge, (m) => m.content === "on my way, save me a cup");
  assert.equal(sent.replyTo, more[10].id, "a reply to the message the row was about");
  assert.equal(sent.sender, bashir.fingerprint, "from Bashir");
  await earlier(b).locator(".item").filter({ hasText: "note 11" }).waitFor({ timeout: 10000 });

  step("scrolled down, a tap opens a row in its conversation; Back returns to the Inbox tab at the same scroll");
  const scroller = () =>
    list(b).evaluateHandle((el) => {
      for (let n = el; n && n !== document.body; n = n.parentElement) {
        if (/auto|scroll/.test(getComputedStyle(n).overflowY) && n.scrollHeight > n.clientHeight + 1) return n;
      }
      return el;
    });
  await (await scroller()).evaluate((el) => (el.scrollTop = 260));
  await sleep(200);
  const before = await (await scroller()).evaluate((el) => el.scrollTop);
  assert.ok(before > 100, `the page has scrolled (${before})`);
  await rowOf(b, "note 04").locator(".row-main").tap();
  await b.waitForMessage("@Bashir note 04 from the lounge");
  await b.page.getByRole("button", { name: "Back to channels" }).tap();
  await list(b).waitFor({ timeout: 10000 });
  await waitFor(async () => Math.abs((await (await scroller()).evaluate((el) => el.scrollTop)) - before) <= 2, {
    message: `the Inbox to be back at ${before}`,
  });
  assert.ok(await b.page.locator('nav[aria-label="Sections"]').isVisible(), "with the tab bar under it");
  assert.deepEqual(b.errors, [], "no page errors");
});
