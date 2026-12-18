// Opening the keyboard to reply re-pads the page once. The Android bridge
// reported the keyboard many times per slide (MainActivity read the animating
// root insets on every nudge; ImeGate now holds one value per slide), and the
// page wrote <html>'s style for every report, so the composer stepped up and
// down for the length of the slide. Every inset now goes through one writer
// (lib/kbinset.js) that writes at most once a frame.
//
// This drives the page the way a slide did: a burst of bridge pushes (the
// samples the old bridge sent), the pull path answering too, and visualViewport
// events, then counts what reached the page: --kb writes, and how many times
// the composer moved, sampled every animation frame.
import { test, sleep } from "../harness.mjs";

test("phone: a keyboard opening is one re-pad, however many reports of it arrive", async ({ world, assert, step, shot }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  await world.guild({ name: "Kiln Club", members: [alice], channels: ["glaze"] });
  const a = await alice.open({ viewport: "phone" });
  await a.openChannel("general", "Kiln Club");
  await a.settled();
  const { page } = a;
  await a.composer().click();

  step("a slide's worth of reports");
  const got = await page.evaluate(async () => {
    const root = document.documentElement;
    const field = document.querySelector(".composer-wrap") || document.querySelector("textarea");
    const kbWrites = [];
    let last = root.style.getPropertyValue("--kb");
    const mo = new MutationObserver(() => {
      const v = root.style.getPropertyValue("--kb");
      if (v !== last) kbWrites.push(v);
      last = v;
    });
    mo.observe(root, { attributes: true, attributeFilter: ["style"] });
    const tops = [];
    let sampling = true;
    const sample = () => {
      tops.push(Math.round(field.getBoundingClientRect().bottom));
      if (sampling) requestAnimationFrame(sample);
    };
    requestAnimationFrame(sample);
    await new Promise((r) => requestAnimationFrame(r));
    await new Promise((r) => requestAnimationFrame(r));
    // What the old bridge sent during one show: samples of the slide (and
    // the gesture bar flipping with them), then the end state.
    // The script MainActivity.pushInsets() sends, as it sends it: to the
    // page's writer when there is one, else straight onto the style (which
    // is all the old bridge ever did).
    const push = (kb) => {
      const s = root.style;
      const v = { "--sa-top": "24px", "--sa-bottom": kb >= 48 ? "0px" : "48px", "--sa-left": "0px", "--sa-right": "0px", "--kb": kb + "px" };
      if (window.__concordInsets) window.__concordInsets(v);
      else for (const k in v) s.setProperty(k, v[k]);
    };
    // Each push is its own task, as each evaluateJavascript is: a task, not
    // a frame, so an observer sees every write a push makes. They start
    // right after a frame so the burst sits inside one.
    const ch = new MessageChannel();
    const task = () => new Promise((r) => ((ch.port1.onmessage = () => r()), ch.port2.postMessage(0)));
    await new Promise((r) => requestAnimationFrame(r));
    for (const kb of [0, 120, 0, 280, 48, 300]) {
      push(kb);
      window.visualViewport?.dispatchEvent(new Event("resize"));
      await task();
    }
    // The pull path answering the same keyboard in the same moment.
    push(300);
    for (let i = 0; i < 20; i++) await new Promise((r) => requestAnimationFrame(r));
    sampling = false;
    mo.disconnect();
    let moves = 0;
    for (let i = 1; i < tops.length; i++) if (tops[i] !== tops[i - 1]) moves++;
    return { kbWrites, moves, frames: tops.length, kb: root.style.getPropertyValue("--kb") };
  });
  await shot(a, "keyboard open");
  assert.equal(got.kb, "300px", "the keyboard's height landed");
  assert.deepEqual(got.kbWrites, ["300px"], `one --kb write, not one per report: ${JSON.stringify(got.kbWrites)}`);
  assert.ok(got.moves <= 1, `the composer moved ${got.moves} times over ${got.frames} frames`);

  step("and closing it is one more");
  const closed = await page.evaluate(async () => {
    const root = document.documentElement;
    const writes = [];
    const mo = new MutationObserver(() => writes.push(root.style.getPropertyValue("--kb")));
    mo.observe(root, { attributes: true, attributeFilter: ["style"] });
    const ch = new MessageChannel();
    const task = () => new Promise((r) => ((ch.port1.onmessage = () => r()), ch.port2.postMessage(0)));
    await new Promise((r) => requestAnimationFrame(r));
    for (const kb of [300, 200, 300, 40, 0]) {
      const v = { "--kb": kb + "px", "--sa-bottom": kb >= 48 ? "0px" : "48px" };
      if (window.__concordInsets) window.__concordInsets(v);
      else for (const k in v) root.style.setProperty(k, v[k]);
      await task();
    }
    for (let i = 0; i < 5; i++) await new Promise((r) => requestAnimationFrame(r));
    mo.disconnect();
    return { writes: [...new Set(writes)], kb: root.style.getPropertyValue("--kb") };
  });
  assert.equal(closed.kb, "0px");
  assert.deepEqual(closed.writes, ["0px"]);
  await sleep(200);
});
