// Not a test: the README's pictures, made the way the release shots are
// (fresh peers, a private rendezvous, the invented cast of kit.mjs). Run as
//
//   RELEASE_SHOTS_RAW=.dev/readme-shots node scripts/e2e/run.mjs scripts/release-shots/readme.spec.mjs
//
// and encode .dev/readme-shots/readme/*.png into docs/media/readme/ as webp
// (guild-phone-* becomes phone-*), each under about 150 KB. The tour at the
// top is frames, not a still: README_TOUR_THEME=light|dark picks its theme,
// and tour.mjs turns .dev/readme-shots/readme/tour into tour-<theme>.webp.
import { sleep, test } from "../e2e/harness.mjs";
import { makeKit, speakingMic } from "./kit.mjs";
import { writeExport } from "./scenes.mjs";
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
      const m = await k.open(maya, { theme, viewport: phone ? { width: 430, height: 932 } : { width: 1100, height: 720 }, mobile: phone, quiet: [g.id, h.id] });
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
      if (phone) {
        // The guild's channel list, one step back from the conversation.
        await m.back();
        await m.page.locator(".channel", { hasText: "Writers room" }).first().waitFor();
        await k.capture(m, "guildlist", { x: 0, y: 0, width: vp.width, height: vp.height }, { phone, settle: 1200 });
      }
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

// A shared screen worth looking at: the crew's dawn shot over the lake, drawn
// on a canvas and handed out by getDisplayMedia, with the soft microphone.
function shareAndSoftMic() {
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
  md.getDisplayMedia = async () => {
    const c = document.createElement("canvas");
    c.width = 1280;
    c.height = 720;
    const x = c.getContext("2d");
    const w = c.width, h = c.height;
    const draw = (t) => {
      const sky = x.createLinearGradient(0, 0, 0, h * 0.7);
      sky.addColorStop(0, "#2c3e78");
      sky.addColorStop(0.55, "#d9826b");
      sky.addColorStop(1, "#f4c27a");
      x.fillStyle = sky;
      x.fillRect(0, 0, w, h);
      x.fillStyle = "rgba(255,236,190,.95)";
      x.beginPath();
      x.arc(w * 0.66, h * 0.55 - (t % 20000) / 2000, h * 0.07, 0, Math.PI * 2);
      x.fill();
      const ridge = (base, amp, seed, color) => {
        x.fillStyle = color;
        x.beginPath();
        x.moveTo(0, h);
        for (let i = 0; i <= 80; i++) x.lineTo((i / 80) * w, base + Math.sin(i * 0.37 + seed) * amp + Math.sin(i * 0.11 + seed * 2) * amp * 1.6);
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
      requestAnimationFrame(draw);
    };
    requestAnimationFrame(draw);
    draw(0);
    return c.captureStream(25);
  };
}

// A picture for a forum post: a flat landscape in the given colours.
function photo(top, mid, low, sun) {
  const body = `<defs><linearGradient id="s" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="${top}"/><stop offset="1" stop-color="${mid}"/></linearGradient></defs>
<rect width="640" height="400" fill="url(#s)"/><circle cx="430" cy="210" r="34" fill="${sun}"/>
<path d="M0 260 Q80 220 160 250 T320 240 T480 236 T640 250 V400 H0z" fill="${low}" opacity=".7"/>
<path d="M0 300 Q120 270 220 296 T430 290 T640 300 V400 H0z" fill="${low}"/>`;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "concord-photo-"));
  try {
    const svg = path.join(dir, "p.svg");
    const out = path.join(dir, "p.jpg");
    fs.writeFileSync(svg, `<svg xmlns="http://www.w3.org/2000/svg" width="640" height="400" viewBox="0 0 640 400">${body}</svg>`);
    execFileSync("magick", [svg, "-quality", "88", out]);
    return `data:image/jpeg;base64,${fs.readFileSync(out).toString("base64")}`;
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

// In a call with a shared screen, reading another channel: the call shrinks
// into its floating window.
scene("float", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya, tomas, , jonas] = people;
  const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
  const j = await jonas.open({ viewport: "laptop", watchMedia: true, init: shareAndSoftMic });
  for (const a of [t, j]) {
    await a.openChannel("general", "Ridge Road");
    await a.page.locator(".channel", { hasText: "Writers room" }).first().click();
  }
  await j.page.getByRole("button", { name: "Share screen" }).first().click();
  for (const theme of k.THEMES) {
    await readAll(maya, g, h);
    const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, watchMedia: true, init: shareAndSoftMic, quiet: [g.id, h.id] });
    await m.openChannel("mixing", "Ridge Road");
    await m.page.locator(".channel", { hasText: "Writers room" }).first().click();
    await m.waitForMedia("audio");
    await readAll(maya, g, h);
    const dock = m.page.locator(".dock");
    await dock.waitFor({ timeout: 30000 });
    await k.waitFor(async () => (await dock.locator("video").first().evaluate((v) => v.videoWidth).catch(() => 0)) > 0, { timeout: 60000, message: "the share in the window" });
    await m.page.getByText("Friday works").first().waitFor({ timeout: 30000 });
    await dock.getByRole("button", { name: /^Expand / }).click();
    await k.sleep(800);
    const latest = m.page.getByRole("button", { name: /Jump to latest/ });
    if (await latest.isVisible().catch(() => false)) await latest.click();
    await m.page.getByText("Friday works").first().evaluate((el) => {
      for (let n = el.parentElement; n; n = n.parentElement) {
        if (n.scrollHeight > n.clientHeight + 4 && /auto|scroll/.test(getComputedStyle(n).overflowY)) {
          n.scrollTop = n.scrollHeight;
          break;
        }
      }
    });
    await k.waitFor(async () => !(await latest.isVisible().catch(() => false)), { timeout: 10000, message: "the feed at its foot" });
    // A test world has no rendezvous, so a warning about call servers that
    // a real guild never shows sits in the corner: not part of the scene.
    await m.page.addStyleTag({ content: ".toasts{display:none!important}" });
    await m.page.evaluate(() => document.activeElement?.blur());
    await k.capture(m, "float", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 3000 });
    await m.close();
  }
});

