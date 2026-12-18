// What a release-shot scene works with: the cast, a page in a theme, and a
// capture cropped to the feature. See scripts/release-shots.mjs.
import fs from "node:fs";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { sleep, waitFor } from "../e2e/harness.mjs";
import { avatarURI } from "./avatars.mjs";

// The people in every shot. Invented, with portraits drawn by avatars.mjs.
export const CAST = {
  maya: { name: "Maya Okafor", bio: "Sound and story at Northwind." },
  tomas: { name: "Tomás Herrera", bio: "Producer. Coffee first." },
  lina: { name: "Lina Haddad", bio: "Editing, mostly." },
  jonas: { name: "Jonas Berg", bio: "Field recordings and long walks." },
  priya: { name: "Priya Raman", bio: "Schedules, budgets, snacks." },
  ledger: { name: "Ledger", bio: "Keeps the studio's calendar." },
};

export const THEMES = (process.env.RELEASE_SHOTS_THEMES || "light,dark").split(",");

// A silent microphone, and one that speaks: a voice-like tone that swells,
// so a speaker's ring is lit and its glow moves.
export function quietMic() {
  const md = navigator.mediaDevices;
  const orig = md.getUserMedia.bind(md);
  md.getUserMedia = async (c) => {
    const s = await orig(c);
    if (c && c.audio) {
      const ac = new AudioContext();
      const d = ac.createMediaStreamDestination();
      for (const t of s.getAudioTracks()) {
        s.removeTrack(t);
        t.stop();
      }
      s.addTrack(d.stream.getAudioTracks()[0]);
    }
    return s;
  };
}
export function speakingMic() {
  const md = navigator.mediaDevices;
  const orig = md.getUserMedia.bind(md);
  md.getUserMedia = async (c) => {
    const s = await orig(c);
    if (c && c.audio) {
      const ac = new AudioContext();
      const o = ac.createOscillator();
      const g = ac.createGain();
      const lfo = ac.createOscillator();
      const depth = ac.createGain();
      o.type = "sawtooth";
      o.frequency.value = 160;
      g.gain.value = 0.45;
      lfo.frequency.value = 0.6;
      depth.gain.value = 0.2;
      lfo.connect(depth).connect(g.gain);
      const d = ac.createMediaStreamDestination();
      o.connect(g).connect(d);
      o.start();
      lfo.start();
      for (const t of s.getAudioTracks()) {
        s.removeTrack(t);
        t.stop();
      }
      s.addTrack(d.stream.getAudioTracks()[0]);
    }
    return s;
  };
}

