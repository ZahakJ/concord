// Performance of data widgets (docs/CHANNEL-PANELS.md §11, §14.3). Not a
// gate: it prints numbers. 1) A dashboard of 64 panels and 200 widgets: how
// long the grid takes to draw every tile, and to redraw one panel after a
// push. 2) Twelve series pushed at the sender's floor (one push per register
// per 5 s) for a minute: the CPU the receiving member's core and page spend,
// against a quiet minute's baseline.
import fs from "node:fs";
import { test, sleep } from "../harness.mjs";

const cpuMs = (pid) => {
  // utime + stime, in clock ticks (100 a second on Linux).
  const f = fs.readFileSync(`/proc/${pid}/stat`, "utf8");
  const rest = f.slice(f.lastIndexOf(")") + 2).split(" ");
  return (Number(rest[11]) + Number(rest[12])) * 10;
};

const wave = (n, base, amp, seed) => Array.from({ length: n }, (_, i) => Math.round((base + amp * Math.sin((i + seed) / 4.7)) * 10) / 10);

test("perf: 64 panels, 200 widgets; 12 series at the floor", async ({ world, step, waitFor }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const g = await world.guild({ name: "Perf", members: [maya, brook], channels: ["wall", "feeds"] });
  const ch = g.channels.wall;
  await maya.rpc("SetChannelView", g.id, ch, "dashboard");
  const now = Math.floor(Date.now() / 1000);

  step("64 panels, 200 widgets, with data");
  const kinds = ["num", "gauge", "series"];
  let made = 0;
  const pids = [];
  for (let p = 0; p < 64; p++) {
    const n = p < 8 ? 4 : 3;
    const pid = await maya.rpc("PanelCreate", ch, `Panel ${p + 1}`);
    pids.push(pid);
    const widgets = [];
    for (let i = 0; i < n; i++) {
      const t = kinds[(p + i) % 3];
      widgets.push({ id: `w${i}`, t, title: `${t} ${p + 1}.${i + 1}`, src: [0, 16 + i], unit: "%", min: 0, max: 100, span: t === "series" ? 6 : 3 });
    }
    await maya.rpc("PanelConfigure", ch, pid, JSON.stringify({ title: `Panel ${p + 1}`, writers: [], widgets }));
    for (let i = 0; i < n; i++) {
      const t = kinds[(p + i) % 3];
      const data = t === "series" ? { t0: now - 59 * 15, dt: 15, v: wave(60, 50, 30, p + i) } : { v: 20 + ((p * 7 + i * 13) % 70) };
      await maya.rpc("PanelPush", ch, pid, 16 + i, t, JSON.stringify(data));
      made++;
    }
  }
  console.log(`[perf] widgets made: ${made}`);
  const t0 = Date.now();
  const all = await maya.rpc("DashboardPanels", ch);
  console.log(`[perf] DashboardPanels (64 panels, ${made} widgets): ${Date.now() - t0} ms in the core round trip, ${all.length} panels`);

  step("the grid draws every tile");
  const a = await maya.open({ viewport: { width: 1440, height: 900 } });
  await a.openChannel("feeds", "Perf");
  await sleep(1000);
  const { page } = a;
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Performance.enable");
  const metric = async (name) => (await cdp.send("Performance.getMetrics")).metrics.find((m) => m.name === name)?.value || 0;
  const runs = [];
  for (let r = 0; r < 3; r++) {
    await a.openChannel("feeds", "Perf");
    await sleep(800);
    const task0 = await metric("TaskDuration");
    const start = await page.evaluate(() => performance.now());
    await a.openChannel("wall", "Perf");
    const end = await page.evaluate(
      (want) =>
        new Promise((res) => {
          const tick = () => (document.querySelectorAll('[data-testid="widget"]').length >= want ? requestAnimationFrame(() => res(performance.now())) : requestAnimationFrame(tick));
          tick();
        }),
      made,
    );
    const task = (await metric("TaskDuration")) - task0;
    runs.push({ ms: Math.round(end - start), task: Math.round(task * 1000) });
  }
  console.log(`[perf] open the wall to all ${made} tiles drawn: ${runs.map((r) => `${r.ms} ms (main-thread tasks ${r.task} ms)`).join(", ")}`);

  // One push redraws one panel.
  const pushes = [];
  for (let r = 0; r < 5; r++) {
    const v = 10 + r * 11;
    const before = await page.evaluate(() => performance.now());
    await maya.rpc("PanelPush", ch, pids[9], 16, "num", JSON.stringify({ v: v + 0.5 }));
    await page.waitForFunction((txt) => [...document.querySelectorAll('[data-testid="widget"]')].some((e) => e.textContent.includes(txt)), `${v}.5`, { timeout: 20000 });
    pushes.push(Math.round((await page.evaluate(() => performance.now())) - before));
    await sleep(5200);
  }
  console.log(`[perf] a push to the visible tile, call to repaint (includes the 1 s event debounce): ${pushes.join(", ")} ms`);
  await a.close();

  step("12 series pushed at the floor for a minute; the receiver's CPU");
  const feeds = g.channels.feeds;
  const fp = [];
  for (let p = 0; p < 3; p++) {
    const pid = await maya.rpc("PanelCreate", feeds, `Feeds ${p + 1}`);
    const widgets = Array.from({ length: 4 }, (_, i) => ({ id: `s${i}`, t: "series", title: `Series ${p * 4 + i + 1}`, src: [0, 16 + i], span: 6 }));
    await maya.rpc("PanelConfigure", feeds, pid, JSON.stringify({ title: `Feeds ${p + 1}`, writers: [], widgets }));
    fp.push(pid);
  }
  await waitFor(async () => (await brook.rpc("ChannelPanels", feeds)).filter((p) => p.widgets?.length === 4).length === 3, { message: "the feed panels never reached Brook" });
  for (const pid of fp) for (let i = 0; i < 4; i++) await maya.rpc("PanelPush", feeds, pid, 16 + i, "series", JSON.stringify({ append: [Math.floor(Date.now() / 1000), 50], dt: 5 }));
  await maya.rpc("SetChannelView", g.id, feeds, "dashboard");
  const b = await brook.open({ viewport: { width: 1440, height: 900 } });
  await b.openChannel("feeds", "Perf");
  await b.page.getByTestId("widget-panel").first().waitFor();
  const bcdp = await b.page.context().newCDPSession(b.page);
  await bcdp.send("Performance.enable");
  const bmetric = async (name) => (await bcdp.send("Performance.getMetrics")).metrics.find((m) => m.name === name)?.value || 0;
  const pidB = brook.child.pid;
  const pidM = maya.child.pid;
  await sleep(5000);

  // Baseline: a quiet minute, the page open on the dashboard.
  let c0 = cpuMs(pidB);
  let m0 = cpuMs(pidM);
  let p0 = await bmetric("TaskDuration");
  await sleep(60000);
  const idle = { core: cpuMs(pidB) - c0, sender: cpuMs(pidM) - m0, page: Math.round(((await bmetric("TaskDuration")) - p0) * 1000) };

  // A minute of twelve series, one push each every 5 s.
  c0 = cpuMs(pidB);
  m0 = cpuMs(pidM);
  p0 = await bmetric("TaskDuration");
  const end = Date.now() + 60000;
  let sent = 0;
  let k = 0;
  while (Date.now() < end) {
    const tick = Date.now();
    for (const pid of fp)
      for (let i = 0; i < 4; i++) {
        await maya.rpc("PanelPush", feeds, pid, 16 + i, "series", JSON.stringify({ append: [Math.floor(Date.now() / 1000), 50 + 30 * Math.sin((k + i) / 3)], dt: 5 }));
        sent++;
      }
    k++;
    await sleep(Math.max(0, 5000 - (Date.now() - tick)));
  }
  const busy = { core: cpuMs(pidB) - c0, sender: cpuMs(pidM) - m0, page: Math.round(((await bmetric("TaskDuration")) - p0) * 1000) };
  console.log(`[perf] 12 series at the floor, ${sent} pushes in 60 s`);
  console.log(`[perf]   receiver core CPU: ${busy.core} ms/min (quiet minute ${idle.core}), so ${((busy.core - idle.core) / 600).toFixed(2)} % of one core`);
  console.log(`[perf]   sender core CPU:   ${busy.sender} ms/min (quiet minute ${idle.sender})`);
  console.log(`[perf]   receiver page main-thread tasks: ${busy.page} ms/min (quiet minute ${idle.page})`);
  await b.close();
}, { timeout: 25 * 60 * 1000 });
