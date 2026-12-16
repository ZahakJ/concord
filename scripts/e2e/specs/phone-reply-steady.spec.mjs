// Reply on a phone holds the conversation still. Tapping Reply mounts the
// reply strip (the composer grows) and raises the keyboard (the shell pads by
// --kb): two resizes of the feed within a few frames. The message list pinned
// the feed to the newest message on each resize, and lib/kbfocus.js pulled the
// replied-to row back into view on the next frame, so for a row nearer the top
// of the screen than the keyboard is tall the conversation jumped down and up
// again: the "vibration" the owner saw on Reply. The row is now held by the
// list itself (MessageList holdInView), one writer, one decision per resize.
//
// This replays it: a long-press on the top row, Reply, and the keyboard's
// height pushed the way MainActivity pushes it, a few frames after the tap.
// Every animation frame records where the replied-to row is on screen. It may
// move (the keyboard takes room), but in one direction only, by no more than
// its net movement, and it ends on screen.
import { test, sleep } from "../harness.mjs";

test("phone: Reply keeps the replied-to row still while the keyboard comes up", async ({ world, assert, step, shot }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Kiln Club", members: [alice, bashir], channels: ["glaze"] });
  const ch = g.channels.glaze;
  const line = (i) =>
    i % 3 ? `glaze note ${i}: the celadon came out greener than the test tile` : `glaze note ${i}`;
  for (let i = 1; i <= 40; i++) await alice.sendRaw(ch, line(i));
  await bashir.waitForMessage(ch, line(40), { timeout: 60000 });

  const b = await bashir.open({ viewport: "phone" });
  await b.openChannel("glaze", "Kiln Club");
  await b.waitForMessage(line(40));
  await b.settled();
  await sleep(500);
  const { page } = b;

  for (const where of ["top", "middle"]) {
    step(`Reply on the ${where} row, keyboard pushed mid-reply`);
    // The row: the first one wholly on screen, or the one a third of the way down.
    const id = await page.evaluate((where) => {
      const f = document.querySelector(".feed");
      f.scrollTop = f.scrollHeight;
      const fr = f.getBoundingClientRect();
      const y = where === "top" ? fr.top + 4 : fr.top + fr.height * 0.35;
      const row = [...f.querySelectorAll(":scope > .msg")].find((r) => r.getBoundingClientRect().top >= y);
      return row.dataset.msgId;
    }, where);
    await sleep(300);
    await b.longPress(page.locator(`.feed .msg[data-msg-id="${id}"] .body`).first());
    const reply = page.getByRole("menuitem", { name: /^Reply/ }).or(page.getByRole("button", { name: "Reply", exact: true })).first();
    await reply.waitFor({ timeout: 5000 });

    // Recorder first, then the tap; the keyboard arrives 3 frames after it.
    await page.evaluate((id) => {
      const f = document.querySelector(".feed");
      const R = (window.__rs = { tops: [], gaps: [], done: false });
      const el = () => f.querySelector(`.msg[data-msg-id="${id}"]`);
      let last = 0;
      let n = 0;
      document.addEventListener(
        "click",
        () => {
          const t0 = performance.now();
          const tick = (ts) => {
            if (last) R.gaps.push(ts - last);
            last = ts;
            const r = el()?.getBoundingClientRect();
            R.tops.push(r ? Math.round(r.top * 10) / 10 : null);
            if (++n === 3) {
              const v = { "--sa-bottom": "0px", "--kb": "300px" };
              if (window.__concordInsets) window.__concordInsets(v);
              else for (const k in v) document.documentElement.style.setProperty(k, v[k]);
            }
            if (ts - t0 < 1200) requestAnimationFrame(tick);
            else {
              const fr = f.getBoundingClientRect();
              R.end = r && { top: r.top, bottom: r.bottom, ftop: fr.top, fbottom: fr.bottom };
              R.done = true;
            }
          };
          requestAnimationFrame(tick);
        },
        { capture: true, once: true },
      );
      const top = el().getBoundingClientRect().top;
      R.tops.push(Math.round(top * 10) / 10);
    }, id);
    await reply.tap();
    await page.waitForFunction(() => window.__rs?.done, null, { timeout: 15000 });
    const got = await page.evaluate(() => window.__rs);
    await shot(b, `replying to the ${where} row`);

    const tops = got.tops.filter((v) => v != null);
    let travel = 0;
    let reversals = 0;
    let dir = 0;
    for (let i = 1; i < tops.length; i++) {
      const d = tops[i] - tops[i - 1];
      travel += Math.abs(d);
      const s = Math.abs(d) > 0.5 ? Math.sign(d) : 0;
      if (s && dir && s !== dir) reversals++;
      if (s) dir = s;
    }
    const net = Math.abs(tops.at(-1) - tops[0]);
    const trail = JSON.stringify(tops.filter((v, i) => i === 0 || v !== tops[i - 1]));
    assert.ok(await page.locator(".reply-banner").isVisible(), "the reply strip is up");
    assert.equal(reversals, 0, `the ${where} row changed direction ${reversals} times: ${trail}`);
    assert.ok(travel <= net + 4, `the ${where} row travelled ${Math.round(travel)}px for a net ${Math.round(net)}px: ${trail}`);
    assert.ok(
      got.end && got.end.top >= got.end.ftop - 1 && got.end.top < got.end.fbottom - 20,
      `the ${where} row ends on screen: ${JSON.stringify(got.end)}`,
    );
    // Long frames in the window: a headless runner under load stalls now and
    // then, so only a stall long enough to be a stutter of its own counts.
    const worst = Math.max(...got.gaps);
    assert.ok(worst < 250, `a ${Math.round(worst)}ms frame in the reply window`);

    // Reset: no reply, no keyboard.
    await page.locator("[aria-label='Cancel reply']").first().click();
    await page.evaluate(() => {
      const v = { "--sa-bottom": "0px", "--kb": "0px" };
      if (window.__concordInsets) window.__concordInsets(v);
      document.activeElement?.blur();
    });
    await sleep(600);
  }
});
