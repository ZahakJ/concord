// Not a test: the README's pictures, made the way the release shots are
// (fresh peers, a private rendezvous, the invented cast of kit.mjs). Run as
//
//   RELEASE_SHOTS_RAW=.dev/readme-shots node scripts/e2e/run.mjs scripts/release-shots/readme.spec.mjs
//
// and encode .dev/readme-shots/readme/*.png into docs/media/readme/.
import { test } from "../e2e/harness.mjs";
import { makeKit, speakingMic } from "./kit.mjs";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

// Guild icons, drawn here: a weather vane on teal, and a moon on night blue.
const VANE = `<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#1f8f86"/><stop offset="1" stop-color="#155e6b"/></linearGradient></defs>
<rect width="256" height="256" fill="url(#g)"/>
<g fill="none" stroke="#f4efe4" stroke-width="10" stroke-linecap="round" stroke-linejoin="round">
<path d="M128 206V70"/><path d="M78 110h100"/><path d="M88 206h80"/>
</g>
<path d="M128 46l26 40h-52z" fill="#f4efe4"/>
<path d="M178 92l34 18-34 18z" fill="#f2b45a"/><path d="M78 96v28l-20-14z" fill="#f4efe4"/>`;
const MOON = `<rect width="256" height="256" fill="#26305e"/>
<circle cx="122" cy="128" r="62" fill="#f3e6c4"/><circle cx="150" cy="108" r="56" fill="#26305e"/>
<g fill="#f3e6c4"><circle cx="186" cy="70" r="5"/><circle cx="200" cy="150" r="4"/><circle cx="68" cy="64" r="3.5"/></g>`;
function guildIcon(body) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "concord-icon-"));
  try {
    const svg = path.join(dir, "i.svg");
    const out = path.join(dir, "i.webp");
    fs.writeFileSync(svg, `<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256" viewBox="0 0 256 256">${body}</svg>`);
    execFileSync("magick", ["-background", "none", "-density", "192", svg, "-resize", "192x192", "-quality", "85", out]);
    return `data:image/webp;base64,${fs.readFileSync(out).toString("base64")}`;
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

// A microphone that is open but nearly silent: packets flow, so the call
// shows the person as connected, but nothing lights their ring.
function softMic() {
  const md = navigator.mediaDevices;
  const orig = md.getUserMedia.bind(md);
  md.getUserMedia = async (c) => {
    const s = await orig(c);
    if (c && c.audio) {
      const ac = new AudioContext();
      const o = ac.createOscillator();
      const g = ac.createGain();
      g.gain.value = 0.002;
      const d = ac.createMediaStreamDestination();
      o.connect(g).connect(d);
      o.start();
      for (const t of s.getAudioTracks()) {
        s.removeTrack(t);
        t.stop();
      }
      s.addTrack(d.stream.getAudioTracks()[0]);
    }
    return s;
  };
}

const scene = (name, run) => test(`readme ${name}`, (t) => run(makeKit(t, { version: "readme", name })), { timeout: 600000 });

// Ridge Road, a film crew's guild, with a conversation in #mixing that has a
// reply, a mention and reactions in it, another in #location, and a few
// other channels and a second guild around it.
async function ridgeRoad(k, keys) {
  const people = await k.cast(keys);
  const [maya, tomas, lina, jonas, priya] = people;
  const g = await k.world.guild({
    name: "Ridge Road",
    members: people,
    channels: ["mixing", "schedule", "location", { name: "Writers room", type: "voice" }],
  });
  await maya.rpc("SetGuildProfile", g.id, "Ridge Road", guildIcon(VANE), "", "");
  const h = await k.world.guild({ name: "Night Owls", members: [maya, jonas], channels: ["reading-list"] });
  await maya.rpc("SetGuildProfile", h.id, "Night Owls", guildIcon(MOON), "", "");
  await jonas.send(h.channel("general"), "Next book: The Dispossessed. Two weeks?");
  await tomas.send(g.channel("general"), "Morning. Coffee is on in the edit suite.");
  const mix = g.channel("mixing");
  const first = await lina.send(mix, "Final mix of reel two is on the drive. Dialogue sits 2 dB lower, and the rain bed now comes in under the second scene.");
  await tomas.send(mix, "Listened on the big speakers. The rain works, but the thunder at 04:12 masks Maya's line.");
  await jonas.send(mix, "I have a cleaner thunder take from the ridge recordings. Want me to drop it in?");
  await maya.send(mix, "Yes please. And keep the old one on a muted track, in case we miss it.", first.id);
  await priya.send(mix, "@Lina Haddad can we lock the mix by Friday? The festival wants the file on Monday.");
  const last = await lina.send(mix, "Friday works. I'll post the new bounce here tomorrow.");
  await tomas.rpc("ToggleReaction", mix, first.id, "🎧");
  await jonas.rpc("ToggleReaction", mix, first.id, "🎧");
  await priya.rpc("ToggleReaction", mix, last.id, "🙏");
  await maya.rpc("ToggleReaction", mix, last.id, "👍");
  const loc = g.channel("location");
  await priya.send(loc, "The jetty permit came through: Saturday from six until noon.");
  await tomas.send(loc, "Then we start at first light. Sunrise is 6:48.");
  await lina.send(loc, "Who has the long lens?");
  await jonas.send(loc, "I do. I walked the ridge path last night to check the angle on the lake.");
  await maya.send(loc, "How did it look?");
  await jonas.send(loc, "Still, and copper coloured for about twenty minutes. The far shore goes dark first, so shoot east.");
  await priya.send(loc, "I'll book the van for five thirty and bring breakfast.");
  await lina.send(loc, "Bring the rain covers too. The forecast says showers after ten.");
  await tomas.send(loc, "Good call. I'll pack the spare batteries as well.");
  await jonas.send(loc, "And a flask of tea for the shore.");
  await maya.send(loc, "Thanks, all. See you at the van.");
  await k.sleep(2500);
  return { people, g, h };
}

// Maya has read everything: no "New" line, no unread dots.
async function readAll(maya, ...guilds) {
  const all = guilds.flatMap((x) => x.allChannels.map((c) => c.id));
  for (const c of all) await maya.rpc("MarkRead", c, Date.now());
  const iso = new Date().toISOString();
  await maya.rpc("WritePageValues", { "concord.lastRead": JSON.stringify(Object.fromEntries(all.map((c) => [c, iso]))) }, []);
}

scene("guild", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya] = people;
  for (const theme of k.THEMES) {
    for (const phone of [false, true]) {
      await readAll(maya, g, h);
      const m = await k.open(maya, { theme, viewport: phone ? { width: 430, height: 932 } : { width: 1280, height: 800 }, mobile: phone, quiet: [g.id, h.id] });
      if (phone) {
        await m.openChannel("location", "Ridge Road");
        await m.page.getByText("See you at the van").first().waitFor({ timeout: 60000 });
      } else {
        await m.openChannel("mixing", "Ridge Road");
        await m.page.getByText("Friday works").first().waitFor({ timeout: 30000 });
      }
      await m.page.evaluate(() => document.activeElement?.blur());
      const vp = m.page.viewportSize();
      await k.capture(m, "guild", { x: 0, y: 0, width: vp.width, height: vp.height }, { phone, settle: 1500 });
      await m.close();
    }
  }
});

scene("call", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya, tomas, lina, jonas] = people;
  const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
  const l = await lina.open({ viewport: "laptop", watchMedia: true, init: softMic });
  const j = await jonas.open({ viewport: "laptop", watchMedia: true, init: softMic });
  for (const a of [t, l, j]) {
    await a.openChannel("general", "Ridge Road");
    await a.page.locator(".channel", { hasText: "Writers room" }).first().click();
  }
  for (const theme of k.THEMES) {
    const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, watchMedia: true, init: softMic, quiet: [g.id, h.id] });
    await m.openChannel("general", "Ridge Road");
    await m.page.locator(".channel", { hasText: "Writers room" }).first().click();
    await m.waitForMedia("audio");
    await readAll(maya, g, h);
    await m.page.getByRole("button", { name: "Return" }).first().click();
    await k.sleep(40000);
    await k.capture(m, "call", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 1500 });
    await m.close();
  }
});