// An instant meeting, with the guest link that opens in any browser.
scene("meeting", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya] = people;
  const port = Number(/\/tcp\/(\d+)\//.exec(k.world.bootstrap)[1]);
  maya.env.CONCORD_GUEST_BASE = `http://127.0.0.1:${port + 1}`;
  await maya.restart();
  for (const theme of k.THEMES) {
    await readAll(maya, g, h);
    const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, init: softMic, quiet: [g.id, h.id] });
    await m.openChannel("mixing", "Ridge Road");
    await readAll(maya, g, h);
    await m.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: "Add a guild" }).click();
    await m.page.getByRole("menuitem", { name: /Instant meeting/ }).click();
    const ready = m.page.getByRole("button", { name: "Start the meeting", exact: true });
    const live = m.page.getByRole("dialog", { name: /Your meeting is live/ });
    await k.waitFor(async () => (await ready.isVisible()) || (await live.isVisible()), { timeout: 30000, message: "a meeting dialog" });
    if (await ready.isVisible()) await ready.click();
    await live.waitFor({ timeout: 30000 });
    // The link points at this machine's test gateway; show it on the
    // address a guild's rendezvous would have.
    await live.locator("code.link").evaluate((el) => {
      el.textContent = el.textContent.replace(/^https?:\/\/[^/]+/, "https://meet.ridgeroad.film");
    });
    // So does a test world's missing media relay, which a guild's rendezvous
    // provides.
    await live.evaluate((d) => {
      for (const el of d.querySelectorAll(".warn-line")) if (/No media relay/.test(el.textContent || "")) el.remove();
    });
    await m.page.evaluate(() => document.activeElement?.blur());
    await k.capture(m, "meeting", live, { pad: 0, settle: 900 });
    await m.closeModals();
    await m.close();
  }
});

