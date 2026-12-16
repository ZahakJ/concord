// A phone call, on a phone, from both ends: every state is a screen of its
// own, not a banner squeezed under the top bar.
//
//   calling and ringing: the person being called, large, with a soft pulse,
//     their name, "Ringing…" and how long, and the controls under them;
//   incoming: the whole screen, the caller large, Decline and Answer big
//     enough for a thumb; while already in a room, "Leave … and answer";
//   connected: the tiles and a bottom dock, the end button a receiver put down;
//   minimized: one slim pill with no buttons in it, which opens the call;
//   alone: "Waiting for them to come back…" on the calling screen;
//   ended: the call screen and the pill are gone.
// At 390 (dark) and 412 (light, reduced motion), with layout audits: nothing
// wider than the screen, every control at least 44px, inside the viewport.
import { test } from "../harness.mjs";

const box = (loc) =>
  loc.first().evaluate((e) => {
    const b = e.getBoundingClientRect();
    return { x: b.x, y: b.y, w: b.width, h: b.height, r: b.right, b: b.bottom };
  });

// Every visible button in `sel`: at least `min` px each way and inside the
// viewport; and the page never scrolls sideways.
async function audit(app, sel, min, what, assert) {
  const r = await app.page.evaluate(
    ({ sel, min }) => {
      const out = { bad: [], wide: document.scrollingElement.scrollWidth > innerWidth + 1, n: 0 };
      for (const el of document.querySelectorAll(`${sel} button`)) {
        const b = el.getBoundingClientRect();
        const cs = getComputedStyle(el);
        if (!b.width || !b.height || cs.visibility === "hidden" || el.closest("[inert]")) continue;
        out.n++;
        const label = el.getAttribute("aria-label") || el.textContent.trim();
        if (b.width < min - 0.5 || b.height < min - 0.5) out.bad.push(`${label}: ${b.width.toFixed(0)}x${b.height.toFixed(0)}`);
        if (b.left < -0.5 || b.right > innerWidth + 0.5 || b.top < -0.5 || b.bottom > innerHeight + 0.5) out.bad.push(`${label}: off screen`);
      }
      return out;
    },
    { sel, min },
  );
  assert.ok(r.n > 0, `${what}: no controls found`);
  assert.deepEqual(r.bad, [], `${what}: controls too small or off screen`);
  assert.ok(!r.wide, `${what}: the page scrolls sideways`);
}


// The call's controls are one centred row with the way out in it: no group
// drawn round the first three, no rule above the row, and hang-up the same
// size as the toggles, last in their line. (It used to be a pill of three at
// the left, a lone ⋯, and End alone at the far right under a hard divider.)
async function oneCentredRow(app, width, what, assert) {
  const r = await app.page.evaluate(() => {
    const bar = document.querySelector(".voice-panel .controls");
    const cs = getComputedStyle(bar);
    const btns = [...bar.querySelectorAll("button")].filter((b) => b.getBoundingClientRect().width > 0);
    const boxes = btns.map((b) => {
      const x = b.getBoundingClientRect();
      return { label: b.getAttribute("aria-label") || "", l: x.left, r: x.right, cy: x.top + x.height / 2, w: x.width, h: x.height };
    });
    const trio = bar.querySelector(".trio");
    const tcs = trio ? getComputedStyle(trio) : null;
    return {
      boxes,
      ruleAbove: parseFloat(cs.borderTopWidth) > 0 && cs.borderTopStyle !== "none",
      trioBox: !!tcs && tcs.display !== "contents",
      outlined: btns.filter((b) => !b.classList.contains("nomic") && !/rgba\(\s*\d+,\s*\d+,\s*\d+,\s*0\s*\)|transparent/.test(getComputedStyle(b).borderTopColor)).length,
    };
  });
  const b = r.boxes;
  assert.ok(b.length >= 5, `${what}: five controls in the row (${b.length})`);
  const mid = (Math.min(...b.map((x) => x.l)) + Math.max(...b.map((x) => x.r))) / 2;
  assert.ok(Math.abs(mid - width / 2) <= 2, `${what}: the row is centred (${mid.toFixed(1)} of ${width})`);
  assert.ok(b.every((x) => Math.abs(x.cy - b[0].cy) <= 1), `${what}: one line`);
  assert.ok(b.every((x) => x.w >= 52 && x.h >= 52 && Math.abs(x.w - x.h) <= 1), `${what}: round targets of at least 52px (${b.map((x) => x.w.toFixed(0)).join(", ")})`);
  const hang = b[b.length - 1];
  assert.match(hang.label, /^(End call|Leave call)$/, `${what}: hang-up is last in the row`);
  const gap = hang.l - b[b.length - 2].r;
  assert.ok(gap >= 8 && gap <= 32, `${what}: hang-up sits with the rest (${gap.toFixed(0)}px from its neighbour)`);
  assert.ok(Math.abs(hang.w - b[0].w) <= 1, `${what}: and is the same size`);
  assert.equal(r.ruleAbove, false, `${what}: no rule above the row`);
  assert.equal(r.trioBox, false, `${what}: no group drawn round the first three`);
  assert.equal(r.outlined, 0, `${what}: no outlines round the controls`);
}

