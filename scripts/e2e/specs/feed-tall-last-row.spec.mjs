// A phone reading a channel of long daily digests (#radar: a bot's post of
// links, a day apart). A long message folds behind "Show more" a frame after
// it mounts, and the window had already measured it at its full length: the
// height it kept was some 2,000px too tall, so a scroll put the window's end
// at the next day divider and left the screen under "Today" blank, the new
// digest never drawn and "Jump to latest" offered over nothing.
import { test, sleep } from "../harness.mjs";

// The history before the new post is moved back a day as the page receives
// it, so the post opens a new day the way a daily bot post does: Today, then
// New, then the post. Only the page's copy changes; the core's is untouched.
const MARK = "RADAR";
async function yesterday(page) {
  await page.route("**/rpc", async (route) => {
    const body = route.request().postData() || "";
    if (!/"method":"Messages(Before)?"/.test(body)) return route.continue();
    const res = await route.fetch();
    const json = await res.json();
    const shift = (m) => {
      if (!m || typeof m.sent !== "string" || String(m.content || "").startsWith(MARK)) return;
      const d = /^(\d{4}-\d{2}-\d{2})(T.*)$/.exec(m.sent);
      if (!d) return;
      const prev = new Date(`${d[1]}T12:00:00Z`);
      prev.setUTCDate(prev.getUTCDate() - 1);
      m.sent = prev.toISOString().slice(0, 10) + d[2];
    };
    const list = Array.isArray(json.result) ? json.result : json.result?.messages;
    if (Array.isArray(list)) list.forEach(shift);
    await route.fulfill({ response: res, json });
  });
}

// Ten items, each two or three lines on a phone and a link: long enough to
// fold behind "Show more".
const digest = (tag) =>
  `${tag} digest\n\n` +
  Array.from(
    { length: 10 },
    (_, i) =>
      `**${i + 1}. Project ${i + 1}**: a sentence on why it matters to us, long enough to wrap twice on a phone. https://example.invalid/${tag.replace(/ /g, "-")}/${i + 1}`,
  ).join("\n\n");

// What the feed's viewport shows, sampled every 20px down its middle: each
// sample lands on a rendered item or on nothing (a spacer, the feed's own
// background). The longest run of nothing is the blank band.
const reading = () => {
  const f = document.querySelector(".feed");
  const r = f.getBoundingClientRect();
  let run = 0;
  let worst = 0;
  for (let y = r.top + 4; y < r.bottom - 4; y += 20) {
    const el = document.elementFromPoint(r.left + r.width / 2, y);
    const hit = el?.closest?.(
      "[data-msg-id], .day-divider, .system-msg, .feed-start, .new-divider, .older-loading, .pmsg, .empty, .feed-error",
    );
    if (hit && f.contains(hit)) run = 0;
    else worst = Math.max(worst, (run += 20));
  }
  return {
    st: Math.round(f.scrollTop),
    max: f.scrollHeight - f.clientHeight,
    blank: worst,
    post: [...f.querySelectorAll("[data-msg-id]")].some((e) => e.innerText.includes("RADAR digest")),
    jump: !!document.querySelector(".older-bar"),
    botPad: f.querySelector(".vs-bot")?.offsetHeight ?? -1,
  };
};

test("phone: a long post under Today and New is drawn when scrolled to", async ({ world, assert, step, shot, log }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Radar", members: [alice, bashir], channels: ["radar"] });
  const ch = g.channels.radar;
  for (let i = 1; i <= 4; i++) await alice.sendRaw(ch, digest(`old ${i}`));
  await bashir.waitForMessage(ch, (m) => m.content.startsWith("old 4 digest"), { timeout: 60000 });

  const b = await bashir.open({ viewport: { width: 412, height: 915 }, mobile: true });
  await yesterday(b.page);
  step("read the channel once, then leave it");
  await b.openChannel("radar", "Radar");
  await b.waitForMessage("old 4 digest");
  await b.settled();
  await sleep(800);
  await b.back();
  await b.page.locator(".channel").filter({ hasText: /radar/ }).first().waitFor({ state: "visible" });

  step("the next day's digest arrives while away");
  await alice.sendRaw(ch, digest(MARK));
  await bashir.waitForMessage(ch, (m) => m.content.startsWith(MARK));

  step("open it on NEW, scroll up a screen and back down, reading the screen at every step");
  await b.page.locator(".channel").filter({ hasText: /radar/ }).first().click();
  await b.settled();
  await b.page.locator(".feed .new-divider").waitFor({ timeout: 10000 });
  await sleep(1200);
  let worst = { blank: 0 };
  let blankShot = false;
  for (let i = 0; i < 40; i++) {
    await b.page.evaluate((y) => document.querySelector(".feed").scrollBy(0, y), i < 8 ? -160 : 160);
    await sleep(120);
    const r = await b.page.evaluate(reading);
    if (r.blank > worst.blank) worst = { ...r, step: i };
    if (r.blank >= 200 && !blankShot) {
      blankShot = true;
      await shot(b, `blank band at step ${i}`);
    }
    if (i >= 8 && r.st >= r.max - 2) break;
  }
  // And at rest, once whatever lands late has landed.
  await sleep(1200);
  const rest = await b.page.evaluate(reading);
  if (rest.blank > worst.blank) worst = { ...rest, step: "rest" };
  log(`worst: ${JSON.stringify(worst)}; at rest: ${JSON.stringify(rest)}`);
  await shot(b, "scrolled to the newest digest");
  // The feed's own bottom padding (the typing line) is under 60px of nothing.
  assert.ok(worst.blank < 200, `a ${worst.blank}px blank band in the feed: ${JSON.stringify(worst)}`);
  assert.ok(rest.post, `the new digest was never drawn: ${JSON.stringify(rest)}`);
  assert.ok(!rest.jump, `"Jump to latest" offered at the newest message: ${JSON.stringify(rest)}`);
});
