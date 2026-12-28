// A message with pictures is in the chat the moment Send is pressed. It used to
// wait, out of sight, until every picture had been read ("Sending once the
// picture has loaded"), and then showed them all alike until the message
// landed, so nobody could tell what had gone and what had not. Now the row is
// there at once with each picture's own state, the box is free, and a picture
// that fails is said, kept, and sent again without the others.
//
// The slow phone is played by a FileReader that takes its time, the slow line
// by Chromium's own throttle (Chromium only).
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { test } from "../harness.mjs";

// A w×h RGB PNG with enough grain that it weighs what a photo does.
function photo(w, h, hue) {
  const raw = Buffer.alloc((w * 3 + 1) * h);
  let r = 1234567 + hue;
  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      r = (r * 1103515245 + 12345) & 0x7fffffff;
      const grain = (r >> 16) % 24;
      const sky = y / h < 0.6;
      const c = sky ? [90 + hue, 130 + (y * 60) / h, 220 - hue] : [30 + hue / 2, 90 + hue / 3, 60];
      for (let k = 0; k < 3; k++) raw[y * (w * 3 + 1) + 1 + x * 3 + k] = Math.min(255, Math.max(0, Math.round(c[k] + grain)));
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

// Each a different width, so the message says which came where.
const WIDTHS = [600, 610, 620, 630, 640];
const photos = (dir, n) =>
  WIDTHS.slice(0, n).map((w, i) => {
    const f = path.join(dir, `photo-${i + 1}.png`);
    fs.writeFileSync(f, photo(w, 450, i * 25));
    return f;
  });

const slowReads = (page, ms) =>
  page.evaluate((ms) => {
    const read = FileReader.prototype.readAsDataURL;
    FileReader.prototype.readAsDataURL = function (blob) {
      setTimeout(() => read.call(this, blob), ms);
    };
  }, ms);

async function slowLine(app, kbPerSec) {
  const cdp = await app.ctx.newCDPSession(app.page);
  await cdp.send("Network.enable");
  await cdp.send("Network.emulateNetworkConditions", { offline: false, latency: 50, downloadThroughput: -1, uploadThroughput: kbPerSec * 1024 });
}

const widths = (m) => [...m.content.matchAll(/concord:\/\/attach\/v\d\/[^)]*?\/(\d+)x\d+/g)].map((x) => Number(x[1]));

async function setup(world, viewport) {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Photos", members: [alice] });
  const a = await alice.open(viewport);
  if (viewport?.mobile && (await a.page.getByRole("button", { name: /^Back to (channels|messages)$/ }).isVisible())) return { alice, a, general: g.channels.general };
  await a.openChannel("general", "Photos");
  return { alice, a, general: g.channels.general };
}

test("one picture: in the chat at once, though it is still being read", async ({ world, assert, step, waitFor, shot }) => {
  const { alice, a, general } = await setup(world);
  const [one] = photos(world.dir, 1);
  await slowReads(a.page, 2500);
  await slowLine(a, 120);

  step("Alice picks a picture, writes a line and presses Enter straight away");
  await a.attach(one);
  await a.composer().fill("Look at this");
  await a.composer().press("Enter");
  await a.page.waitForTimeout(700);
  await shot(a, "one picture 07s after send");
  const row = a.page.locator(".pmsg");
  assert.equal(await row.count(), 1, "the message is in the chat");
  assert.equal(await row.locator("img").count() >= 1, true, "with its picture");
  assert.ok((await row.innerText()).includes("Look at this"), "and its words");
  assert.equal(await a.composer().inputValue(), "", "the box is free");

  step("she goes on writing while it is on its way");
  await a.composer().fill("and another thing");
  await a.composer().press("Enter");
  await alice.waitForMessage(general, "and another thing", { timeout: 20_000 });
  await waitFor(async () => (await row.locator(".ptile.sending .pring:not(.turn)").count()) === 1, { message: "its bytes to be counted" });
  await a.page.waitForTimeout(600);
  await shot(a, "one picture while it goes");

  const m = await alice.waitForMessage(general, (x) => x.content.endsWith("Look at this"), { timeout: 60_000 });
  assert.deepEqual(widths(m), [600]);
  await waitFor(async () => (await row.count()) === 0, { message: "the row to settle" });
});

