// A picture staged first and words typed after it are one message: the picture
// with the words under it. The owner staged an image, typed a line, pressed
// Enter, and only the image arrived. This sends exactly that, on the desktop
// and on a phone, and reads the result on the receiving side.
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { test } from "../harness.mjs";

// A 2x2 PNG, small enough to write inline.
const PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAFElEQVR4nGP8z8DwnwEIGBmQAQMAKf4C/k9rnZgAAAAASUVORK5CYII=",
  "base64",
);

// A picture too big to send as a picture goes as a large file (a phone's
// camera makes those): random noise, so no encoder can shrink it under the cap.
function bigPng(file) {
  const w = 1400, h = 1400;
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let i = 0; i < raw.length; i++) raw[i] = (Math.random() * 256) | 0;
  for (let y = 0; y < h; y++) raw[y * (w * 3 + 1)] = 0;
  const crc = (b) => {
    let c = ~0;
    for (const x of b) {
      c ^= x;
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
  fs.writeFileSync(file, Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw, { level: 0 })), chunk("IEND", Buffer.alloc(0))]));
}

for (const [viewport, big] of [["desktop", false], ["phone", false], ["desktop", true]]) {
  test(`an image staged first keeps the words typed after it (${viewport}${big ? ", large" : ""})`, async ({ world, assert, step, waitFor, shot }) => {
    const [alice, bashir] = await world.peers(2);
    const g = await world.guild({ name: `Captions ${viewport}${big ? " large" : ""}`, members: [alice, bashir] });
    const general = g.channels.general;
    const pic = path.join(world.dir, "cap.png");
    if (big) bigPng(pic);
    else fs.writeFileSync(pic, PNG);
    const words = `the words after the picture ${viewport}`;

    const a = await alice.open(viewport === "phone" ? { viewport: "phone" } : {});
    await a.openChannel("general", `Captions ${viewport}${big ? " large" : ""}`);

    step("stage the picture, then type");
    await a.attach(pic);
    await waitFor(async () => (await a.page.locator(".attach-tray .att-chip, [aria-label=\"Attached to this message\"] [role=listitem]").count()) === 1, { message: "the image to be staged" });
    await a.composer().click();
    await a.composer().pressSequentially(words, { delay: 5 });
    // A phone's Enter is a new line; its send is the button.
    if (viewport === "phone") await a.page.getByRole("button", { name: "Send", exact: true }).click();
    else await a.composer().press("Enter");

    step("the receiver has one message with the picture and the words");
    let got;
    await waitFor(
      async () => {
        got = (await bashir.messages(general)).find((m) => /concord:\/\/(attach|file)\//.test(m.content));
        return !!got;
      },
      { timeout: 90000, message: "the picture to reach Bashir" },
    );
    assert.ok(got.content.includes(words), `the words must ride with the picture, got ${JSON.stringify(got.content)}`);

    step("and the receiver's feed shows the words");
    const b = await bashir.open(viewport === "phone" ? { viewport: "phone" } : {});
    await b.openChannel("general", `Captions ${viewport}${big ? " large" : ""}`);
    await waitFor(async () => (await b.page.getByText(words).count()) > 0, { timeout: 20000, message: "the words to render under the picture" });
    await shot(b, `caption on the receiving side (${viewport})`);
  });
}
