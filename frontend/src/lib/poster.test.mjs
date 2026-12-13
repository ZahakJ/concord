import { frameStats, goodFrame, posterTimes, posterSize } from "./poster.js";

let failures = 0;
const ok = (c, msg) => {
  if (!c) {
    console.error(`FAIL: ${msg}`);
    failures++;
  }
};
const fill = (n, f) => {
  const a = new Uint8ClampedArray(n * 4);
  for (let i = 0; i < n; i++) {
    const [r, g, b] = f(i);
    a.set([r, g, b, 255], i * 4);
  }
  return a;
};

ok(!goodFrame(frameStats(fill(100, () => [0, 0, 0]))), "black is not a poster");
ok(!goodFrame(frameStats(fill(100, () => [12, 12, 14]))), "near-black is not a poster");
ok(!goodFrame(frameStats(fill(100, () => [120, 120, 120]))), "a flat grey card is not a poster");
ok(!goodFrame(frameStats(fill(100, () => [255, 255, 255]))), "a white flash is not a poster");
ok(goodFrame(frameStats(fill(100, (i) => (i % 2 ? [200, 120, 40] : [30, 60, 90])))), "a picture with something in it is");
ok(frameStats(new Uint8ClampedArray(0)).mean === 0, "no pixels");

ok(JSON.stringify(posterTimes(10)) === "[0,0.5,1,2,3.5]", "a long clip tries every moment");
ok(JSON.stringify(posterTimes(0.8)) === "[0,0.5,0.75]", `a short clip stops at its end: ${JSON.stringify(posterTimes(0.8))}`);
ok(JSON.stringify(posterTimes(NaN)) === "[0]", "an unknown length tries the start");

const s = posterSize(1920, 1080);
ok(s.w === 960 && s.h === 540, "fits 960");
const p = posterSize(1080, 1920);
ok(p.w === 540 && p.h === 960, "portrait fits 960 tall");
const t = posterSize(320, 240);
ok(t.w === 320 && t.h === 240, "never scaled up");

if (failures) {
  console.error(`poster.test.mjs: ${failures} failure(s)`);
  process.exit(1);
}
console.log("poster.test.mjs: ok");
