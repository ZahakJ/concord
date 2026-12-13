// The envelope behind every speaking ring (speaklevel.js): it rises with a
// voice in tens of milliseconds, falls away smoothly, never flickers across
// its own threshold, and maps louder to brighter without ever reversing.
import { follower, follow, intensity, OPEN, CLOSE, ATTACK_MS, RELEASE_MS } from "./speaklevel.js";

let failures = 0;
const ok = (cond, what) => {
  if (!cond) {
    console.error(`  FAIL ${what}`);
    failures++;
  }
};
const DT = 50; // the mesh's sampling period

// Louder is brighter, and never the reverse.
let prev = -1;
for (let r = 0; r <= 1; r += 0.001) {
  const v = intensity(r);
  ok(v >= prev, `intensity is not monotonic at rms ${r.toFixed(3)}`);
  prev = v;
}
ok(intensity(CLOSE) === 0, "intensity is not zero where the gate shuts");
ok(intensity(OPEN) > 0.1, "a voice at the gate's threshold draws next to nothing");
ok(intensity(0.5) === 1, "a loud voice does not reach full intensity");
// Perceptual: equal ratios of level are equal steps of intensity.
const step1 = intensity(0.08) - intensity(0.04);
const step2 = intensity(0.16) - intensity(0.08);
ok(Math.abs(step1 - step2) < 1e-9, "intensity is not logarithmic in level");

// Attack: a voice switched on is most of the way there within ~2 attack times.
{
  const st = follower();
  let t = 0;
  while (st.env < 0.1 * 0.8 && t < 1000) {
    follow(st, 0.1, 10);
    t += 10;
  }
  ok(t <= ATTACK_MS * 2 + 10, `attack took ${t}ms to reach 80%`);
}

// Release: after the voice stops, the level falls every sample, by a step no
// larger than the release constant allows, and the gate shuts once.
{
  const st = follower();
  for (let i = 0; i < 20; i++) follow(st, 0.2, DT);
  ok(st.open, "a steady voice does not open the gate");
  let last = intensity(st.env);
  let closes = 0;
  let wasOpen = st.open;
  const maxDrop = 1 - Math.exp(-DT / RELEASE_MS);
  for (let i = 0; i < 60; i++) {
    const before = st.env;
    follow(st, 0, DT);
    ok(st.env <= before, "the level rose during release");
    ok(before - st.env <= before * maxDrop + 1e-12, "the level dropped faster than the release");
    const v = intensity(st.env);
    ok(v <= last, "the drawn intensity rose during release");
    ok(last - v < 0.15, `the drawn intensity stepped by ${(last - v).toFixed(3)} in one sample`);
    last = v;
    if (wasOpen && !st.open) closes++;
    wasOpen = st.open;
  }
  ok(closes === 1 && !st.open, `the gate shut ${closes} times during one release`);
  ok(intensity(st.env) === 0, "the release does not end at zero");
}

// No flicker: a level wandering right around the threshold (noise, a quiet
// voice) toggles the gate at most a couple of times, not once per crossing.
{
  const st = follower();
  let flips = 0;
  let was = false;
  let seed = 7;
  const rnd = () => ((seed = (seed * 16807) % 2147483647) / 2147483647);
  for (let i = 0; i < 400; i++) {
    const r = OPEN * (0.8 + 0.4 * rnd()); // ±20% around the opening level
    follow(st, r, DT);
    if (st.open !== was) flips++;
    was = st.open;
  }
  ok(flips <= 2, `the gate flipped ${flips} times on a level hovering at the threshold`);
}

// Bursts: syllables 150ms on, 100ms off keep the gate open through the gaps.
{
  const st = follower();
  let flips = 0;
  let was = false;
  for (let i = 0; i < 80; i++) {
    const on = i * DT % 250 < 150;
    follow(st, on ? 0.12 : 0.002, DT);
    if (st.open !== was) flips++;
    was = st.open;
  }
  ok(flips === 1, `the gate flipped ${flips} times across the gaps between syllables`);
}

if (failures) {
  console.error(`speaklevel: ${failures} failure(s)`);
  process.exit(1);
}
console.log("speaklevel: ok");