// A chat archive from elsewhere, imported: the old conversation, with its
// people, replies and reactions.
scene("import", async (k) => {
  const [maya] = await k.cast(["maya"]);
  const g = await k.world.guild({ name: "Night Owls", members: [maya] });
  const dir = path.join(k.world.dir, "export");
  writeExport(dir);
  const job = await maya.rpc("ImportChatExport", g.id, dir, { includeReactions: true, includeEmoji: true, includeImages: true });
  await k.waitFor(async () => {
    const s = await maya.rpc("ChronicleImportStatus", job);
    if (s.error) throw Object.assign(new Error(s.error), { fatal: true });
    return !s.running && s.phase !== "scanning";
  }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
  await maya.rpc("SetGuildProfile", g.id, "Night Owls", guildIcon(MOON), "", "");
  // Said here after the move: the archive above, the first live line below.
  await maya.send(g.channel("general"), "Welcome to the new home, everyone. Our old chat moved with us: everything above this is from before.");
  for (const theme of k.THEMES) {
    const m = await k.open(maya, { theme, viewport: { width: 1100, height: 760 }, quiet: [g.id] });
    await m.openChannel("general", "Night Owls");
    await m.page.locator(".msg.arc .arc-reply").first().waitFor({ timeout: 60000 });
    await m.page.getByText("Welcome to the new home").first().waitFor({ timeout: 30000 });
    await m.page.getByRole("button", { name: "Close the inspector" }).click().catch(() => {});
    await m.page.evaluate(() => document.activeElement?.blur());
    await k.capture(m, "import", { x: 0, y: 0, width: 1100, height: 760 }, { settle: 1200 });
    await m.close();
  }
});

// A forum channel in the Gallery layout.
scene("forum", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya, tomas, lina, jonas, priya] = people;
  const f = await maya.rpc("CreateChannel", g.id, "stills", "forum", "");
  const replies = new Map();
  const posts = [
    [maya, "Foley wishlist", "Footsteps on wet planks, a rope creak, distant gulls.", ""],
    [jonas, "Dawn on the jetty", "First light from the ridge path, shot east as planned.", photo("#2c3e78", "#f2a66b", "#2a2140", "#ffe7b0")],
    [lina, "Colour pass: reel two", "Warmer greens in the forest scenes. Thoughts?", photo("#3b6b5a", "#cfe0b4", "#1f3b2f", "#fff4c8")],
    [priya, "Festival poster drafts", "Three options. Vote with a reaction.", photo("#5b2a4a", "#f08a6c", "#2d1628", "#ffd9a0")],
    [tomas, "Location: the boathouse", "Free on the 14th. Power on site, no parking.", photo("#1e4a6e", "#9cc8de", "#16324a", "#f6f1d8")],
    [jonas, "Night sky timelapse", "Four hours compressed to twenty seconds.", photo("#0d1330", "#2b3a7a", "#05081a", "#e8ecff")],
  ];
  for (const [who, title, text, pic] of posts) {
    const th = await who.rpc("CreateThread", g.id, f.id, title, text, []);
    if (pic) await who.rpc("SendAttachment", th.id, pic, 640, 400, "", false, "still.jpg", "", "", "");
    replies.set(title, th.id);
  }
  const say = [
    ["Dawn on the jetty", [[maya, "That light on the water. Opening shot?"], [lina, "Agreed, it has to be."], [priya, "Printing this one for the poster wall."]]],
    ["Festival poster drafts", [[tomas, "The second one. Big title, quiet picture."], [jonas, "Second for me too."]]],
    ["Night sky timelapse", [[lina, "Could we hold the last frame for a beat longer?"]]],
    ["Colour pass: reel two", [[maya, "Warmer works. Keep the shadows where they are."], [tomas, "Agreed."]]],
  ];
  for (const [title, lines] of say) for (const [who, text] of lines) await who.send(replies.get(title), text);
  await k.sleep(3000);
  for (const theme of k.THEMES) {
    const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id, h.id] });
    await m.openChannel("stills", "Ridge Road").catch(async () => {
      await m.openGuild("Ridge Road");
      await m.page.locator(".channel", { hasText: "stills" }).first().click();
    });
    await m.page.locator("ul.posts").waitFor();
    await m.page.getByRole("button", { name: /^Layout: / }).click();
    await m.page.getByRole("menuitem", { name: /^Gallery/ }).click();
    await k.waitFor(async () => /\bgallery\b/.test(await m.page.locator("ul.posts").getAttribute("class")), { message: "the gallery layout" });
    await readAll(maya, g, h);
    await m.page.getByRole("button", { name: "Close the inspector" }).click().catch(() => {});
    await m.page.evaluate(() => document.activeElement?.blur());
    await k.capture(m, "forum", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 2500 });
    await m.close();
  }
});

// Ctrl+K: one box for channels, people, guilds and actions.
scene("palette", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya] = people;
  for (const theme of k.THEMES) {
    await readAll(maya, g, h);
    const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id, h.id] });
    await m.openChannel("mixing", "Ridge Road");
    await readAll(maya, g, h);
    await m.page.getByText("Friday works").first().waitFor({ timeout: 30000 });
    await m.page.keyboard.press("Control+k");
    await m.page.keyboard.type(process.env.README_PALETTE_QUERY || "ri");
    await m.page.getByRole("option").first().waitFor();
    await k.capture(m, "palette", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 1200 });
    await m.close();
  }
});

