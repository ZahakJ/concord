// Data widgets on a dashboard channel (docs/CHANNEL-PANELS.md §11, §14.3).
// The owner configures six panels of numbers, gauges, series, a table and a
// list, and pushes their data with PanelPush; a listed writer pushes its own
// registers; a second member's grid draws every widget, updates in place
// when a value is pushed, and dims a value that has gone stale. Then shots,
// desktop and phone, light and dark; SHOTS_OUT copies them out. Synthetic
// names and numbers only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

// A smooth, deterministic window of n points around base.
const wave = (n, base, amp, seed, drift = 0) =>
  Array.from({ length: n }, (_, i) => Math.round((base + amp * Math.sin((i + seed) / 5.3) + (amp / 3) * Math.sin((i * seed) / 2.1) + drift * i) * 10) / 10);

const W = (id, t, title, src, more = {}) => ({ id, t, title, src, ...more });

test("dashboard widgets: configured, pushed, drawn live, stale dims; shots", async ({ world, assert, step, waitFor, shot }) => {
  const out = process.env.SHOTS_OUT || "";
  const [maya, atlas, brook] = await world.peers(3, { names: ["Maya", "Atlas", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, atlas, brook], channels: ["ops"] });
  const ch = g.channels.ops;
  await maya.rpc("SetChannelView", g.id, ch, "dashboard");

  const now = Math.floor(Date.now() / 1000);
  const push = (who, pid, slot, kind, data) => who.rpc("PanelPush", ch, pid, slot, kind, JSON.stringify(data));
  const configure = (pid, title, widgets, writers = []) =>
    maya.rpc("PanelConfigure", ch, pid, JSON.stringify({ title, writers, widgets }));

  step("six panels, each a set of widgets");
  const fleet = await maya.rpc("PanelCreate", ch, "Fleet");
  await configure(fleet, "Fleet", [
    W("rps", "num", "Requests a second", [0, 16], { dec: 0 }),
    W("p95", "num", "Latency, p95", [0, 17], { unit: "ms", dec: 0, th: [250, 400] }),
    W("err", "num", "Error rate", [0, 18], { unit: "%", dec: 2, th: [1, 5] }),
    W("calls", "num", "Calls in progress", [0, 19], { dec: 0 }),
  ]);
  const hosts = await maya.rpc("PanelCreate", ch, "Hosts");
  await configure(
    hosts,
    "Hosts",
    [
      W("cpu", "gauge", "CPU", [1, 16], { unit: "%", min: 0, max: 100, th: [70, 90] }),
      W("mem", "gauge", "Memory", [1, 17], { unit: "%", min: 0, max: 100, th: [80, 95] }),
      W("disk", "gauge", "Disk", [1, 18], { unit: "%", min: 0, max: 100, th: [80, 90] }),
      W("load", "gauge", "Load", [1, 19], { min: 0, max: 16, dec: 1 }),
    ],
    [{ fingerprint: atlas.fingerprint, slots: 8, name: "Atlas" }],
  );
  const traffic = await maya.rpc("PanelCreate", ch, "Traffic");
  await configure(traffic, "Traffic", [
    W("rpsw", "series", "Requests a second", [0, 16], { dec: 0, min: 0, span: 6 }),
    W("latw", "series", "Latency, p95", [0, 17], { unit: "ms", dec: 0, th: [250, 400], span: 6 }),
  ]);
  const services = await maya.rpc("PanelCreate", ch, "Services");
  await configure(services, "Services", [
    W("svc", "table", "Health", [0, 16], { cols: ["Service", "State", "p50", "Region"], span: 6 }),
    W("relay", "series", "Relay traffic", [0, 17], { unit: "MB/s", dec: 1, span: 6, min: 0 }),
  ]);
  const release = await maya.rpc("PanelCreate", ch, "Release 0.70");
  await configure(release, "Release 0.70", [
    W("work", "list", "In motion", undefined, { span: 6 }),
    W("left", "num", "Items left", [0, 40], { dec: 0, iv: 3600 }),
    W("days", "num", "Days to the cut", [0, 41], { dec: 0, iv: 3600 }),
  ]);
  const mesh = await maya.rpc("PanelCreate", ch, "Mesh");
  await configure(mesh, "Mesh", [
    W("peers", "num", "Peers online", [0, 16], { dec: 0 }),
    W("relayed", "gauge", "Relayed share", [0, 17], { unit: "%", min: 0, max: 100, th: [40, 60] }),
    W("backup", "num", "Last backup size", [0, 18], { unit: "GB", dec: 1, iv: 2 }),
    W("rtt", "series", "Round trip", [0, 19], { unit: "ms", dec: 0, span: 3 }),
  ]);

  step("data from the owner and from a listed writer");
  await push(maya, fleet, 16, "num", { v: 1284 });
  await push(maya, fleet, 17, "num", { v: 312, s: "over target since 14:02" });
  await push(maya, fleet, 18, "num", { v: 0.42 });
  await push(maya, fleet, 19, "num", { v: 37, s: "6 with video" });
  await waitFor(async () => (await atlas.rpc("Panel", ch, hosts)).canWrite, { message: "Atlas was never listed" });
  await push(atlas, hosts, 16, "gauge", { v: 63 });
  await push(atlas, hosts, 17, "gauge", { v: 82.5 });
  await push(atlas, hosts, 18, "gauge", { v: 41 });
  await push(atlas, hosts, 19, "gauge", { v: 3.2 });
  await push(maya, traffic, 16, "series", { t0: now - 59 * 15, dt: 15, v: wave(60, 1200, 160, 3, 1.2) });
  await push(maya, traffic, 17, "series", { t0: now - 59 * 15, dt: 15, v: wave(60, 220, 70, 7, 1.4) });
  await push(maya, services, 16, "table", {
    rows: [
      ["api", "ok", "12 ms", "eu-west"],
      ["rendezvous", "ok", "9 ms", "us-east"],
      ["mailbox", "warn", "84 ms", "eu-west"],
      ["media relay", "ok", "21 ms", "ap-south"],
      ["push gateway", "bad", "timeout", "us-west"],
    ],
  });
  await push(maya, services, 17, "series", { t0: now - 89 * 10, dt: 10, v: wave(90, 42, 9, 5) });
  const items = [
    ["Data widgets", "building", 2],
    ["Feeds for CI status", "asked", 6],
    ["Voice rejoin after sleep", "review", 1],
    ["Signed Android builds", "building", -1],
    ["Store screenshots", "asked", 4],
  ];
  for (const [i, [t, st, d]] of items.entries()) {
    await maya.rpc("PanelAddItem", ch, release, JSON.stringify({ t, st, eta: new Date(Date.now() + d * 86400000).toISOString().slice(0, 10), ord: i }));
  }
  await push(maya, release, 40, "num", { v: 5 });
  await push(maya, release, 41, "num", { v: 6, s: "cut on Tuesday" });
  await push(maya, mesh, 16, "num", { v: 214 });
  await push(maya, mesh, 17, "gauge", { v: 46 });
  await push(maya, mesh, 18, "num", { v: 18.6, s: "nightly job" });
  await push(maya, mesh, 19, "series", { t0: now - 39 * 30, dt: 30, v: wave(40, 48, 12, 2) });

  await waitFor(async () => (await brook.rpc("DashboardPanels", ch)).filter((p) => p.widgets?.length).length === 6, {
    message: "the six panels never reached Brook",
  });

  step("Brook's grid draws every widget with its value");
  const a = await brook.open({ viewport: { width: 1440, height: 900 } });
  const { page } = a;
  await a.openChannel("ops", "Workshop");
  const dash = page.getByTestId("dashboard");
  await dash.getByTestId("widget-panel").first().waitFor();
  const tile = (id) => dash.locator(`[data-widget="${id}"]`);
  await waitFor(async () => (await dash.getByTestId("widget").count()) === 19, { message: "not every widget is drawn" });
  await waitFor(async () => /1,284/.test(await tile("rps").innerText()), { message: "the number was not drawn" });
  assert.match(await tile("p95").getAttribute("class"), /lvl-warn/, "a value over its warn threshold is not marked");
  assert.match(await tile("svc").innerText(), /push gateway/, "the table was not drawn");
  assert.equal(await tile("svc").locator(".dot.d-bad").count(), 1, "a bad cell is not a dot");
  assert.equal(await tile("rpsw").locator("path.line").count(), 1, "the series has no line");
  // The list's items arrive as their own records, after the panel itself.
  await waitFor(async () => /Data widgets/.test(await tile("work").innerText()), { message: "the list was not drawn" });
  assert.equal(await page.locator("script[src*='chart'], link[href*='chart']").count(), 0, "a charting library was loaded");

  step("a push updates the tile in place");
  await push(maya, fleet, 16, "num", { v: 1312 });
  await waitFor(async () => /1,312/.test(await tile("rps").innerText()), { message: "the pushed value never showed", timeout: 30000 });

  step("a value past three intervals dims and says so");
  await waitFor(async () => /\bstale\b/.test((await tile("backup").getAttribute("class")) || ""), { message: "the stale value was not dimmed", timeout: 20000 });
  await a.close();

  step("shots");
  const save = async (b, name) => {
    await sleep(600);
    await shot(b, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await b.page.screenshot({ path: path.join(out, `${name}.png`), fullPage: false });
    }
  };
  for (const theme of ["light", "dark"])
    for (const vp of ["desktop", "phone"]) {
      const b = await maya.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await b.prefs({ theme });
      await b.reload();
      await b.phoneHome();
      await b.openChannel("ops", "Workshop");
      await b.page.getByTestId("widget-panel").first().waitFor();
      if (vp === "desktop") {
        const x = b.page.getByRole("button", { name: "Close the inspector" });
        if (await x.count()) await x.click();
      }
      await sleep(900);
      await save(b, `after-dashboard-${vp}-${theme}`);
      if (vp === "phone") {
        await b.page.getByTestId("dashboard").evaluate((el) => el.scrollBy(0, 760));
        await save(b, `after-dashboard-${vp}-${theme}-2`);
      } else {
        await b.page.getByTestId("dashboard").evaluate((el) => el.scrollBy(0, 600));
        await save(b, `after-dashboard-${vp}-${theme}-2`);
      }
      await b.close();
    }

  step("close-ups of each widget, at 2x");
  for (const theme of ["light", "dark"]) {
    const b = await maya.open({ viewport: { width: 1440, height: 900 }, colorScheme: theme, scale: 2 });
    await b.prefs({ theme });
    await b.reload();
    await b.openChannel("ops", "Workshop");
    const x = b.page.getByRole("button", { name: "Close the inspector" });
    if (await x.count()) await x.click();
    await b.page.getByTestId("widget-panel").first().waitFor();
    await sleep(900);
    for (const [id, name] of [
      ["rps", "num"],
      ["p95", "num-warn"],
      ["mem", "gauge-warn"],
      ["cpu", "gauge"],
      ["latw", "series"],
      ["svc", "table"],
      ["work", "list"],
      ["backup", "num-stale"],
    ]) {
      const t = b.page.locator(`[data-widget="${id}"]`);
      await t.scrollIntoViewIfNeeded();
      await sleep(150);
      if (out) {
        fs.mkdirSync(path.join(out, "closeups"), { recursive: true });
        await t.screenshot({ path: path.join(out, "closeups", `${name}-${theme}.png`) });
      }
    }
    await b.close();
  }
}, { timeout: 20 * 60 * 1000 });
