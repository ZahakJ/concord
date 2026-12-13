// A photo is made smaller before it is sent (internal/imgscale): a 4000×3000
// camera picture arrives at 2048 on its long edge with no EXIF, with a
// preview the reader draws first; "Send original" keeps its 4000×3000, still
// without EXIF.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const SECRET = "GPS-SECRET-E2E";
const ATTACH_RE = /concord:\/\/attach\/v[12]\/([0-9a-f]{64})\/([A-Za-z0-9_-]{75})\/(png|jpeg|gif|webp)\/(\d+)x(\d+)/;

// jpegSize reads a JPEG's frame header.
function jpegSize(b) {
  let i = 2;
  while (i + 9 < b.length) {
    if (b[i] !== 0xff) return null;
    const m = b[i + 1];
    const len = b.readUInt16BE(i + 2);
    if (m >= 0xc0 && m <= 0xcf && m !== 0xc4 && m !== 0xc8 && m !== 0xcc) {
      return { h: b.readUInt16BE(i + 5), w: b.readUInt16BE(i + 7) };
    }
    i += 2 + len;
  }
  return null;
}

// withExif puts an APP1 Exif block carrying a GPS-like string after SOI.
function withExif(jpeg) {
  const tiff = Buffer.concat([Buffer.from("MM\x00\x2a\x00\x00\x00\x08\x00\x00\x00\x00\x00\x00", "latin1"), Buffer.from(SECRET)]);
  const body = Buffer.concat([Buffer.from("Exif\x00\x00", "latin1"), tiff]);
  const seg = Buffer.alloc(4);
  seg.writeUInt16BE(0xffe1, 0);
  seg.writeUInt16BE(body.length + 2, 2);
  return Buffer.concat([jpeg.subarray(0, 2), seg, body, jpeg.subarray(2)]);
}

const dataBytes = (url) => Buffer.from(String(url).split(",")[1], "base64");

test("a 4000px photo arrives at 2048 without EXIF; Send original keeps its size", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Photos", members: [alice, bashir] });
  const ch = g.channels.general;
  const a = await alice.open();

  step("draw a 4000×3000 photo and give it EXIF with a location");
  const b64 = await a.page.evaluate(() => {
    const c = document.createElement("canvas");
    c.width = 4000;
    c.height = 3000;
    const x = c.getContext("2d");
    const gr = x.createLinearGradient(0, 0, 4000, 3000);
    gr.addColorStop(0, "#1d4ed8");
    gr.addColorStop(0.5, "#f59e0b");
    gr.addColorStop(1, "#065f46");
    x.fillStyle = gr;
    x.fillRect(0, 0, 4000, 3000);
    for (let i = 0; i < 400; i++) {
      x.fillStyle = `hsl(${(i * 37) % 360} 70% 60% / 0.5)`;
      x.beginPath();
      x.arc((i * 997) % 4000, (i * 613) % 3000, 40 + (i % 90), 0, Math.PI * 2);
      x.fill();
    }
    return c.toDataURL("image/jpeg", 0.92).split(",")[1];
  });
  const photo = withExif(Buffer.from(b64, "base64"));
  assert.ok(photo.length <= 5 * 1024 * 1024, `fixture is ${photo.length} bytes; it must fit as an original`);
  assert.deepEqual(jpegSize(photo), { w: 4000, h: 3000 });
  const file = path.join(world.dir, "photo.jpg");
  fs.writeFileSync(file, photo);

  const sent = async () => (await alice.messages(ch)).filter((m) => ATTACH_RE.test(m.content));
  const fetched = async (m) => {
    const t = m.content.match(ATTACH_RE);
    return dataBytes(await bashir.rpc("FetchAttachment", ch, t[1], t[2], t[3]));
  };

  step("staged, it says what will be sent");
  await a.openChannel("general", "Photos");
  await a.attach(file);
  const chip = a.page.locator(".attach-tray .att-chip");
  await waitFor(async () => (await chip.count()) === 1, { message: "the photo to be staged" });
  await waitFor(async () => /2048×1536/.test(await a.page.getByTestId("att-size").innerText()), { message: "the size line to say 2048×1536" });
  await shot(a, "staged scaled");

  step("sent, it arrives at 2048×1536 with no EXIF, and with a preview");
  await a.composer().press("Enter");
  await waitFor(async () => (await sent()).length === 1, { message: "the photo to be sent" });
  const [m1] = await sent();
  await bashir.waitForMessage(ch, (x) => x.id === m1.id);
  let got;
  await waitFor(async () => {
    got = await fetched(m1).catch(() => null);
    return !!got;
  }, { message: "Bashir to fetch the photo" });
  assert.deepEqual(jpegSize(got), { w: 2048, h: 1536 }, "scaled to 2048 on the long edge");
  assert.ok(!got.includes(Buffer.from(SECRET)), "the location is gone");
  assert.ok(!got.includes(Buffer.from("Exif\x00\x00", "latin1")), "no EXIF at all (the photo was upright)");
  assert.ok(got.length < photo.length / 2, `smaller: ${got.length} of ${photo.length}`);
  assert.match(m1.content, /\)\[lp\]\(concord:\/\/lp\/v1\//, "a preview rider follows the token");

  step("Bashir's feed draws it");
  const b = await bashir.open();
  await b.openChannel("general", "Photos");
  const img = b.page.locator(".frame.done img").first();
  await waitFor(async () => (await img.count()) === 1 && (await img.evaluate((e) => e.naturalWidth)) > 0, { message: "the picture in Bashir's feed" });
  await shot(b, "received");

  step("reporting it shows the full picture, never the sender's preview");
  await b.page.locator(`[data-msg-id="${m1.id}"]`).click({ button: "right", position: { x: 8, y: 8 } });
  await b.page.getByRole("menuitem", { name: /^Report message/ }).click();
  const rep = b.page.getByTestId("report-pictures").locator("img");
  await waitFor(async () => (await rep.count()) === 1 && (await rep.evaluate((e) => e.naturalWidth)) > 0, { message: "the reported picture" });
  assert.equal(await rep.evaluate((e) => e.naturalWidth), 2048, "the report dialog loads the full picture");
  await shot(b, "report-full-picture");
  await b.page.keyboard.press("Escape");

  step("Send original keeps 4000×3000, still without EXIF");
  await a.attach(file);
  await waitFor(async () => (await chip.count()) === 1, { message: "the photo to be staged again" });
  await a.page.getByTestId("att-original").click();
  await waitFor(async () => /4000×3000/.test(await a.page.getByTestId("att-size").innerText()), { message: "the size line to say 4000×3000" });
  assert.equal(await a.page.getByTestId("att-original").getAttribute("aria-pressed"), "true");
  await shot(a, "staged original");
  await a.composer().press("Enter");
  await waitFor(async () => (await sent()).length === 2, { message: "the original to be sent" });
  const m2 = (await sent()).find((x) => x.id !== m1.id);
  let orig;
  await waitFor(async () => {
    orig = await fetched(m2).catch(() => null);
    return !!orig;
  }, { message: "Bashir to fetch the original" });
  assert.deepEqual(jpegSize(orig), { w: 4000, h: 3000 }, "the original keeps its size");
  assert.ok(!orig.includes(Buffer.from(SECRET)), "the original's location is gone too");
  assert.match(m2.content, /\/4000x3000\)/, "the token reserves the original's size");
});
