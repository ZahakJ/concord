// The floating call window stays inside the window in every channel. Placed
// in its corner, it steps right to clear the text you are reading and may lap
// the member list's edge by a little; with no member list beside the
// conversation that lap went past the window's own edge, so in a channel whose
// lines ran long (and only there) the window hung about 20 px off the right
// side at 1280 px wide.
import { test } from "../harness.mjs";

const dock = (app) => app.page.locator(".dock");

async function inside(app, assert, waitFor, where, log = () => {}) {
  await waitFor(async () => await dock(app).isVisible(), { timeout: 15000, message: `the call window in ${where}` });
  // The corner settles a frame or two after the panes do (FloatingCall's fit).
  await app.page.waitForTimeout(600);
  const r = await dock(app).evaluate((el) => {
    const b = el.getBoundingClientRect();
    const m = document.querySelector("main.chat")?.getBoundingClientRect();
    const range = document.createRange();
    let tr = 0;
    for (const x of document.querySelectorAll("main.chat .feed .msg .body")) {
      range.selectNodeContents(x);
      tr = Math.max(tr, range.getBoundingClientRect().right);
    }
    return { mainRight: m?.right, textRight: tr, left: b.left, right: b.right, top: b.top, bottom: b.bottom, vw: document.documentElement.clientWidth, vh: document.documentElement.clientHeight };
  });
  assert.ok(r.left >= 0 && r.right <= r.vw, `the call window runs off the side in ${where}: ${JSON.stringify(r)}`);
  assert.ok(r.top >= 0 && r.bottom <= r.vh, `the call window runs off the top or bottom in ${where}: ${JSON.stringify(r)}`);
  log(where, JSON.stringify(r));
  return r;
}

test("the floating call window stays inside a 1280 px window, long lines or short", async ({ world, assert, step, waitFor, shot, log }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({
    name: "Studio",
    members: [alice, bashir],
    channels: ["location", "mixing", { name: "Lounge", type: "voice" }],
  });
  await bashir.send(g.channels.location, "Back lot, gate 3.");
  const long =
    "Bounce the stems at 48k, keep the master bus clean of the limiter until the last pass, and leave three dB of headroom on every vocal take so the mix has room to breathe when the strings come in over the bridge.";
  for (let i = 0; i < 3; i++) await bashir.send(g.channels.mixing, `${long} (${i + 1})`);

  const a = await alice.open({ viewport: { width: 1280, height: 800 }, watchMedia: true, prefs: { memberPanel: false } });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  for (const app of [a, b]) {
    await app.openChannel("location", "Studio");
    await app.page.locator(".channel", { hasText: "Lounge" }).first().click();
  }

  step("short lines: #location");
  await a.openChannel("location", "Studio");
  await a.waitForMessage("Back lot, gate 3.");
  await inside(a, assert, waitFor, "#location", log);

  step("long lines: #mixing");
  await a.openChannel("mixing", "Studio");
  await a.waitForMessage("(3)");
  await inside(a, assert, waitFor, "#mixing", log);
  await shot(a, "dock in mixing");
});
