// The registry of release shots: one scene per picture the What's new deck
// shows. A release adds its own entries; `version` is the notes file's
// version and `name` is what the notes name in <!-- shot: name -->. A scene
// sets up the people it needs once, then for each theme opens its pages and
// captures the feature. `phone: true` says the scene also writes a phone
// variant (<name>-phone-<theme>), which the notes declare as
// <!-- shot: name +phone -->.
import fs from "node:fs";
import path from "node:path";
import { execFileSync, spawn } from "node:child_process";
import { fileURLToPath } from "node:url";
import { CAST, quietMic, speakingMic } from "./kit.mjs";
import { avatarURI } from "./avatars.mjs";
import { PEOPLE, writePeopleExport } from "../e2e/fixtures/people-export.mjs";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");
const CAST_MAYA = CAST.maya.name;

const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();

async function joinVoice(app, guild, channel) {
  await app.openChannel("general", guild);
  await room(app, channel).click();
}

export const SCENES = [
  {
    version: "0.69.43",
    name: "archive-gaps",
    async run(k) {
      // Maya imports the studio's old Discord channel. A bot posted the
      // week's reading list as a card, Inés ran a poll, Kofi forwarded
      // something, one message came out empty and a file was never saved
      // with the export. Each reads as what it was, or says plainly what the
      // export left out, instead of raw ids or nothing at all.
      const [maya, lina] = await k.cast(["maya", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, lina] });
      const INES = { id: "111111111111111111", name: "ines", nickname: "Inés", isBot: false, avatarUrl: "" };
      const KOFI = { id: "333333333333333333", name: "kofi", nickname: "Kofi", isBot: false, avatarUrl: "" };
      const BOT = { id: "222222222222222222", name: "shelfbot", nickname: "Shelfbot", isBot: true, avatarUrl: "" };
      const msg = (id, at, content, author, extra = {}) => ({
        id, type: "Default", timestamp: at, timestampEdited: null, isPinned: false, content, author,
        attachments: [], embeds: [], stickers: [], reactions: [], mentions: [], ...extra,
      });
      const at = (m) => `2023-05-01T10:0${m}:00.000+00:00`;
      const body = {
        guild: { id: "g1", name: "Northwind", iconUrl: "" },
        channel: { id: "1100000000000000120", type: "GuildTextChat", categoryId: "k2", category: "Chat", name: "reading-room", topic: "" },
        messages: [
          msg("1200000000000000001", at(0), "who's keeping score this week?", INES),
          msg("1200000000000000002", at(1), "", BOT, {
            mentions: [KOFI],
            embeds: [{
              title: "This week's *reading* board", url: "", color: "#ffcc00",
              description: "<@111111111111111111> passed <@333333333333333333> in <#1100000000000000120>\nwith 212 pages",
              fields: [{ name: "Next reset", value: "<t:1683600000:R>", isInline: false }, { name: "Prize", value: "picks the next book", isInline: true }],
              footer: { text: "page 1 of 3" },
            }],
          }),
          msg("1200000000000000003", at(2), "", INES, { poll: { question: { text: "Thursday or Friday?" } } }),
          msg("1200000000000000004", at(3), "", KOFI, { reference: { messageId: "9", channelId: "8", guildId: "7", type: "Forward" } }),
          msg("1200000000000000005", at(4), "", INES),
          msg("1200000000000000006", at(5), "the map from the inside cover", KOFI, {
            attachments: [{ id: "56", url: "https://cdn.discordapp.com/attachments/1/56/map%20%5B2%5D.png", fileName: "map [2].png", fileSizeBytes: 0 }],
          }),
          msg("1200000000000000007", at(6), "printing two copies", INES),
        ],
      };
      const dir = path.join(maya.home, "..", "shot-export");
      fs.mkdirSync(dir, { recursive: true });
      fs.writeFileSync(path.join(dir, "Northwind - Chat - reading-room [1100000000000000120].json"), JSON.stringify(body));
      const job = await maya.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
      await k.waitFor(async () => {
        const st = await maya.rpc("ChronicleImportStatus", job);
        if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
        return st && !st.running && st.finished;
      }, { timeout: 120000, message: "the import to finish" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        await m.openChannel("reading-room", "Northwind");
        const last = m.page.locator(".msg.arc .body", { hasText: "printing two copies" }).first();
        await last.waitFor({ timeout: 60000 });
        const first = m.page.locator(".msg.arc", { hasText: "who's keeping score" }).first();
        await first.scrollIntoViewIfNeeded();
        const a = await first.boundingBox();
        const b = await m.page.locator(".msg.arc", { hasText: "printing two copies" }).first().boundingBox();
        await k.capture(m, "archive-gaps", { x: a.x - 8, y: a.y - 8, width: 640, height: b.y + b.height - a.y + 16 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.43",
    name: "link-journal",
    async run(k) {
      // Maya and Tomás share a guild. Stats & diagnostics now keeps a journal
      // of every link: when it came up, how it travels, when it changed.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas] });
      await k.sleep(4000);
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Northwind");
        await m.page.keyboard.press("Control+Shift+Comma");
        const head = m.page.locator("section", { has: m.page.locator("strong.label", { hasText: /^Links$/ }) }).first();
        await head.waitFor({ timeout: 30000 });
        await head.locator(".pushrow").first().waitFor({ timeout: 30000 });
        await head.scrollIntoViewIfNeeded();
        await k.capture(m, "link-journal", head, { pad: 16, settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.42",
    name: "mirror-emoji",
    async run(k) {
      // #general in Night Owls is mirrored from Discord, and the talk there
      // is full of emoji built from several joined together: a facepalm with
      // a skin tone, a family, a flag, a heart on fire. Each reads as one
      // picture, as it did on Discord.
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas, lina] });
      const general = g.channels["general"];
      await maya.rpc("SetBridgePolicy", g.id, JSON.stringify({
        bridge: tomas.fingerprint, net: "discord", space: "1101234567890123456", spaceName: "Night Owls", state: "on", auto: "ask",
        rooms: [{ channel: general, remote: "1101234567890999999", mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
      }));
      await k.waitFor(async () => (await lina.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "Lina to hold the policy" });
      const said = [
        ["Inés", "I left the book on the bus. Again. \u{1F926}\u{1F3FD}\u200D\u2642\uFE0F"],
        ["Kofi", "Bring the whole crew on Saturday \u{1F468}\u200D\u{1F469}\u200D\u{1F467} there's room for everyone"],
        ["Inés", "The parade goes past Ferro's at noon \u{1F3F3}\uFE0F\u200D\u{1F308}"],
        ["Kofi", "That last chapter though \u2764\uFE0F\u200D\u{1F525}"],
      ];
      for (const [i, [name, text]] of said.entries()) {
        await tomas.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: `120123456789015500${i}`, pid: String((i % 2) + 1).repeat(32).slice(0, 32), name, t: Date.now() - (4 - i) * 60000 }), `shot-emoji-${i}`);
      }
      await k.waitFor(async () => (await lina.messages(general)).some((m) => m.content === said[3][1]), { timeout: 90000, message: "Lina to hold the mirrored rows" });
      for (const theme of k.THEMES) {
        const m = await k.open(lina, { theme, viewport: { width: 1280, height: 760 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls", { readOnly: true });
        await m.page.getByText("That last chapter though").first().waitFor({ timeout: 60000 });
        await k.capture(m, "mirror-emoji", { x: 280, y: 320, width: 680, height: 360 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.41",
    name: "mirror-cards",
    async run(k) {
      // #general in Night Owls is mirrored from Discord. A bot posts the
      // meeting as an embed, and a link someone shared gets its preview:
      // both read as cards, in the words the mirror writes for them
      // (internal/mirror/discordnet/card.go).
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas, lina] });
      const general = g.channels["general"];
      await maya.rpc("SetBridgePolicy", g.id, JSON.stringify({
        bridge: tomas.fingerprint, net: "discord", space: "1101234567890123456", spaceName: "Night Owls", state: "on", auto: "ask",
        rooms: [{ channel: general, remote: "1101234567890999999", mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
      }));
      await k.waitFor(async () => (await lina.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "Lina to hold the policy" });
      const said = [
        ["Inés", "Who's coming on Thursday? I'll book the back room.", {}],
        ["Shelfbot", "> [**Reading group: The Left Hand of Darkness**](https://shelf.example/events/412)\n> Thursday at 19:30, back room at Ferro's\n> \n> Chapters 1 to 7. Bring your copy and a question.\n> **Places**: 9/12\n> — via shelf.example", { bot: true }],
        ["Kofi", "The map from the inside cover, if anyone wants it printed: https://maps.example/gethen\n> [**Gethen, the winter planet**](https://maps.example/gethen)\n> A hand-drawn map of Karhide and Orgoreyn, from the first edition.\n> — via maps.example", {}],
        ["Inés", "Perfect, I'll print two.", {}],
      ];
      for (const [i, [name, text, extra]] of said.entries()) {
        await tomas.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: `120123456789014400${i}`, pid: String((i % 3) + 1).repeat(32).slice(0, 32), name, t: Date.now() - (4 - i) * 60000, ...extra }), `shot-card-${i}`);
      }
      await k.waitFor(async () => (await lina.messages(general)).some((m) => m.content === said[3][1]), { timeout: 90000, message: "Lina to hold the mirrored rows" });
      const sec = Math.floor(Date.now() / 1000);
      await tomas.rpc("E2EPublishBridgeStatus", JSON.stringify({ guild: g.id, instance: "0123456789abcdef", at: sec, state: "live", last: sec - 5, rooms: { [general]: { state: "live", last: sec - 5 } } }));
      await k.waitFor(async () => (await lina.rpc("BridgeStatus", g.id))?.at >= sec, { timeout: 60000, message: "Lina to hold the bridge status" });
      for (const theme of k.THEMES) {
        const m = await k.open(lina, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls", { readOnly: true });
        await m.page.getByText(said[3][1]).first().waitFor({ timeout: 60000 });
        await k.capture(m, "mirror-cards", { x: 0, y: 0, width: 1280, height: 900 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.41",
    name: "picture-walk",
    async run(k) {
      // Priya posts the ridge, the lake and the hut over an afternoon, with
      // talk in between. Maya opens the last picture and steps back: the
      // viewer walks on into the earlier messages' pictures.
      const [maya, priya] = await k.cast(["maya", "priya"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, priya], channels: ["location-scout"] });
      const ch = g.channels["location-scout"];
      const m0 = await k.open(maya, { theme: k.THEMES[0], viewport: { width: 1280, height: 820 }, quiet: [g.id] });
      const paint = (seed) =>
        m0.page.evaluate((seed) => {
          const w = 1600, h = 1067;
          const c = document.createElement("canvas");
          c.width = w;
          c.height = h;
          const x = c.getContext("2d");
          const skies = [["#1f3b6e", "#e08a64", "#f6c97f"], ["#2a5d8a", "#8fc1d9", "#e8f1f2"], ["#3b2a5a", "#c76b8a", "#f2b880"], ["#24423a", "#7fb59a", "#e6efd8"], ["#47325e", "#e28d5e", "#ffd89a"], ["#183a52", "#5c9ec2", "#d5e9f0"]];
          const [a, b, cc] = skies[seed % skies.length];
          const sky = x.createLinearGradient(0, 0, 0, h * 0.7);
          sky.addColorStop(0, a);
          sky.addColorStop(0.6, b);
          sky.addColorStop(1, cc);
          x.fillStyle = sky;
          x.fillRect(0, 0, w, h);
          x.fillStyle = "rgba(255,240,200,.9)";
          x.beginPath();
          x.arc(w * (0.25 + 0.1 * seed), h * (0.35 + 0.04 * (seed % 3)), h * 0.06, 0, Math.PI * 2);
          x.fill();
          const ridge = (base, amp, s, color) => {
            x.fillStyle = color;
            x.beginPath();
            x.moveTo(0, h);
            for (let i = 0; i <= 80; i++) x.lineTo((i / 80) * w, base + Math.sin(i * 0.33 + s) * amp + Math.sin(i * 0.12 + s * 2) * amp * 1.7);
            x.lineTo(w, h);
            x.fill();
          };
          ridge(h * 0.58, h * 0.03, seed + 1, "rgba(60,50,80,.75)");
          ridge(h * 0.68, h * 0.035, seed + 2.7, "rgba(40,36,60,.9)");
          ridge(h * 0.8, h * 0.02, seed + 4.1, "#1d1b2b");
          return c.toDataURL("image/jpeg", 0.85);
        }, seed);
      const shots = [
        ["Ridge at noon", "First stop, the ridge. Wide open but very windy."],
        ["Lower lake", "The lower lake, much calmer."],
        ["Hut", "The hut is unlocked, we could store gear here."],
        ["Pass", "From the pass on the way back."],
        ["Ridge at dusk", "And the ridge again at dusk. This might be the poster."],
      ];
      const talk = ["The track up is fine for the van.", "Parking for maybe four cars.", "Light goes fast after five."];
      for (const [i, [name, text]] of shots.entries()) {
        await priya.rpc("SendAttachment", ch, await paint(i), 1600, 1067, "", false, `${name}.jpg`, name, text, "", "");
        if (talk[i]) await priya.send(ch, talk[i]);
      }
      await m0.close();
      await k.waitFor(async () => (await maya.rpc("MediaCounts", ch)).visual === shots.length, { timeout: 90000, message: "every picture at Maya" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        await m.openChannel("location-scout", "Northwind");
        await m.waitForMessage(shots[4][1]);
        const last = m.page.locator(".msg", { hasText: shots[4][1] }).last().locator(".frame.done").first();
        await last.waitFor({ timeout: 30000 });
        await last.click();
        const dlg = m.page.locator('[role="dialog"][aria-label="Image viewer"]');
        await dlg.waitFor();
        // Step back one picture at a time, each step only once the last has
        // landed, until the hut two messages up is on screen.
        for (const want of [shots[3][0], shots[2][0]]) {
          await k.waitFor(async () => {
            const prev = dlg.getByRole("button", { name: "Previous" });
            if (await prev.isEnabled()) await prev.click();
            return (await dlg.locator(".mv-desc", { hasText: want }).count()) > 0;
          }, { timeout: 30000, message: `the viewer to step back to ${want}` });
          await m.page.waitForTimeout(400);
        }
        await dlg.locator("img.mv-media").waitFor({ timeout: 30000 });
        await k.capture(m, "picture-walk", { x: 0, y: 0, width: 1280, height: 820 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.40",
    name: "mirror-forwards",
    async run(k) {
      // #general in Night Owls is mirrored from Discord. Someone forwards a
      // message from another channel and someone else starts a poll; both
      // read as what they are, in the words the mirror writes for them.
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas, lina] });
      const general = g.channels["general"];
      await maya.rpc("SetBridgePolicy", g.id, JSON.stringify({
        bridge: tomas.fingerprint, net: "discord", space: "1101234567890123456", spaceName: "Night Owls", state: "on", auto: "ask",
        rooms: [{ channel: general, remote: "1101234567890999999", mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
      }));
      await k.waitFor(async () => (await lina.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "Lina to hold the policy" });
      const said = [
        ["Inés", "Is anyone still up for the reading group this week?"],
        ["Kofi", "*Forwarded message*\nThe library has moved the late hours to Thursday, 7 to 11."],
        ["Inés", "*Poll:* Which night suits everyone?\n- Wednesday\n- Thursday\n- Friday"],
        ["Kofi", "Thursday works for me."],
      ];
      for (const [i, [name, text]] of said.entries()) {
        await tomas.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: `120123456789012400${i}`, pid: String((i % 2) + 1).repeat(32).slice(0, 32), name, t: Date.now() - (4 - i) * 60000 }), `shot-fw-${i}`);
      }
      await k.waitFor(async () => (await lina.messages(general)).some((m) => m.content === said[3][1]), { timeout: 90000, message: "Lina to hold the mirrored rows" });
      // The bridge reports live, so the header has nothing to say.
      const sec = Math.floor(Date.now() / 1000);
      await tomas.rpc("E2EPublishBridgeStatus", JSON.stringify({ guild: g.id, instance: "0123456789abcdef", at: sec, state: "live", last: sec - 5, rooms: { [general]: { state: "live", last: sec - 5 } } }));
      await k.waitFor(async () => (await lina.rpc("BridgeStatus", g.id))?.at >= sec, { timeout: 60000, message: "Lina to hold the bridge status" });
      for (const theme of k.THEMES) {
        const m = await k.open(lina, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls", { readOnly: true });
        await m.page.getByText(said[3][1]).first().waitFor({ timeout: 60000 });
        await k.capture(m, "mirror-forwards", { x: 0, y: 0, width: 1280, height: 900 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.39",
    name: "member-history",
    async run(k) {
      // Night Owls came over from Discord with its old messages, and #general
      // is still mirrored from there. Lina joins after the mirror has been
      // running and sees what came before her: the archive, the mirrored
      // rows under their authors' names, and the composer saying the
      // conversation is still on Discord.
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const dir = path.join(k.world.dir, "export");
      writeExport(dir);
      const job = await maya.rpc("ImportChatExport", g.id, dir, { includeReactions: true, includeEmoji: true, includeImages: true });
      await k.waitFor(async () => {
        const s = await maya.rpc("ChronicleImportStatus", job);
        if (s.error) throw Object.assign(new Error(s.error), { fatal: true });
        return !s.running && s.phase !== "scanning";
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      const general = g.channels["general"];
      await maya.rpc("SetBridgePolicy", g.id, JSON.stringify({
        bridge: tomas.fingerprint, net: "discord", space: "1101234567890123456", spaceName: "Night Owls", state: "on", auto: "ask",
        rooms: [{ channel: general, remote: "1101234567890999999", mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
      }));
      await k.waitFor(async () => (await tomas.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the bridge to hold the policy" });
      const said = [
        ["Inés", "Finished it on the train. The last chapter is a whole other book."],
        ["Kofi", "Same night as usual? I'll bring the good tea."],
      ];
      for (const [i, [name, text]] of said.entries()) {
        await tomas.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: `120123456789012300${i}`, pid: String(i + 1).repeat(32).slice(0, 32), name, t: Date.now() - (2 - i) * 60000 }), `shot-${i}`);
      }
      const code = await maya.rpc("InviteCode", g.id);
      await lina.rpc("JoinViaInvite", code);
      await k.waitFor(async () => (await lina.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: "Lina to hold the archive" });
      await k.waitFor(async () => (await lina.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "Lina to hold the mirror policy" });
      await k.waitFor(async () => (await lina.messages(general)).some((m) => m.content === said[1][1]), { timeout: 90000, message: "Lina to hold the mirrored rows" });
      for (const theme of k.THEMES) {
        const m = await k.open(lina, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls", { readOnly: true });
        await m.page.getByText(said[1][1]).first().waitFor({ timeout: 60000 });
        await m.page.locator(".locked-strip").first().waitFor({ timeout: 30000 });
        await k.capture(m, "member-history", { x: 0, y: 0, width: 1280, height: 900 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.34",
    name: "aurora-steady",
    async run(k) {
      // The Aurora pack, curtain mid-sweep across a short conversation, the
      // member list closed so the backdrop has the window: the backdrop that
      // now holds a third of the video memory and looks the same.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas] });
      const ch = g.allChannels[0].id;
      await maya.sendRaw(ch, "Room tone is fixed on the second take. Bouncing the stems now.");
      await tomas.sendRaw(ch, "Great. Send the cover art when you can, I want to see it against the new theme.");
      await maya.sendRaw(ch, "On its way. The teal holds up.");
      await tomas.sendRaw(ch, "It does. Let's lock it for Friday.");
      for (const theme of k.THEMES) {
        const t = await k.open(tomas, { theme, viewport: { width: 1280, height: 800 }, prefs: { themePack: "aurora", themeShine: true, themeFx: "", memberPanel: false } });
        await t.openChannel(g.allChannels[0].name, "Northwind");
        await t.waitForMessage("lock it for Friday");
        // The curtain where it crosses the conversation.
        await t.page.evaluate(() => {
          for (const a of document.getAnimations()) {
            a.pause();
            a.currentTime = a.animationName === "sheen-sweep" ? 5600 : a.animationName === "sheen-sweep-back" ? 9500 : 2500;
          }
        });
        await k.capture(t, "aurora-steady", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 600 });
        await t.close();
      }
    },
  },
  // ---- 0.69.8 ---------------------------------------------------------------
  {
    version: "0.69.8",
    name: "iphone-calls",
    phone: true,
    async run(k) {
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina], channels: [{ name: "Standup", type: "voice" }] });
      const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
      const l = await lina.open({ viewport: "laptop", watchMedia: true, init: quietMic });
      await joinVoice(t, "Northwind", "Standup");
      await joinVoice(l, "Northwind", "Standup");
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          const m = await k.open(maya, { theme, viewport: phone ? "phone" : { width: 960, height: 640 }, watchMedia: true, init: quietMic, quiet: [g.id] });
          if (phone) {
            await m.page.locator(".channel", { hasText: "Standup" }).first().click().catch(async () => {
              await m.openGuild("Northwind");
              await room(m, "Standup").click();
            });
          } else await joinVoice(m, "Northwind", "Standup");
          await m.waitForMedia("audio");
          if (phone) {
            // The call strip over the tabs opens the call.
            await m.page.getByText("Voice connected").first().click();
            await m.page.waitForTimeout(800);
          } else {
            await m.page.locator(".dock").getByRole("button", { name: "Return to call" }).click();
          }
          const stage = m.page.locator(".voice-panel").first();
          await k.waitFor(async () => (await stage.locator(".tile").count()) >= 3, { timeout: 45000, message: "three tiles" });
          const tt = stage.locator(".tile", { hasText: "Tomás" }).first();
          await k.waitFor(async () => (await tt.getAttribute("class")).includes("speaking"), { timeout: 30000, message: "Tomás speaking" });
          await k.capture(m, "iphone-calls", phone ? { x: 0, y: 0, width: 390, height: 844 } : stage, { phone, settle: 900 });
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.8",
    name: "device-switch",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas] });
      const phone = await k.world.linkDevice(maya, { name: "Maya phone" });
      await k.world.settleGuild({ id: g.id, name: g.name }, [maya, phone]);
      const dm = await k.world.dm(tomas, maya);
      await k.waitFor(async () => (await phone.guilds()).some((x) => x.id === dm.id), { timeout: 60000, message: "the phone to have the DM" });
      await tomas.send(dm.channelId, "Got a minute? The mix is back from mastering.");
      const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
      const m = await maya.open({ viewport: "laptop", watchMedia: true, init: quietMic });
      await t.openDM("Maya");
      await t.page.getByRole("button", { name: "Start a call" }).click();
      const ring = m.page.locator(".ring-card:not(.invite)");
      await ring.waitFor({ timeout: 45000 });
      await ring.getByRole("button", { name: "Answer" }).click();
      await m.waitForMedia("audio");
      for (const theme of k.THEMES) {
        const p = await k.open(phone, { theme, viewport: "phone", watchMedia: true, init: quietMic, quiet: [g.id] });
        const card = p.page.locator(".ring-card.own-device-call");
        await card.waitFor({ timeout: 30000 });
        await k.waitFor(async () => !/your other device/.test(await card.innerText()), { timeout: 40000, message: "the device's name on the card" });
        await p.page.locator('nav[aria-label="Sections"]').getByRole("button", { name: /^Messages/ }).click();
        await p.page.locator(".dm-item").first().waitFor();
        await k.capture(p, "device-switch", { x: 0, y: 0, width: 390, height: 600 }, { settle: 900 });
        await p.close();
      }
    },
  },
  {
    version: "0.69.8",
    name: "channel-access",
    async run(k) {
      const [maya, tomas, lina, jonas, ledger] = await k.cast(["maya", "tomas", "lina", "jonas", "ledger"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina, jonas, ledger], channels: ["mixing", "scripts"] });
      const editors = await maya.rpc("UpsertRole", g.id, "", "Editors", "#5b8def", 0, 2);
      const guests = await maya.rpc("UpsertRole", g.id, "", "Guests", "#e0a030", 0, 1);
      await maya.rpc("AssignRole", g.id, tomas.fingerprint, editors, true);
      await maya.rpc("AssignRole", g.id, lina.fingerprint, editors, true);
      await maya.rpc("AssignRole", g.id, jonas.fingerprint, guests, true);
      await maya.rpc("MarkBot", g.id, ledger.fingerprint, true);
      await k.waitFor(async () => (await maya.rpc("Members", g.id)).find((x) => x.fingerprint === ledger.fingerprint)?.bot === true, { message: "Ledger marked" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("mixing", "Northwind");
        const row = m.page.locator(".channel").filter({ hasText: /^\s*#?\s*mixing(\s|$)/ }).first();
        await row.click({ button: "right" });
        await m.page.locator(".cm[role=menu]").getByText("Who can see this…", { exact: true }).click();
        const dlg = m.dialog();
        await dlg.waitFor({ state: "visible" });
        const modes = dlg.getByRole("radiogroup", { name: "Who can read" });
        await modes.getByRole("radio", { name: "Everyone except…" }).click();
        const keepOut = dlg.getByRole("group", { name: "Keep out" });
        await keepOut.locator(".token.bots").waitFor();
        await keepOut.locator(".offers").getByRole("button", { name: "Guests" }).click();
        const summary = dlg.locator(".summary");
        await k.waitFor(async () => /Would lose access/.test(await summary.innerText()), { message: "the summary to name who loses access" });
        await k.capture(m, "channel-access", dlg, { settle: 700 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.8",
    name: "video-player",
    async run(k) {
      const [maya, lina] = await k.cast(["maya", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, lina], channels: ["dailies"] });
      const l = await lina.open({ viewport: "laptop" });
      const clip = await k.paintClip(l, k.world.dir);
      await l.openChannel("dailies", "Northwind");
      await l.attach(clip);
      await l.composer().fill("Dusk pass, one take. Sound is from the shore mic.");
      await l.composer().press("Enter");
      await k.waitFor(async () => (await lina.messages(g.channels.dailies)).some((x) => x.content.includes("concord://file/v1/")), {
        timeout: 90000,
        message: "the clip sent",
      });
      await maya.send(g.channels.dailies, "That light. Can we use it for the opening?");
      await l.close();
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id], prefs: { memberPanel: false } });
        await m.openChannel("dailies", "Northwind");
        const vp = m.page.getByTestId("video-player").first();
        await vp.waitFor({ timeout: 60000 });
        // The poster: an <img> before anything is fetched, or the poster of
        // a <video> this device already holds.
        await k.waitFor(
          () =>
            vp.evaluate((root) => {
              const img = root.querySelector(".vp-poster");
              const v = root.querySelector("video");
              return (img && img.naturalWidth > 0) || (v && v.readyState >= 2);
            }),
          { timeout: 60000, message: "the poster" },
        );
        const mb = await m.page.locator(".msg-main", { has: vp }).first().boundingBox();
        const vb = await vp.boundingBox();
        await k.capture(m, "video-player", { x: mb.x - 64, y: mb.y - 14, width: vb.x + vb.width - mb.x + 64 + 48, height: mb.height + 28 }, { settle: 600 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.8",
    name: "discord-import",
    async run(k) {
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
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 1100 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        const quote = m.page.locator(".msg.arc .arc-reply").first();
        await quote.waitFor({ timeout: 60000 });
        // From the head of a message to the archive's foot, so no row is cut.
        const feed = await m.page.locator(".feed, .messages, [data-feed]").first().boundingBox();
        const first = await m.page.locator(".msg.arc", { hasText: "best thing I've read" }).first().locator(".msg-main").boundingBox();
        const foot = await m.page.getByText("imported archive", { exact: false }).last().boundingBox();
        const y = first.y - 22;
        await k.capture(m, "discord-import", { x: feed.x, y, width: feed.width, height: foot.y + foot.height + 14 - y }, { settle: 900 });
        await m.close();
      }
    },
  },

  // ---- 0.69.9 (in main, notes still to be written) --------------------------
  {
    version: "0.69.9",
    name: "settings-search",
    phone: true,
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          const m = await k.open(maya, { theme, viewport: phone ? "phone" : { width: 1280, height: 820 } });
          const dlg = await m.openSettings();
          const box = dlg.getByRole("combobox", { name: "Search settings" });
          await box.fill("notif");
          await dlg.getByRole("option").first().waitFor();
          // The field's own focus ring doubles the box in a still picture.
          await box.evaluate((e) => e.blur());
          if (!(await dlg.getByRole("option").count())) await box.focus();
          await k.capture(m, "settings-search", phone ? { x: 0, y: 0, width: 390, height: 844 } : dlg, { phone, settle: 600 });
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.9",
    name: "smaller-images",
    async run(k) {
      const [maya, priya] = await k.cast(["maya", "priya"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, priya], channels: ["location-scout"] });
      await priya.send(g.channels["location-scout"], "Any shots from the ridge? We need options for the poster.");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        const file = await k.paintPhoto(m, path.join(k.world.dir, "Ridge.jpg"));
        await m.openChannel("location-scout", "Northwind");
        await m.attach(file);
        await k.waitFor(async () => /2048×1536/.test(await m.page.getByTestId("att-size").innerText()), { message: "the size line" });
        await m.page.getByTestId("att-original").hover();
        await m.page.waitForTimeout(900);
        const tray = m.page.locator(".attach-tray").first();
        const comp = m.page.locator(".composer, form.composer, .compose").first();
        const tb = await tray.boundingBox();
        const cb = (await comp.boundingBox().catch(() => null)) || tb;
        const top = Math.min(tb.y, cb.y) - 150;
        const box = { x: Math.min(tb.x, cb.x) - 16, y: top, width: Math.max(tb.width, cb.width) + 32, height: cb.y + cb.height - top + 12 };
        await k.capture(m, "smaller-images", box, { settle: 300, keepMouse: true });
        await m.close();
      }
    },
  },
  {
    version: "0.69.9",
    name: "speaking-highlight",
    async run(k) {
      const [maya, tomas, lina, jonas] = await k.cast(["maya", "tomas", "lina", "jonas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina, jonas], channels: ["scripts", { name: "Writers room", type: "voice" }] });
      const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
      const l = await lina.open({ viewport: "laptop", watchMedia: true, init: quietMic });
      const j = await jonas.open({ viewport: "laptop", watchMedia: true, init: quietMic });
      for (const a of [t, l, j]) await joinVoice(a, "Northwind", "Writers room");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, watchMedia: true, init: quietMic, quiet: [g.id] });
        await joinVoice(m, "Northwind", "Writers room");
        await m.waitForMedia("audio");
        const side = m.page.locator(".vc-member", { hasText: "Tomás" }).first();
        await side.waitFor({ timeout: 45000 });
        await k.waitFor(async () => /speaking/.test((await side.getAttribute("class")) || "") || (await side.locator(".speaking, .speak-ring").count()) > 0, {
          timeout: 30000,
          message: "Tomás lit in the sidebar",
        });
        const lb = await side.boundingBox();
        await k.capture(m, "speaking-highlight", { x: 0, y: 0, width: lb.x + lb.width + 24, height: 800 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.9",
    name: "phone-call-screen",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas] });
      await k.world.dm(tomas, maya);
      const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
      await t.openDM("Maya");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: "phone", watchMedia: true, init: quietMic, quiet: [g.id] });
        await t.page.getByRole("button", { name: "Start a call" }).click();
        const ring = m.page.locator(".ring-full");
        await ring.waitFor({ timeout: 45000 });
        await m.page.waitForTimeout(1200); // the pulse under way
        await k.capture(m, "phone-call-screen", { x: 0, y: 0, width: 390, height: 844 }, { settle: 300 });
        await t.page.getByRole("button", { name: "End call" }).click();
        await ring.waitFor({ state: "detached", timeout: 30000 }).catch(() => {});
        await m.close();
        await k.sleep(1500);
      }
    },
  },
  {
    version: "0.69.9",
    name: "pinned-channels",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas], channels: ["mixing", "scripts", "schedule"] });
      const h = await k.world.guild({ name: "Night Owls", members: [maya], channels: ["reading-list"] });
      const listRow = (app, name) =>
        app.page.locator(".channel-row:not(.pin-row) .channel").filter({ has: app.page.locator(".ch-name", { hasText: new RegExp(`^${name}$`) }) }).first();
      const pin = async (app, name) => {
        await listRow(app, name).click({ button: "right" });
        await app.page.getByRole("menuitem", { name: "Pin to top", exact: true }).click();
      };
      let pinned = false;
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id, h.id] });
        if (!pinned) {
          await m.openChannel("general", "Night Owls");
          await pin(m, "reading-list");
          await m.openChannel("general", "Northwind");
          await pin(m, "mixing");
          await pin(m, "schedule");
          pinned = true;
        } else await m.openChannel("general", "Northwind");
        const pins = m.page.locator('section[aria-label="Pinned channels"]');
        await k.waitFor(async () => (await pins.locator(".channel").count()) === 3, { message: "three pins" });
        await m.openChannel("mixing", "Northwind");
        const last = await listRow(m, "schedule").boundingBox();
        await k.capture(m, "pinned-channels", { x: 0, y: 0, width: last.x + last.width + 16, height: last.y + last.height + 70 }, { settle: 700 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.9",
    name: "theme-packs",
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      for (const theme of k.THEMES) {
        const pack = theme === "light" ? "linen" : "ink";
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, prefs: { themePack: pack } });
        const dlg = await m.openSettings("Appearance");
        await k.waitFor(() => m.page.evaluate((p) => document.documentElement.dataset.themePack === p, pack), { message: `the ${pack} pack` });
        await k.capture(m, "theme-packs", dlg, { settle: 900 });
        await m.close();
      }
    },
  },
  // ---- 0.69.11 --------------------------------------------------------------
  {
    version: "0.69.11",
    name: "sealed-drafts",
    async run(k) {
      const [maya, tomas, lina, priya] = await k.cast(["maya", "tomas", "lina", "priya"]);
      // People meet in a guild first; a DM is to someone you already know.
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina, priya] });
      const dms = {};
      for (const [p, line] of [
        [priya, "Budget sheet is in the shared folder, tab three."],
        [tomas, "Can you send me the final mix before Friday?"],
        [lina, "Cut two is up. The ending still drags a little."],
      ]) {
        // As world.dm, without its "says hi": the line is the whole conversation.
        const dm = await p.rpc("StartDM", maya.fingerprint);
        dms[p.key] = dm.channels[0].id;
        await p.sendRaw(dms[p.key], line);
        await k.waitFor(async () => (await maya.guilds()).some((x) => x.id === dm.id), { timeout: 60000, message: `the DM from ${p.name}` });
        await maya.waitForMessage(dms[p.key], line);
      }
      const drafts = [
        ["Tomás Herrera", "Final mix is nearly there, I'm redoing the rain under the"],
        ["Lina Haddad", "Agreed on the ending. What if we lose the last shot of the harbour and"],
      ];
      let typed = false;
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1180, height: 680 }, quiet: [g.id] });
        if (!typed) {
          for (const [who, text] of drafts) {
            await m.openDM(who);
            await m.composer().click();
            await m.composer().pressSequentially(text, { delay: 5 });
          }
          await m.page.waitForTimeout(1200); // past the store's debounce
          // Back after a reload: what the picture shows came from the sealed store.
          await m.reload();
          typed = true;
        }
        await m.openDM("Lina Haddad");
        await k.waitFor(async () => (await m.composer().inputValue()).startsWith("Agreed on the ending"), { message: "Lina's draft back" });
        await k.waitFor(async () => (await m.page.locator(".dm-draft").count()) >= 1, { message: "the Draft mark in the list" });
        await m.composer().evaluate((e) => e.blur());
        await k.capture(m, "sealed-drafts", { x: 0, y: 0, width: 1180, height: 680 }, { settle: 900 });
        await m.close();
      }
    },
  },
  // ---- 0.69.12 --------------------------------------------------------------
  {
    version: "0.69.12",
    name: "settings-overview",
    phone: true,
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          const m = await k.open(maya, { theme, viewport: phone ? "phone" : { width: 1280, height: 860 } });
          const dlg = await m.openSettings();
          await dlg.locator("[data-settings-door]").first().waitFor();
          await m.page.evaluate(() => document.activeElement?.blur());
          await k.capture(m, "settings-overview", phone ? { x: 0, y: 0, width: 390, height: 844 } : dlg, { phone, settle: 900 });
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.12",
    name: "import-picker",
    async run(k) {
      // A home of the scene's own, so the browser lists invented folders and
      // never the home of whoever takes the pictures.
      const [maya] = await k.world.peers(1, { names: [CAST_MAYA], start: false });
      const home = path.join(path.dirname(maya.home), "shot-home");
      for (const d of ["Desktop", "Documents/scripts", "Music", "Pictures/location-scout", "Downloads/old-installers", "Downloads/night-owls-export"]) {
        fs.mkdirSync(path.join(home, d), { recursive: true });
      }
      fs.writeFileSync(path.join(home, "Downloads", "budget-2027.pdf"), Buffer.alloc(184_000));
      fs.writeFileSync(path.join(home, "Downloads", "poster-draft.png"), Buffer.alloc(2_400_000));
      execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", path.join(home, "Downloads", "night-owls-export")], { cwd: ROOT, stdio: "ignore" });
      // The fixture leaves a file beside the export for the containment test.
      for (const f of fs.readdirSync(path.join(home, "Downloads"))) {
        if (!["old-installers", "night-owls-export", "budget-2027.pdf", "poster-draft.png"].includes(f)) fs.rmSync(path.join(home, "Downloads", f), { recursive: true, force: true });
      }
      maya.env.HOME = home;
      for (const x of ["DOWNLOAD", "DOCUMENTS", "DESKTOP"]) maya.env[`XDG_${x}_DIR`] = "";
      await maya.start();
      await maya.unlock();
      await maya.rpc("SetProfile", "Maya Okafor", "", "", "", avatarURI("maya"), "", "", "Sound and story at Northwind.");
      const g = await k.world.guild({ name: "Night Owls", members: [maya] });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        await m.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
        await m.dialog().getByText("Import a chat archive").first().click();
        const d = m.dialog();
        const list = d.getByRole("listbox", { name: "Folder contents" });
        await list.waitFor();
        await d.getByRole("navigation", { name: "Places" }).getByRole("button", { name: "Downloads", exact: true }).click();
        await k.waitFor(async () => (await d.locator(".crumb.last").innerText()) === "Downloads", { message: "Downloads open" });
        await list.locator(".row .badge").first().waitFor();
        // The places list the disks mounted on whatever machine takes the
        // picture; they are not part of the scene.
        await d.getByRole("navigation", { name: "Places" }).evaluate((nav) => {
          for (const b of nav.querySelectorAll("button")) {
            if (!["Home", "Downloads", "Documents", "Desktop"].includes(b.textContent.trim())) (b.closest("li") || b).remove();
          }
        });
        await m.page.evaluate(() => document.activeElement?.blur());
        // The import pane, not the whole settings box: its rail runs off the foot.
        const db = await d.boundingBox();
        const hb = await d.getByRole("heading", { name: "Import a chat archive" }).boundingBox();
        const eb = await d.getByRole("button", { name: "Enter a path" }).boundingBox();
        const x = hb.x - 32;
        await k.capture(m, "import-picker", { x, y: db.y, width: db.x + db.width - x, height: eb.y + eb.height + 20 - db.y }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.12",
    name: "invite",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas], channels: ["mixing", "scripts"] });
      await maya.rpc("SetGuildProfile", g.id, "Northwind", avatarURI("ledger"), "", "");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Northwind");
        await m.page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
        await m.page.getByRole("menuitem", { name: "Invite people" }).click();
        const dlg = m.dialog();
        await dlg.getByRole("button", { name: "Copy invite" }).waitFor({ state: "visible" });
        await dlg.locator(".qr img").waitFor({ state: "visible" });
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "invite", dlg, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.12",
    name: "setup-card",
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya] });
      await maya.rpc("WritePageValues", { [`setup:${g.id}`]: JSON.stringify({ welcome: false, invite: false }) }, []);
      await maya.rpc("UpsertRole", g.id, "", "Moderators", "#e91e63", 0, 1);
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        const card = m.page.getByRole("region", { name: "Set up this guild" });
        await card.waitFor();
        await k.waitFor(async () => /1 of 4 done/.test(await card.innerText()), { timeout: 30000, message: "the role ticked" });
        await card.getByText("Invite people").waitFor();
        const cb = await card.boundingBox();
        await k.capture(m, "setup-card", { x: 0, y: 0, width: cb.x + cb.width + 16, height: Math.min(820, cb.y + cb.height + 200) }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.12",
    name: "discord-link",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const dir = path.join(k.world.dir, "night-owls-export");
      fs.mkdirSync(dir, { recursive: true });
      execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: ROOT, stdio: "ignore" });
      // The fixture's portraits are test swatches; the scene's people get faces.
      for (const [file, look] of [["u1", "priya"], ["u2", "lina"]]) {
        fs.writeFileSync(path.join(dir, "assets", "avatars", `${file}.png`), Buffer.from(avatarURI(look, 128).split(",")[1], "base64"));
      }
      const job = await maya.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
      await k.waitFor(async () => {
        const st = await maya.rpc("ChronicleImportStatus", job);
        if (st && !st.running && st.error) throw Object.assign(new Error(st.error), { fatal: true });
        return st && !st.running && st.finished;
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      await k.waitFor(async () => (await tomas.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "Tomás to have the archive" });
      for (const theme of k.THEMES) {
        const m = await k.open(tomas, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        await m.page.locator(".arc-sender", { hasText: "Grace" }).first().waitFor({ timeout: 30000 });
        await m.page.locator(".arc-sender", { hasText: "Grace" }).first().click();
        const card = m.page.locator(".arc-card").first();
        await card.waitFor();
        await card.getByTestId("arc-claim").click();
        await m.page.getByTestId("claim-consent").waitFor();
        await m.page.evaluate(() => document.activeElement?.blur());
        // Asked for nothing: the sheet as it stands before Ask for a code.
        await k.capture(m, "discord-link", m.dialog(), { settle: 900 });
        await m.close();
      }
    },
  },

  // ---- 0.69.13 --------------------------------------------------------------
  {
    version: "0.69.13",
    name: "login",
    phone: true,
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      await maya.rpc("Logout");
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          // Not k.open: its settings go to the account's sealed store, and the
          // account is locked here. The login screen wears the device's look.
          const m = await maya.open({ viewport: phone ? "phone" : { width: 1280, height: 800 }, scale: 2, colorScheme: theme, unlock: false });
          m.theme = theme;
          await m.ctx.addInitScript((t) => localStorage.setItem("concord.look.theme", t), theme);
          await m.page.goto(`${maya.url}/?t=${maya.token}`, { waitUntil: "domcontentloaded" });
          await m.page.addStyleTag({ content: "*{caret-color:transparent!important}" }).catch(() => {});
          await m.page.locator('input[aria-label="Passphrase"]').waitFor();
          await m.page.waitForTimeout(900); // the screen's arrival settles
          await m.page.evaluate(() => document.activeElement?.blur());
          await k.capture(m, "login", phone ? { x: 0, y: 0, width: 390, height: 844 } : { x: 0, y: 0, width: 1280, height: 800 }, { phone, settle: 600 });
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.13",
    name: "arabic",
    async run(k) {
      const [maya, lina, tomas] = await k.cast(["maya", "lina", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, lina, tomas], channels: ["design"] });
      const ch = g.channels.design;
      await lina.send(ch, "ميزان for a scale app is honestly elite");
      await tomas.send(ch, "Agreed. Does it mean balance?");
      await lina.send(ch, "نعم، يعني balance أو scale، وهو اسم قديم جدا");
      await lina.send(ch, "ذهبنا إلى المدرسة مع أحمد أمس لنريه التصميم");
      await maya.send(ch, "And what did Ahmed think?");
      await lina.send(ch, "أحمد قال إن الشعار rocks 😄");
      // Read once first, so no "New" line runs through the picture.
      {
        const w = await k.open(maya, { theme: k.THEMES[0], viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await w.openChannel("design", "Northwind");
        await w.waitForMessage("أحمد قال");
        await w.page.waitForTimeout(1500);
        await w.close();
      }
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await m.openChannel("design", "Northwind");
        await m.waitForMessage("أحمد قال");
        await m.page.waitForTimeout(600);
        // The conversation: lines that mix Arabic and English, each read the
        // way most of its letters go.
        const first = await m.page.locator(".msg", { hasText: "ميزان for a scale" }).first().boundingBox();
        const last = await m.page.locator(".msg", { hasText: "أحمد قال" }).first().boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        const y = first.y - 16;
        await k.capture(m, "arabic", { x: feed.x, y, width: Math.min(feed.width, 760), height: last.y + last.height + 16 - y }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.13",
    name: "current-look",
    async run(k) {
      const [maya, lina, tomas] = await k.cast(["maya", "lina", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, lina, tomas] });
      const dir = path.join(k.world.dir, "night-owls-export");
      fs.mkdirSync(dir, { recursive: true });
      execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: ROOT, stdio: "ignore" });
      for (const [file, look] of [["u1", "priya"], ["u2", "jonas"]]) {
        fs.writeFileSync(path.join(dir, "assets", "avatars", `${file}.png`), Buffer.from(avatarURI(look, 128).split(",")[1], "base64"));
      }
      const job = await maya.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
      await k.waitFor(async () => {
        const st = await maya.rpc("ChronicleImportStatus", job);
        if (st && !st.running && st.error) throw Object.assign(new Error(st.error), { fatal: true });
        return st && !st.running && st.finished;
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      for (const p of [lina, tomas]) await k.waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: `${p.name} to have the archive` });
      const chron = await maya.rpc("ChronicleInfo", g.id);
      const grace = (await maya.rpc("ChronicleAuthors", g.id, "", 50)).find((a) => a.name === "Grace");
      await maya.rpc("ChronicleLocateExport", g.id, dir);
      const req = await lina.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "grace");
      await k.waitFor(async () => ((await maya.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.member === lina.fingerprint), { message: "Lina's request" });
      await maya.rpc("ChronicleLinkConfirm", g.id, lina.fingerprint, req.claimId, "word", "", "");
      await k.waitFor(async () => ((await lina.rpc("ChronicleLinks", g.id)) || []).some((l) => l.name === "Grace"), { timeout: 60000, message: "Lina linked" });
      await k.waitFor(async () => ((await tomas.rpc("ChronicleLinks", g.id)) || []).some((l) => l.name === "Grace" && l.look), { timeout: 60000, message: "Tomás to draw Lina's look" });
      for (const theme of k.THEMES) {
        const m = await k.open(tomas, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        const asOn = m.page.getByTestId("arc-imported-as").first();
        await asOn.waitFor({ timeout: 30000 });
        const row = m.page.locator(".msg.arc", { has: m.page.getByTestId("arc-imported-as") }).first();
        await row.scrollIntoViewIfNeeded();
        await row.locator(".arc-sender").click();
        await m.page.locator(".arc-card").first().waitFor();
        await m.page.waitForTimeout(600);
        // The linked row and its card; the fixture's test pictures below stay out.
        const rb = await row.locator(".msg-head").boundingBox();
        const cb = await m.page.locator(".arc-card").first().boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        const y = rb.y - 14;
        await k.capture(m, "current-look", { x: feed.x, y, width: cb.x + cb.width + 40 - feed.x, height: cb.y + cb.height + 4 - y }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.13",
    name: "members-sheet",
    async run(k) {
      const [maya, tomas, lina, jonas, priya] = await k.cast(["maya", "tomas", "lina", "jonas", "priya"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina, jonas, priya] });
      const sound = await maya.rpc("UpsertRole", g.id, "", "Sound", "#e0803a", 0, 1);
      const edit = await maya.rpc("UpsertRole", g.id, "", "Editors", "#3a8ee0", 0, 1);
      await maya.rpc("AssignRole", g.id, tomas.fingerprint, sound, true);
      await maya.rpc("AssignRole", g.id, jonas.fingerprint, sound, true);
      await maya.rpc("AssignRole", g.id, lina.fingerprint, edit, true);
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: "phone", quiet: [g.id] });
        await m.openGuild("Northwind");
        await m.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
        await m.dialog().getByRole("button", { name: /^Members/ }).first().click();
        const dlg = m.dialog();
        await dlg.getByRole("textbox", { name: "Search members" }).waitFor();
        await dlg.getByText("Editors").first().waitFor();
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "members-sheet", { x: 0, y: 0, width: 390, height: 844 }, { settle: 900 });
        await m.close();
      }
    },
  },

  // ---- 0.69.14 --------------------------------------------------------------
  {
    version: "0.69.14",
    name: "settings-lists",
    phone: true,
    async run(k) {
      const [maya, tomas, lina, jonas, priya] = await k.cast(["maya", "tomas", "lina", "jonas", "priya"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina, jonas, priya], channels: ["mixing", "scripts", "schedule"] });
      const roles = {};
      // Each its own position: roles that tie on position come back in no fixed order.
      const list = [["Producers", "#d9534f"], ["Sound", "#e0803a"], ["Editors", "#3a8ee0"], ["Writers", "#8e5bd9"], ["Guests", "#7a8a99"]];
      for (const [i, [name, color]] of list.entries()) {
        roles[name] = await maya.rpc("UpsertRole", g.id, "", name, color, 0, list.length - i);
      }
      for (const [who, r] of [[tomas, "Producers"], [tomas, "Sound"], [jonas, "Sound"], [lina, "Editors"], [priya, "Producers"], [lina, "Writers"]]) {
        await maya.rpc("AssignRole", g.id, who.fingerprint, roles[r], true);
      }
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          const m = await k.open(maya, { theme, viewport: phone ? "phone" : { width: 1280, height: 820 }, quiet: [g.id] });
          if (phone) await m.openGuild("Northwind");
          else await m.openChannel("general", "Northwind");
          await m.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
          await m.dialog().getByRole("button", { name: /^Roles/ }).first().click();
          const d = m.dialog();
          await d.getByRole("searchbox", { name: "Search roles" }).waitFor();
          await d.locator(".k-row", { hasText: "Writers" }).first().waitFor();
          await m.page.evaluate(() => document.activeElement?.blur());
          let box = { x: 0, y: 0, width: 390, height: 844 };
          if (!phone) {
            // The Roles pane: the settings rail runs off the box's foot.
            const db = await d.boundingBox();
            const sb = await d.getByRole("searchbox", { name: "Search roles" }).boundingBox();
            const lb = await d.locator(".k-row").last().boundingBox();
            const hb = await d.getByRole("heading", { name: "Roles" }).first().boundingBox().catch(() => null);
            const x = Math.min(sb.x, hb ? hb.x : sb.x) - 24;
            box = { x, y: db.y, width: db.x + db.width - x, height: lb.y + lb.height + 28 - db.y };
          }
          await k.capture(m, "settings-lists", box, { phone, settle: 900 });
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.14",
    name: "eastern-digits",
    async run(k) {
      const [maya, lina, tomas] = await k.cast(["maya", "lina", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, lina, tomas], channels: ["design"] });
      const ch = g.channels.design;
      await lina.send(ch, "صباح الخير! النسخة الجديدة من الشعار جاهزة");
      await tomas.send(ch, "Looks great. Can we ship it on the 14th?");
      await lina.send(ch, "نعم، يوم ١٤ مناسب جدا");
      await maya.send(ch, "Perfect, I'll book the studio for 10:30");
      {
        const w = await k.open(maya, { theme: k.THEMES[0], viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await w.openChannel("design", "Northwind");
        await w.waitForMessage("book the studio");
        await w.page.waitForTimeout(1500);
        await w.close();
      }
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id], prefs: { easternDigits: true } });
        await m.openChannel("design", "Northwind");
        await m.waitForMessage("book the studio");
        await k.waitFor(async () => /[٠-٩]/.test((await m.page.locator(".msg .time").first().textContent()) || ""), { message: "Eastern digits in the times" });
        await m.page.waitForTimeout(600);
        const first = await m.page.locator(".msg", { hasText: "صباح الخير" }).first().boundingBox();
        const last = await m.page.locator(".msg", { hasText: "book the studio" }).first().boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        const y = first.y - 16;
        await k.capture(m, "eastern-digits", { x: feed.x, y, width: Math.min(feed.width, 760), height: last.y + last.height + 16 - y }, { settle: 900 });
        await m.close();
      }
    },
  },

  // ---- 0.69.15 --------------------------------------------------------------
  {
    version: "0.69.15",
    name: "update-progress",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas], channels: ["mixing"] });
      // The release server is not reached: the check and the download's
      // progress are answered here, the dialog is the real one.
      const MB = 1024 * 1024;
      const fake = {
        CheckForUpdate: {
          available: true,
          latest: "0.69.16",
          current: "0.69.15",
          channel: "stable",
          notes: "Calls reconnect faster after a network change.\n\n- Fixes for voice on slow connections.\n- Smaller fixes in guild settings.",
        },
        UpdateState: { phase: "downloading", percent: 64, done: Math.round(25.7 * MB), total: Math.round(40.2 * MB), version: "0.69.16" },
        ApplyUpdate: null,
      };
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        await m.page.route("**/rpc", async (route) => {
          let method = "";
          try {
            method = JSON.parse(route.request().postData() || "{}").method;
          } catch {}
          if (method in fake) return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: fake[method] }) });
          return route.continue();
        });
        await m.reload();
        await m.openChannel("mixing", "Northwind");
        await m.page.getByRole("button", { name: "Update", exact: true }).first().click();
        const d = m.dialog();
        await d.getByRole("progressbar").waitFor();
        await d.getByText("25.7 MB of 40.2 MB").waitFor();
        await k.capture(m, "update-progress", d, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.15",
    name: "connect-discord",
    async run(k) {
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas, lina], channels: ["reading-list"] });
      // The wizard's questions to the bridge are answered here, so nothing
      // reaches Discord; the names are invented.
      const SPACE = "1301234567890123456";
      const APP = "1101234567890123456";
      const probe = {
        name: "Night Owls Bridge",
        appId: APP,
        content: true,
        servers: [{ id: SPACE, name: "Night Owls" }],
        invite: `https://discord.com/oauth2/authorize?client_id=${APP}&permissions=66560&scope=bot`,
      };
      const rooms = [
        { id: "1401234567890000001", name: "general", kind: "text" },
        { id: "1401234567890000002", name: "reading-list", kind: "text" },
        { id: "1401234567890000003", name: "book-talk", kind: "forum", tags: ["spoilers"] },
        { id: "1401234567890000004", name: "announcements", kind: "announcement" },
        { id: "1401234567890000005", name: "mods", kind: "text", private: true },
        { id: "1401234567890000006", name: "Reading room", kind: "" },
      ];
      const fake = {
        DiscordHostBegin: { hosted: true, state: "setup", fpr: "ABCD EFGH" },
        DiscordHostCheck: { ok: true, probe, last4: "…x4Qz" },
        DiscordHostServers: { ok: true, probe },
        DiscordHostRooms: { ok: true, rooms },
      };
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.page.route("**/rpc", async (route) => {
          let method = "";
          try {
            method = JSON.parse(route.request().postData() || "{}").method;
          } catch {}
          if (method in fake) return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: fake[method] }) });
          return route.continue();
        });
        await m.openChannel("general", "Night Owls");
        await m.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
        const d = m.dialog();
        await d.getByRole("button", { name: /^Discord/ }).first().click();
        await d.getByRole("button", { name: "Get started" }).click();
        await d.getByLabel("Bot token").fill("MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.not-a-real-token-only-its-shape-xxxxxx");
        await d.getByText("Connected as").waitFor();
        await d.getByRole("button", { name: "Continue" }).click();
        await d.getByText("Add it to your server").waitFor();
        await d.getByRole("button", { name: "Continue" }).click();
        await d.getByText("Choose channels").waitFor();
        await d.locator(".chan", { hasText: "mods" }).waitFor();
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "connect-discord", d, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.15",
    name: "forward-card",
    async run(k) {
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina], channels: ["mixing", "schedule"] });
      await lina.send(g.channel("mixing"), "Final mix is up: the dialogue sits 2 dB lower and the rain bed comes in under the second scene.");
      await lina.send(g.channel("mixing"), "Notes by Thursday, please.");
      {
        // Tomás forwards it once; each theme then shows the same card.
        const t = await k.open(tomas, { theme: k.THEMES[0], viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await t.openChannel("mixing", "Northwind");
        await t.waitForMessage("Final mix is up");
        await t.messageAction("Final mix is up", "Forward…");
        await t.dialog().locator(".dest", { hasText: "#schedule" }).first().click();
        await t.dialog().waitFor({ state: "detached" }).catch(() => {});
        await t.send("Worth hearing before the review on Friday.");
        await t.page.locator(".fwd").last().waitFor();
        await t.close();
      }
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await m.openChannel("schedule", "Northwind");
        await m.waitForMessage("review on Friday");
        const card = m.page.locator(".fwd").last();
        await card.waitFor();
        await m.page.waitForTimeout(600);
        const first = await m.page.locator(".msg", { has: card }).first().boundingBox();
        const last = await m.page.locator(".msg", { hasText: "review on Friday" }).last().boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        const top = Math.min(first.y, last.y) - 12;
        const bottom = Math.max(first.y + first.height, last.y + last.height) + 12;
        await k.capture(m, "forward-card", { x: feed.x, y: top, width: Math.min(feed.width, 760), height: bottom - top }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.15",
    name: "agent-approve",
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      const { world } = k;
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 } });
        const dlg = await m.openSettings("Agents");
        await dlg.getByRole("button", { name: "Add an agent", exact: true }).click();
        const boxes = m.page.locator(".cmd code");
        await k.waitFor(async () => (await boxes.count()) === 2, { timeout: 30000, message: "the command and the pairing code" });
        const code = (await boxes.nth(1).textContent()).trim();
        // A real `concord agent pair` on the other end, as in agents-pair-revoke.
        const home = path.join(world.dir, `agent-${theme}`);
        const runDir = fs.mkdtempSync(path.join(world.dir, "agent-run-"));
        const child = spawn(world.cliBin, ["agent", "pair", "--name", "Scout", "--", "/bin/echo", "pong"], {
          env: {
            ...process.env,
            CONCORD_HOME: home,
            XDG_CONFIG_HOME: path.join(runDir, "xdg-config"),
            XDG_RUNTIME_DIR: runDir,
            CONCORD_PASSPHRASE: "",
            CONCORD_BOOTSTRAP: world.bootstrap,
            CONCORD_DISABLE_MDNS: "1",
          },
          cwd: world.dir,
          stdio: ["pipe", "ignore", "ignore"],
          detached: true,
        });
        world.cleanups.push(() => {
          try {
            process.kill(-child.pid, "SIGTERM");
          } catch {}
        });
        child.stdin.write(code + "\n");
        child.stdin.end();
        const approve = m.page.getByRole("button", { name: "Approve", exact: true });
        await m.page.locator("code.fpr").waitFor({ timeout: 90000 });
        await k.waitFor(async () => approve.isEnabled(), { timeout: 60000, message: "Approve to be offered" });
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "agent-approve", m.dialog(), { settle: 900 });
        await m.page.getByRole("button", { name: "Not mine", exact: true }).click();
        try {
          process.kill(-child.pid, "SIGTERM");
        } catch {}
        await m.close();
      }
    },
  },

  // ---- 0.69.16 --------------------------------------------------------------
  {
    version: "0.69.16",
    name: "channel-panels",
    phone: true,
    async run(k) {
      const [maya, tomas, lina, ledger] = await k.cast(["maya", "tomas", "lina", "ledger"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina, ledger], channels: ["production"] });
      const ch = g.channel("production");
      await tomas.send(ch, "Where are we with the trailer? The festival wants a cut by the 20th.");
      await lina.send(ch, "Picture is locked. Ledger keeps the list up to date, it is all on the panel.");
      // The owner makes the panel and lists the calendar bot as its writer;
      // the bot fills it, as the Workshop tracker does.
      const pid = await maya.rpc("PanelCreate", ch, "Trailer");
      await maya.rpc("PanelConfigure", ch, pid, JSON.stringify({ title: "Trailer", writers: [{ fingerprint: ledger.fingerprint, slots: 64, name: "Ledger" }] }));
      await maya.rpc("PinMessage", ch, pid, "");
      await k.waitFor(async () => (await ledger.rpc("Panel", ch, pid)).canWrite, { timeout: 60000, message: "Ledger listed as a writer" });
      const day = (n) => (n ? new Date(Date.now() + n * 86400000).toISOString().slice(0, 10) : "");
      const items = [
        ["Picture lock", "shipped", "Cut 3", -4, lina],
        ["Colour grade, scenes 1 to 6", "building", "Cut 3", 2, tomas],
        ["Dialogue mix", "review", "Cut 3", 1, maya],
        ["Rain bed under scene two", "building", "Cut 3", 3, maya],
        ["Title cards", "asked", "Cut 3", 5, lina],
        ["Subtitles, French and German", "asked", "Festival", 9, tomas],
        ["Festival upload", "asked", "Festival", 12, maya],
      ];
      for (const [i, [t, st, rel, eta, who]] of items.entries()) {
        await ledger.rpc("PanelAddItem", ch, pid, JSON.stringify({ t, st, rel, eta: day(eta), o: who.fingerprint, ord: i * 10 }));
      }
      await k.waitFor(async () => (await maya.rpc("Panel", ch, pid)).items.length === items.length, { timeout: 60000, message: "the items to land" });
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          const m = await k.open(maya, { theme, viewport: phone ? "phone" : { width: 1280, height: 860 }, quiet: [g.id] });
          if (phone) await m.phoneHome();
          await m.openChannel("production", "Northwind");
          const card = m.page.getByRole("region", { name: /Panel Trailer/ });
          await card.waitFor({ timeout: 30000 });
          const head = card.locator(".h-main");
          if (phone) {
            await head.click();
            await m.page.waitForTimeout(800);
            await k.capture(m, "channel-panels", { x: 0, y: 0, width: 390, height: 844 }, { phone, settle: 900 });
          } else {
            if ((await head.getAttribute("aria-expanded")) === "false") await head.click();
            await card.getByText("Dialogue mix").first().waitFor();
            const c = await card.boundingBox();
            const feed = await m.page.locator(".feed").first().boundingBox();
            const top = Math.max(0, c.y - 64);
            await k.capture(m, "channel-panels", { x: feed.x, y: top, width: feed.width, height: c.y + c.height + 16 - top }, { settle: 900 });
          }
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.16",
    name: "albums",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas], channels: ["location"] });
      await maya.send(g.channel("location"), "How did the lake look this morning?");
      {
        const t = await k.open(tomas, { theme: k.THEMES[0], viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        const dir = fs.mkdtempSync(path.join(k.world.dir, "album-"));
        const base = await k.paintPhoto(t, path.join(dir, "base.jpg"), { w: 2400, h: 1600 });
        // Three takes of the same shore at different light.
        const shots = [
          ["Lake, first light.jpg", ["-modulate", "85,90,92"]],
          ["Lake, sunrise.jpg", ["-modulate", "100,110,100"]],
          ["Lake, from the jetty.jpg", ["-flop", "-modulate", "105,100,108"]],
        ].map(([name, ops]) => {
          const f = path.join(dir, name);
          execFileSync("magick", [base, ...ops, "-quality", "88", f]);
          return f;
        });
        await t.openChannel("location", "Northwind");
        await t.attach(...shots);
        const chips = t.page.locator(".attach-tray .att-chip:not(.loading)");
        await k.waitFor(async () => (await chips.count()) === 3, { timeout: 30000, message: "the three photos staged" });
        await t.composer().fill("Three from the shore at six. The second one is the opening shot, I think.");
        await t.composer().press("Enter");
        await t.waitForMessage("opening shot");
        await t.close();
      }
      // Maya's answer keeps the album off the feed's bottom edge, and clears
      // the New line, since she has read up to it.
      await maya.send(g.channel("location"), "Agreed, the second one.");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("location", "Northwind");
        await m.waitForMessage("opening shot");
        const row = m.page.locator(".msg", { hasText: "opening shot" }).last();
        await k.waitFor(async () => (await row.locator(".att-grid img").count()) === 3, { timeout: 60000, message: "three pictures in one row" });
        await k.waitFor(
          async () => row.locator(".att-grid img").evaluateAll((imgs) => imgs.every((i) => i.complete && i.naturalWidth > 0)),
          { timeout: 60000, message: "the pictures to load" },
        );
        const ask = await m.page.locator(".msg", { hasText: "lake look" }).last().boundingBox();
        const r = await row.boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        const top = Math.min(ask.y, r.y) - 12;
        await k.capture(m, "albums", { x: feed.x, y: top, width: Math.min(feed.width, 760), height: r.y + r.height + 12 - top }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.16",
    name: "agent-modes",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const { world } = k;
      const g = await world.guild({ name: "Northwind", members: [maya, tomas], channels: ["mixing", "schedule"] });
      // Pair and approve a real `concord agent pair` once, add it to the
      // guild, then show its channels in each theme.
      const m0 = await k.open(maya, { theme: k.THEMES[0], viewport: { width: 1280, height: 900 }, quiet: [g.id] });
      const dlg = await m0.openSettings("Agents");
      await dlg.getByRole("button", { name: "Add an agent", exact: true }).click();
      const boxes = m0.page.locator(".cmd code");
      await k.waitFor(async () => (await boxes.count()) === 2, { timeout: 30000, message: "the command and the pairing code" });
      const code = (await boxes.nth(1).textContent()).trim();
      const home = path.join(world.dir, "agent-modes");
      const runDir = fs.mkdtempSync(path.join(world.dir, "agent-run-"));
      const child = spawn(world.cliBin, ["agent", "pair", "--name", "Scout", "--", "/bin/echo", "pong"], {
        env: {
          ...process.env,
          CONCORD_HOME: home,
          XDG_CONFIG_HOME: path.join(runDir, "xdg-config"),
          XDG_RUNTIME_DIR: runDir,
          CONCORD_PASSPHRASE: "",
          CONCORD_BOOTSTRAP: world.bootstrap,
          CONCORD_DISABLE_MDNS: "1",
        },
        cwd: world.dir,
        stdio: ["pipe", "ignore", "ignore"],
        detached: true,
      });
      world.cleanups.push(() => {
        try {
          process.kill(-child.pid, "SIGTERM");
        } catch {}
      });
      child.stdin.write(code + "\n");
      child.stdin.end();
      const approve = m0.page.getByRole("button", { name: "Approve", exact: true });
      await m0.page.locator("code.fpr").waitFor({ timeout: 90000 });
      await k.waitFor(async () => approve.isEnabled(), { timeout: 60000, message: "Approve to be offered" });
      await approve.click();
      await m0.page.getByText("3. Where it answers").waitFor({ timeout: 60000 });
      await m0.page.getByRole("button", { name: "Add to Northwind" }).first().click();
      await k.waitFor(async () => (await m0.page.locator(".where .chan", { hasText: "mixing" }).count()) > 0, { timeout: 120000, message: "the agent to join Northwind" });
      await m0.page.getByRole("button", { name: "Done", exact: true }).click();
      const agents = await maya.rpc("Agents");
      await maya.rpc("SetAgentChannel", agents[0].fingerprint, g.channel("schedule"), "owner").catch(() => {});
      await m0.close();
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        const d = await m.openSettings("Agents");
        const row = m.page.locator("li.agent").filter({ hasText: "Scout" });
        await row.waitFor({ timeout: 30000 });
        const toggle = row.locator("button[aria-expanded]").first();
        if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
        await m.page.locator(".where .chan", { hasText: "schedule" }).waitFor();
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "agent-modes", d, { settle: 900 });
        await m.close();
      }
    },
  },

  // ---- 0.69.17 --------------------------------------------------------------
  {
    version: "0.69.17",
    name: "inbox-away",
    async run(k) {
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina], channels: ["mixing", "schedule", "location"] });
      // Maya read the whole guild nine hours ago; since then the others wrote.
      const then = Date.now() - 9 * 3600_000;
      const all = ["general", "mixing", "schedule", "location"].map((n) => g.channel(n));
      for (const c of all) await maya.rpc("MarkRead", c, then);
      await tomas.send(g.channel("general"), "Morning. Coffee is on in the edit suite.");
      await tomas.send(g.channel("mixing"), "@Maya Okafor the rain bed under scene two is in, can you listen before lunch?");
      await lina.send(g.channel("mixing"), "Dialogue stem is up as well.");
      await lina.send(g.channel("schedule"), "@Maya Okafor can we move the review to Thursday at ten?");
      await tomas.send(g.channel("location"), "Permit for the jetty came through.");
      await lina.send(g.channel("location"), "Great, I will tell the crew.");
      await k.waitFor(async () => ((await maya.rpc("Inbox", [], 0, 50, false))?.entries || []).length >= 2, { timeout: 60000, message: "the mentions to reach Maya" });
      const iso = new Date(then).toISOString();
      for (const theme of k.THEMES) {
        // Each page starts as one closed nine hours ago would have left it.
        for (const c of all) await maya.rpc("MarkRead", c, then);
        await maya.rpc("WritePageValues", { "concord.lastRead": JSON.stringify(Object.fromEntries(all.map((c) => [c, iso]))) }, []);
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.page.getByRole("button", { name: /^Inbox/ }).first().click();
        const dlg = m.dialog();
        await dlg.locator("section.group.away").waitFor({ timeout: 30000 });
        await dlg.locator(".item").filter({ hasText: "review to Thursday" }).waitFor({ timeout: 30000 });
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "inbox-away", dlg, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.17",
    name: "dashboard",
    phone: true,
    async run(k) {
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina], channels: ["status"] });
      const ch = g.channel("status");
      await tomas.send(ch, "Where do we see what is left before the festival?");
      await maya.send(ch, "Here. One panel for each thing we track.");
      const day = (n) => (n ? new Date(Date.now() + n * 86400000).toISOString().slice(0, 10) : "");
      const panels = {
        Trailer: [
          ["Picture lock", "shipped", "Cut 3", -4, lina],
          ["Colour grade, scenes 1 to 6", "building", "Cut 3", 2, tomas],
          ["Dialogue mix", "review", "Cut 3", 1, maya],
          ["Title cards", "asked", "Cut 3", 5, lina],
        ],
        Festival: [
          ["Subtitles, French and German", "building", "Festival", 6, tomas],
          ["Press kit", "asked", "Festival", 9, lina],
          ["Festival upload", "asked", "Festival", 12, maya],
        ],
        Locations: [
          ["Jetty permit", "shipped", "", -1, tomas],
          ["Boathouse at dawn", "review", "", 3, lina],
          ["Ferry crossing", "asked", "", 8, maya],
        ],
      };
      for (const [title, items] of Object.entries(panels)) {
        const pid = await maya.rpc("PanelCreate", ch, title);
        for (const [i, [t, st, rel, eta, who]] of items.entries()) {
          await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t, st, rel, eta: day(eta), o: who.fingerprint, ord: i * 10 }));
        }
        await k.waitFor(async () => (await maya.rpc("Panel", ch, pid)).items.length === items.length, { timeout: 60000, message: `${title} to land` });
      }
      await maya.rpc("SetChannelView", g.id, ch, "dashboard");
      await k.waitFor(async () => (await maya.rpc("DashboardPanels", ch)).length === 3, { timeout: 60000, message: "the grid to hold three panels" });
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          const m = await k.open(maya, { theme, viewport: phone ? "phone" : { width: 1440, height: 900 }, quiet: [g.id] });
          if (phone) await m.phoneHome();
          await m.openChannel("status", "Northwind");
          const grid = m.page.getByTestId("dashboard");
          await grid.waitFor({ timeout: 30000 });
          await grid.getByText("Dialogue mix").first().waitFor({ timeout: 30000 }).catch(() => {});
          if (!phone) {
            const x = m.page.getByRole("button", { name: "Close the inspector" });
            if (await x.count()) await x.click();
            await m.page.waitForTimeout(500);
            await k.capture(m, "dashboard", { x: 0, y: 0, width: 1440, height: 900 }, { settle: 900 });
          } else {
            await k.capture(m, "dashboard", { x: 0, y: 0, width: 390, height: 844 }, { phone, settle: 900 });
          }
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.17",
    name: "settings-you",
    phone: true,
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      for (const theme of k.THEMES) {
        for (const phone of [false, true]) {
          const m = await k.open(maya, { theme, viewport: phone ? "phone" : { width: 1280, height: 860 } });
          const dlg = await m.openSettings();
          await dlg.locator("[data-settings-door]").first().waitFor();
          await m.page.evaluate(() => document.activeElement?.blur());
          await k.capture(m, "settings-you", phone ? { x: 0, y: 0, width: 390, height: 844 } : dlg, { phone, settle: 900 });
          await m.close();
        }
      }
    },
  },
  {
    version: "0.69.17",
    name: "mirror-authors",
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      const [bridge] = await k.world.peers(1, { names: ["Night Owls Bridge"] });
      const g = await k.world.guild({ name: "Night Owls", members: [maya, bridge], channels: [] });
      const general = g.channel("general");
      const SPACE = "1301234567890123456";
      await maya.rpc(
        "SetBridgePolicy",
        g.id,
        JSON.stringify({
          bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Night Owls", state: "on", auto: "ask",
          rooms: [{ channel: general, remote: "1401234567890000001", mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
        }),
      );
      await k.waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, { timeout: 60000, message: "the bridge to hold the policy" });
      // Each Discord author's picture as the bridge redraws it: a 64 px JPEG.
      const m0 = await k.open(maya, { theme: k.THEMES[0], viewport: { width: 1280, height: 860 }, quiet: [g.id] });
      const jpeg = (key) =>
        m0.page.evaluate(async (src) => {
          const img = new Image();
          img.src = src;
          await img.decode();
          const c = document.createElement("canvas");
          c.width = c.height = 64;
          const x = c.getContext("2d");
          x.fillStyle = "#fff";
          x.fillRect(0, 0, 64, 64);
          x.drawImage(img, 0, 0, 64, 64);
          return c.toDataURL("image/jpeg", 0.82);
        }, avatarURI(key, 64));
      const people = [
        ["a1".repeat(16), "Inés", await jpeg("lina")],
        ["b2".repeat(16), "Kofi", await jpeg("tomas")],
        ["c3".repeat(16), "Sam", await jpeg("jonas")],
      ];
      await m0.close();
      for (const [pid, name, avatar] of people) {
        await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid, name, avatar }));
      }
      const said = [
        [0, "Did everyone get through the first seven chapters?"],
        [1, "Just about. The bit on the ice had me reading past midnight."],
        [2, "Halfway. No spoilers past the sledge please"],
        [0, "Fair. Thursday at Ferro's, back room, half seven."],
        [1, "I'll bring the map from the inside cover, printed big."],
      ];
      const t0 = Date.now() - 20 * 60 * 1000;
      let mid = 1501234567890123000n;
      for (const [n, [i, text]] of said.entries()) {
        mid += 1n;
        const [pid, name] = people[i];
        await bridge.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: String(mid), pid, name, t: t0 + n * 90000 }), `discord-${mid}`);
      }
      await k.waitFor(async () => (await maya.messages(general)).filter((m) => m.mirror?.name).length === said.length, { timeout: 60000, message: "the mirrored rows" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls", { readOnly: true });
        await m.waitForMessage(said[4][1]);
        const imgs = m.page.locator(".msg[data-msg-id] .av-btn img");
        await k.waitFor(async () => (await imgs.count()) >= 3, { timeout: 30000, message: "the authors' pictures" });
        await k.waitFor(async () => imgs.evaluateAll((l) => l.every((i) => i.complete && i.naturalWidth > 0)), { timeout: 30000, message: "the pictures to load" });
        const first = await m.page.locator(".msg", { hasText: "first seven chapters" }).last().boundingBox();
        const last = await m.page.locator(".msg", { hasText: "inside cover" }).last().boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        // The rows only: with no Discord behind the kit, the header's chip says offline.
        const top = first.y - 14;
        await k.capture(m, "mirror-authors", { x: feed.x, y: top, width: feed.width, height: last.y + last.height + 16 - top }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.17",
    name: "call-controls",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas] });
      await k.world.dm(tomas, maya);
      const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
      await t.openDM("Maya");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: "phone", watchMedia: true, init: quietMic, quiet: [g.id] });
        await t.page.getByRole("button", { name: "Start a call" }).click();
        const ring = m.page.locator(".ring-full");
        await ring.waitFor({ timeout: 45000 });
        await ring.getByRole("button", { name: "Answer" }).click();
        await m.page.getByRole("button", { name: /End call|Hang up|Leave/ }).first().waitFor({ timeout: 45000 });
        await m.page.waitForTimeout(4000);
        // The kit runs with no rendezvous; its notice is not this release's subject.
        const note = m.page.getByText("No rendezvous is set").locator("xpath=ancestor::*[.//button][1]");
        if (await note.count()) await note.getByRole("button").last().click();
        await m.page.getByText("No rendezvous is set").waitFor({ state: "detached", timeout: 10000 }).catch(() => {});
        await k.capture(m, "call-controls", { x: 0, y: 0, width: 390, height: 844 }, { settle: 600 });
        await t.page.getByRole("button", { name: /End call|Hang up|Leave/ }).first().click().catch(() => {});
        await m.page.waitForTimeout(1500);
        await m.close();
        await k.sleep(1500);
      }
    },
  },
  // ---- 0.69.18 --------------------------------------------------------------
  {
    version: "0.69.18",
    name: "archive",
    phone: true,
    async run(k) {
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina], channels: ["mixing"] });
      const old = await k.world.guild({ name: "Summer Shoot 2025", members: [maya, tomas] });
      const club = await k.world.guild({ name: "Night Owls", members: [maya, lina] });
      await k.world.dm(maya, tomas);
      const dmLina = await k.world.dm(maya, lina);
      await tomas.send(g.channel("general"), "Rough cut is on the drive. Reel two still needs room tone.");
      await tomas.send(old.allChannels[0].id, "Last call for receipts from the shoot.");
      await lina.send(dmLina.channelId, "Thanks for the notes on act one.");
      await maya.rpc("SetGuildArchived", old.id, true);
      await maya.rpc("SetChatArchived", dmLina.channelId, true);
      for (const theme of k.THEMES) {
        // Desktop: the rail, with the Archived spot opened at its foot.
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, prefs: { navModel: "rail" }, quiet: [g.id, old.id, club.id] });
        await m.openChannel("general", "Northwind");
        await m.waitForMessage("room tone");
        const rail = m.page.locator('nav.rail[aria-label="Guilds"]');
        for (let i = 0; i < 5 && !(await rail.locator(".arch-body").count()); i++) {
          await rail.getByRole("button", { name: "Archived guilds" }).click();
          await k.sleep(400);
        }
        await rail.locator(".arch-body").waitFor();
        // The rail and the guild's channels: the Archived spot sits under the guilds.
        await k.capture(m, "archive", { x: 0, y: 0, width: 328, height: 440 }, { settle: 900 });
        await m.close();
        // Phone: the Messages list, Archived as its last row.
        const p = await k.open(maya, { theme, viewport: "phone", prefs: { navModel: "sidebar" }, quiet: [g.id, old.id, club.id] });
        await p.openChannel("general", "Northwind");
        await p.back();
        await p.page.locator(".tabbar").getByRole("button", { name: /Messages/ }).click();
        await p.page.locator(".dm-name", { hasText: /^Archived$/ }).first().waitFor({ timeout: 30000 });
        await k.capture(p, "archive", { x: 0, y: 0, width: 390, height: 844 }, { phone: true, settle: 900 });
        await p.close();
      }
    },
  },
  {
    version: "0.69.18",
    name: "discord-self",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const dir = path.join(k.world.dir, "night-owls-export-self");
      fs.mkdirSync(dir, { recursive: true });
      execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: ROOT, stdio: "ignore" });
      for (const [file, look] of [["u1", "priya"], ["u2", "lina"]]) {
        fs.writeFileSync(path.join(dir, "assets", "avatars", `${file}.png`), Buffer.from(avatarURI(look, 128).split(",")[1], "base64"));
      }
      const job = await maya.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
      await k.waitFor(async () => {
        const st = await maya.rpc("ChronicleImportStatus", job);
        if (st && !st.running && st.error) throw Object.assign(new Error(st.error), { fatal: true });
        return st && !st.running && st.finished;
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        await m.page.locator(".arc-sender", { hasText: "Ada" }).first().waitFor({ timeout: 30000 });
        await m.page.locator(".arc-sender", { hasText: "Ada" }).first().click();
        const card = m.page.locator(".arc-card", { has: m.page.locator(".pname", { hasText: "Ada" }) }).first();
        await card.getByTestId("arc-self").waitFor();
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "discord-self", card, { pad: 1, settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.18",
    name: "appearance-grid",
    async run(k) {
      const [maya] = await k.cast(["maya"]);
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 } });
        const dlg = await m.openSettings("Appearance");
        await k.capture(m, "appearance-grid", dlg, { settle: 1200 });
        await m.close();
      }
    },
  },
  // ---- 0.69.19 --------------------------------------------------------------
  {
    version: "0.69.19",
    name: "linked-persona",
    async run(k) {
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const dir = path.join(k.world.dir, "night-owls-export-linked");
      fs.mkdirSync(dir, { recursive: true });
      execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: ROOT, stdio: "ignore" });
      for (const [file, look] of [["u1", "priya"], ["u2", "lina"]]) {
        fs.writeFileSync(path.join(dir, "assets", "avatars", `${file}.png`), Buffer.from(avatarURI(look, 128).split(",")[1], "base64"));
      }
      const job = await maya.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
      await k.waitFor(async () => {
        const st = await maya.rpc("ChronicleImportStatus", job);
        if (st && !st.running && st.error) throw Object.assign(new Error(st.error), { fatal: true });
        return st && !st.running && st.finished;
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      // The owner's own persona, linked in one tap (here by the same calls).
      const info = await maya.rpc("ChronicleInfo", g.id);
      const ada = (await maya.rpc("ChronicleAuthors", g.id, "", 50)).find((x) => x.name === "Ada");
      const res = await maya.rpc("ChronicleLinkClaim", g.id, info.id, ada.index, "");
      await maya.rpc("ChronicleLinkConfirm", g.id, maya.fingerprint, res.claimId, "self", "", "");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        const row = m.page.locator(".msg.arc", { has: m.page.getByTestId("arc-imported-as") }).first();
        await row.waitFor({ timeout: 30000 });
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "linked-persona", row, { pad: 8, settle: 900 });
        await m.close();
      }
    },
  },
  // ---- 0.69.20 --------------------------------------------------------------
  {
    version: "0.69.20",
    name: "sealed-join",
    async run(k) {
      // Real joins through an invite, every device on this build: each join
      // is sealed. The seal itself has nothing to show, so the picture is the
      // guild those joins made.
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas, lina] });
      await maya.send(g.channel("general"), "Welcome, both of you. Rough cut is on the drive.");
      await tomas.send(g.channel("general"), "Thanks. I'll start on the room tone for reel two.");
      await lina.send(g.channel("general"), "Glad to be in. Notes on act one by Friday.");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await m.openChannel("general", "Northwind");
        await m.waitForMessage("Notes on act one");
        await m.page.evaluate(() => document.activeElement?.blur());
        await m.page.waitForTimeout(600);
        // The two joins and the first words after them.
        const first = await m.page.getByText("has joined the guild").first().boundingBox();
        const last = await m.page.locator(".msg", { hasText: "Notes on act one" }).first().boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        const y = first.y - 12;
        await k.capture(m, "sealed-join", { x: feed.x, y, width: Math.min(feed.width, 760), height: last.y + last.height + 16 - y }, { settle: 900 });
        await m.close();
      }
    },
  },
  // ---- 0.69.21 --------------------------------------------------------------
  {
    version: "0.69.21",
    name: "name-guard",
    async run(k) {
      // Maya imports the book club's history; Priya then goes by the name of
      // one of its authors, Hana, whom nobody has linked. Every member sees
      // the mark after her name, and her card says whom she is not.
      const [maya, priya] = await k.cast(["maya", "priya"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, priya] });
      const dir = path.join(k.world.dir, "export");
      writeExport(dir);
      const job = await maya.rpc("ImportChatExport", g.id, dir, { includeReactions: true, includeEmoji: true, includeImages: true });
      await k.waitFor(async () => {
        const s = await maya.rpc("ChronicleImportStatus", job);
        if (s.error) throw Object.assign(new Error(s.error), { fatal: true });
        return !s.running && s.phase !== "scanning";
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      await k.waitFor(async () => (await priya.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "Priya to have the archive" });
      await priya.rpc("SetProfile", "Hana", "", "", "", avatarURI("priya"), "", "", CAST.priya.bio);
      const general = g.channel("general");
      await priya.send(general, "Hi all, I'm new. Is the Thursday meeting still on?");
      await k.waitFor(async () => {
        const ms = (await maya.rpc("Members", g.id)) || [];
        return ms.find((m) => m.fingerprint === priya.fingerprint)?.guard?.mark;
      }, { timeout: 60000, message: "Maya to draw the mark" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        await m.waitForMessage("Thursday meeting still on");
        const row = m.page.locator(".msg", { hasText: "Thursday meeting still on" }).last();
        await row.locator(".sender").click();
        const card = m.page.locator(".pop-wrap").first();
        await card.getByTestId("guard-line").waitFor();
        await m.page.waitForTimeout(600);
        const rb = await row.boundingBox();
        const cb = await card.boundingBox();
        const x = Math.min(rb.x, cb.x) - 12;
        const y = Math.min(rb.y, cb.y) - 12;
        const right = Math.max(cb.x + cb.width, rb.x + Math.min(rb.width, 560)) + 12;
        const bottom = Math.max(rb.y + rb.height, cb.y + cb.height) + 12;
        await k.capture(m, "name-guard", { x, y, width: right - x, height: bottom - y }, { settle: 600, keepMouse: true });
        await m.close();
      }
    },
  },
  // ---- 0.69.22 --------------------------------------------------------------
  {
    version: "0.69.22",
    name: "mirror-apply",
    async run(k) {
      // Maya imported the book club's history and runs its mirror elsewhere.
      // The mirror proposes which Discord account wrote as two of its
      // authors; Migration shows the proposal waiting for her Apply.
      const [maya] = await k.cast(["maya"]);
      const [bridge] = await k.world.peers(1, { names: ["Night Owls Bridge"] });
      const g = await k.world.guild({ name: "Night Owls", members: [maya, bridge] });
      const dir = path.join(k.world.dir, "export");
      writeExport(dir);
      const job = await maya.rpc("ImportChatExport", g.id, dir, { includeReactions: true, includeEmoji: true, includeImages: true });
      await k.waitFor(async () => {
        const s = await maya.rpc("ChronicleImportStatus", job);
        if (s.error) throw Object.assign(new Error(s.error), { fatal: true });
        return !s.running && s.phase !== "scanning";
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      await k.waitFor(async () => (await bridge.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "the bridge to have the archive" });
      const chron = await maya.rpc("ChronicleInfo", g.id);
      const general = chron.channels.find((c) => c.name === "general" && c.mapped);
      await maya.rpc(
        "SetBridgePolicy",
        g.id,
        JSON.stringify({
          bridge: bridge.fingerprint, net: "discord", space: "1301234567890123456", spaceName: "Night Owls", state: "on", auto: "ask",
          rooms: [{ channel: general.mapped, remote: general.id, mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
        }),
      );
      await k.waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the bridge to hold the policy" });
      const authors = await maya.rpc("ChronicleAuthors", g.id, "", 50);
      const map = ["Inés", "Kofi"].map((name, i) => ({ author: authors.find((a) => a.name === name).index, pid: ["a1", "b2"][i].repeat(16) }));
      await bridge.rpc("E2EPublishPersonaMap", g.id, JSON.stringify({ net: "discord", chronicle: chron.id, seq: 1, complete: true, map }));
      await k.waitFor(async () => (await maya.rpc("MirrorAuthors", g.id))?.pending, { timeout: 60000, message: "the proposal to reach Maya" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls", { readOnly: true });
        await m.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
        await m.dialog().getByText("Migration", { exact: true }).first().click();
        const sec = m.page.getByTestId("mirror-authors");
        await sec.getByTestId("apply-mirror-authors").waitFor();
        await sec.scrollIntoViewIfNeeded();
        const b = await sec.boundingBox();
        await k.capture(m, "mirror-apply", { x: b.x - 16, y: b.y - 12, width: b.width + 32, height: b.height + 24 }, { settle: 600 });
        await m.close();
      }
    },
  },
  // ---- 0.69.23 --------------------------------------------------------------
  {
    version: "0.69.23",
    name: "dashboard-grid",
    async run(k) {
      // Northwind's render-farm channel as a dashboard: Maya's render farm reports its
      // numbers with PanelPush, and the grid draws them as live tiles.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas], channels: ["render-farm"] });
      const ch = g.channels["render-farm"];
      await maya.rpc("SetChannelView", g.id, ch, "dashboard");
      const now = Math.floor(Date.now() / 1000);
      const wave = (n, base, amp, seed) => Array.from({ length: n }, (_, i) => Math.round((base + amp * Math.sin((i + seed) / 5.3) + (amp / 3) * Math.sin((i * seed) / 2.1)) * 10) / 10);
      const W = (id, t, title, src, more = {}) => ({ id, t, title, src, ...more });
      const panel = async (title, widgets) => {
        const pid = await maya.rpc("PanelCreate", ch, title);
        await maya.rpc("PanelConfigure", ch, pid, JSON.stringify({ title, writers: [], widgets }));
        return pid;
      };
      const push = (pid, slot, kind, data) => maya.rpc("PanelPush", ch, pid, slot, kind, JSON.stringify(data));
      const farm = await panel("Render farm", [
        W("frames", "num", "Frames today", [0, 16], { dec: 0 }),
        W("queue", "num", "Jobs waiting", [0, 17], { dec: 0, th: [20, 40] }),
        W("gpu", "gauge", "GPU", [0, 18], { unit: "%", min: 0, max: 100, th: [85, 95] }),
        W("disk", "gauge", "Scratch disk", [0, 19], { unit: "%", min: 0, max: 100, th: [75, 90] }),
      ]);
      const upload = await panel("Delivery", [
        W("rate", "series", "Upload to the lab", [0, 16], { unit: "MB/s", dec: 1, min: 0, span: 6 }),
        W("reels", "table", "Reels", [0, 17], { cols: ["Reel", "State", "Size"], span: 6 }),
      ]);
      await push(farm, 16, "num", { v: 18432, s: "reel 4 since 09:10" });
      await push(farm, 17, "num", { v: 27 });
      await push(farm, 18, "gauge", { v: 78 });
      await push(farm, 19, "gauge", { v: 81 });
      await push(upload, 16, "series", { t0: now - 59 * 15, dt: 15, v: wave(60, 42, 9, 5) });
      await push(upload, 17, "table", { rows: [["Reel 1", "ok", "212 GB"], ["Reel 2", "ok", "198 GB"], ["Reel 3", "warn", "240 GB"], ["Reel 4", "bad", "rendering"]] });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        await m.openChannel("render-farm", "Northwind");
        const dash = m.page.getByTestId("dashboard");
        await dash.getByTestId("widget-panel").first().waitFor();
        const x = m.page.getByRole("button", { name: "Close the inspector" });
        if (await x.count()) await x.click();
        await k.waitFor(async () => (await dash.getByTestId("widget").count()) === 6, { message: "every widget drawn" });
        const panels = dash.getByTestId("widget-panel");
        const a = await panels.first().boundingBox();
        const b = await panels.last().boundingBox();
        const left = Math.min(a.x, b.x), right = Math.max(a.x + a.width, b.x + b.width);
        await k.capture(m, "dashboard-grid", { x: left - 16, y: a.y - 12, width: right - left + 32, height: b.y + b.height - a.y + 24 }, { settle: 900 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.23",
    name: "people-sheet",
    async run(k) {
      // Maya brought the book club's history over. Tomás and Jonas both ask
      // to be linked to Kofi; People shows the name's sheet with both
      // requests, for her to link one and decline the other.
      const [maya, tomas, jonas] = await k.cast(["maya", "tomas", "jonas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas, jonas] });
      const dir = path.join(k.world.dir, "export");
      writeExport(dir);
      const job = await maya.rpc("ImportChatExport", g.id, dir, { includeReactions: true, includeEmoji: true, includeImages: true });
      await k.waitFor(async () => {
        const s = await maya.rpc("ChronicleImportStatus", job);
        if (s.error) throw Object.assign(new Error(s.error), { fatal: true });
        return !s.running && s.phase !== "scanning";
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      for (const p of [tomas, jonas]) await k.waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: "the archive" });
      const chron = await maya.rpc("ChronicleInfo", g.id);
      const authors = await maya.rpc("ChronicleAuthors", g.id, "", 50);
      const kofi = authors.find((a) => a.name === "Kofi").index;
      await tomas.rpc("ChronicleLinkClaim", g.id, chron.id, kofi, "");
      await jonas.rpc("ChronicleLinkClaim", g.id, chron.id, kofi, "");
      await k.waitFor(async () => ((await maya.rpc("ChronicleLinkQueue", g.id)) || []).length === 2, { timeout: 60000, message: "both requests" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        await m.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
        await m.dialog().locator("button.r-item", { hasText: /^\s*People\s*$/ }).first().click();
        await m.page.getByTestId("people-wait-row").filter({ hasText: "Kofi" }).first().click();
        const sheet = m.page.getByTestId("people-sheet");
        await sheet.waitFor();
        await k.capture(m, "people-sheet", sheet, { pad: 12, settle: 700 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.23",
    name: "clean-row",
    async run(k) {
      // The book club's history in Night Owls: the last old rows, Tomás's
      // link to the name he wrote under, the seam, and the first word said
      // here.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const dir = path.join(k.world.dir, "export");
      writeExport(dir);
      const job = await maya.rpc("ImportChatExport", g.id, dir, { includeReactions: true, includeEmoji: true, includeImages: true });
      await k.waitFor(async () => {
        const s = await maya.rpc("ChronicleImportStatus", job);
        if (s.error) throw Object.assign(new Error(s.error), { fatal: true });
        return !s.running && s.phase !== "scanning";
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      await k.waitFor(async () => (await tomas.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: "the archive" });
      const chron = await maya.rpc("ChronicleInfo", g.id);
      const general = chron.channels.find((c) => c.name === "general" && c.mapped).mapped;
      const authors = await maya.rpc("ChronicleAuthors", g.id, "", 50);
      const kofi = authors.find((a) => a.name === "Kofi").index;
      const claim = await tomas.rpc("ChronicleLinkClaim", g.id, chron.id, kofi, "");
      await k.waitFor(async () => ((await maya.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === claim.claimId), { message: "Tomás's request" });
      await maya.rpc("ChronicleLinkConfirm", g.id, tomas.fingerprint, claim.claimId, "word", "", "");
      await k.waitFor(async () => ((await tomas.rpc("ChronicleLinks", g.id)) || []).length === 1, { timeout: 60000, message: "the link to reach Tomás" });
      await tomas.send(general, "Moved my copy of The Left Hand of Darkness to the shelf by the door. Take it whenever.");
      for (const theme of k.THEMES) {
        const m = await k.open(tomas, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        const seam = m.page.getByTestId("arc-seam");
        await seam.waitFor();
        await m.page.getByText("shelf by the door").waitFor();
        const list = await m.page.locator(".arc-divider").locator("xpath=..").boundingBox();
        const s = await seam.boundingBox();
        const last = await m.page.getByText("shelf by the door").boundingBox();
        await k.capture(m, "clean-row", { x: list.x, y: s.y - 266, width: list.width, height: last.y + last.height - s.y + 282 }, { settle: 700 });
        await m.close();
      }
    },
  },
  // ---- 0.69.38 --------------------------------------------------------------
  {
    version: "0.69.38",
    name: "invite-link",
    async run(k) {
      // A friend taps the guild's invite link with Concord open: it comes up
      // at Join with the guild already named, one press from inside.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya] });
      const code = await maya.rpc("InviteCode", g.id);
      const env = {
        ...process.env,
        CONCORD_HOME: tomas.home,
        XDG_CONFIG_HOME: path.join(tomas.home, "xdg-config"),
        CONCORD_WEB_ADDR: `127.0.0.1:${tomas.port}`,
        CONCORD_NO_OPEN: "1",
        XDG_RUNTIME_DIR: tomas.runtimeDir(),
      };
      for (const theme of k.THEMES) {
        const m = await k.open(tomas, { theme, viewport: { width: 1280, height: 800 } });
        execFileSync(k.world.bin, [`concord://join?c=${code}`], { env, timeout: 15000 });
        await m.page.getByTestId("join-pasted").waitFor({ timeout: 30000 });
        const box = await m.dialog().boundingBox();
        await k.capture(m, "invite-link", { x: box.x - 24, y: box.y - 24, width: box.width + 48, height: box.height + 48 }, { settle: 900 });
        await m.close();
      }
    },
  },
  // ---- 0.69.37 --------------------------------------------------------------
  {
    version: "0.69.37",
    name: "history-loading",
    async run(k) {
      // A newcomer's first look at a guild whose history is still on its way:
      // every channel in its category at once, and the channel saying it is
      // loading rather than that nothing was ever said.
      const [maya] = await k.cast(["maya"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya] });
      const reading = await maya.rpc("CreateCategory", g.id, "Reading");
      const week = await maya.rpc("CreateChannel", g.id, "this-week", "text", reading.id);
      await maya.rpc("CreateChannel", g.id, "quotes", "text", reading.id);
      const film = await maya.rpc("CreateCategory", g.id, "Film night");
      await maya.rpc("CreateChannel", g.id, "media-of-the-day", "text", film.id);
      await maya.send(week.id, "Chapter four for Thursday, the one with the wall.");
      const [tomas] = await k.world.peers(1, { names: [CAST.tomas.name], start: false });
      tomas.env = { CONCORD_E2E_HOLD_SYNC: "1" };
      await tomas.start();
      await tomas.unlock();
      await tomas.rpc("SetProfile", CAST.tomas.name, "", "", "", avatarURI("tomas"), "", "", CAST.tomas.bio);
      const code = await maya.rpc("InviteCode", g.id);
      await k.waitFor(async () => {
        await tomas.rpc("JoinViaInvite", code);
        return true;
      }, { timeout: 90000, interval: 2000 });
      for (const theme of k.THEMES) {
        const m = await k.open(tomas, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await m.openChannel("this-week", "Night Owls");
        await m.page.locator('[data-history-state="loading"]').waitFor();
        await k.capture(m, "history-loading", { x: 0, y: 0, width: 1280, height: 800 }, { settle: 700 });
        await m.close();
      }
    },
  },
  // ---- 0.69.36 --------------------------------------------------------------
  {
    version: "0.69.36",
    name: "formatted-rows",
    async run(k) {
      // A few formatted messages in the book club's channel, drawn as they
      // always were: a quote, a list, code, a link with its site beside it.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const general = g.allChannels[0];
      await maya.send(general.id, "> The book is a bit of a trap, Le Guin said, and she was right.\nWho is bringing **The Dispossessed** on Thursday?");
      await tomas.send(general.id, "Me. Also on the list:\n- *Always Coming Home*\n- `The Lathe of Heaven` (the short one)\n- [the reading guide](https://www.ursulakleguin.com/)");
      await maya.send(general.id, "Perfect. Doors at seven.");
      for (const theme of k.THEMES) {
        const m = await k.open(tomas, { theme, viewport: { width: 1280, height: 800 }, quiet: [g.id] });
        await m.openChannel(general.name, "Night Owls");
        await m.waitForMessage("Doors at seven.");
        const first = await m.messageRow("The book is a bit of a trap").boundingBox();
        const last = await m.messageRow("Doors at seven.").boundingBox();
        const feed = await m.page.locator(".feed").first().boundingBox();
        await k.capture(m, "formatted-rows", { x: feed.x, y: first.y - 10, width: feed.width, height: last.y + last.height - first.y + 20 }, { settle: 700 });
        await m.close();
      }
    },
  },
  // ---- 0.69.26 --------------------------------------------------------------
  {
    version: "0.69.26",
    name: "offgrid-file",
    async run(k) {
      // A field team with no signal: Maya carries Field site's messages on a
      // stick, and her two newest wait to be saved for the trip down.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Field site", members: [maya, tomas], channels: ["general"] });
      const ch = g.channels["general"];
      await maya.rpc("SetLinkEnabled", "file", true);
      await k.waitFor(async () => (await maya.rpc("OffGrid")).links.find((l) => l.name === "file")?.running, { message: "Maya's file link" });
      await maya.send(ch, "Got it. Two jerrycans left at the lower hut.");
      await maya.send(ch, "Radio check at 18:00 if the weather holds.");
      await k.waitFor(async () => (await maya.rpc("OffGrid")).links.find((l) => l.name === "file")?.queued >= 2, { message: "Maya's outbox" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        const dlg = await m.openSettings("Off-grid links");
        await dlg.getByText(/Save \d+ waiting as a file/).waitFor();
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "offgrid-file", dlg, { settle: 900 });
        await m.close();
      }
    },
  },
  // ---- 0.69.27 --------------------------------------------------------------
  {
    version: "0.69.29",
    name: "switch-line",
    async run(k) {
      // Maya is in a call on her laptop; her phone, open on her messages,
      // says so in one line under the top bar, with Switch.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, tomas] });
      const phone = await k.world.linkDevice(maya, { name: "Maya phone" });
      await k.world.settleGuild({ id: g.id, name: g.name }, [maya, phone]);
      const dm = await k.world.dm(tomas, maya);
      await k.waitFor(async () => (await phone.guilds()).some((x) => x.id === dm.id), { timeout: 60000, message: "the phone to have the DM" });
      await tomas.send(dm.channelId, "Got a minute? The mix is back from mastering.");
      const t = await tomas.open({ viewport: "laptop", watchMedia: true, init: speakingMic });
      const m = await maya.open({ viewport: "laptop", watchMedia: true, init: quietMic });
      await t.openDM("Maya");
      await t.page.getByRole("button", { name: "Start a call" }).click();
      const ring = m.page.locator(".ring-card:not(.invite)");
      await ring.waitFor({ timeout: 45000 });
      await ring.getByRole("button", { name: "Answer" }).click();
      await m.waitForMedia("audio");
      for (const theme of k.THEMES) {
        const p = await k.open(phone, { theme, viewport: "phone", watchMedia: true, init: quietMic, quiet: [g.id] });
        const line = p.page.locator(".odl");
        await line.waitFor({ timeout: 30000 });
        await k.waitFor(async () => !/your other device/.test(await line.innerText()), { timeout: 40000, message: "the device's name on the line" });
        // The second theme reopens where the first left off, in the DM.
        const msgs = p.page.locator('nav[aria-label="Sections"]').getByRole("button", { name: /^Messages/ });
        if (await msgs.isVisible().catch(() => false)) {
          await msgs.click();
          await p.page.locator(".dm-item", { hasText: "Tomás" }).first().click();
        }
        await line.waitFor({ timeout: 10000 });
        await k.capture(p, "switch-line", { x: 0, y: 0, width: 390, height: 600 }, { settle: 900 });
        await p.close();
      }
    },
  },
  {
    version: "0.69.30",
    name: "picture-caption",
    async run(k) {
      // Maya attaches a photo of the ridge and presses Enter at once, while
      // it is still being read in: the picture and her words arrive together.
      const [maya, priya] = await k.cast(["maya", "priya"]);
      const g = await k.world.guild({ name: "Northwind", members: [maya, priya], channels: ["location-scout"] });
      await priya.send(g.channels["location-scout"], "Any shots from the ridge? We need options for the poster.");
      const words = "The ridge at six, before the fog lifted. I think this is the poster.";
      let sent = false;
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 820 }, quiet: [g.id] });
        await m.openChannel("location-scout", "Northwind");
        if (!sent) {
          const file = await k.paintPhoto(m, path.join(k.world.dir, "Ridge.jpg"));
          await m.attach(file);
          const c = m.composer();
          await c.click();
          await c.fill(words);
          await c.press("Enter");
          sent = true;
        }
        // The picture sits beside the words' body, in the same row.
        const pic = m.messageRow(words).locator("img").last();
        await pic.waitFor({ state: "visible", timeout: 45000 });
        await m.page.waitForTimeout(900);
        const pb = await pic.boundingBox();
        const ask = await m.message("Any shots from the ridge?").boundingBox();
        const top = ask.y - 36;
        const left = ask.x - 60;
        await k.capture(m, "picture-caption", { x: left, y: top, width: pb.x + pb.width - left + 40, height: pb.y + pb.height - top + 16 }, { settle: 300 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.33",
    name: "people-no-bots",
    async run(k) {
      // Maya owns Benzene, brought over with its old messages and a bot
      // among them. People lists the people and says the bot is left out.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Benzene", members: [maya, tomas] });
      await peopleImport(k, maya, g);
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Benzene");
        await openPeopleRail(m);
        const bots = m.page.getByTestId("people-bots");
        await bots.waitFor({ timeout: 30000 });
        const list = m.page.getByTestId("people-list");
        await list.waitFor();
        const a = await bots.boundingBox();
        const l = await list.boundingBox();
        await k.capture(m, "people-no-bots", { x: l.x - 16, y: a.y - 12, width: l.width + 32, height: Math.min(l.y + l.height, a.y + 420) - a.y + 12 }, { settle: 400 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.35",
    name: "export-found",
    async run(k) {
      // Maya's Benzene was imported by a build that kept no author map, so
      // nobody could be invited. The core finds the export in the folder she
      // imported from, by itself: invites open, and the register waits for
      // her to update it.
      const [maya] = await k.cast(["maya"]);
      const g = await k.world.guild({ name: "Benzene", members: [maya] });
      await peopleImport(k, maya, g);
      const dir = path.join(k.world.dir, "people-export");
      // What an import before 0.69.14 left behind: no author map, no table.
      await maya.stop();
      const db = findFile(maya.home, "concord.db");
      execFileSync("sqlite3", [db, "DELETE FROM link_author_maps; DELETE FROM link_tables;"]);
      await maya.start();
      await maya.unlock();
      await maya.rpc("WritePageValues", { "concord.importRecent": JSON.stringify([{ path: dir, file: false, at: Date.now() }]) }, []);
      await k.waitFor(async () => (await maya.rpc("ChronicleLocatedExport", g.id))?.auto, { timeout: 120000, message: "the export found" });
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Benzene");
        await openPeopleRail(m);
        const found = m.page.getByTestId("export-found");
        await found.waitFor({ timeout: 30000 });
        const box = m.page.getByTestId("locate-export");
        await box.scrollIntoViewIfNeeded();
        await k.capture(m, "export-found", box, { pad: 16, settle: 400 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.33",
    name: "give-to",
    async run(k) {
      // Maya gives an old name, deuterium, to one member from its sheet in
      // People: the members, or someone not here, who gets a link.
      const [maya, tomas, lina] = await k.cast(["maya", "tomas", "lina"]);
      const g = await k.world.guild({ name: "Benzene", members: [maya, tomas, lina] });
      await peopleImport(k, maya, g);
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 900 }, quiet: [g.id] });
        await m.openChannel("general", "Benzene");
        await openPeopleRail(m);
        await m.page.getByTestId("people-row").filter({ has: m.page.locator(".nm", { hasText: /^deuterium$/ }) }).click();
        const sheet = m.page.getByTestId("people-sheet");
        await sheet.getByTestId("people-give-open").click();
        const pick = sheet.getByTestId("people-give-pick");
        await pick.waitFor();
        await k.capture(m, "give-to", pick, { pad: 16, settle: 400 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.33",
    name: "invite-why",
    async run(k) {
      // Maya owns Night Owls, brought over with its old messages. Grace's
      // card draws Invite off, with the core's reason under it, rather than
      // a button that fails and points elsewhere.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const dir = path.join(k.world.dir, "night-owls-export");
      fs.mkdirSync(dir, { recursive: true });
      execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: ROOT, stdio: "ignore" });
      for (const [file, look] of [["u1", "priya"], ["u2", "lina"]]) {
        fs.writeFileSync(path.join(dir, "assets", "avatars", `${file}.png`), Buffer.from(avatarURI(look, 128).split(",")[1], "base64"));
      }
      // An export that did not record Grace's account, as older exporters
      // sometimes did not: her messages carry a name and no id.
      for (const f of fs.readdirSync(dir).filter((x) => x.endsWith(".json") && x !== "guild.json")) {
        const doc = JSON.parse(fs.readFileSync(path.join(dir, f), "utf8"));
        for (const msg of doc.messages || []) if (msg.author?.id === "u2") msg.author.id = "";
        fs.writeFileSync(path.join(dir, f), JSON.stringify(doc));
      }
      const job = await maya.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
      await k.waitFor(async () => {
        const st = await maya.rpc("ChronicleImportStatus", job);
        if (st && !st.running && st.error) throw Object.assign(new Error(st.error), { fatal: true });
        return st && !st.running && st.finished;
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      // So the core refuses Grace an invite: noid.
      const grace = (await maya.rpc("ChronicleAuthors", g.id, "", 50)).find((a) => a.name === "Grace");
      const why = await maya.rpc("InvitesWhyNot", g.id, grace.index);
      if (!why) throw new Error("Grace is invitable; the scene draws a refusal");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        const sender = m.page.locator(".arc-sender", { hasText: "Grace" }).first();
        await sender.waitFor({ timeout: 30000 });
        await sender.click();
        const card = m.page.locator(".arc-card", { has: m.page.locator(".pname", { hasText: "Grace" }) }).first();
        await card.waitFor();
        await card.getByTestId("arc-invite-why").waitFor();
        await m.page.waitForTimeout(700);
        const cb = await card.boundingBox();
        await k.capture(m, "invite-why", { x: cb.x - 20, y: cb.y, width: cb.width + 40, height: cb.height + 14 }, { settle: 300 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.32",
    name: "claim-invite",
    async run(k) {
      // Maya owns Night Owls, brought over with its old messages, and has
      // linked herself to her own old name, Ada. Grace's card now offers her
      // Invite, Grace's personal invite, and no second This is me.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Night Owls", members: [maya, tomas] });
      const dir = path.join(k.world.dir, "night-owls-export");
      fs.mkdirSync(dir, { recursive: true });
      execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: ROOT, stdio: "ignore" });
      for (const [file, look] of [["u1", "priya"], ["u2", "lina"]]) {
        fs.writeFileSync(path.join(dir, "assets", "avatars", `${file}.png`), Buffer.from(avatarURI(look, 128).split(",")[1], "base64"));
      }
      const job = await maya.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
      await k.waitFor(async () => {
        const st = await maya.rpc("ChronicleImportStatus", job);
        if (st && !st.running && st.error) throw Object.assign(new Error(st.error), { fatal: true });
        return st && !st.running && st.finished;
      }, { timeout: 120000, message: "the import to finish", fatal: (e) => e.fatal });
      await maya.rpc("ChronicleLocateExport", g.id, dir);
      const chron = await maya.rpc("ChronicleInfo", g.id);
      const ada = (await maya.rpc("ChronicleAuthors", g.id, "", 50)).find((a) => a.name === "Ada");
      const r = await maya.rpc("ChronicleLinkClaim", g.id, chron.id, ada.index, "");
      await maya.rpc("ChronicleLinkConfirm", g.id, maya.fingerprint, r.claimId, "self", "", "");
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: { width: 1280, height: 860 }, quiet: [g.id] });
        await m.openChannel("general", "Night Owls");
        const sender = m.page.locator(".arc-sender", { hasText: "Grace" }).first();
        await sender.waitFor({ timeout: 30000 });
        await sender.click();
        const card = m.page.locator(".arc-card", { has: m.page.locator(".pname", { hasText: "Grace" }) }).first();
        await card.waitFor();
        await card.getByTestId("arc-invite").waitFor();
        // The card alone; the message above it is the fixture's test sticker.
        await m.page.waitForTimeout(700);
        const cb = await card.boundingBox();
        await k.capture(m, "claim-invite", { x: cb.x - 20, y: cb.y, width: cb.width + 40, height: cb.height + 14 }, { settle: 300 });
        await m.close();
      }
    },
  },
  {
    version: "0.69.27",
    name: "phone-large-file",
    async run(k) {
      // Maya, on her phone, sends the morning's photos to Field site: a file
      // of 312 MB, far past the old 25 MB line.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Field site", members: [maya, tomas] });
      const mk = (name, mib) => {
        const f = path.join(k.world.dir, name);
        const fd = fs.openSync(f, "w");
        const piece = Buffer.alloc(4 * 1024 * 1024, 7);
        for (let i = 0; i < mib / 4; i++) fs.writeSync(fd, piece);
        fs.closeSync(fd);
        return f;
      };
      const first = mk("ridge-photos.zip", 312);
      await tomas.send(g.channels["general"], "Can you send the photos from this morning? The light on the ridge was unreal.");
      await maya.waitForMessage(g.channels["general"], (m) => m.content.includes("light on the ridge"));
      const s = await maya.open({ viewport: "phone", quiet: [g.id] });
      await s.openChannel("general", "Field site");
      await s.attach(first);
      await k.waitFor(async () => {
        if ((await s.page.locator(".lf").count()) > 0) return true;
        const send = s.page.locator('button.sendbtn[aria-label="Send"]:not([disabled])').last();
        if (await send.count()) await send.click().catch(() => {});
        return false;
      }, { timeout: 180000, interval: 2000, message: "the photos to be posted" });
      await s.close();
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: "phone", quiet: [g.id] });
        await m.openChannel("general", "Field site");
        await m.page.locator(".lf").first().waitFor();
        await m.page.evaluate(() => document.activeElement?.blur());
        await k.capture(m, "phone-large-file", { x: 0, y: 0, width: 390, height: 844 }, { settle: 1200 });
        await m.close();
      }
    },
  },
  // ---- 0.69.28 --------------------------------------------------------------
  {
    version: "0.69.28",
    name: "phone-camera",
    async run(k) {
      // Maya opens the attach row on her phone, where Camera now opens the
      // camera.
      const [maya, tomas] = await k.cast(["maya", "tomas"]);
      const g = await k.world.guild({ name: "Field site", members: [maya, tomas] });
      await tomas.send(g.channels["general"], "Is the gate at the lower hut still open? Send a picture if you pass it.");
      await maya.waitForMessage(g.channels["general"], (m) => m.content.includes("lower hut"));
      for (const theme of k.THEMES) {
        const m = await k.open(maya, { theme, viewport: "phone", quiet: [g.id] });
        await m.openChannel("general", "Field site");
        await m.page.getByRole("button", { name: "Add photos and more" }).click();
        await m.page.getByText("Camera", { exact: true }).first().waitFor();
        await k.capture(m, "phone-camera", { x: 0, y: 0, width: 390, height: 844 }, { settle: 900 });
        await m.close();
      }
    },
  },
];

// ---- the Discord export for discord-import ---------------------------------

// A small book club's server in DiscordChatExporter's layout: two channels,
// replies, a pin, an edit, a bot's embed, reactions and portraits.
export function writeExport(dir) {
  fs.mkdirSync(path.join(dir, "assets"), { recursive: true });
  const guild = { id: "900", name: "Night Owls", iconUrl: "" };
  const face = (who, look) => {
    fs.writeFileSync(path.join(dir, "assets", `${who}.webp`), Buffer.from(avatarURI(look, 128).split(",")[1], "base64"));
    return `assets/${who}.webp`;
  };
  const people = {
    ines: { id: "11", name: "ines", nickname: "Inés", isBot: false, avatarUrl: face("ines", "lina") },
    kofi: { id: "12", name: "kofi", nickname: "Kofi", isBot: false, avatarUrl: face("kofi", "tomas") },
    sam: { id: "13", name: "sam.w", nickname: "Sam", isBot: false, avatarUrl: face("sam", "jonas") },
    hana: { id: "14", name: "hana", nickname: "Hana", isBot: false, avatarUrl: face("hana", "priya") },
    bot: { id: "15", name: "Shelfbot", nickname: "Shelfbot", isBot: true, avatarUrl: face("bot", "ledger") },
  };
  const base = Date.UTC(2023, 9, 14, 19, 2);
  let n = 0;
  const msg = (who, content, extra = {}) => {
    n++;
    return {
      id: String(5000 + n),
      type: "Default",
      timestamp: new Date(base + n * 4 * 60000).toISOString(),
      timestampEdited: null,
      content,
      author: people[who],
      attachments: [],
      reactions: [],
      embeds: [],
      stickers: [],
      ...extra,
    };
  };
  const general = [
    msg("ines", "Okay, who actually finished Piranesi this week?"),
    msg("kofi", "Finished it on the train. I had to sit there for a minute afterwards."),
    msg("sam", "Halfway. No spoilers past the drowned halls please"),
    msg("hana", "The statues chapter is the best thing I've read this year", { reactions: [{ emoji: { id: "", name: "💯", code: "100" }, count: 4 }] }),
  ];
  general.push(msg("ines", "Agreed. The quiet is the point, it never explains itself.", { reference: { messageId: general[3].id } }));
  general.push(msg("kofi", "Next month: The Left Hand of Darkness? I can bring my copy for whoever wants it.", { isPinned: true, reactions: [{ emoji: { id: "", name: "👍", code: "thumbsup" }, count: 5 }] }));
  general.push(msg("sam", "Yes! Been meaning to read it for years.", { reference: { messageId: general[5].id } }));
  general.push(
    msg("bot", "", {
      embeds: [{ title: "Meeting on Thursday, 19:30", description: "The Left Hand of Darkness, chapters 1 to 7. Back room at Ferro's.", fields: [] }],
    }),
  );
  general.push(msg("hana", "I'll book the back room again. Same time works for everyone?", { timestampEdited: new Date(base + 40 * 60000).toISOString() }));
  general.push(msg("ines", "Works for me. Bringing the good biscuits this time.", { reference: { messageId: general[8].id } }));
  const write = (file, channel, messages) =>
    fs.writeFileSync(path.join(dir, file), JSON.stringify({ guild, channel, messages, exportedAt: "2024-02-01T10:00:00Z" }, null, 1));
  write("general.json", { id: "901", type: "GuildTextChat", categoryId: "800", category: "Text Channels", name: "general", topic: "Books, mostly", position: 0 }, general);
  n = 40;
  write(
    "reading-list.json",
    { id: "902", type: "GuildTextChat", categoryId: "800", category: "Text Channels", name: "reading-list", topic: "One title per message", position: 1 },
    [msg("kofi", "The Dispossessed"), msg("hana", "A Psalm for the Wild-Built"), msg("sam", "Station Eleven")],
  );
}

// The People fixture (scripts/e2e/fixtures/people-export.mjs), imported and
// located, for the 0.69.33 People scenes.
async function peopleImport(k, owner, g) {
  const dir = path.join(k.world.dir, "people-export");
  fs.mkdirSync(dir, { recursive: true });
  writePeopleExport(dir, PEOPLE);
  const job = await owner.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await k.waitFor(async () => {
    const st = await owner.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw Object.assign(new Error(st.error), { fatal: true });
    return st && !st.running && st.finished;
  }, { timeout: 180000, message: "the import to finish", fatal: (e) => e.fatal });
}

// findFile is the first file named name under dir.
function findFile(dir, name) {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name);
    if (e.isFile() && e.name === name) return p;
    if (e.isDirectory()) {
      const f = findFile(p, name);
      if (f) return f;
    }
  }
  return "";
}

async function openPeopleRail(app) {
  await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await app.dialog().locator("button.r-item", { hasText: /^\s*People\s*$/ }).first().click();
  await app.page.getByTestId("people-mode").waitFor({ timeout: 30000 });
}
