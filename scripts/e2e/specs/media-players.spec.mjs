// Concord's own video and audio players (VideoAttachment.svelte,
// AudioAttachment.svelte): a video is sent with a poster frame the sender
// drew from its first good frame, the reader sees that poster and the clip's
// length before fetching anything, and the controls answer the mouse, the
// keyboard and a finger, in both themes and at phone width.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const FIX = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "fixtures");
// clip.mp4: 0.6 s of black, then 5.4 s of test pattern with a tone, 640×360.
const CLIP = path.join(FIX, "clip.mp4");
// tune.m4a: 9 s of a pulsing tone.
const TUNE = path.join(FIX, "tune.m4a");

const setTheme = async (a, theme) => {
  await a.page.evaluate((t) => {
    const p = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
    p.theme = t;
    localStorage.setItem("concord.prefs", JSON.stringify(p));
  }, theme);
  await a.reload();
};

// Mean luma of an <img> (0..1), drawn small.
const luma = (loc) =>
  loc.evaluate((img) => {
    const c = document.createElement("canvas");
    c.width = 32;
    c.height = 18;
    const g = c.getContext("2d");
    g.drawImage(img, 0, 0, 32, 18);
    const d = g.getImageData(0, 0, 32, 18).data;
    let s = 0;
    for (let i = 0; i < d.length; i += 4) s += (0.2126 * d[i] + 0.7152 * d[i + 1] + 0.0722 * d[i + 2]) / 255;
    return s / (d.length / 4);
  });

// Nothing of the player but the seek control itself may be drawn over the
// track or the strip just above it; the time tip is allowed only while the
// track is hovered, and must be gone (opacity 0) otherwise.
async function trackClear(vp, hovered) {
  await vp.page().waitForTimeout(250); // the tip's fade
  const bad = await vp.evaluate((root, hovered) => {
    const track = root.querySelector(".vp-track").getBoundingClientRect();
    const band = { top: track.top - 10, bottom: track.bottom, left: track.left, right: track.right };
    const seen = (el) => {
      for (let e = el; e && e !== root.parentElement; e = e.parentElement) {
        const cs = getComputedStyle(e);
        if (cs.display === "none" || cs.visibility === "hidden" || Number(cs.opacity) < 0.02) return false;
      }
      return true;
    };
    const out = [];
    for (const el of root.querySelectorAll("*")) {
      if (el.matches("video, .vp-poster") || el.closest(".vp-track") || el.matches(".vp-seek, .vp-bar, .vp-knob")) continue;
      if (el.matches(".vp-tip") && hovered) continue;
      const r = el.getBoundingClientRect();
      if (!r.width || !r.height || !seen(el)) continue;
      if (r.left < band.right && r.right > band.left && r.top < band.bottom && r.bottom > band.top)
        if (!el.contains(root.querySelector(".vp-track"))) out.push(`${el.tagName}.${el.className}`);
    }
    return out;
  }, hovered);
  return bad;
}

