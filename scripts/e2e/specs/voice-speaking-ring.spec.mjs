// Who is speaking, in the full call view: the ring is drawn inside the tile
// and inside the focused picture, over the face and the video, so it is seen
// whole rather than as a sliver at the edges (it was the focused frame's own
// inset shadow, painted under the picture that filled it). A glow follows how
// loud they are, and a muted mic is a clear badge. Both themes; reduced motion
// keeps the ring and a fixed glow.
import { test } from "../harness.mjs";

// A steady tone in place of the fake microphone's once-a-second beep, so the
// speaker is speaking for as long as the spec looks.
function steadyMic() {
  const md = navigator.mediaDevices;
  const orig = md.getUserMedia.bind(md);
  md.getUserMedia = async (c) => {
    const s = await orig(c);
    if (c && c.audio) {
      const ac = new AudioContext();
      const o = ac.createOscillator();
      const g = ac.createGain();
      const lfo = ac.createOscillator();
      const depth = ac.createGain();
      o.frequency.value = 220;
      g.gain.value = 0.5;
      // A slow swell, so the level the glow follows actually moves.
      lfo.frequency.value = 0.7;
      depth.gain.value = 0.35;
      lfo.connect(depth).connect(g.gain);
      const d = ac.createMediaStreamDestination();
      o.connect(g).connect(d);
      o.start();
      lfo.start();
      for (const t of s.getAudioTracks()) {
        s.removeTrack(t);
        t.stop();
      }
      s.addTrack(d.stream.getAudioTracks()[0]);
    }
    return s;
  };
}

// The ring of `sel`'s first match: drawn, on top of the picture, inside the
// box that clips it.
function ringState(sel) {
  const host = document.querySelector(sel);
  if (!host) return null;
  const ring = host.querySelector(":scope > .ring");
  const glow = host.querySelector(":scope > .glow");
  const r = (e) => {
    const b = e.getBoundingClientRect();
    return { x: b.x, y: b.y, w: b.width, h: b.height };
  };
  const kids = [...host.children];
  const media = kids.filter((k) => k.matches("video, .face, .focus-face"));
  const cs = getComputedStyle(ring);
  return {
    host: r(host),
    ring: r(ring),
    opacity: Number(cs.opacity),
    shadow: cs.boxShadow,
    zIndex: cs.zIndex,
    afterMedia: media.every((m) => kids.indexOf(m) < kids.indexOf(ring)),
    glow: glow ? Number(getComputedStyle(glow).opacity) : null,
    lvl: Number(getComputedStyle(host).getPropertyValue("--lvl")) || 0,
    vw: innerWidth,
    vh: innerHeight,
  };
}

function assertRing(assert, s, what) {
  assert.ok(s, `${what}: nothing to measure`);
  assert.ok(s.afterMedia, `${what}: the ring is under the face or the video`);
  assert.equal(s.opacity, 1, `${what}: the ring is not drawn (${s.opacity})`);
  assert.match(s.shadow, /inset/, `${what}: the ring is not inset`);
  assert.match(s.shadow, /3px|2px/, `${what}: the ring is thinner than 2px`);
  for (const k of ["x", "y", "w", "h"]) assert.ok(Math.abs(s.ring[k] - s.host[k]) <= 2.5, `${what}: the ring is not the box it marks (${JSON.stringify(s)})`);
  assert.ok(s.host.x >= 0 && s.host.y >= 0 && s.host.x + s.host.w <= s.vw + 0.5 && s.host.y + s.host.h <= s.vh + 0.5, `${what}: off screen`);
}

