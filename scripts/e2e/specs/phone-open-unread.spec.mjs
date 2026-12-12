// Opening a channel with unread messages on a phone. The feed lands on the
// NEW divider with scrollIntoView, and it did so while the page was still
// sliding in: scrollIntoView scrolls every ancestor, sideways too, and the
// stack the page slides inside clips its overflow without being unscrollable.
// The divider sat off the right edge in the half-slid page, so the stack was
// scrolled to it and kept that offset once the page landed: the page stopped
// short of the left edge, a sliver of Home showing, the feed blank until a
// swipe. Both tests assert the page arrives flush and stays flush, with no
// ancestor scrolled sideways and the divider on screen.
import { test, sleep } from "../harness.mjs";

// Everything the reader would see as "where the page is": its box, and the
// sideways scroll of every ancestor up to the document.
const geometry = () => {
  const p = document.querySelector(".mshell .page");
  if (!p) return null;
  const scrolled = [];
  for (let n = p.parentElement; n; n = n.parentElement) {
    if (n.scrollLeft) scrolled.push(`${n.className || n.tagName}: ${n.scrollLeft}`);
  }
  const se = document.scrollingElement;
  if (se?.scrollLeft && !scrolled.length) scrolled.push(`scrollingElement: ${se.scrollLeft}`);
  const d = document.querySelector(".mshell .page .new-divider");
  const r = d?.getBoundingClientRect();
  return {
    x: Math.round(p.getBoundingClientRect().x),
    moving: p.classList.contains("moving"),
    transform: p.style.transform || "",
    scrolled,
    divider: r ? { x: Math.round(r.x), top: Math.round(r.top), bottom: Math.round(r.bottom) } : null,
    vh: innerHeight,
  };
};

// Taps the row and watches every frame of the slide that follows, recording
// any frame on which an ancestor of the page was scrolled sideways. On desktop
// Chromium that offset unwound by itself as the slide ended, so the final
// geometry alone does not catch the bug; this does.
async function tapAndWatch(a, row) {
  await a.page.evaluate(() => {
    window.__sideways = [];
    const t0 = performance.now();
    const frame = () => {
      const p = document.querySelector(".mshell .page");
      for (let n = p?.parentElement; n; n = n.parentElement) {
        if (n.scrollLeft) window.__sideways.push(`${Math.round(performance.now() - t0)}ms ${n.className || n.tagName}: ${n.scrollLeft}`);
      }
      if (document.scrollingElement?.scrollLeft) window.__sideways.push(`scrollingElement: ${document.scrollingElement.scrollLeft}`);
      if (performance.now() - t0 < 1500) requestAnimationFrame(frame);
    };
    requestAnimationFrame(frame);
  });
  await row.tap();
}

async function landsFlush(a, assert, what) {
  const { page } = a;
  // The slide is 320ms; give it a generous second, then require it at rest.
  await sleep(1600);
  const sideways = await page.evaluate(() => window.__sideways);
  assert.deepEqual(sideways, [], `${what}: the stack was scrolled sideways during the slide:\n${sideways.slice(0, 5).join("\n")}`);
  const g = await page.evaluate(geometry);
  assert.ok(g, "no conversation page");
  assert.deepEqual(g.scrolled, [], `${what}: an ancestor of the page was scrolled sideways: ${JSON.stringify(g)}`);
  assert.equal(g.x, 0, `${what}: the page stopped short of the left edge: ${JSON.stringify(g)}`);
  assert.ok(g.transform === "none" || g.transform === "", `${what}: the page kept a transform: ${JSON.stringify(g)}`);
  assert.ok(g.divider, `${what}: the NEW divider is not rendered`);
  // The divider has its own small inset; anything past it is the page offset.
  assert.ok(g.divider.x >= 0 && g.divider.x < 24, `${what}: the divider is offset sideways: ${JSON.stringify(g)}`);
  assert.ok(g.divider.bottom > 0 && g.divider.top < g.vh, `${what}: the divider is off screen: ${JSON.stringify(g)}`);
  // And it stays there: nothing settles it late or pulls it back.
  await sleep(600);
  const later = await page.evaluate(geometry);
  assert.equal(later.x, 0, `${what}: the page moved after landing: ${JSON.stringify(later)}`);
  assert.deepEqual(later.scrolled, [], `${what}: scrolled sideways after landing: ${JSON.stringify(later)}`);
}

async function setup(world) {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Pocket", members: [alice, bashir], channels: ["later"] });
  const chId = g.channels.later;
  const a = await alice.open({ viewport: "phone" });
  // Read the channel once, so it has a read point for the NEW divider to mark.
  await bashir.send(chId, "before you left");
  await a.openChannel("later", "Pocket");
  await a.waitForMessage("before you left");
  await a.settled();
  await a.back();
  await a.page.locator(".channel").filter({ hasText: /later/ }).first().waitFor({ state: "visible" });
  return { alice, bashir, a, chId };
}

async function burst(bashir, chId, n, tag) {
  for (let i = 1; i <= n; i++) await bashir.send(chId, `${tag} ${i} — enough lines to scroll the feed`);
}

const unreadRow = (a) => a.page.locator(".channel-row.unread").filter({ hasText: /later/ }).first();

test("phone: a channel with unread messages slides in flush to the left edge", async ({ world, assert, step }) => {
  const { alice, bashir, a, chId } = await setup(world);

  step("Thirty messages arrive while Alice is on Home");
  await burst(bashir, chId, 30, "missed");
  await alice.waitForMessage(chId, "missed 30 — enough lines to scroll the feed");
  await unreadRow(a).waitFor({ state: "visible", timeout: 45000 });

  step("Tap the unread channel: the page lands flush, the divider in view");
  await tapAndWatch(a, unreadRow(a).locator(".channel"));
  await landsFlush(a, assert, "open with unreads");

  step("Back, more arrive, and the same holds a second time");
  await a.back();
  await a.page.locator(".mshell .page.parked").waitFor({ state: "attached" });
  await burst(bashir, chId, 25, "again");
  await unreadRow(a).waitFor({ state: "visible", timeout: 45000 });
  await alice.waitForMessage(chId, "again 25 — enough lines to scroll the feed");
  await tapAndWatch(a, unreadRow(a).locator(".channel"));
  await landsFlush(a, assert, "second open with unreads");
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});

test("phone: opening an unread channel while messages are still arriving lands flush", async ({ world, assert, step }) => {
  const { alice, bashir, a, chId } = await setup(world);

  step("Twenty unread, then tap while more keep coming");
  await burst(bashir, chId, 20, "missed");
  await unreadRow(a).waitFor({ state: "visible", timeout: 45000 });
  await alice.waitForMessage(chId, "missed 20 — enough lines to scroll the feed");
  const more = burst(bashir, chId, 12, "during");
  await tapAndWatch(a, unreadRow(a).locator(".channel"));
  await more;
  await alice.waitForMessage(chId, "during 12 — enough lines to scroll the feed");
  await landsFlush(a, assert, "open while messages arrive");
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});
