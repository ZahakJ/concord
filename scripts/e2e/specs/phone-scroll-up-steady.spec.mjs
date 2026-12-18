// Scrolling up through a long channel on a phone shows every message, and the
// conversation moves by exactly what the finger asked for.
//
// A long message folds behind "Show more" (Message.svelte foldLong). The fold
// used to be decided on the frame AFTER the row mounted, so every long message
// the window mounted above the reader stood at full length for one painted
// frame: the browser's scroll anchoring shifted the conversation to make room
// for it, the window measured the unfolded height, and the next frame took it
// back. Scrolling up jumped by a long message's height at a time and messages
// in between never reached the screen. The fold is now decided before the
// row's first paint.
//
// The window guesses the height of rows it has not drawn from the median of
// those it has, and every guess used to follow the median: in a channel of
// one-liners and long posts it swung between the two as rows were measured,
// the spacer above the screen jumped by thousands of pixels in a frame, and
// the next window was built for a scroll position that no longer meant the
// same row. A row's guess now stays what it was until it is measured.
//
// An older page also held the reader's place by an anchor taken when the page
// was ASKED for; the reader kept scrolling while it loaded, and its landing put
// them back where they had been, a jump the length of the fling so far. The
// anchor is now read when the rows go in.
//
// This scrolls a phone-sized feed up, one fixed step per animation frame, from
// the newest message to the first, across two older pages (200 rows open the
// channel, older pages are 200 each, and each takes 400ms to arrive). Every frame it records which messages
// are on screen and where. Every message must cross the screen, and a row on
// screen in two consecutive frames must have moved by the step and nothing
// else: anything more is the conversation jumping under the reader.
import { test, sleep } from "../harness.mjs";

const N = 620;
const STEP = 70; // px per frame, a brisk flick