const SCREENS = [["desktop", undefined], ["phone", { viewport: { width: 412, height: 915 }, mobile: true }]];

for (const [where, viewport] of SCREENS) {
  test(`five pictures on a slow line, ${where}: each says where it has got to`, async ({ world, assert, step, waitFor, shot }) => {
    const { alice, a, general } = await setup(world, viewport);
    const files = photos(world.dir, 5);
    await slowReads(a.page, 1500);
    await slowLine(a, 250);

    step("five pictures picked: five cards, before any is read");
    await a.attach(...files);
    await a.page.waitForTimeout(500);
    await shot(a, `five picked ${where}`);
    const cards = await a.page.locator(".attach-tray .att-chip:not(.blank), .chips [role=listitem]").count();
    await a.composer().fill("Five from today");
    await a.page.getByRole("button", { name: "Send", exact: true }).click();
    await a.page.waitForTimeout(500);
    await shot(a, `five 05s after send ${where}`);
    assert.equal(cards, 5, "one card for each picture");
    assert.equal(await a.page.locator(".pmsg").count(), 1, "the message is in the chat");
    assert.equal(await a.page.locator(".pmsg .ptile img").count(), 5, "with all five pictures");

    step("part of the way: some sent, one going, the rest waiting");
    const state = (s) => a.page.locator(`.pmsg .ptile.${s}`).count();
    await waitFor(async () => (await state("sent")) >= 2 && (await state("sending")) === 1 && (await state("waiting")) >= 1, { timeout: 60_000, message: "a picture sent, one going and one waiting" });
    await a.page.waitForTimeout(400);
    await shot(a, `five part way ${where}`);

    const m = await alice.waitForMessage(general, (x) => x.content.endsWith("Five from today"), { timeout: 90_000 });
    assert.deepEqual(widths(m), WIDTHS, "one message, the pictures in the order they were picked");
    await waitFor(async () => (await a.page.locator(".pmsg").count()) === 0, { message: "the row to settle" });
    await a.page.waitForTimeout(500);
    await shot(a, `five sent ${where}`);
  });
}

for (const [where, viewport] of SCREENS) {
  test(`one of five fails, ${where}: the others and the words stay, and Retry sends that one`, async ({ world, assert, step, waitFor, shot }) => {
    const { alice, a, general } = await setup(world, viewport);
    const files = photos(world.dir, 5);
    let prepared = 0;
    let broken = true;
    await a.page.route("**/rpc", async (route) => {
      const body = route.request().postData() || "";
      if (!body.includes('"PrepareAttachment"')) return route.continue();
      prepared++;
      if (broken && body.includes('"w":620,')) return route.fulfill({ json: { error: "the picture didn't arrive whole" } });
      return route.continue();
    });

    await a.attach(...files);
    await waitFor(async () => (await a.page.locator(".attach-tray .att-chip:not(.loading) img, .chips [role=listitem] img").count()) === 5 && (await a.page.locator(".chips .ring").count()) === 0, { message: "the five to be read" });
    await a.composer().fill("Five, one of them stubborn");
    await a.page.getByRole("button", { name: "Send", exact: true }).click();

    step("the row says which one, and keeps the rest");
    const row = a.page.locator(".pmsg.failed");
    await row.waitFor({ timeout: 30_000 });
    await a.page.waitForTimeout(400);
    await shot(a, `one of five failed ${where}`);
    assert.equal(await row.locator(".ptile.failed").count(), 1);
    assert.equal(await row.locator(".ptile.sent").count(), 4, "the others went on");
    const said = await row.innerText();
    assert.ok(said.includes("1 of 5 didn't go") && said.includes("Five, one of them stubborn"), said);
    assert.equal((await alice.messages(general)).filter((m) => m.content.includes("concord://attach/")).length, 0, "nothing goes out short of a picture");

    step("Retry");
    broken = false;
    prepared = 0;
    await row.getByRole("button", { name: "Retry" }).click();
    const m = await alice.waitForMessage(general, (x) => x.content.endsWith("Five, one of them stubborn"), { timeout: 60_000 });
    assert.deepEqual(widths(m), WIDTHS);
    assert.equal(prepared, 1, "only the one that failed was sent again");
  });
}
