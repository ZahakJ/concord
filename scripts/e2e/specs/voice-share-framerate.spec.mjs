// A screen share plays as a moving picture, not a slideshow: the viewer
// decodes at least 20 frames a second of a 1080p30 share that keeps changing
// on a direct path, and at least 12 through the member relay on a circuit
// held to 300 kbit/s (CIRCUIT_VIDEO_BPS in lib/voice.js), at a sane size.
// Before the share had an encoding of its own these measured 13.9 fps at
// 1920x1080 direct and 1.4 fps at 1920x1080 on the circuit.
//
// The share is a canvas, 1920x1080 at 30 fps, drawn busy enough to cost the
// encoder like a video playing on screen. Chromium marks a real screen
// capture as a screencast and holds its resolution under pressure, dropping
// frames instead; the stand-in track carries contentHint "detail", which asks
// the encoder for exactly that, so it behaves as a real share does unless
// Concord says otherwise.
import { test } from "../harness.mjs";

function fakeScreen() {
  const md = navigator.mediaDevices;
  if (!md) return;
  md.getDisplayMedia = async () => {
    const c = document.createElement("canvas");
    c.width = 1920;
    c.height = 1080;
    const g = c.getContext("2d");
    // A desktop with text on it, and a 960x540 video playing in a window:
    // what a share of a film or a game looks like.
    g.fillStyle = "#f4f4f2";
    g.fillRect(0, 0, 1920, 1080);
    g.fillStyle = "#222";
    g.font = "22px sans-serif";
    for (let y = 40; y < 1080; y += 34) g.fillText("Concord screen share test, a line of ordinary text on a desktop ".repeat(2), 20, y);
    let n = 0;
    setInterval(() => {
      n++;
      const grd = g.createLinearGradient(480, 270, 1440, 810);
      grd.addColorStop(0, `hsl(${(n * 4) % 360} 70% 45%)`);
      grd.addColorStop(1, `hsl(${(n * 4 + 160) % 360} 70% 35%)`);
      g.fillStyle = grd;
      g.fillRect(480, 270, 960, 540);
      for (let k = 0; k < 12; k++) {
        g.fillStyle = `hsl(${(k * 30 + n * 6) % 360} 80% 60%)`;
        const x = 480 + ((n * (7 + k) + k * 80) % 900);
        const y = 270 + ((n * (3 + k) + k * 40) % 500);
        g.beginPath();
        g.arc(x, y, 30, 0, 7);
        g.fill();
      }
      g.fillStyle = "#fff";
      g.font = "40px sans-serif";
      g.fillText(`frame ${n}`, 520, 330);
    }, 1000 / 30);
    const s = c.captureStream(30);
    s.getVideoTracks()[0].contentHint = "detail";
    return s;
  };
}

// What the page receives and sends for video, over a window of ms.
async function videoStats(app, ms) {
  const read = () =>
    app.page.evaluate(async () => {
      const out = { inFrames: 0, w: 0, h: 0, outFrames: 0, outW: 0, outH: 0, limit: "", bps: 0, bytesIn: 0 };
      for (const pc of window.__pcs || []) {
        if (pc.connectionState !== "connected") continue;
        (await pc.getStats()).forEach((r) => {
          if (r.kind !== "video") return;
          if (r.type === "inbound-rtp") {
            out.inFrames += r.framesDecoded || 0;
            out.bytesIn += r.bytesReceived || 0;
            out.w = Math.max(out.w, r.frameWidth || 0);
            out.h = Math.max(out.h, r.frameHeight || 0);
          }
          if (r.type === "outbound-rtp") {
            out.outFrames += r.framesEncoded || 0;
            out.outW = Math.max(out.outW, r.frameWidth || 0);
            out.outH = Math.max(out.outH, r.frameHeight || 0);
            out.limit = r.qualityLimitationReason || out.limit;
          }
        });
      }
      return out;
    });
  const a = await read();
  await app.page.waitForTimeout(ms);
  const b = await read();
  const s = ms / 1000;
  return {
    fps: (b.inFrames - a.inFrames) / s,
    kbps: Math.round(((b.bytesIn - a.bytesIn) * 8) / s / 1000),
    w: b.w,
    h: b.h,
    outFps: (b.outFrames - a.outFrames) / s,
    outW: b.outW,
    outH: b.outH,
    limit: b.limit,
  };
}

for (const path of ["direct", "circuit"]) {
  const floor = path === "direct" ? 20 : 12;
  test(`a 1080p30 share reaches the viewer at ${floor} fps or more (${path})`, async ({ world, assert, step, waitFor, sleep }) => {
    const [alice, bashir] = await world.peers(2);
    await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
    if (path === "circuit") {
      for (const p of [alice, bashir]) {
        p.env.CONCORD_E2E_PEER_RELAY_ONLY = "1";
        p.env.CONCORD_E2E_RELAY_CIRCUIT = "1";
        await p.restart();
      }
    }
    const a = await alice.open({ viewport: "desktop", watchMedia: true });
    const b = await bashir.open({ viewport: "desktop", watchMedia: true, init: fakeScreen });
    for (const app of [a, b]) {
      await app.openChannel("general", "Studio");
      await app.page.locator(".channel", { hasText: "Lounge" }).first().click();
    }
    await a.waitForMedia("audio", { timeout: 60000 });

    step("Bashir shares a busy 1080p30 screen");
    await b.page.getByRole("button", { name: "Share screen" }).first().click();
    await a.waitForMedia("video", { timeout: 60000 });
    await sleep(8000); // past the encoder's ramp-up

    const rx = await videoStats(a, 8000);
    const tx = await videoStats(b, 3000);
    step(`viewer: ${rx.fps.toFixed(1)} fps at ${rx.w}x${rx.h}, ${rx.kbps} kbit/s; sender: ${tx.outFps.toFixed(1)} fps at ${tx.outW}x${tx.outH}, limited by ${tx.limit || "nothing"}`);
    assert.ok(rx.fps >= floor, `the viewer decodes ${rx.fps.toFixed(1)} fps (${rx.w}x${rx.h}, ${rx.kbps} kbit/s, sender limited by ${tx.limit})`);
    assert.ok(rx.h >= 360 && rx.h <= 1080 && rx.w <= 1920, `a sane picture size: ${rx.w}x${rx.h}`);
  }, { timeout: 240000 });
}
