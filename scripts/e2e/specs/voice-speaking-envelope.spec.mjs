// The speaking highlight follows the voice: continuous, tuned by loudness,
// steady at its threshold, and the same speaker's audio wherever that speaker
// is shown. Each microphone here is a synthetic oscillator whose amplitude the
// spec drives (a ramp, bursts of syllables, silence), and Alice's page records
// the drawn level (--lvl) on every animation frame.
//
//   louder is brighter: the level at each step of the ramp never goes down;
//   no flicker: syllables with gaps keep "speaking" on, one transition each way;
//   smooth decay: after the voice stops the level falls every frame, in small
//     steps, to zero;
//   the right participant: Bob's voice lights Bob's faces only, and Alice's own
//     tile and card follow her own microphone;
//   the same envelope in the tile, the focused picture, the floating dock, the
//     sidebar's voice list and her card at the foot of the sidebar;
//   muted, her card shows the mute instead of a ring;
//   reduced motion: the ring is steady, nothing scales with the voice.
import { test } from "../harness.mjs";

// The microphone, replaced by an oscillator behind a gain the spec sets
// through window.__mic(level). Starts silent.
function synthMic() {
  const md = navigator.mediaDevices;
  const orig = md.getUserMedia.bind(md);
  md.getUserMedia = async (c) => {
    const s = await orig(c);
    if (c && c.audio) {
      const ac = new AudioContext();
      const o = ac.createOscillator();
      const g = ac.createGain();
      o.frequency.value = 180;
      g.gain.value = 0;
      const d = ac.createMediaStreamDestination();
      o.connect(g).connect(d);
      o.start();
      window.__mic = (v) => g.gain.setTargetAtTime(v, ac.currentTime, 0.004);
      for (const t of s.getAudioTracks()) {
        s.removeTrack(t);
        t.stop();
      }
      s.addTrack(d.stream.getAudioTracks()[0]);
    }
    return s;
  };
}

// Records, every animation frame, each selector's --lvl and whether it is
// marked speaking. `targets` is { name: [selector, text, child?] }: the first
// element matching the selector whose text includes `text` (or its `child`).
function startRecorder(targets) {
  const find = ([sel, text, child]) => {
    const e = [...document.querySelectorAll(sel)].find((x) => !text || x.textContent.includes(text)) || null;
    return e && child ? e.querySelector(child) : e;
  };
  const rec = (window.__rec = { t0: performance.now(), frames: [], on: true });
  const loop = (now) => {
    if (!rec.on) return;
    const f = { t: now - rec.t0 };
    for (const [name, spec] of Object.entries(targets)) {
      const e = find(spec);
      f[name] = e ? { lvl: Number(getComputedStyle(e).getPropertyValue("--lvl")) || 0, on: e.classList.contains("speaking") } : null;
    }
    rec.frames.push(f);
    requestAnimationFrame(loop);
  };
  requestAnimationFrame(loop);
}
function stopRecorder() {
  window.__rec.on = false;
  return window.__rec.frames;
}
const mark = () => performance.now() - window.__rec.t0;

const median = (xs) => {
  const s = [...xs].sort((a, b) => a - b);
  return s.length ? s[Math.floor(s.length / 2)] : 0;
};
const flips = (frames, name) => {
  let n = 0;
  let was = null;
  for (const f of frames) {
    const on = !!f[name]?.on;
    if (was !== null && on !== was) n++;
    was = on;
  }
  return n;
};

