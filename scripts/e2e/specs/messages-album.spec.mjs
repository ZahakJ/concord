// Several attachments and a caption arrive as ONE message. The composer used
// to send each file as a message of its own, with the caption on the last,
// and each landed when its own upload finished: a large file minutes after
// the rest. Now the files are readied first (prepared by the core, or staged
// by the large-file upload), the pending row shows them as one message, and
// the album goes once, every file and then the caption under them.
//
// The second test runs the receiver on an older build (E2E_OLD_BIN, the
// concord-web of 0.69.15, say): it must show the album sanely, the caption
// and every file, never a blank row or raw tokens.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { test } from "../harness.mjs";

const CAPTION = "Three things, one message";
const MIB = 1024 * 1024;

// A w×h RGB PNG painted by fn(x, y) → [r, g, b].
function png(w, h, fn) {
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0; y < h; y++) {
    raw[y * (w * 3 + 1)] = 0;
    for (let x = 0; x < w; x++) {
      const [r, g, b] = fn(x, y);
      const o = y * (w * 3 + 1) + 1 + x * 3;
      raw[o] = r;
      raw[o + 1] = g;
      raw[o + 2] = b;
    }
  }
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(zlib.crc32(td));
    return Buffer.concat([len, td, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", zlib.deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

// A sunset: a warm sky over a dark sea, so the shots read as a photo.
const sunset = (w, h) =>
  png(w, h, (x, y) => {
    const t = y / h;
    if (t > 0.62) return [20 + 30 * (1 - t), 40 + 40 * (1 - t), 70 + 60 * (1 - t)].map(Math.round);
    const d = Math.hypot(x - w * 0.6, y - h * 0.55) / w;
    const sun = Math.max(0, 1 - d * 6);
    return [Math.min(255, 240 * (1 - t * 0.4) + 15 * sun), Math.min(255, 120 + 80 * t + 120 * sun), Math.min(255, 80 + 60 * t + 40 * sun)].map(Math.round);
  });

// Three files: a photo (inline), a small PDF (one piece), and a 30 MiB file,
// over the 25 MiB a file goes in one piece, so it takes the large-file path.
function files(dir) {
  const photo = path.join(dir, "harbour.png");
  fs.writeFileSync(photo, sunset(640, 420));
  const doc = path.join(dir, "itinerary.pdf");
  fs.writeFileSync(doc, "%PDF-1.4\n%%EOF\n" + "x".repeat(30000));
  const big = path.join(dir, "harbour-footage.zip");
  const fd = fs.openSync(big, "w");
  const piece = Buffer.alloc(4 * MIB);
  for (let done = 0; done < 30 * MIB; done += piece.length) {
    crypto.randomFillSync(piece);
    fs.writeSync(fd, piece);
  }
  fs.closeSync(fd);
  return { photo, doc, big };
}

const isAlbum = (m) =>
  m.content.includes("concord://attach/") && m.content.includes("concord://file/v1/") && m.content.includes("concord://file/v2/");
const withFiles = (m) => /concord:\/\/(attach|file)\//.test(m.content);

// Stage the three files and the caption in Alice's composer and press Enter,
// without waiting for the large file to finish preparing.
async function sendAlbum(a, f, { waitFor }) {
  await a.attach(f.photo, f.doc, f.big);
  const chips = a.page.locator(".attach-tray .att-chip:not(.loading)");
  await waitFor(async () => (await chips.count()) === 3, { timeout: 30_000, message: "the three files to be staged" });
  await a.composer().fill(CAPTION);
  await a.composer().press("Enter");
  // One pending row for the whole batch, never one per file: counted now,
  // asserted by the caller.
  return a.page.locator(".pmsg").count();
}

test("three files and a caption arrive as one message", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Album", members: [alice, bashir] });
  const general = g.channels.general;
  const f = files(world.dir);

  const a = await alice.open();
  const b = await bashir.open();
  await a.openChannel("general", "Album");
  await b.openChannel("general", "Album");

  step("Alice sends a photo, a PDF and a 30 MiB file with a caption");
  const pending = await sendAlbum(a, f, { waitFor });
  // The pending row, if the send is still being readied (best effort: on a
  // fast machine the album may already have landed).
  if (await a.page.locator(".pmsg").count()) {
    await a.page.waitForTimeout(300);
    await shot(a, "album sending");
  }

  // Shots first, then the checks, so a build that sends one message per file
  // still leaves its picture of the feed behind.
  step("Bashir's feed once the caption has arrived, desktop and 412×915 phone");
  await bashir.waitForMessage(general, (m) => m.content.endsWith(CAPTION), { timeout: 120_000 });
  await bashir.waitForMessage(general, (m) => m.content.includes("concord://file/v2/"), { timeout: 120_000 });
  const row = b.page.locator(".msg").filter({ hasText: CAPTION }).last();
  await row.waitFor({ timeout: 30_000 });
  await b.page.locator(".msg img").first().waitFor({ timeout: 30_000 });
  await row.scrollIntoViewIfNeeded();
  await shot(b, "album desktop");
  const p = await bashir.open({ viewport: { width: 412, height: 915 }, mobile: true });
  const back = p.page.getByRole("button", { name: /^Back to (channels|messages)$/ });
  const tabs = p.page.locator('nav[aria-label="Sections"]');
  await waitFor(async () => (await back.isVisible()) || (await tabs.isVisible()), { message: "the phone shell up" });
  if (!(await back.isVisible())) await p.openChannel("general", "Album");
  await p.settled();
  const prow = p.page.locator(".msg").filter({ hasText: CAPTION }).last();
  await prow.waitFor({ timeout: 30_000 });
  await p.page.locator(".msg img").first().waitFor({ timeout: 30_000 });
  await prow.scrollIntoViewIfNeeded();
  await shot(p, "album phone");

  step("one pending row while it was readied, and one message");
  assert.ok(pending <= 1, `${pending} pending rows for one album`);
  const m = await bashir.waitForMessage(general, isAlbum, { timeout: 5_000 });
  // One line per file, in the tray's order (the photo is staged last, once
  // it is decoded), the large file's old-peer line after it, the caption last.
  const lines = m.content.split("\n");
  const kinds = lines.filter((l) => l.includes("concord://")).map((l) => l.match(/concord:\/\/(attach|file\/v1|file\/v2)\//)?.[1]);
  assert.deepEqual([...kinds].sort(), ["attach", "file/v1", "file/v2"], `one line per file: ${m.content}`);
  assert.equal(lines.length, 5, `three files, the old-peer line, the caption: ${m.content}`);
  assert.equal(lines.at(-1), CAPTION, "the caption last");
  const fromAlice = (await bashir.messages(general)).filter((x) => x.sender === alice.fingerprint && withFiles(x));
  assert.equal(fromAlice.length, 1, "one message, not one per file");
  assert.equal((await alice.messages(general)).filter(withFiles).length, 1, "Alice sent one message");
  await waitFor(async () => (await a.page.locator(".pmsg").count()) === 0, { message: "Alice's pending row to settle" });

  step("the album, with the caption under the files");
  const album = row.locator(".album");
  await album.waitFor();
  assert.ok((await album.locator("img").count()) >= 1, "the photo is in the album");
  assert.equal(await album.locator(".file-card").count(), 1, "the PDF's card is in the album");
  assert.equal(await album.locator(".lf").count(), 1, "the large file's card is in the album");
  const under = await row.evaluate((el) => {
    const alb = el.querySelector(".album");
    const body = [...el.querySelectorAll(".body")].find((x) => x.textContent.includes("Three things"));
    return !!alb && !!body && !!(alb.compareDocumentPosition(body) & Node.DOCUMENT_POSITION_FOLLOWING);
  });
  assert.ok(under, "the caption sits under the files");
  assert.equal(await b.page.getByText("Large file. Update Concord to open it.").count(), 0, "the old-peer line is not shown");

  step("on the phone, nothing of the album runs past the edge");
  const over = await prow.evaluate((el) =>
    [...el.querySelectorAll(".album, .album *, .body")]
      .filter((e) => e.getBoundingClientRect().width > 0)
      .filter((e) => e.getBoundingClientRect().right > innerWidth + 0.5)
      .map((e) => `${e.tagName.toLowerCase()}.${String(e.className).split(" ")[0]}`),
  );
  assert.deepEqual(over, [], "nothing of the album runs past the phone's edge");
});

test("an older build shows the album's caption and every file", async ({ world, assert, step, waitFor, shot, log }) => {
  const old = process.env.E2E_OLD_BIN;
  if (!old) {
    log("E2E_OLD_BIN not set: skipped (point it at an older concord-web, 0.69.15 say)");
    return;
  }
  const [alice] = await world.peers(1);
  const [bashir] = await world.peers(1, { names: ["Bashir"], start: false });
  bashir.bin = path.resolve(old);
  await bashir.start();
  await bashir.unlock();
  const g = await world.guild({ name: "Album", members: [alice, bashir] });
  const general = g.channels.general;
  const f = files(world.dir);

  const a = await alice.open();
  const b = await bashir.open();
  await a.openChannel("general", "Album");
  await b.openChannel("general", "Album");

  step("Alice (this build) sends the album");
  await sendAlbum(a, f, { waitFor });
  await bashir.waitForMessage(general, isAlbum, { timeout: 120_000 });

  step("the older build draws the caption, the photo and both file cards in one row");
  const row = b.page.locator(".msg").filter({ hasText: CAPTION }).last();
  await row.waitFor({ timeout: 30_000 });
  await row.locator("img").first().waitFor({ timeout: 30_000 });
  assert.equal(await row.locator(".file-card").count(), 1, "the PDF's card");
  assert.equal(await row.locator(".lf").count(), 1, "the large file's card");
  const text = await row.innerText();
  assert.ok(!text.includes("concord://"), "no raw token is shown");
  assert.ok(!text.includes("Large file. Update Concord"), "0.69.15 knows large files and drops their line");
  await row.scrollIntoViewIfNeeded();
  await shot(b, "album on the older build");
});

test("a file Concord cannot clean holds the album on that file", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Album", members: [alice, bashir] });
  const general = g.channels.general;
  const photo = path.join(world.dir, "harbour.png");
  fs.writeFileSync(photo, sunset(640, 420));
  // A Matroska video: nothing here cleans it, so it goes only on the
  // person's word.
  const clip = path.join(world.dir, "boat.mkv");
  fs.writeFileSync(clip, Buffer.concat([Buffer.from([0x1a, 0x45, 0xdf, 0xa3]), crypto.randomBytes(4000)]));

  const a = await alice.open();
  await a.openChannel("general", "Album");
  await a.attach(photo, clip);
  const chips = a.page.locator(".attach-tray .att-chip:not(.loading)");
  await waitFor(async () => (await chips.count()) === 2, { message: "the two files to be staged" });
  await a.composer().fill("The boat, and the harbour");
  await a.composer().press("Enter");

  step("the album waits, as one row, with the choice on the video");
  const row = a.page.locator(".pmsg.failed");
  await row.waitFor({ timeout: 30_000 });
  assert.equal(await a.page.locator(".pmsg").count(), 1, "one row for the album");
  assert.equal(await row.locator(".prow.held").count(), 1, "the video is the file held");
  await row.getByRole("button", { name: "Send as it is" }).waitFor();
  assert.equal((await alice.messages(general)).filter(withFiles).length, 0, "nothing went out");
  await shot(a, "album held");

  step("Send as it is: the album goes, once, whole");
  await row.getByRole("button", { name: "Send as it is" }).click();
  const m = await bashir.waitForMessage(general, (x) => x.content.endsWith("\nThe boat, and the harbour"), { timeout: 60_000 });
  assert.ok(m.content.includes("concord://attach/") && m.content.includes("concord://file/v1/"), m.content);
  assert.equal((await bashir.messages(general)).filter(withFiles).length, 1);
  await waitFor(async () => (await a.page.locator(".pmsg").count()) === 0, { message: "the row to settle" });
});

test("Send without it: the album goes without the file that was held", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Album", members: [alice, bashir] });
  const general = g.channels.general;
  const photo = path.join(world.dir, "harbour.png");
  fs.writeFileSync(photo, sunset(640, 420));
  const clip = path.join(world.dir, "boat.mkv");
  fs.writeFileSync(clip, Buffer.concat([Buffer.from([0x1a, 0x45, 0xdf, 0xa3]), crypto.randomBytes(4000)]));

  const a = await alice.open();
  await a.openChannel("general", "Album");
  await a.attach(photo, clip);
  const chips = a.page.locator(".attach-tray .att-chip:not(.loading)");
  await waitFor(async () => (await chips.count()) === 2, { message: "the two files to be staged" });
  await a.composer().fill("Just the harbour");
  await a.composer().press("Enter");

  step("held on the video, the row offers to send without it");
  const row = a.page.locator(".pmsg.failed");
  await row.waitFor({ timeout: 30_000 });
  await shot(a, "album held, send without it");
  await row.getByRole("button", { name: "Send without it" }).click();

  step("the photo and the caption go, as one message, the video never");
  const m = await bashir.waitForMessage(general, (x) => x.content.endsWith("\nJust the harbour"), { timeout: 60_000 });
  assert.ok(m.content.includes("concord://attach/"), m.content);
  assert.ok(!m.content.includes("concord://file/"), `the video went: ${m.content}`);
  assert.equal((await bashir.messages(general)).filter(withFiles).length, 1);
  await waitFor(async () => (await a.page.locator(".pmsg").count()) === 0, { message: "the row to settle" });
});
