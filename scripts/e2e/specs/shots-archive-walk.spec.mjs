// Before | After pair for the picture walk past the gallery's end (0.69.42):
// a member who never read the archive opens the newest picture and walks
// older. Before, the walk ended at the pictures of pages this device held;
// after, it fetches the next archive page at the edge and walks into the
// archived pictures. SHOTS_OUT=<dir>; SHOTS_TAG=before on a build without the
// change, then after. Synthetic names only. Checks nothing beyond staging.
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

function png(w, h, rgb) {
  const crc = (buf) => {
    let c = ~0;
    for (const b of buf) {
      c ^= b;
      for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1));
    }
    return ~c >>> 0;
  };
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type), data]);
    const c = Buffer.alloc(4);
    c.writeUInt32BE(crc(td));
    return Buffer.concat([len, td, c]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  const row = Buffer.concat([Buffer.from([0]), Buffer.alloc(w * 3).map((_, i) => rgb[i % 3])]);
  const raw = Buffer.concat(Array.from({ length: h }, () => row));
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}

function writeExport(dir) {
  fs.mkdirSync(path.join(dir, "assets", "attachments"), { recursive: true });
  const author = { id: "900000000000000001", name: "layla", nickname: "Layla", isBot: false, avatarUrl: "" };
  const colours = [[200, 80, 60], [60, 160, 90], [70, 90, 210]];
  const msgs = colours.map((rgb, i) => {
    const file = `assets/attachments/p${i}.png`;
    const buf = png(320, 240, rgb);
    fs.writeFileSync(path.join(dir, file), buf);
    return {
      id: String(1100000000000002000n + BigInt(i)), type: "Default",
      timestamp: new Date(Date.UTC(2022, 4, 10 + i, 12)).toISOString(), timestampEdited: null, isPinned: false,
      content: `archived picture ${i + 1}`, author,
      attachments: [{ id: String(1200000000000000000n + BigInt(i)), url: file, fileName: `p${i}.png`, fileSizeBytes: buf.length }],
      embeds: [], stickers: [], reactions: [], mentions: [],
    };
  });
  const doc = {
    guild: { id: "1090000000000000001", name: "Benzene", iconUrl: "" },
    channel: { id: "1100000000000000101", type: "GuildTextChat", categoryId: "", category: "", name: "general", topic: "" },
    messages: msgs,
  };
  fs.writeFileSync(path.join(dir, "Benzene - general [1100000000000000101].json"), JSON.stringify(doc));
}

test("archive walk: shots", async ({ world, step, waitFor, sleep }) => {
  const dir = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  if (!dir) return;
  const [amina, bashir] = await world.peers(2, { names: ["Amina", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [amina, bashir] });
  const gen = g.allChannels[0];

  step("the owner imports three archived pictures");
  const ex = path.join(amina.home, "..", "walk-export");
  writeExport(ex);
  const job = await amina.rpc("ImportChatExport", g.id, ex, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await amina.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 180000, message: "the import" });
  await waitFor(async () => (await bashir.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: "Bashir to have the archive index" });

  step("enough chat that the feed never reaches the archive, then a live picture");
  for (let i = 0; i < 80; i++) await amina.sendRaw(gen.id, `chatter ${i}`);
  const buf = png(320, 240, [220, 180, 40]);
  await amina.rpc("SendAttachment", gen.id, `data:image/png;base64,${buf.toString("base64")}`, 320, 240, "", false, "", "", "today's picture", "");
  await bashir.waitForMessage(gen.id, (m) => m.content.includes("today's picture"), { timeout: 90000 });
  const info = await bashir.rpc("ChronicleInfo", g.id);
  if (info.chunksCached !== 0) throw new Error(`Bashir already holds ${info.chunksCached} archive pages`);

  const b = await bashir.open({ viewport: "desktop", scale: 2 });
  await b.page.addStyleTag({ content: ".toasts { display: none !important; }" });
  await b.openChannel("general", "Benzene");
  const frame = b.page.locator(".msg", { hasText: "today's picture" }).locator(".frame").first();
  await frame.waitFor({ timeout: 60000 });
  await sleep(1500);
  await frame.click();
  const viewer = b.page.locator('[role="dialog"][aria-label="Image viewer"]');
  await viewer.waitFor({ timeout: 30000 });
  await sleep(2500);
  step("walk older as far as it goes");
  for (let i = 0; i < 6; i++) {
    await b.page.keyboard.press("ArrowLeft");
    await sleep(1500);
  }
  await sleep(1500);
  await pairClip(b.page, {
    dir, name: "archive-walk-oldest", tag, region: viewer, pad: 0, mark: viewer.getByText(/Today at|May 10, 2022/).first(),
    caption: "A member who never read the archive walks older from today's picture: before, the walk ended there; after, it fetches the archive's pages at the edge and reaches the archived pictures.",
  });
  if (tag === "after") await stitchPairs(dir, b.page);
}, { timeout: 400000 });
