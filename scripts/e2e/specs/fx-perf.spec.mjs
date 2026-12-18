// Ambient effects stay inside their frame budget: no more than 1 ms of
// main-thread work per frame on a desktop, and 2 ms on a mid phone (Chromium's
// CPU throttled 4x). Measured over a few seconds of the real overlay with
// Performance.getMetrics: the growth in TaskDuration (everything the main
// thread did: script, style, layout, paint recording) divided by the frames
// drawn in the same window. An effect that pushes work back onto the main
// thread — a per-frame layout, a canvas redraw that got too big, a style
// recalc on every speck — fails here before anybody hears the fan.
import { test, SCALE } from "../harness.mjs";
import { THEME_FX } from "../../../frontend/src/lib/themefx.js";

const FX = (process.env.FX_ONLY || THEME_FX.filter((f) => f.id && f.id !== "seasonal").map((f) => f.id).join(",")).split(",");
const BUDGET = { desktop: 1, phone: 2 };
const SECONDS = Number(process.env.FX_SECONDS || 3);

// The lower of two windows: anything else on the machine only ever adds.
async function measure(app, throttle) {
  const a = await measureOnce(app, throttle);
  const b = await measureOnce(app, throttle);
  return a.msPerFrame <= b.msPerFrame ? a : b;
}

async function measureOnce(app, throttle) {
  const cdp = await app.ctx.newCDPSession(app.page);
  await cdp.send("Performance.enable");
  if (throttle > 1) await cdp.send("Emulation.setCPUThrottlingRate", { rate: throttle });
  // Let the effect settle (first sprite renders, layer promotion) before timing.
  await app.page.waitForTimeout(1200);
  const metric = async () => {
    const { metrics } = await cdp.send("Performance.getMetrics");
    return Object.fromEntries(metrics.map((m) => [m.name, m.value]));
  };
  await app.page.evaluate(() => {
    window.__frames = 0;
    const tick = () => {
      window.__frames++;
      window.__fr = requestAnimationFrame(tick);
    };
    window.__fr = requestAnimationFrame(tick);
  });
  const a = await metric();
  await app.page.waitForTimeout(SECONDS * 1000);
  const b = await metric();
  const frames = await app.page.evaluate(() => (cancelAnimationFrame(window.__fr), window.__frames));
  if (throttle > 1) await cdp.send("Emulation.setCPUThrottlingRate", { rate: 1 });
  await cdp.detach();
  const task = (b.TaskDuration - a.TaskDuration) * 1000;
  return { msPerFrame: task / Math.max(1, frames), frames, task };
}

for (const vp of ["desktop", "phone"]) {
  test(`ambient effects stay within ${BUDGET[vp]} ms a frame (${vp})`, async ({ world, assert, log }) => {
    const [alice] = await world.peers(1);
    // A mid phone is a quarter of a desktop. A box run with
    // E2E_TIMEOUT_SCALE (CI's shared runners) is already that much slower,
    // so it is throttled that much less to stand for the same phone.
    const throttle = vp === "phone" ? Math.max(1, 4 / SCALE) : 1;
    const base = await (async () => {
      const app = await alice.open({ viewport: vp });
      const r = await measure(app, throttle);
      await app.close();
      return r;
    })();
    log(`baseline (no effect): ${base.msPerFrame.toFixed(3)} ms/frame over ${base.frames} frames`);
    const over = [];
    for (const id of FX) {
      const app = await alice.open({
        viewport: vp,
        prefs: { themeFx: id },
      });
      await app.page.locator(".fx-overlay").first().waitFor({ state: "attached" });
      // A paused effect costs nothing and would pass for the wrong reason: the
      // page must be focused, and a canvas field must actually be changing.
      assert.ok(await app.page.evaluate(() => document.hasFocus()), "the page has focus");
      if (await app.page.locator(".fx-overlay canvas").count()) {
        const snap = () => app.page.locator(".fx-overlay canvas").evaluate((c) => c.toDataURL().length + ":" + c.toDataURL().slice(-64));
        const s1 = await snap();
        await app.page.waitForTimeout(300);
        assert.notEqual(await snap(), s1, `${id}: the canvas is not animating`);
      }
      const r = await measure(app, throttle);
      // The effect's own cost: what it adds over the idle app.
      const own = Math.max(0, r.msPerFrame - base.msPerFrame);
      log(`${id}: ${r.msPerFrame.toFixed(3)} ms/frame total, ${own.toFixed(3)} over idle, ${r.frames} frames`);
      if (own > BUDGET[vp]) over.push(`${id} ${own.toFixed(2)} ms/frame`);
      assert.deepEqual(app.errors, [], app.errors.join("\n"));
      await app.close();
    }
    assert.deepEqual(over, [], `over the ${BUDGET[vp]} ms budget on ${vp}: ${over.join(", ")}`);
  }, { timeout: 10 * 60 * 1000 });
}