// Settings, Appearance: themes and layouts.
scene("appearance", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya] = people;
  for (const theme of k.THEMES) {
    await readAll(maya, g, h);
    const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id, h.id] });
    await m.openChannel("mixing", "Ridge Road");
    await readAll(maya, g, h);
    await m.openSettings("Appearance");
    await k.capture(m, "appearance", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 1500 });
    await m.close();
  }
});

// Your devices: a new device is linked by scanning a code.
scene("link", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya] = people;
  for (const theme of k.THEMES) {
    await readAll(maya, g, h);
    const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id, h.id] });
    // A real link code carries the capturing machine's addresses, its
    // public IPv6 among them, and the README is public. Answer the offer
    // with a code that holds nothing.
    const dummy = Buffer.from(Array.from({ length: 196 }, (_, i) => (i * 73 + 41) & 255)).toString("base64url");
    await m.page.route("**/rpc", async (route) => {
      let method = "";
      try {
        method = JSON.parse(route.request().postData() || "{}").method;
      } catch {}
      if (method === "LinkOffer") return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: dummy }) });
      return route.continue();
    });
    await m.openChannel("mixing", "Ridge Road");
    await readAll(maya, g, h);
    const dlg = await m.openSettings("Your devices");
    await dlg.getByRole("button", { name: /^Link a new device/ }).click();
    await dlg.getByRole("button", { name: "Copy code instead" }).waitFor();
    await m.page.evaluate(() => document.activeElement?.blur());
    await k.capture(m, "link", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 1500 });
    await m.close();
  }
});

// The same conversation in four of the themes, for a collage.
scene("themes", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya] = people;
  for (const [pack, theme] of [["linen", "light"], ["ink", "dark"], ["rose", "dark"], ["nord", "dark"]]) {
    await readAll(maya, g, h);
    const m = await k.open(maya, { theme, viewport: { width: 1000, height: 640 }, prefs: { themePack: pack }, quiet: [g.id, h.id] });
    m.theme = pack;
    await m.openChannel("mixing", "Ridge Road");
    await m.page.getByText("Friday works").first().waitFor({ timeout: 30000 });
    await m.page.getByRole("button", { name: "Close the inspector" }).click().catch(() => {});
    await m.page.evaluate(() => document.activeElement?.blur());
    await k.capture(m, "theme", { x: 0, y: 0, width: 1000, height: 640 }, { settle: 1500 });
    await m.close();
  }
});

// The README's opening picture: a short tour of the app, recorded as frames
// (Chrome's screencast, at twice the pixels) for tour.mjs to cut and encode.
// A pointer is drawn into the page, since a screencast shows none, and a key
// cap shows what was pressed.
function tourOverlay() {
  const put = () => {
    if (document.getElementById("tour-pointer")) return;
    const css = document.createElement("style");
    css.textContent = `
#tour-pointer,#tour-keys{position:fixed;margin:0;border:0;padding:0;background:none;overflow:visible;inset:auto;pointer-events:none}
#tour-pointer{left:0;top:0;width:24px;height:30px;transform:translate(-100px,-100px);z-index:2147483647}
#tour-pointer svg{display:block;filter:drop-shadow(0 1px 2px rgba(0,0,0,.45))}
#tour-pointer .ring{position:absolute;left:-14px;top:-14px;width:28px;height:28px;border-radius:50%;border:2px solid rgba(255,255,255,.9);opacity:0;transform:scale(.4)}
#tour-pointer.down .ring{animation:tour-ring .45s ease-out}
@keyframes tour-ring{0%{opacity:.9;transform:scale(.4)}100%{opacity:0;transform:scale(1.5)}}
#tour-keys{left:50%;bottom:48px;transform:translateX(-50%);display:flex;gap:6px;opacity:0;transition:opacity .18s ease}
#tour-keys.on{opacity:1}
#tour-keys kbd{font:600 15px/1 Inter,system-ui,sans-serif;color:#f4f4f6;background:rgba(28,29,34,.92);border:1px solid rgba(255,255,255,.18);border-bottom-width:3px;border-radius:8px;padding:9px 12px;box-shadow:0 6px 20px rgba(0,0,0,.35)}`;
    document.head.appendChild(css);
    const p = document.createElement("div");
    p.id = "tour-pointer";
    p.popover = "manual";
    p.innerHTML = `<span class="ring"></span><svg width="24" height="30" viewBox="0 0 24 30"><path d="M2 2v22l6-5.5 4 9 3.6-1.6-4-8.9H20z" fill="#fff" stroke="#111" stroke-width="1.6" stroke-linejoin="round"/></svg>`;
    const k = document.createElement("div");
    k.id = "tour-keys";
    k.popover = "manual";
    document.body.append(p, k);
    // Keep both above any dialog: the top layer stacks in order shown.
    const raise = () => {
      for (const el of [p, k]) {
        try {
          el.hidePopover();
        } catch {}
        el.showPopover();
      }
    };
    raise();
    new MutationObserver(() => {
      if (document.querySelector("dialog[open]") && document.body.lastElementChild !== k) raise();
    }).observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["open"] });
    addEventListener("mousemove", (e) => (p.style.transform = `translate(${e.clientX - 2}px,${e.clientY - 2}px)`), true);
    addEventListener("mousedown", () => {
      p.classList.remove("down");
      void p.offsetWidth;
      p.classList.add("down");
    }, true);
    window.__tourKeys = (keys, ms) => {
      k.innerHTML = keys.map((x) => `<kbd>${x}</kbd>`).join("");
      k.classList.add("on");
      raise();
      setTimeout(() => k.classList.remove("on"), ms || 1100);
    };
    // A test world has no rendezvous: its warnings about call servers and a
    // media relay are not part of the scene.
    const hide = document.createElement("style");
    hide.textContent = ".toasts{display:none!important}";
    document.head.appendChild(hide);
    new MutationObserver(() => {
      for (const el of document.querySelectorAll(".warn-line")) if (/No media relay/.test(el.textContent || "")) el.remove();
    }).observe(document.body, { childList: true, subtree: true });
  };
  if (document.body) put();
  else addEventListener("DOMContentLoaded", put);
}

