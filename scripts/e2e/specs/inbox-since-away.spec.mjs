// "Since you were away" is part of the Inbox's one list, and survives being
// used. It used to be a card in the feed, then a block above the Inbox's list
// that repeated what the list said. Now a guild you were away from is one
// group: its header says how long and how much, what was aimed at you is the
// group's rows, and the unread channels with nothing aimed at you are chips.
// Going somewhere ticks that item and keeps it; the summary goes once
// everything on it has been visited, or when it is cleared. Nothing is listed
// twice, the filters fit a phone, and the list updates by itself.
import { test } from "../harness.mjs";

const HOUR = 3600_000;
const GUILD = "The Foundry";

// Bashir last read every channel of the guild six hours ago, then Alice wrote
// in three of them and named him once. Returns his page, open on the guild.
async function awayFromGuild({ world, waitFor, step }, open = {}) {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: GUILD, members: [alice, bashir], channels: ["forge", "lounge"] });
  const general = g.allChannels.find((c) => c.name === "general").id;
  const { forge, lounge } = g.channels;

  step("Bashir read the whole guild six hours ago");
  const then = Date.now() - 6 * HOUR;
  for (const c of g.allChannels) await bashir.rpc("MarkRead", c.id, then);

  step("and since then Alice has been busy");
  await alice.send(general, "@Bashir the forge is lit, come and look");
  await alice.send(forge, "first pour of the morning");
  await alice.send(forge, "second pour, cleaner");
  await alice.send(lounge, "kettle is on");
  for (const [ch, t] of [[general, "the forge is lit"], [forge, "second pour"], [lounge, "kettle is on"]]) {
    await bashir.waitForMessage(ch, (m) => m.content.includes(t));
  }
  await waitFor(async () => ((await bashir.rpc("Inbox", [], 0, 50, false))?.entries || []).length > 0, {
    timeout: 30000,
    message: "the mention to reach Bashir's inbox",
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
  b.fixture = { alice, bashir, g, general, forge, lounge };
  return b;
}

// The guild's group in the list; `.away` while its summary is live.
const group = (b) => b.dialog().getByRole("region", { name: GUILD });
const awayGroup = (b) => b.dialog().locator("section.group.away");
const chip = (b, name) => group(b).locator(".chip").filter({ hasText: name });
const hit = (b) => group(b).locator(".row").filter({ hasText: "the forge is lit" });
const hasClass = async (loc, c) => new RegExp(`\\b${c}\\b`).test((await loc.getAttribute("class")) || "");

// Nothing is listed twice: one group for the guild, one row for the mention,
// and no channel both as a row's channel and as a chip.
async function assertNoDuplicates(b, assert) {
  assert.equal(await group(b).count(), 1, "one group for the guild");
  assert.equal(await b.dialog().getByText("the forge is lit").count(), 1, "the mention is listed once");
  assert.equal(await b.dialog().getByText(GUILD, { exact: true }).count(), 1, "the guild is named once");
  assert.equal(await b.dialog().getByText("Since you were away").count(), 0, "no summary block over the list");
}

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

test("the Inbox's away summary stays while you visit what it lists, and goes once all of it is visited", async (t) => {
  const { assert, step, waitFor } = t;
  const b = await awayFromGuild(t);

  step("the Inbox opens with the guild as one group: header, the mention as a row, chips for the rest");
  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  await hit(b).waitFor({ timeout: 20000 });
  const meta = await group(b).locator(".gmeta").innerText();
  assert.match(meta, /^Away 6h · 4 new · 1 mention$/, "the header carries the summary");
  assert.equal(await group(b).locator(".gicon").count(), 1, "the guild has its icon");
  const names = await group(b).locator(".chip .cname").allTextContents();
  assert.deepEqual([...names].sort(), ["forge", "lounge"], "a chip per unread channel that has no row of its own");
  assert.match(await hit(b).innerText(), /Alice\s+mentioned you in\s+#general/, "the row says who, what and where");
  await assertNoDuplicates(b, assert);
  assert.equal(await b.dialog().getByRole("button", { name: /refresh/i }).count(), 0, "no Refresh button");
  assert.equal(await b.page.getByRole("button", { name: "Mark all read" }).count(), 1, "one Mark all read");

  step("a chip takes him to #forge; back in the Inbox, #forge is ticked and the rest are not");
  await chip(b, "forge").getByRole("button").click();
  await landedIn(b, waitFor, "forge");
  await b.waitForMessage("second pour");
  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 10000 });
  assert.ok(await hasClass(chip(b, "forge"), "done"), "#forge is marked visited");
  assert.ok(!(await hasClass(chip(b, "lounge"), "done")), "#lounge is not");
  assert.ok(!(await hasClass(hit(b), "visited")), "nor the mention");

  step("the mention lands on the message in #general and is ticked");
  await hit(b).click();
  await landedIn(b, waitFor, "general");
  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 10000 });
  assert.ok(await hasClass(hit(b), "visited"), "the mention is marked visited");
  assert.ok(await hasClass(chip(b, "forge"), "done"), "and #forge still is");
  await assertNoDuplicates(b, assert);

  step("the last one, #lounge, and the summary is gone by itself; the mention stays in the list");
  await chip(b, "lounge").getByRole("button").click();
  await landedIn(b, waitFor, "lounge");
  await openInbox(b);
  await awayGroup(b).waitFor({ state: "detached", timeout: 10000 });
  await hit(b).waitFor({ timeout: 10000 });
  assert.equal(await group(b).locator(".chip").count(), 0, "no chips left");
  assert.equal(await group(b).locator(".gmeta").count(), 0, "the header no longer says away");
  await assertNoDuplicates(b, assert);
  assert.deepEqual(b.errors, [], "no page errors");
});

