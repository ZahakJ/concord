// The desktop sidebar (DM list or channel list) folds away and comes back:
// from the chat header's toggle, Ctrl/Cmd+B (Ctrl+Shift+B from a text box,
// where Ctrl+B is Bold), the grip on the left edge, or by dragging its edge to
// near nothing. The column closes smoothly — the conversation's left edge only
// ever moves one way and the header never shifts vertically — the state
// survives a reload, and under reduced motion it simply changes.
import { test } from "../harness.mjs";

const geo = (page) =>
  page.evaluate(() => {
    const r = (s) => {
      const e = document.querySelector(s);
      if (!e) return null;
      const b = e.getBoundingClientRect();
      return { x: b.x, y: b.y, w: b.width, h: b.height, r: b.right };
    };
    const slot = document.querySelector(".sb-slot");
    return {
      vw: innerWidth,
      chat: r("main.chat"),
      head: r(".chat-head .row.title"),
      composer: r("main.chat .composer"),
      slot: r(".sb-slot"),
      inert: !!slot?.inert,
      edge: r(".sb-edge"),
      overflowX: document.documentElement.scrollWidth > innerWidth + 1,
      transition: getComputedStyle(document.querySelector(".app")).transitionProperty,
    };
  });

// Clicks `act` and records main.chat's left edge and the title row's top on
// every frame until both settle.
async function track(page, act) {
  await page.evaluate(() => {
    window.__sbTrack = [];
    const t0 = performance.now();
    const tick = () => {
      const c = document.querySelector("main.chat").getBoundingClientRect();
      const h = document.querySelector(".chat-head .row.title").getBoundingClientRect();
      window.__sbTrack.push({ x: c.x, top: h.top });
      if (performance.now() - t0 < 700) requestAnimationFrame(tick);
    };
    requestAnimationFrame(tick);
  });
  await act();
  await page.waitForTimeout(800);
  return page.evaluate(() => window.__sbTrack);
}

function monotonic(assert, xs, dir, what) {
  for (let i = 1; i < xs.length; i++) {
    const d = (xs[i].x - xs[i - 1].x) * dir;
    assert.ok(d >= -0.5, `${what}: the chat's edge went back by ${-d}px at frame ${i}`);
  }
  const tops = new Set(xs.map((p) => Math.round(p.top)));
  assert.equal(tops.size, 1, `${what}: the header moved vertically (${[...tops]})`);
}