// Frames as fast as Chrome will hand them over, each with the time it was
// taken, written as they come so a long take does not sit in memory. The
// page paints at twice the pixels and each frame is scaled to `width`;
// Chrome's screencast would be quicker, but paints at one.
async function record(app, dir, { width: out = 1600 } = {}) {
  fs.rmSync(dir, { recursive: true, force: true });
  fs.mkdirSync(dir, { recursive: true });
  const cdp = await app.ctx.newCDPSession(app.page);
  const { width, height } = app.page.viewportSize();
  const clip = { x: 0, y: 0, width, height, scale: out / width };
  const frames = [];
  const marks = [];
  let on = true;
  const loop = (async () => {
    while (on) {
      const t0 = Date.now() / 1000;
      const r = await cdp.send("Page.captureScreenshot", { format: "jpeg", quality: 95, optimizeForSpeed: true, clip }).catch(() => null);
      if (!r) continue;
      const file = `${String(frames.length).padStart(5, "0")}.jpg`;
      frames.push({ t: t0, file });
      fs.writeFile(path.join(dir, file), Buffer.from(r.data, "base64"), () => {});
    }
  })();
  return {
    mark(name) {
      marks.push({ name, t: Date.now() / 1000 });
    },
    async stop() {
      on = false;
      await loop;
      await sleep(500);
      fs.writeFileSync(path.join(dir, "timeline.json"), JSON.stringify({ slow: this.slow || 1, frames, marks }, null, 1));
      return frames.length;
    },
  };
}

// The take runs at 1/SLOW speed, page animations and script alike, and
// tour.mjs plays it back at full speed: a frame grabbed every 50 ms of the
// take is one every 25 ms of the picture.
const SLOW = Number(process.env.README_TOUR_SLOW || 2);
const nap = (ms) => sleep(ms * SLOW);

// Glides the pointer to the middle of `loc` the way a hand would, and clicks.
async function glide(page, loc, { click = true, ms = 380 } = {}) {
  const b = await loc.boundingBox();
  await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2, { steps: Math.round((ms * SLOW) / 30) });
  if (click) {
    await nap(140);
    await page.mouse.down();
    await nap(70);
    await page.mouse.up();
  }
}