export function makeKit(t, scene) {
  const out = path.join(process.env.RELEASE_SHOTS_RAW, scene.version);
  fs.mkdirSync(out, { recursive: true });
  const kit = {
    ...t,
    sleep,
    waitFor,
    THEMES,
    // n people from the cast, started, named and pictured.
    async cast(keys) {
      const peers = await t.world.peers(keys.length, { names: keys.map((k) => CAST[k].name) });
      for (let i = 0; i < keys.length; i++) {
        const p = peers[i];
        p.key = keys[i];
        await p.rpc("SetProfile", CAST[keys[i]].name, "", "", "", avatarURI(keys[i]), "", "", CAST[keys[i]].bio);
      }
      return peers;
    },
    // A page on `peer` in `theme`, at twice the pixels.
    // `quiet` lists guild ids whose owner nudges ("Name an heir") are put
    // away, as a person who had read them once would have.
    async open(peer, { theme, viewport = "desktop", prefs = {}, quiet = [], ...rest } = {}) {
      const app = await peer.open({
        viewport,
        scale: 2,
        colorScheme: theme,
        prefs: { theme, notifyAskDeclined: true, layoutHintSeen: true, ...prefs },
        unlock: false,
        ...rest,
      });
      // Invite and link codes list the capturing machine's addresses, its
      // public IPv6 among them, and these pictures ship in every build and
      // the README. Every shot gets codes that hold nothing.
      await app.ctx.route("**/rpc", async (route) => {
        let method = "";
        try {
          method = JSON.parse(route.request().postData() || "{}").method;
        } catch {}
        if (method === "InviteCode" || method === "LinkOffer") {
          const code = Buffer.from(Array.from({ length: 190 }, (_, i) => (i * 73 + 41) & 255)).toString("base64url");
          return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: code }) });
        }
        return route.fallback();
      });
      if (quiet.length) {
        const seen = Object.fromEntries(quiet.flatMap((id) => [[id, true], [`heir:${id}`, true]]));
        await app.ctx.addInitScript((s) => localStorage.setItem("heirNudgeDismissed", s), JSON.stringify(seen));
      }
      if (rest.unlock !== false) await app.unlock();
      app.theme = theme;
      await app.page.addStyleTag({ content: "*{caret-color:transparent!important}" }).catch(() => {});
      return app;
    },
    // A screenshot of `target` (a locator, or a {x,y,width,height} box in
    // CSS pixels), grown by `pad` and kept on the page. Written as
    // <name>[-phone]-<theme>.png for release-shots.mjs to encode.
    async capture(app, name, target, { pad = 0, phone = false, settle = 500, keepMouse = false } = {}) {
      if (!keepMouse) await app.page.mouse.move(1, 1).catch(() => {});
      await sleep(settle);
      let box = target;
      if (typeof target?.boundingBox === "function") box = await target.boundingBox();
      if (!box) throw new Error(`${name}: nothing to capture`);
      const vp = app.page.viewportSize();
      const x = Math.max(0, Math.floor(box.x - pad));
      const y = Math.max(0, Math.floor(box.y - pad));
      const clip = {
        x,
        y,
        width: Math.min(vp.width, Math.ceil(box.x + box.width + pad)) - x,
        height: Math.min(vp.height, Math.ceil(box.y + box.height + pad)) - y,
      };
      const file = path.join(out, `${name}${phone ? "-phone" : ""}-${app.theme}.png`);
      await app.page.screenshot({ path: file, clip, animations: "allow" });
      t.step(`captured ${path.relative(process.cwd(), file)} (${clip.width}×${clip.height})`);
      return file;
    },
    // A picture file made here: a landscape painted in the browser, for a
    // scene that needs a photo.
    async paintPhoto(app, file, { w = 4000, h = 3000 } = {}) {
      const b64 = await app.page.evaluate(
        ({ w, h }) => {
          const c = document.createElement("canvas");
          c.width = w;
          c.height = h;
          const x = c.getContext("2d");
          const sky = x.createLinearGradient(0, 0, 0, h * 0.7);
          sky.addColorStop(0, "#2c3e78");
          sky.addColorStop(0.55, "#d9826b");
          sky.addColorStop(1, "#f4c27a");
          x.fillStyle = sky;
          x.fillRect(0, 0, w, h);
          x.fillStyle = "rgba(255,236,190,.95)";
          x.beginPath();
          x.arc(w * 0.66, h * 0.52, h * 0.07, 0, Math.PI * 2);
          x.fill();
          const ridge = (base, amp, seed, color) => {
            x.fillStyle = color;
            x.beginPath();
            x.moveTo(0, h);
            for (let i = 0; i <= 80; i++) {
              const px = (i / 80) * w;
              const py = base + Math.sin(i * 0.37 + seed) * amp + Math.sin(i * 0.11 + seed * 2) * amp * 1.6;
              x.lineTo(px, py);
            }
            x.lineTo(w, h);
            x.fill();
          };
          ridge(h * 0.6, h * 0.025, 1, "#7a4f6d");
          ridge(h * 0.68, h * 0.03, 2.4, "#4b3558");
          ridge(h * 0.78, h * 0.035, 4.1, "#2a2140");
          const lake = x.createLinearGradient(0, h * 0.84, 0, h);
          lake.addColorStop(0, "#c7866f");
          lake.addColorStop(1, "#1d1830");
          x.fillStyle = lake;
          x.fillRect(0, h * 0.86, w, h * 0.14);
          return c.toDataURL("image/jpeg", 0.9).split(",")[1];
        },
        { w, h },
      );
      fs.writeFileSync(file, Buffer.from(b64, "base64"));
      return file;
    },
    // A six-second clip: the same landscape drifting, made with ffmpeg.
    async paintClip(app, dir) {
      const still = await kit.paintPhoto(app, path.join(dir, "still.jpg"), { w: 1920, h: 1080 });
      const clip = path.join(dir, "Lakeside at dusk.mp4");
      execFileSync("ffmpeg", [
        "-y", "-loglevel", "error", "-loop", "1", "-i", still,
        "-f", "lavfi", "-i", "sine=frequency=220:duration=6",
        "-vf", "scale=2560:-1,zoompan=z='1+0.0008*on':d=150:s=1280x720:fps=25",
        "-t", "6", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", clip,
      ]);
      return clip;
    },
  };
  return kit;
}
