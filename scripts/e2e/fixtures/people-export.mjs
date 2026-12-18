// A synthetic chat export in the exporter's JSON form, for People
// (docs/MIGRATION-DISCORD.md 2.18): one channel, and an author for every
// name given, each with a few messages and, every so often, a portrait. Bots
// and deleted accounts are marked as the exporter marks them. Synthetic
// names only.
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";

// png is a solid square, so portraits differ by colour.
function png(rgb, size = 32) {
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
  ihdr.writeUInt32BE(size, 0);
  ihdr.writeUInt32BE(size, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  const row = Buffer.concat([Buffer.from([0]), Buffer.alloc(size * 3).map((_, i) => rgb[i % 3])]);
  const raw = Buffer.concat(Array.from({ length: size }, () => row));
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}

const PALETTE = [
  [196, 92, 72],
  [72, 128, 196],
  [92, 160, 112],
  [180, 140, 60],
  [140, 96, 176],
  [60, 150, 160],
];

// writePeopleExport writes the export into dir. authors: [{ name, bot,
// deleted, messages, portrait }]; returns how many messages it wrote.
export function writePeopleExport(dir, authors, { guild = "Benzene" } = {}) {
  fs.mkdirSync(path.join(dir, "assets", "avatars"), { recursive: true });
  const base = Date.UTC(2021, 2, 25, 9, 0, 0);
  const msgs = [];
  let id = 1100000000000001000n;
  authors.forEach((a, i) => {
    const uid = a.deleted ? `45622657779813${String(5000 + i).padStart(4, "0")}` : String(900000000000000000n + BigInt(i + 1));
    let avatarUrl = "";
    if (a.portrait) {
      avatarUrl = `assets/avatars/u${i}.png`;
      fs.writeFileSync(path.join(dir, avatarUrl), png(PALETTE[i % PALETTE.length]));
    }
    const author = { id: uid, name: a.deleted ? "Deleted User" : a.name.toLowerCase().replace(/\s+/g, "_"), nickname: a.name, isBot: !!a.bot, avatarUrl };
    for (let k = 0; k < (a.messages || 1); k++) {
      id += 1n;
      msgs.push({
        id: String(id),
        type: "Default",
        timestamp: new Date(base + (i * 37 + k * 3600 * 24 * 9) * 1000).toISOString(),
        timestampEdited: null,
        isPinned: false,
        content: `${a.name}: note ${k + 1} on the mechanism`,
        author,
        attachments: [],
        embeds: [],
        stickers: [],
        reactions: [],
        mentions: [],
      });
    }
  });
  msgs.sort((x, y) => x.timestamp.localeCompare(y.timestamp));
  const doc = {
    guild: { id: "1090000000000000001", name: guild, iconUrl: "" },
    channel: { id: "1100000000000000101", type: "GuildTextChat", categoryId: "", category: "", name: "general", topic: "" },
    messages: msgs,
  };
  fs.writeFileSync(path.join(dir, `${guild} - general [1100000000000000101].json`), JSON.stringify(doc));
  return msgs.length;
}

// The names the People shots and the end-to-end test use.
export const PEOPLE = [
  { name: "Amina", messages: 40, portrait: true },
  { name: "Malikovnikov's Rule", messages: 34, portrait: true },
  { name: "deuterium", messages: 21, portrait: true },
  { name: "quinoline", messages: 18 },
  { name: "أبو الفلسفة", messages: 16, portrait: true },
  { name: "Layla H.", messages: 12, portrait: true },
  { name: "Binary", messages: 11, bot: true },
  { name: "Kepler's Third", messages: 9, portrait: true },
  { name: "Noor", messages: 7 },
  { name: "Deleted User", messages: 5, deleted: true },
  { name: "Deleted User", messages: 4, deleted: true },
  { name: "Sami", messages: 3, portrait: true },
  { name: "ibn hayyan", messages: 2 },
];