scene("tour", async (k) => {
  const { people, g, h } = await ridgeRoad(k, ["maya", "tomas", "lina", "jonas", "priya"]);
  const [maya, tomas, lina, jonas, priya] = people;
  const mix = g.channel("mixing");
  const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
  const j = await jonas.open({ viewport: "laptop", watchMedia: true, init: shareAndSoftMic });
  for (const a of [t, j]) {
    await a.openChannel("general", "Ridge Road");
    await a.page.locator(".channel", { hasText: "Writers room" }).first().click();
  }
  await j.page.getByRole("button", { name: "Share screen" }).first().click();
  await readAll(maya, g, h);
  const theme = process.env.README_TOUR_THEME || "dark";
  // No hover previews of the room: the pointer crosses it on the way to
  // joining, and a card for a call you are already in is noise.
  const m = await k.open(maya, { theme, viewport: { width: 1100, height: 700 }, watchMedia: true, init: shareAndSoftMic, prefs: { peekHover: false }, quiet: [g.id, h.id] });
  const page = m.page;
  await m.ctx.addInitScript(tourOverlay);
  await page.evaluate(tourOverlay);
  await m.openChannel("mixing", "Ridge Road");
  await page.getByText("Friday works").first().waitFor({ timeout: 30000 });
  await page.getByRole("button", { name: "Close the inspector" }).click().catch(() => {});
  await page.evaluate(() => document.activeElement?.blur());
  const rest = { x: 150, y: 520 }; // empty sidebar, where hovering shows nothing
  await page.mouse.move(rest.x, rest.y);
  const anim = await m.ctx.newCDPSession(page);
  await anim.send("Animation.enable");
  await anim.send("Animation.setPlaybackRate", { playbackRate: 1 / SLOW });
  await sleep(1500);

  const rec = await record(m, path.join(process.env.RELEASE_SHOTS_RAW, "readme", "tour"));
  rec.slow = SLOW;
  rec.mark("start");
  await nap(500);
  // A conversation going on: Maya answers, and three people react.
  await glide(page, m.composer(), { ms: 420 });
  await nap(200);
  const line = "New thunder is perfect. Locking it in.";
  await page.keyboard.type(line, { delay: 24 * SLOW });
  await nap(350);
  await page.keyboard.press("Enter");
  const mine = page.getByText("Locking it in.").first();
  await mine.waitFor();
  const said = await maya.waitForMessage(mix, line);
  await Promise.all([tomas, lina, priya].map((p) => p.waitForMessage(mix, line)));
  await nap(300);
  await tomas.rpc("ToggleReaction", mix, said.id, "🔥");
  await nap(450);
  await lina.rpc("ToggleReaction", mix, said.id, "🔥");
  await nap(350);
  await priya.rpc("ToggleReaction", mix, said.id, "🙌");
  await nap(800);
  rec.mark("palette");
  // Ctrl+K, and a few letters to anywhere.
  await page.evaluate((ms) => window.__tourKeys(["Ctrl", "K"], ms), 1100 * SLOW);
  await nap(250);
  await page.keyboard.press("Control+k");
  await nap(550);
  await page.keyboard.type("loc", { delay: 130 * SLOW });
  await nap(700);
  await page.keyboard.press("Enter");
  await page.getByText("See you at the van").first().waitFor({ timeout: 10000 });
  await nap(800);
  rec.mark("call");
  // Into the call, where Jonas is sharing his screen: a click joins, a
  // second on your own name under the room opens the call.
  const room = page.locator(".channel", { hasText: "Writers room" }).first();
  await glide(page, room);
  // Off the row while the join completes, so no tooltip sits up waiting.
  const rb = await room.boundingBox();
  await page.mouse.move(rb.x + rb.width * 0.4, rb.y + rb.height * 7, { steps: Math.round((260 * SLOW) / 30) });
  rec.mark("joined");
  const me = page.locator(".vc-member", { hasText: "Maya Okafor" }).first();
  await me.waitFor({ timeout: 15000 });
  await nap(150);
  await glide(page, me, { ms: 300 });
  // The stage is black until the share's first frame is decoded there; the
  // picture leaves that wait out.
  rec.mark("cut");
  await m.waitForMedia("audio");
  const shown = async () => page.evaluate(() => [...document.querySelectorAll("video")].some((v) => v.videoWidth > 0 && v.getBoundingClientRect().width > 600 && v.currentTime > 0));
  await k.waitFor(shown, { timeout: 30000, message: "the share on the stage" });
  await nap(150);
  rec.mark("uncut");
  await page.mouse.move(rest.x, rest.y, { steps: Math.round((420 * SLOW) / 30) });
  await nap(3000);
  // Back to the conversation: the call shrinks into its window.
  rec.mark("shrink");
  await glide(page, page.locator(".channel", { hasText: "location" }).first());
  await nap(2400);
  rec.mark("end");
  k.step(`tour: ${await rec.stop()} frames`);
  await m.close();
});