test("phone: scrolling up shows every message and never jumps", async ({ world, assert, step, shot }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Kiln Club", members: [alice, bashir], channels: ["log"] });
  const ch = g.channels.log;
  const para = "The third firing ran hot near the top shelf, which explains the crawling on the bowls by the vent. ";
  // Eight shapes in turn: one-liners, a paragraph, a wall of text that folds
  // behind Show more, a code block, a list, a link. Half the rows are short
  // and half are tall, so the typical row height the window guesses with
  // swings between the two as rows get measured.
  const shapes = [
    (t) => `${t} ok`,
    (t) => `${t} ${para}`,
    (t) => `${t} ${para.repeat(24)}`,
    (t) => `${t} quick one`,
    (t) => `${t}\n\`\`\`\nramp 150/h to 1100\nramp 80/h to 1222\nhold 15\n\`\`\``,
    (t) => `${t} ${para.repeat(3)}`,
    (t) => `${t}\n- glaze A\n- glaze B\n- wax resist\n- sponge the foot`,
    (t) => `${t} see example.com/kiln/${t.slice(4)}`,
  ];
  const text = (i) => shapes[(i * 7) % shapes.length](`log ${String(i).padStart(4, "0")}`);
  step(`seed ${N} messages`);
  for (let i = 1; i <= 10; i++) await alice.sendRaw(ch, text(i));
  for (let i = 11; i <= N; i += 4) {
    const batch = [];
    for (let k = i; k < Math.min(N + 1, i + 4); k++) batch.push(alice.sendRaw(ch, text(k)));
    await Promise.all(batch);
  }
  await bashir.waitForMessage(ch, text(N), { timeout: 180000 });

  const b = await bashir.open({ viewport: "phone" });
  await b.openChannel("log", "Kiln Club");
  await b.waitForMessage(text(N).split("\n")[0]);
  await b.settled();
  await sleep(800);
  const { page } = b;

  // An older page takes a moment on a phone (two hundred rows through the
  // core); here it takes 400ms, and the scrolling goes on meanwhile.
  await page.evaluate(() => {
    const inner = window.fetch;
    window.fetch = async (...a) => {
      const res = await inner(...a);
      if (String(a[1]?.body || "").includes('"MessagesBefore"')) await new Promise((r) => setTimeout(r, 400));
      return res;
    };
  });

  step("scroll up a step per frame to the first message");
  const got = await page.evaluate(
    async ({ STEP }) => {
      const f = document.querySelector(".feed");
      const seen = new Set();
      const frames = [];
      let older = 0;
      let lastSh = f.scrollHeight;
      const t0 = performance.now();
      let idle = 0;
      await new Promise((done) => {
        let prev = null; // { rows: Map(id -> top), input }
        const tick = () => {
          const fr = f.getBoundingClientRect();
          const rows = new Map();
          for (const r of f.querySelectorAll(":scope > .msg[data-msg-id]")) {
            const b = r.getBoundingClientRect();
            if (b.bottom <= fr.top || b.top >= fr.bottom) continue;
            rows.set(r.dataset.msgId, [b.top, b.bottom]);
            const n = /\blog (\d{4})\b/.exec(r.textContent);
            if (n) seen.add(+n[1]);
          }
          if (prev) {
            const ds = [];
            // Both edges of every row seen twice: a row whose own height changed (a
            // name line going away as an older page puts its sender above it)
            // moves one edge and not the other; the conversation moving moves both.
            for (const [id, [top, bottom]] of rows)
              if (prev.rows.has(id)) ds.push(top - prev.rows.get(id)[0], bottom - prev.rows.get(id)[1]);
            ds.sort((a, b) => a - b);
            frames.push({
              // No row on screen in both frames, at a step far shorter than the
              // screen: the conversation jumped by more than a screenful.
              d: ds.length ? ds[ds.length >> 1] : rows.size && prev.rows.size ? Infinity : null,
              input: prev.input,
              common: ds.length,
              st: Math.round(f.scrollTop),
              // scrollTop moved by something other than this loop since its last write.
              ext: Math.round(f.scrollTop - prev.after),
              wrote: prev.wrote,
              // What sits above the rows, for a failure to say what moved.
              head: [...f.children].slice(0, 4).map((e) => `${e.className.split(" ")[0]}:${Math.round(e.getBoundingClientRect().height)}`).join(","),
            });
          }
          if (f.scrollHeight > lastSh + 2000) older++;
          lastSh = f.scrollHeight;
          const start = !!f.querySelector(".feed-start");
          if ((start && f.scrollTop <= 0) || performance.now() - t0 > 150000) return done();
          // The finger: scrollTop up by STEP. What it actually moved (clamped
          // at 0 while the next page loads) is the input this frame.
          const before = f.scrollTop;
          f.scrollTop = Math.max(0, before - STEP);
          const input = before - f.scrollTop;
          idle = input ? 0 : idle + 1;
          prev = { rows, input, after: f.scrollTop, wrote: Math.round(before) };
          requestAnimationFrame(tick);
        };
        requestAnimationFrame(tick);
      });
      return { seen: [...seen], frames, older, ms: Math.round(performance.now() - t0) };
    },
    { STEP },
  );
  await shot(b, "the first message");

  const seen = new Set(got.seen);
  const missed = [];
  for (let i = 1; i <= N; i++) if (!seen.has(i)) missed.push(i);
  // Movement: a row on screen in two frames moved by the input, give or take
  // the rounding of a fractional device pixel.
  const off = got.frames.filter((x) => x.d != null && Math.abs(x.d - x.input) > 6);
  const worst = off.reduce((w, x) => Math.max(w, Math.abs(x.d - x.input)), 0);
  console.log(`  ${got.frames.length} frames in ${got.ms}ms, ${got.older} older pages, ${seen.size} rows seen, ${missed.length} missed, ${off.length} jumps (worst ${Math.round(worst)}px)`);
  assert.ok(got.older >= 2, `crossed ${got.older} older-page landings, wanted two`);
  assert.equal(missed.length, 0, `${missed.length} messages never crossed the screen: ${missed.slice(0, 20).join(", ")}`);
  assert.equal(off.length, 0, `${off.length} frames where the conversation moved by other than the scroll (worst ${Math.round(worst)}px): ${JSON.stringify(off.slice(0, 8))}`);
});