test("video and audio play in Concord's own players", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Screening", members: [alice, bashir] });
  const ch = g.channels.general;
  const shots = path.join(world.dir, "player-shots");
  fs.mkdirSync(shots, { recursive: true });
  const snap = (loc, name) => loc.screenshot({ path: path.join(shots, `${name}.png`) });

  step("Alice stages the clip; a poster is drawn while it waits");
  const a = await alice.open();
  await a.openChannel("general", "Screening");
  await a.attach(CLIP);
  const poster = a.page.locator(".attach-tray .af-poster");
  await waitFor(async () => (await poster.count()) === 1, { message: "the staged clip's poster" });
  await shot(a, "staged clip with poster");
  await a.composer().press("Enter");
  await a.attach(TUNE);
  await waitFor(async () => (await a.page.locator(".attach-tray .att-chip").count()) === 1, { message: "the tune staged" });
  await a.composer().press("Enter");
  const sent = async () => (await alice.messages(ch)).filter((m) => m.content.includes("concord://file/v1/"));
  await waitFor(async () => (await sent()).length === 2, { message: "both files sent" });
  const vmsg = (await sent()).find((m) => m.content.includes("[lp](concord://lp/v1/"));
  assert.ok(vmsg, "the video carries a poster rider");

  step("Bashir sees the poster, not black, and the length, before fetching");
  const b = await bashir.open({ viewport: { width: 1280, height: 860 } });
  await b.openChannel("general", "Screening");
  const vp = b.page.getByTestId("video-player");
  const pimg = vp.locator(".vp-poster");
  await waitFor(async () => (await pimg.count()) === 1 && (await pimg.evaluate((e) => e.naturalWidth)) > 0, { message: "the poster in Bashir's feed" });
  assert.ok((await luma(pimg)) > 0.1, "the poster is the first good frame, past the black lead-in");
  assert.equal(await vp.locator("video").count(), 0, "nothing fetched before play");
  assert.match(await vp.locator(".vp-chip").innerText(), /0:06/, "the clip's length shows before it is fetched");
  await vp.scrollIntoViewIfNeeded();
  await snap(vp, "video-poster-desktop-dark");

  step("play: the bar comes up and time moves");
  await b.page.getByTestId("video-play").click();
  const video = vp.locator("video");
  await waitFor(async () => (await video.count()) === 1 && (await video.evaluate((v) => !v.paused && v.currentTime > 0.4)), { message: "the video playing" });
  await vp.hover();
  await waitFor(async () => (await vp.locator(".vp-time").innerText()).startsWith("0:0"), { message: "the time" });
  const label = (sel) => vp.locator(sel).getAttribute("aria-label");
  assert.equal(await label('[data-testid="video-toggle"]'), "Pause (k)");
  assert.equal(await vp.locator(".vp-seek").getAttribute("role"), "slider");
  await vp.locator(".vp-seek").hover({ position: { x: 120, y: 9 } });
  assert.deepEqual(await trackClear(vp, true), [], "only the tip over the track while it is hovered");
  assert.ok(Number(await vp.locator(".vp-tip").evaluate((e) => getComputedStyle(e).opacity)) > 0.9, "the tip shows on hover");
  const th = await vp.locator(".vp-track").evaluate((e) => e.getBoundingClientRect().height);
  assert.ok(th >= 7, `the track grows on hover (${th}px)`);
  await snap(vp, "video-playing-desktop-dark");

  step("the keyboard: k, arrows, m, speed");
  await vp.focus();
  await b.page.keyboard.press("k");
  await waitFor(() => video.evaluate((v) => v.paused), { message: "k pauses" });
  const t0 = await video.evaluate((v) => v.currentTime);
  await b.page.keyboard.press("ArrowLeft");
  const t1 = await video.evaluate((v) => v.currentTime);
  assert.ok(t1 < t0 - 0.3 || t1 === 0, `left seeks back (${t0} → ${t1})`);
  await b.page.keyboard.press("ArrowRight");
  assert.ok((await video.evaluate((v) => v.currentTime)) > t1 + 0.3, "right seeks on");
  await b.page.keyboard.press("m");
  assert.equal(await video.evaluate((v) => v.muted), true, "m mutes");
  assert.equal(await label('[aria-pressed="true"]'), "Unmute (m)");
  await b.page.keyboard.press("m");
  await b.page.getByTestId("video-speed").click();
  assert.equal(await video.evaluate((v) => v.playbackRate), 1.25, "speed steps to 1.25");
  assert.equal(await b.page.getByTestId("video-speed").innerText(), "1.25×");
  assert.deepEqual(await trackClear(vp, false), [], "nothing over the track, and no tip, off it");
  const tr = await vp.locator(".vp-track").evaluate((e) => e.getBoundingClientRect().height);
  assert.ok(tr >= 5 && tr < 7, `the track at rest (${tr}px)`);
  await snap(vp, "video-paused-desktop-dark");

  step("playing with the pointer away, the controls fade");
  await video.evaluate((v) => (v.currentTime = 0));
  await b.page.getByTestId("video-toggle").click();
  await b.page.mouse.move(5, 5);
  await waitFor(() => vp.evaluate((e) => e.classList.contains("idle")), { message: "the controls to fade", timeout: 8000 });
  await waitFor(async () => Number(await vp.locator(".vp-bar").evaluate((e) => getComputedStyle(e).opacity)) < 0.05, { message: "the bar faded" });
  await vp.hover();
  await waitFor(() => vp.evaluate((e) => !e.classList.contains("idle")), { message: "the controls back on a move" });
  await b.page.getByTestId("video-toggle").click();

  step("the audio file gets the compact player; voice clips keep theirs");
  const ap = b.page.getByTestId("audio-player");
  assert.equal(await ap.count(), 1);
  await ap.scrollIntoViewIfNeeded();
  await snap(ap, "audio-idle-desktop-dark");
  await b.page.getByTestId("audio-play").click();
  await waitFor(async () => /^0:0[1-9]/.test(await ap.locator(".ap-time").innerText()), { message: "the tune playing" });
  await b.page.getByTestId("audio-speed").click();
  assert.equal(await b.page.getByTestId("audio-speed").innerText(), "1.25×");
  await snap(ap, "audio-playing-desktop-dark");
  await b.page.getByTestId("audio-play").click();

  step("light theme");
  await setTheme(b, "light");
  await b.openChannel("general", "Screening");
  await waitFor(async () => (await b.page.locator(".vp-poster").count()) === 1, { message: "the poster again" });
  await snap(b.page.getByTestId("video-player"), "video-poster-desktop-light");
  await snap(b.page.getByTestId("audio-player"), "audio-idle-desktop-light");
  await b.page.getByTestId("video-play").click();
  await waitFor(() => b.page.locator("video").evaluate((v) => !v.paused && v.currentTime > 1.5), { message: "playing in light" });
  await b.page.getByTestId("video-toggle").click();
  await waitFor(() => b.page.locator("video").evaluate((v) => v.paused), { message: "paused in light" });
  assert.deepEqual(await trackClear(b.page.getByTestId("video-player"), false), [], "light: nothing over the track");
  await snap(b.page.getByTestId("video-player"), "video-paused-desktop-light");
  await shot(b, "desktop light feed");
  await b.close();

  step("phone, dark and light");
  for (const theme of ["dark", "light"]) {
    const p = await bashir.open({ viewport: { width: 390, height: 844 }, mobile: true, colorScheme: theme });
    await setTheme(p, theme);
    // The reload may land back in the conversation rather than on the lists.
    const inChat = (await p.composer().isVisible().catch(() => false)) && /general/.test((await p.composer().getAttribute("placeholder")) || "");
    if (!inChat) {
      const back = p.page.getByRole("button", { name: /^Back to (channels|messages)$/ });
      if (await back.isVisible().catch(() => false)) await back.tap();
      await p.openChannel("general", "Screening");
    }
    const pv = p.page.getByTestId("video-player");
    await waitFor(async () => (await pv.locator(".vp-poster").count()) === 1, { message: `phone ${theme} poster` });
    const box = await pv.boundingBox();
    assert.ok(box.width <= 390 && box.x >= 0, `the frame fits the phone (${JSON.stringify(box)})`);
    await snap(pv, `video-poster-phone-${theme}`);
    await p.page.getByTestId("video-play").tap();
    await waitFor(() => pv.locator("video").evaluate((v) => !v.paused && v.currentTime > 0.5), { message: `phone ${theme} playing` });
    // On a finger the bar fades while playing; the first tap on the picture
    // brings it back without pausing, and the pause button then pauses.
    await waitFor(() => pv.evaluate((e) => e.classList.contains("idle")), { message: `phone ${theme}: the bar fades`, timeout: 8000 });
    await pv.locator("video").tap();
    await waitFor(() => pv.evaluate((e) => !e.classList.contains("idle")), { message: `phone ${theme}: a tap shows the bar` });
    assert.equal(await pv.locator("video").evaluate((v) => v.paused), false, `phone ${theme}: that tap did not pause`);
    await pv.locator("video").evaluate((v) => (v.currentTime = 2));
    // Let the bar's idle clock nearly run out: a touch on a control must
    // still land on it, not on the picture behind a bar fading out.
    await p.page.waitForTimeout(1500);
    // A finger lifting is a pointerleave too; it must not hide the bar
    // before the tap's click lands on the button under it.
    await p.page.getByTestId("video-toggle").tap();
    await waitFor(() => pv.locator("video").evaluate((v) => v.paused && !v.ended), { message: `phone ${theme}: a tap on pause pauses` });
    await p.page.waitForTimeout(400);
    assert.equal(await pv.locator("video").evaluate((v) => v.paused), true, `phone ${theme}: still paused`);
    const btn = await p.page.getByTestId("video-toggle").boundingBox();
    assert.ok(btn.width >= 44 && btn.height >= 44, `finger-sized controls (${JSON.stringify(btn)})`);
    assert.deepEqual(await trackClear(pv, false), [], `phone ${theme}: nothing over the track`);
    await snap(pv, `video-paused-phone-${theme}`);
    const pa = p.page.getByTestId("audio-player");
    await pa.scrollIntoViewIfNeeded();
    const abox = await pa.boundingBox();
    assert.ok(abox.x + abox.width <= 390, "the audio row fits the phone");
    await snap(pa, `audio-idle-phone-${theme}`);
    await shot(p, `phone ${theme} feed`);
    await p.close();
  }
});