test("the speaking highlight follows each speaker's own voice, smoothly and everywhere", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Studio", members: [alice, bob], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "desktop", watchMedia: true, init: synthMic });
  const b = await bob.open({ viewport: "desktop", watchMedia: true, init: synthMic });
  for (const app of [a, b]) {
    await app.openChannel("general", "Studio");
    await app.page.locator(".channel", { hasText: "Lounge" }).first().click();
  }
  await a.waitForMedia("audio");
  await b.waitForMedia("audio");
  const dock = a.page.locator(".dock");
  await dock.waitFor({ state: "visible", timeout: 15000 });
  const bobMic = (v) => b.page.evaluate((x) => window.__mic(x), v);
  const aliceMic = (v) => a.page.evaluate((x) => window.__mic(x), v);

  step("in the floating dock and the sidebar, Bob's face follows his voice");
  await bobMic(0.4);
  await waitFor(async () => (await dock.locator(".face.speaking").count()) === 1, { timeout: 30000, message: "Bob speaking in the dock" });
  await a.page.waitForTimeout(300);
  const dockLvl = await dock.locator(".face.speaking").evaluate((e) => Number(getComputedStyle(e).getPropertyValue("--lvl")));
  assert.ok(dockLvl > 0.2, `the dock face's level is ${dockLvl}`);
  const sideBob = a.page.locator(".vc-member", { hasText: "Bob" }).locator(".vc-av");
  await waitFor(async () => (await sideBob.getAttribute("class")).includes("speaking"), { message: "Bob speaking in the sidebar" });
  const ringOp = await sideBob.evaluate((e) => Number(getComputedStyle(e, "::after").opacity));
  assert.ok(ringOp > 0.8, `the sidebar ring is drawn at ${ringOp}`);
  await shot(a, "dock and sidebar speaking");
  await bobMic(0);
  await waitFor(async () => (await dock.locator(".face.speaking").count()) === 0, { timeout: 5000, message: "Bob stops speaking in the dock" });

  await dock.getByRole("button", { name: "Return to call" }).click();
  const stage = a.page.locator(".voice-panel.on-stage");
  await waitFor(async () => (await stage.locator(".stage .tile").count()) === 2, { timeout: 45000, message: "two tiles" });
  const targets = {
    bob: [".voice-panel.on-stage .stage .tile", "Bob"],
    self: [".voice-panel.on-stage .stage .tile", "Alice"],
    side: [".vc-member", "Bob", ".vc-av"],
    me: [".me-av", null],
  };
  await a.page.evaluate(startRecorder, targets);

  step("a ramp: louder is brighter, at every step");
  const ramp = [0.03, 0.06, 0.12, 0.25, 0.5];
  const spans = [];
  for (const v of ramp) {
    await bobMic(v);
    const t0 = await a.page.evaluate(mark);
    await a.page.waitForTimeout(1300);
    spans.push([t0 + 600, await a.page.evaluate(mark)]);
  }
  step("silence: the level falls away smoothly");
  await bobMic(0);
  const stopAt = await a.page.evaluate(mark);
  await a.page.waitForTimeout(2200);

  step("bursts of syllables: speaking stays on through the gaps");
  const burstFrom = await a.page.evaluate(mark);
  for (let i = 0; i < 12; i++) {
    await bobMic(0.25);
    await a.page.waitForTimeout(150);
    await bobMic(0.0);
    await a.page.waitForTimeout(100);
  }
  await a.page.waitForTimeout(1500);
  const burstTo = await a.page.evaluate(mark);
  const frames = await a.page.evaluate(stopRecorder);

  const at = (from, to) => frames.filter((f) => f.t >= from && f.t <= to);
  const plateau = spans.map(([f, t]) => median(at(f, t).map((x) => x.bob?.lvl || 0)));
  console.log("ramp levels", ramp.map((v, i) => `${v}→${plateau[i].toFixed(3)}`).join("  "));
  for (let i = 1; i < plateau.length; i++) assert.ok(plateau[i] >= plateau[i - 1] - 0.02, `the level went down from step ${i} to ${i + 1}: ${plateau.join(", ")}`);
  assert.ok(plateau.at(-1) - plateau.find((x) => x > 0) >= 0.25 || plateau.at(-1) - plateau[0] >= 0.3, `the ramp barely moves the level: ${plateau.join(", ")}`);
  assert.ok(plateau.at(-1) > 0.6, `a loud voice reaches only ${plateau.at(-1)}`);

  // Decay: from the last frame at the loud level, every frame lower or equal,
  // no step larger than a small fraction, down to zero within two seconds.
  const tail = at(stopAt, stopAt + 2200).map((f) => f.bob?.lvl || 0);
  const peak = tail.indexOf(Math.max(...tail));
  const fall = tail.slice(peak);
  let rises = 0;
  let worst = 0;
  for (let i = 1; i < fall.length; i++) {
    if (fall[i] > fall[i - 1] + 0.005) rises++;
    worst = Math.max(worst, fall[i - 1] - fall[i]);
  }
  console.log(`decay: ${fall.length} frames from ${fall[0]?.toFixed(3)}, largest step ${worst.toFixed(3)}, ${rises} rises`);
  assert.equal(rises, 0, "the level rose while the voice was fading");
  assert.ok(worst < 0.09, `the fade stepped by ${worst.toFixed(3)} in one frame`);
  assert.ok(fall.at(-1) === 0, `the fade did not reach zero: ${fall.at(-1)}`);
  assert.ok(fall.length >= 15, `the fade took only ${fall.length} frames: a cut, not a fade`);

  const bursts = at(burstFrom, burstTo);
  const nBurst = flips(bursts, "bob");
  console.log(`bursts: ${nBurst} speaking transitions`);
  assert.ok(nBurst <= 2, `speaking flickered ${nBurst} times across syllable gaps`);

  // The right participant: Alice is silent all along.
  const selfMax = Math.max(...frames.map((f) => f.self?.lvl || 0));
  const meOn = frames.some((f) => f.me?.on);
  assert.equal(selfMax, 0, "Alice's own tile lit up while only Bob was talking");
  assert.ok(!meOn, "Alice's card lit up while only Bob was talking");
  // The same envelope on Bob's tile and Bob's sidebar row, frame by frame.
  const sideDiff = Math.max(...frames.filter((f) => f.side && f.bob).map((f) => Math.abs(f.side.lvl - f.bob.lvl)));
  assert.ok(sideDiff < 0.01, `the sidebar and the tile disagree by ${sideDiff}`);

  step("Alice talks: her own tile and her card follow her own microphone");
  await a.page.evaluate(startRecorder, targets);
  await aliceMic(0.3);
  const me = a.page.locator(".me-av");
  await waitFor(async () => (await me.getAttribute("class")).includes("speaking"), { timeout: 10000, message: "Alice's card speaking" });
  await a.page.waitForTimeout(800);
  await shot(a, "alice speaking: tile and card");
  const mine = await a.page.evaluate(stopRecorder);
  const late = mine.slice(-20);
  assert.ok(median(late.map((f) => f.me?.lvl || 0)) > 0.3, "Alice's card does not follow her voice");
  assert.ok(median(late.map((f) => f.self?.lvl || 0)) > 0.3, "Alice's tile does not follow her voice");
  assert.ok(Math.abs(late.at(-1).me.lvl - late.at(-1).self.lvl) < 0.01, "Alice's card and tile disagree");
  assert.ok(late.every((f) => (f.bob?.lvl || 0) === 0), "Bob's tile lit up from Alice's voice");

  // A sequence for a person to look at: the ring and glow fading after she
  // stops (artifacts: "fade 1".."fade 5").
  await aliceMic(0);
  for (let i = 1; i <= 5; i++) {
    await shot(a, `fade ${i}`);
    await a.page.waitForTimeout(90);
  }
  await aliceMic(0.3);
  await waitFor(async () => (await me.getAttribute("class")).includes("speaking"), { timeout: 10000, message: "Alice speaking again" });

  step("expanded: the focused picture carries the same level");
  // The tile's edge focuses it; its face opens the profile (6fa139a8).
  await stage.locator(".stage .tile", { hasText: "Alice" }).first().click({ position: { x: 16, y: 16 } });
  const frame = a.page.locator(".focus-frame.speaking");
  await frame.waitFor({ timeout: 10000 });
  const flv = () => frame.evaluate((e) => Number(getComputedStyle(e).getPropertyValue("--lvl")));
  await waitFor(async () => (await flv()) > 0.3, { timeout: 3000, message: "the focused picture's level stays low" });

  step("muted: her card shows the mute, not a ring");
  await a.page.keyboard.press("Escape");
  await a.page.getByRole("button", { name: "Mute", exact: true }).first().click();
  await a.page.locator(".me-av .me-muted").waitFor({ timeout: 5000 });
  await waitFor(async () => !(await me.getAttribute("class")).includes("speaking"), { timeout: 3000, message: "the ring goes when muted" });
  await shot(a, "alice muted: card");
  await a.page.getByRole("button", { name: "Unmute", exact: true }).first().click();
  await a.page.locator(".me-av .me-muted").waitFor({ state: "detached", timeout: 5000 });

  step("reduced motion: the ring is steady and nothing scales");
  await a.page.evaluate(() => (document.documentElement.dataset.motion = "reduced"));
  await waitFor(async () => (await me.getAttribute("class")).includes("speaking"), { timeout: 10000, message: "speaking again" });
  // Let any style change settle before sampling (nothing should be moving).
  await a.page.waitForTimeout(400);
  const still = [];
  for (let i = 0; i < 6; i++) {
    still.push(
      await me.evaluate((e) => ({
        ring: getComputedStyle(e, "::after").opacity,
        glow: getComputedStyle(e, "::before").opacity,
        tf: getComputedStyle(e, "::before").transform,
      })),
    );
    await aliceMic(i % 2 ? 0.1 : 0.5);
    await a.page.waitForTimeout(120);
  }
  assert.ok(still.every((s) => s.ring === "1" && s.tf === "none"), `the ring moves under reduced motion: ${JSON.stringify(still)}`);
  const tile = await a.page.evaluate(() => {
    const t = [...document.querySelectorAll(".voice-panel .tile.speaking, .focus-frame.speaking")][0];
    return t ? { ring: getComputedStyle(t.querySelector(".ring")).opacity, glow: getComputedStyle(t.querySelector(".glow")).opacity } : null;
  });
  if (tile) assert.ok(tile.ring === "1" && tile.glow === "0.6", `the tile moves under reduced motion: ${JSON.stringify(tile)}`);
  await aliceMic(0);
});