test("clearing a guild's away summary removes it for good, and the open Inbox updates by itself", async (t) => {
  const { assert, step } = t;
  const b = await awayFromGuild(t);
  const { alice, bashir, lounge } = b.fixture;

  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  step("he clears it: the summary goes, the mention stays");
  await group(b).getByRole("button", { name: `Clear ${GUILD} from the summary` }).click();
  await awayGroup(b).waitFor({ state: "detached", timeout: 10000 });
  await hit(b).waitFor({ timeout: 10000 });

  step("a new mention arrives while the Inbox is open, and appears without anything being pressed");
  await alice.send(lounge, "@Bashir tea is ready when you are");
  await bashir.waitForMessage(lounge, (m) => m.content.includes("tea is ready"));
  const fresh = group(b).locator(".row").filter({ hasText: "tea is ready" });
  await fresh.waitFor({ timeout: 20000 });
  assert.equal(await fresh.count(), 1, "listed once");
  assert.ok(await hasClass(fresh, "unread"), "and unread");
  assert.equal((await group(b).locator(".row").allInnerTexts()).findIndex((x) => x.includes("tea is ready")), 0, "newest first");
  await assertNoDuplicates(b, assert);

  step("it stays cleared across going somewhere and opening the Inbox again");
  await b.closeModals();
  await b.openChannel("forge");
  await b.waitForMessage("second pour");
  await openInbox(b);
  await hit(b).waitFor({ timeout: 10000 });
  assert.equal(await awayGroup(b).count(), 0, "not back");
  assert.deepEqual(b.errors, [], "no page errors");
});

// Every filter is on screen and whole at a phone's width. The row used to
// scroll sideways and the fifth label was cut to "E…".
async function assertFiltersFit(b, assert, want) {
  const fit = await b.dialog().getByRole("radiogroup", { name: "Filter the inbox" }).evaluate((el) => {
    const vw = document.documentElement.clientWidth;
    const box = el.getBoundingClientRect();
    return {
      vw,
      left: box.left,
      right: box.right,
      overflow: el.scrollWidth - el.clientWidth,
      scrollers: [el, el.parentElement].filter((n) => /auto|scroll/.test(getComputedStyle(n).overflowX)).length,
      segs: [...el.querySelectorAll('[role="radio"]')].map((r) => {
        const b = r.getBoundingClientRect();
        return { text: r.textContent.trim(), name: r.getAttribute("aria-label") || r.textContent.trim(), left: b.left, right: b.right, cut: r.scrollWidth - r.clientWidth };
      }),
    };
  });
  assert.deepEqual(fit.segs.map((s) => s.name), want, "every filter is there, by its full name");
  assert.ok(fit.left >= 0 && fit.right <= fit.vw, `the control is inside the screen (${fit.left}..${fit.right} of ${fit.vw})`);
  assert.ok(fit.overflow <= 0, `the control does not overflow (${fit.overflow}px)`);
  assert.equal(fit.scrollers, 0, "and is not a sideways scroller");
  for (const s of fit.segs) {
    assert.ok(s.left >= 0 && s.right <= fit.vw, `"${s.text}" is on screen`);
    assert.ok(s.cut <= 0, `"${s.text}" is not cut (${s.cut}px)`);
  }
  const doc = await b.page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  assert.ok(doc <= 0, "the page does not scroll sideways");
}

test("on a phone the Inbox tab is the same one list, and its filters fit the screen", async (t) => {
  const { assert, step } = t;
  const b = await awayFromGuild(t, { viewport: "phone" });
  const { alice } = b.fixture;

  step("the Inbox tab: one group, the mention once, chips for the rest");
  await openInbox(b);
  await awayGroup(b).waitFor({ timeout: 20000 });
  await hit(b).waitFor({ timeout: 20000 });
  await assertNoDuplicates(b, assert);
  assert.equal(await b.dialog().getByRole("button", { name: /refresh/i }).count(), 0, "no Refresh button");
  await assertFiltersFit(b, assert, ["Everything", "Mentions", "Replies", "Alert words", "Events"]);

  step("tapping the mention lands in #general");
  await hit(b).click();
  await b.waitForMessage("the forge is lit");

  step("the guild's owner has a sixth filter, and on the smallest phone all six still fit");
  const a = await alice.open({ viewport: "phoneSmall" });
  await openInbox(a);
  await assertFiltersFit(a, assert, ["Everything", "Mentions", "Replies", "Alert words", "Events", "Moderation"]);
  assert.deepEqual(b.errors, [], "no page errors");
});