for (const [width, height, scheme, reduced] of [
  [390, 844, "dark", false],
  [412, 915, "light", true],
]) {
  test(`phone call screens at ${width} (${scheme}${reduced ? ", reduced motion" : ""})`, async ({ world, assert, step, waitFor, shot }) => {
    const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
    await world.guild({ name: "Calls", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
    await world.dm(alice, bashir);
    // The theme is a pref; set it before the app reads it.
    const o = { viewport: { width, height }, mobile: true, watchMedia: true, colorScheme: scheme, reducedMotion: reduced, prefs: { theme: scheme } };
    const a = await alice.open(o);
    const b = await bashir.open(o);
    const tag = `${width}`;

    step("Alice calls: the calling screen, Bashir large, the controls under him");
    await a.openDM("Bashir");
    await a.page.locator(".call-btn").first().click();
    const hero = a.page.locator(".voice-panel .call-hero");
    await hero.waitFor({ timeout: 15000 });
    // Let the pulse get going, so the screenshot below catches it mid-ring.
    await a.page.waitForTimeout(700);
    assert.match(await hero.locator(".ch-name").innerText(), /Bashir/);
    assert.equal(await a.page.locator(".phone-call:visible, .call-pill:visible").count(), 0, "a banner over the calling screen");
    const face = await box(hero.locator(".ch-face"));
    assert.ok(face.w >= 120, `the face is ${face.w}px`);
    assert.ok(Math.abs(face.x + face.w / 2 - width / 2) < 2, "the face is not centred");
    const wave = await hero.locator(".ch-wave").first().evaluate((e) => getComputedStyle(e).animationName);
    if (reduced) assert.equal(wave, "none", "the pulse runs under reduced motion");
    else assert.notEqual(wave, "none", "no pulse while it rings");

    step("ringing: the line says so, with the time");
    await waitFor(async () => /Ringing…\s*\d+:\d\d/.test(await hero.locator(".ch-status").innerText()), { timeout: 30000, message: "Ringing… 0:0x" });
    await audit(a, ".voice-panel .controls", 44, "calling screen", assert);
    await oneCentredRow(a, width, "calling screen", assert);
    assert.equal(await a.page.getByRole("button", { name: "End call" }).count(), 1, "the end button is not named End call");
    await shot(a, `${tag} calling`);

    step("Bashir is rung: the whole screen, Alice large, two big buttons");
    const ring = b.page.locator(".ring-full");
    await ring.waitFor({ timeout: 45000 });
    const rb = await box(ring);
    assert.ok(rb.x <= 0.5 && rb.y <= 0.5 && rb.w >= width - 1 && rb.h >= height - 1, `the incoming screen is not the whole screen: ${JSON.stringify(rb)}`);
    assert.match(await ring.locator(".ch-name").innerText(), /Alice/);
    await audit(b, ".ring-full", 64, "incoming screen", assert);
    await shot(b, `${tag} incoming`);

    step("Bashir answers: both are on the call screen with tiles and the dock");
    await ring.getByRole("button", { name: "Answer" }).click();
    for (const app of [a, b]) {
      await waitFor(async () => (await app.page.locator(".voice-panel .stage .tile").count()) === 2, { timeout: 45000, message: "two tiles" });
      await app.page.locator(".voice-panel .call-hero").waitFor({ state: "detached", timeout: 30000 });
      await audit(app, ".voice-panel .controls", 44, "call screen", assert);
      await oneCentredRow(app, width, "call screen", assert);
    }
    await shot(a, `${tag} connected`);

    step("minimized: one slim pill with nothing else in it, which opens the call");
    await a.page.getByRole("button", { name: "Minimize the call" }).click();
    const pill = a.page.locator(".call-pill:visible");
    await pill.waitFor({ timeout: 5000 });
    const pb = await box(pill);
    assert.ok(pb.h >= 44 && pb.h <= 60, `the pill is ${pb.h}px tall`);
    assert.ok(pb.x >= 0 && pb.r <= width, "the pill is off screen");
    assert.equal(await pill.locator("button").count(), 0, "buttons inside the pill");
    assert.match(await pill.getAttribute("aria-label"), /Bashir/);
    // The pill is alive: its meter follows the call's audio (the fake
    // microphones beep once a second).
    await waitFor(
      async () => (await pill.locator(".cp-meter").evaluate((e) => Number(getComputedStyle(e).getPropertyValue("--lvl")))) > 0.05,
      { timeout: 8000, message: "the pill's meter never moved" },
    );
    await shot(a, `${tag} minimized`);
    await pill.click();
    await a.page.locator(".voice-panel.on-stage").waitFor({ timeout: 5000 });
    assert.equal(await a.page.locator(".call-pill:visible").count(), 0, "the pill stays over the call screen");

    step("Bashir hangs up: Alice waits on the calling screen");
    await b.page.getByRole("button", { name: "End call" }).click();
    await hero.waitFor({ timeout: 30000 });
    await waitFor(async () => /Waiting/.test(await hero.locator(".ch-status").innerText()), { timeout: 30000, message: "Waiting for them" });
    await shot(a, `${tag} alone`);

    step("Alice ends it: the call screen and the pill are gone");
    await a.page.getByRole("button", { name: "End call" }).click();
    await a.page.locator(".voice-panel.on-stage").waitFor({ state: "detached", timeout: 15000 });
    assert.equal(await a.page.locator(".call-pill:visible").count(), 0, "a pill for a call that ended");
    await shot(a, `${tag} ended`);

    step("busy: Alice is in Lounge when Bashir calls; the answer says it leaves");
    await a.back();
    await a.page.getByRole("button", { name: /^Guilds/ }).tap();
    await a.page.locator(".channel", { hasText: "Lounge" }).first().click();
    await a.page.locator(".call-pill:visible, .voice-panel.on-stage").first().waitFor({ timeout: 30000 });
    // Bashir is still in their conversation, where he answered.
    await b.page.locator(".call-btn").first().click();
    const ringA = a.page.locator(".ring-full");
    await ringA.waitFor({ timeout: 45000 });
    await ringA.getByRole("button", { name: /^Leave .+ and answer$/ }).waitFor();
    assert.match(await ringA.innerText(), /Answering leaves/);
    await shot(a, `${tag} incoming while busy`);
    await ringA.getByRole("button", { name: "Decline" }).click();
    await ringA.waitFor({ state: "detached", timeout: 10000 });
  });
}
