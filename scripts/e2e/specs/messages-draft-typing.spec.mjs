// What typing in the composer costs, from the key to the next painted frame.
// Drafts are saved on every keystroke; that used to be a synchronous write to
// localStorage and is now a Map write with the core written a moment later
// (lib/pagestore.js). This measures the whole keystroke, so a regression in
// the save path, or anywhere else on it, shows here.
import { test, sleep } from "../harness.mjs";

test("typing in the composer stays quick", async ({ world, assert, step, log }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  await world.guild({ name: "Typing", members: [alice] });
  const a = await alice.open({ viewport: "laptop" });
  await a.openChannel("general", "Typing");
  await a.composer().click();

  step("measure key to frame over a long line, after a warm-up");
  await a.composer().pressSequentially("warm up ", { delay: 20 });
  await a.page.evaluate(() => {
    window.__keyLat = [];
    addEventListener(
      "keydown",
      () => {
        const t0 = performance.now();
        requestAnimationFrame(() => setTimeout(() => window.__keyLat.push(performance.now() - t0), 0));
      },
      true,
    );
  });
  const batches0 = await a.page.evaluate(() => window.__concordPageStore?.batches ?? -1);
  const line = "the quick brown fox jumps over the lazy dog ".repeat(4);
  await a.composer().pressSequentially(line, { delay: 25 });
  await sleep(500);
  const lat = (await a.page.evaluate(() => window.__keyLat)).sort((x, y) => x - y);
  const batches = (await a.page.evaluate(() => window.__concordPageStore?.batches ?? -1)) - batches0;
  const pct = (p) => lat[Math.min(lat.length - 1, Math.floor(p * lat.length))];
  const mean = lat.reduce((s, x) => s + x, 0) / lat.length;
  log(`keys ${lat.length}: mean ${mean.toFixed(1)} ms, p50 ${pct(0.5).toFixed(1)}, p95 ${pct(0.95).toFixed(1)}, max ${lat.at(-1).toFixed(1)}; store batches ${batches}`);
  assert.ok(lat.length >= line.length - 2, "every key was measured");
  assert.ok(pct(0.95) < 100, `p95 key to frame ${pct(0.95).toFixed(1)} ms`);
});