test("the speaking ring is whole in the full call view, and the mic-off badge is clear", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });

  for (const [theme, reducedMotion] of [
    ["dark", false],
    ["light", true],
  ]) {
    const tag = `${theme}${reducedMotion ? " reduced" : ""}`;
    step(`${tag}: both join; Alice mutes and opens the call`);
    const a = await alice.open({ viewport: "desktop", colorScheme: theme, reducedMotion, watchMedia: true });
    const b = await bashir.open({ viewport: "desktop", watchMedia: true, init: steadyMic });
    await a.prefs({ theme });
    await a.reload();
    for (const app of [a, b]) {
      await app.openChannel("general", "Studio");
      await app.page.locator(".channel", { hasText: "Lounge" }).first().click();
    }
    await a.waitForMedia("audio");
    const dock = a.page.locator(".dock");
    await dock.waitFor({ state: "visible", timeout: 15000 });
    await dock.getByRole("button", { name: "Mute", exact: true }).click();
    await dock.getByRole("button", { name: "Return to call" }).click();
    const stage = a.page.locator(".voice-panel.on-stage");
    await waitFor(async () => (await stage.locator(".stage .tile").count()) === 2, { timeout: 45000, message: "two tiles" });

    step(`${tag}: Bashir speaks: his tile's ring, glow and level`);
    const bTile = stage.locator(".stage .tile", { hasText: "Bashir" }).first();
    await waitFor(async () => (await bTile.getAttribute("class")).includes("speaking"), { timeout: 30000, message: "Bashir speaking" });
    const sel = '.voice-panel.on-stage .stage .tile.speaking';
    // The ring's opacity is the voice's level (min(1, 4 × level)), which
    // climbs over a few frames after "speaking" is set; a slow box takes
    // longer than the 400 ms this once waited.
    await waitFor(async () => (await a.page.evaluate(ringState, sel))?.opacity === 1, { timeout: 10000, message: "the grid ring to come up" });
    await shot(a, `${tag} grid speaking`);
    let s = await a.page.evaluate(ringState, sel);
    assertRing(assert, s, `${tag} grid tile`);
    if (!reducedMotion) {
      // The glow is the level (lib/speaklevel.js), not a floor plus a share.
      await waitFor(async () => ((await a.page.evaluate(ringState, sel))?.lvl || 0) > 0.3, { message: "a level on the tile" });
      s = await a.page.evaluate(ringState, sel);
      assert.ok(Math.abs(s.glow - 0.85 * s.lvl) < 0.05, `${tag}: the glow is ${s.glow} at level ${s.lvl}`);
    } else {
      assert.equal(s.glow, 0.6, `${tag}: under reduced motion the glow is fixed`);
      const tr = await bTile.locator(".ring").evaluate((e) => getComputedStyle(e).transitionDuration);
      assert.ok(parseFloat(tr) <= 0.001, `the ring still fades under reduced motion (${tr})`);
    }

    step(`${tag}: Alice's own tile wears a clear mic-off badge`);
    const badge = stage.locator(".stage .tile", { hasText: "Alice" }).locator(".mute-badge");
    await badge.waitFor();
    const m = await badge.evaluate((e) => {
      const b = e.getBoundingClientRect();
      const t = e.closest(".tile").getBoundingClientRect();
      return { w: b.width, inside: b.left >= t.left && b.right <= t.right && b.top >= t.top && b.bottom <= t.bottom, bg: getComputedStyle(e).backgroundColor };
    });
    assert.ok(m.w >= 24 && m.inside, `the mic-off badge: ${JSON.stringify(m)}`);

    step(`${tag}: expanded, the focused picture carries the whole ring`);
    // The tile's edge focuses it; its face opens the profile (6fa139a8).
    await bTile.click({ position: { x: 16, y: 16 } });
    const frame = a.page.locator(".focus-frame");
    await frame.waitFor();
    await waitFor(async () => (await frame.getAttribute("class")).includes("speaking"), { timeout: 30000, message: "speaking in the full view" });
    await waitFor(async () => (await a.page.evaluate(ringState, ".focus-frame.speaking"))?.opacity === 1, { timeout: 10000, message: "the focused ring to come up" });
    await shot(a, `${tag} focused speaking`);
    s = await a.page.evaluate(ringState, ".focus-frame.speaking");
    assertRing(assert, s, `${tag} focused`);
    // No other inset shadow left on the outer box to be hidden under the frame.
    assert.equal(await a.page.locator(".focus-main").evaluate((e) => getComputedStyle(e).boxShadow), "none");

    await a.close();
    await b.close();
  }
});
