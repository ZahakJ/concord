// Send effects (/hearts, /fireworks, /confetti) play over the whole screen,
// from the emoji, once. They used to be painted inside the message row, whose
// overflow clip cut every heart and spark off at the row's edges. This proves
// the effect layer lives outside the row and reaches past it, that it plays on
// live arrival and on your own send, and that it does not play again on reload
// or at all under reduced motion.
//
// FX_SHOTS=<dir> FX_SHOT_TAG=<before|after> saves mid-animation screenshots.
import path from "node:path";
import { test } from "../harness.mjs";

const PHONE = { width: 412, height: 915 };
const SHOTS = process.env.FX_SHOTS || "";
const TAG = process.env.FX_SHOT_TAG || "after";

async function shoot(app, name, ms = 900) {
  if (!SHOTS) return;
  await app.page.waitForTimeout(ms);
  await app.page.screenshot({ path: path.join(SHOTS, `emoji-fx-${TAG}-${name}.png`) });
}

// A slash command through the composer, as a person types it. The command
// menu may take the first Enter (or Send) to pick the command; the second sends.
async function sendCommand(app, cmd) {
  const c = app.composer();
  await c.click();
  await c.fill(cmd);
  for (let i = 0; i < 3 && (await c.inputValue()) !== ""; i++) {
    if (app.isPhone) await app.page.getByRole("button", { name: "Send", exact: true }).click();
    else await c.press("Enter");
    await app.page.waitForTimeout(400);
  }
}

// Where the effect is, against the row it belongs to. Read in the page.
const geometry = (id) => {
  const layer = document.querySelector(".fx-once");
  const row = document.querySelector(`.msg[data-msg-id="${id}"]`);
  const body = row?.querySelector(".body");
  if (!layer || !body) return null;
  const lr = layer.getBoundingClientRect();
  const br = body.getBoundingClientRect();
  // Every ancestor that clips the layer to less than the whole viewport.
  const clips = [];
  for (let el = layer.parentElement; el && el !== document.body; el = el.parentElement) {
    const s = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    const full = r.top <= 0 && r.left <= 0 && r.bottom >= innerHeight && r.right >= innerWidth;
    if ((s.overflow !== "visible" || /paint|strict|content/.test(s.contain)) && !full) clips.push(el.className || el.tagName);
  }
  // Particles that are already out of the row's vertical band and still
  // inside the layer: they would have been cut off by the old row clip.
  let outside = 0;
  for (const p of layer.querySelectorAll(".fxo")) {
    const r = p.getBoundingClientRect();
    if (r.height && (r.bottom < br.top - 4 || r.top > br.bottom + 4) && r.top >= lr.top && r.bottom <= lr.bottom) outside++;
  }
  return {
    inRow: !!layer.closest(".msg"),
    clips,
    layer: { top: lr.top, bottom: lr.bottom, height: lr.height, width: lr.width },
    body: { top: br.top, bottom: br.bottom, height: br.height },
    outside,
    opacity: Number(getComputedStyle(layer).opacity),
    pointer: getComputedStyle(layer).pointerEvents,
    vw: innerWidth,
    vh: innerHeight,
  };
};

test("send effects play over the screen, from the emoji, once", async ({ world, assert: strict, step, waitFor: wait, sleep }) => {
  // FX_SHOT_TAG=before photographs the old build, where every check fails:
  // checks are skipped there so the run reaches every shot.
  const before = TAG === "before";
  const gone = (app, timeout) =>
    app.page.locator(".fx-once").first().waitFor({ state: "detached", timeout }).catch((e) => {
      if (!before) throw e;
    });
  const assert = before ? { equal() {}, ok() {}, deepEqual() {} } : strict;
  const waitFor = before ? (fn, o = {}) => wait(fn, { ...o, timeout: 3000 }).catch(() => null) : wait;
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Party", members: [alice, bashir] });
  const general = g.allChannels[0];

  const b = await bashir.open({ viewport: PHONE, mobile: true });
  const a = await alice.open({ viewport: "desktop" });
  await b.openChannel(general.name, "Party");
  await a.openChannel(general.name, "Party");

  step("Alice sends hearts; Bashir's phone plays them over the whole screen");
  const hearts = await alice.send(general.id, "❤️ [fx](concord://fx/v1/hearts)");
  await b.page.locator(`.msg[data-msg-id="${hearts.id}"] .body`).waitFor();
  await b.page.locator(".fx-once").first().waitFor({ state: "attached", timeout: 8000 });
  await shoot(b, "phone-hearts");
  const geo = (await waitFor(() => b.page.evaluate(geometry, hearts.id).then((x) => x?.outside > 0 && x), {
    timeout: 4000,
    message: "no heart has left the row's band",
  })) || {};
  if (!before) {
  assert.equal(geo.inRow, false, "the effect layer is not inside the message row");
  assert.deepEqual(geo.clips, [], "nothing between the layer and the document clips it short of the viewport");
  assert.ok(geo.layer.height >= geo.vh - 1 && geo.layer.width >= geo.vw - 1, "the layer covers the viewport");
  assert.ok(geo.layer.height > geo.body.height * 3, "the layer is far taller than the row");
  assert.equal(geo.pointer, "none", "the layer never takes a tap");
  assert.ok(geo.opacity > 0 && geo.opacity <= 0.7, `the effect is light (opacity ${geo.opacity})`);
  }

  step("the layer tears itself down");
  await gone(b, 8000);

  step("Bashir sends fireworks himself; his phone plays them, Alice's desktop too");
  await sendCommand(b, "/fireworks");
  const fw = await wait(async () => (await bashir.messages(general.id)).find((m) => m.content.includes("fx/v1/fireworks")));
  await Promise.all([
    b.page.locator(".fx-once").first().waitFor({ state: "attached", timeout: 8000 }),
    a.page.locator(".fx-once").first().waitFor({ state: "attached", timeout: 8000 }),
  ]);
  await Promise.all([shoot(b, "phone-fireworks", 1500), shoot(a, "desktop-fireworks", 1500)]);
  const fgeo = await b.page.evaluate(geometry, fw.id);
  assert.equal(fgeo?.inRow, false, "own fireworks play outside the row");
  await gone(b, 10000);

  step("Alice sends confetti; her desktop and Bashir's phone pop it from the emoji");
  await sendCommand(a, "/confetti");
  await Promise.all([
    b.page.locator(".fx-once").first().waitFor({ state: "attached", timeout: 8000 }),
    a.page.locator(".fx-once").first().waitFor({ state: "attached", timeout: 8000 }),
  ]);
  await Promise.all([shoot(b, "phone-confetti", 700), shoot(a, "desktop-confetti", 700)]);
  await gone(b, 10000);

  step("a reload shows the same messages and plays nothing");
  await b.reload();
  await b.openChannel(general.name, "Party");
  await b.page.locator(`.msg[data-msg-id="${hearts.id}"] .body`).waitFor();
  await sleep(2500);
  assert.equal(await b.page.locator(".fx-once").count(), 0, "no effect replays on reload");

  step("under reduced motion nothing plays");
  const r = await bashir.open({ viewport: PHONE, mobile: true, reducedMotion: true });
  await r.openChannel(general.name, "Party");
  await alice.send(general.id, "🎉 [fx](concord://fx/v1/confetti)");
  await r.waitForMessage("🎉").catch(() => {});
  await sleep(1500);
  assert.equal(await r.page.locator(".fx-once").count(), 0, "reduced motion plays no effect");
});