test("desktop: the sidebar folds away and comes back, and remembers", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir] });
  await world.dm(alice, bashir);

  for (const theme of ["dark", "light"]) {
    step(theme);
    const a = await alice.open({ viewport: "desktop", colorScheme: theme });
    const { page } = a;
    await a.prefs({ theme, sidebarHidden: false });
    await a.reload();
    await a.openDM("Bashir");
    await a.settled();
    const toggle = page.locator(".chat-head .sb-toggle");

    step(`${theme}: open, the toggle leads the header`);
    let g = await geo(page);
    assert.ok(g.slot.w >= 240, `the sidebar is ${g.slot.w} wide`);
    assert.ok(Math.abs(g.chat.x - g.slot.r) <= 1, "the chat starts where the sidebar ends");
    assert.equal(await toggle.getAttribute("aria-label"), "Hide sidebar");
    assert.equal(await toggle.getAttribute("aria-expanded"), "true");
    await toggle.hover();
    await waitFor(async () => /Hide sidebar\s+Ctrl\+B/.test((await page.locator(".app-tooltip.show").textContent().catch(() => "")) || ""), {
      message: "the toggle's tooltip naming the shortcut",
    });
    await shot(a, `${theme} dm open`);

    step(`${theme}: the header's toggle folds it, smoothly and without a jump`);
    const closing = await track(page, () => toggle.click());
    monotonic(assert, closing, -1, "closing");
    assert.ok(closing.length >= 4, `the close took ${closing.length} frames: not animated`);
    g = await geo(page);
    assert.ok(g.slot.w <= 0.5, `the closed column is ${g.slot.w} wide`);
    assert.ok(g.chat.x <= 0.5, `the chat starts at ${g.chat.x}`);
    assert.ok(g.inert, "the folded list can still take focus");
    assert.ok(!g.overflowX, "the page scrolls sideways");
    assert.ok(g.composer && g.composer.r <= g.vw + 0.5 && g.composer.w > 0.6 * g.vw, `the composer is ${JSON.stringify(g.composer)}`);
    assert.ok(g.edge && g.edge.x === 0 && g.edge.w > 0, "no grip on the left edge");
    assert.equal(await toggle.getAttribute("aria-label"), "Show sidebar");
    await shot(a, `${theme} dm collapsed`);
    await page.locator(".sb-edge").hover();
    await page.waitForTimeout(400);
    await shot(a, `${theme} dm collapsed edge hover`);

    step(`${theme}: it stays folded across a reload`);
    await a.reload();
    await a.settled();
    g = await geo(page);
    assert.ok(g.slot.w <= 0.5 && g.chat.x <= 0.5, `after reload the sidebar is ${g.slot.w} wide`);

    step(`${theme}: Ctrl+B outside a text box brings it back`);
    // The reload returns once the shell is up; the DM is restored after it,
    // and on a desktop its composer takes the caret a frame later. Blurring
    // before that left the caret to land in the composer, where Ctrl+B is
    // Bold and the sidebar stayed shut. Let the caret arrive, then take it.
    await waitFor(() => page.evaluate(() => !!document.activeElement?.matches("textarea.draft")), {
      message: "the restored DM's composer to take the caret",
    });
    await page.evaluate(() => document.activeElement?.blur());
    const opening = await track(page, () => page.keyboard.press("Control+b"));
    monotonic(assert, opening, 1, "opening");
    g = await geo(page);
    assert.ok(g.slot.w >= 240 && !g.inert, `reopened at ${g.slot.w}`);

    step(`${theme}: in the composer Ctrl+B is Bold; Ctrl+Shift+B folds the sidebar`);
    await a.composer().click();
    await page.keyboard.press("Control+b");
    await page.waitForTimeout(250);
    assert.ok((await geo(page)).slot.w >= 240, "Ctrl+B in the composer folded the sidebar");
    await page.keyboard.press("Control+Shift+b");
    await waitFor(async () => (await geo(page)).slot.w <= 0.5, { message: "folded from the composer" });
    await a.composer().fill("");

    step(`${theme}: the edge grip brings it back`);
    await page.locator(".sb-edge").click();
    await waitFor(async () => (await geo(page)).slot.w >= 240, { message: "reopened from the edge" });

    if (theme === "dark") {
      step("a guild channel: dragging the edge to near nothing folds it, the width is kept");
      await a.openChannel("general", "Studio");
      await a.settled();
      const before = (await geo(page)).slot.w;
      const rz = await page.locator(".rz-channels").boundingBox();
      await page.mouse.move(rz.x + 2, rz.y + 300);
      await page.mouse.down();
      await page.mouse.move(rz.x - 100, rz.y + 300, { steps: 5 });
      // Not yet past the snap: it would spring back to the minimum.
      await page.mouse.move(40, rz.y + 300, { steps: 8 });
      await page.mouse.up();
      await waitFor(async () => (await geo(page)).slot.w <= 0.5, { message: "the drag to fold it" });
      assert.equal((await a.savedPrefs()).sidebarHidden, true);
      await shot(a, "channel collapsed");
      await page.locator(".chat-head .sb-toggle").click();
      await waitFor(async () => Math.abs((await geo(page)).slot.w - before) <= 1, { message: `back at ${before}` });

      step("a drag that stops short of the snap only narrows it");
      const rz2 = await page.locator(".rz-channels").boundingBox();
      await page.mouse.move(rz2.x + 2, rz2.y + 300);
      await page.mouse.down();
      await page.mouse.move(rz2.x - 60, rz2.y + 300, { steps: 6 });
      await page.mouse.up();
      await page.waitForTimeout(300);
      g = await geo(page);
      assert.ok(g.slot.w >= 239.5, `the sidebar went under its minimum: ${g.slot.w}`);
    }
    await a.close();
  }

  step("reduced motion: the column changes without a transition");
  const r = await alice.open({ viewport: "desktop", reducedMotion: true });
  await r.prefs({ sidebarHidden: false });
  await r.reload();
  await r.openDM("Bashir");
  assert.equal((await geo(r.page)).transition, "none", "the grid still transitions under reduced motion");
  const steps = await track(r.page, () => r.page.locator(".chat-head .sb-toggle").click());
  const moving = steps.filter((p) => p.x > 0.5 && p.x < steps[0].x - 0.5);
  assert.equal(moving.length, 0, `under reduced motion the edge passed through ${moving.length} in-between frames`);
});
