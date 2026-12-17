// Portraits for shot fixtures: a head and shoulders on a coloured ground,
// drawn here as a PNG so a shot shows a face where the export's placeholder
// bytes would show a broken image. Nothing is downloaded.
//
//   fs.writeFileSync(file, portraitPNG({ ground: "#e9b44c", skin: "#8d5a3b", hair: "#1f1a17", shirt: "#2c5d8a" }));
import zlib from "node:zlib";

const hex = (h) => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));

function crc32(buf) {
  let c = ~0;
  for (const b of buf) {
    c ^= b;
    for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1));
  }
  return ~c >>> 0;
}

function chunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const td = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(td));
  return Buffer.concat([len, td, crc]);
}

// The figure in a unit square, painted back to front; the last shape that
// covers a point gives its colour.
function shade(x, y, c) {
  const inEllipse = (cx, cy, rx, ry) => ((x - cx) / rx) ** 2 + ((y - cy) / ry) ** 2 <= 1;
  let col = c.ground;
  if (inEllipse(0.5, 1.02, 0.4, 0.3)) col = c.shirt; // shoulders
  if (x > 0.43 && x < 0.57 && y > 0.6 && y < 0.78) col = c.skin; // neck
  if (inEllipse(0.5, 0.4, 0.22, 0.25)) col = c.hair; // hair behind
  if (inEllipse(0.5, 0.46, 0.18, 0.22) && !(y < 0.36 && inEllipse(0.5, 0.3, 0.24, 0.14))) col = c.skin; // face under the fringe
  if (inEllipse(0.43, 0.46, 0.018, 0.022) || inEllipse(0.57, 0.46, 0.018, 0.022)) col = c.eye;
  if (inEllipse(0.5, 0.57, 0.05, 0.012) && y > 0.565) col = c.mouth;
  return col;
}

export function portraitPNG({ ground, skin, hair, shirt, eye = "#2a1f1a", mouth = "#9c4a44" }, size = 160) {
  const c = { ground: hex(ground), skin: hex(skin), hair: hex(hair), shirt: hex(shirt), eye: hex(eye), mouth: hex(mouth) };
  const n = 4; // samples per side, for smooth edges
  const rows = [];
  for (let py = 0; py < size; py++) {
    const row = Buffer.alloc(1 + size * 3);
    for (let px = 0; px < size; px++) {
      const acc = [0, 0, 0];
      for (let sy = 0; sy < n; sy++)
        for (let sx = 0; sx < n; sx++) {
          const col = shade((px + (sx + 0.5) / n) / size, (py + (sy + 0.5) / n) / size, c);
          for (let k = 0; k < 3; k++) acc[k] += col[k];
        }
      for (let k = 0; k < 3; k++) row[1 + px * 3 + k] = Math.round(acc[k] / (n * n));
    }
    rows.push(row);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(size, 0);
  ihdr.writeUInt32BE(size, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // RGB
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", zlib.deflateSync(Buffer.concat(rows))),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

// The clone export's two members, Ada (u1) and Grace (u2) (internal/chronimport/clonefixture.go).
export const FIXTURE_PORTRAITS = {
  "avatars/u2.png": { ground: "#e9b44c", skin: "#8d5a3b", hair: "#1f1a17", shirt: "#2c5d8a" },
  "avatars/u1.png": { ground: "#7fb7a4", skin: "#f1c8a5", hair: "#7a4a2a", shirt: "#7d3c6b" },
};
