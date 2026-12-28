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

// The Android app as far as its photo pickers go: the plugins are played here,
// their copies are answered by the page's own route, each after ms.
async function androidPage(world, files, ms) {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Photos", members: [alice] });
  const a = await alice.open({ viewport: { width: 412, height: 915 }, mobile: true, unlock: false });
  await a.ctx.addInitScript(
    ({ port, token }) => {
      const on = {};
      const listen = (name, fn) => ((on[name] = fn), Promise.resolve({ remove() {} }));
      window.__native = (name, ev) => on[name](ev);
      const quiet = async () => ({});
      window.Capacitor = {
        getPlatform: () => "android",
        convertFileSrc: (p) => `/__copy${p}`,
        Plugins: {
          App: { addListener: () => ({ remove() {} }), getLaunchUrl: quiet },
          ConcordCore: { start: async () => ({ port, token }), addListener: listen, releaseShared: quiet, pickMedia: async () => ({ files: window.__picks }), setBackDepth: quiet },
          ConcordPicker: { available: async () => ({ embedded: true }), addListener: listen, open: quiet, show: quiet, hide: quiet, close: quiet, prime: quiet, cover: quiet, deselect: quiet },
        },
      };
    },
    { port: Number(new URL(alice.url).port), token: alice.token },
  );
  await a.ctx.route("**/__copy/*", async (route) => {
    const n = Number(new URL(route.request().url()).pathname.split("/").pop());
    await new Promise((r) => setTimeout(r, ms));
    await route.fulfill({ contentType: "image/png", body: fs.readFileSync(files[n]) });
  });
  await a.unlock();
  await a.openChannel("general", "Photos");
  return { alice, a, general: g.channels.general };
}
const copy = (n) => ({ path: `/${n}`, name: `p${n}.png`, type: "image/png", size: 1000 });

test("five from the phone's photo picker: Send does not wait for them to be read", async ({ world, assert, step, waitFor, shot }) => {
  const files = photos(world.dir, 5);
  const { alice, a, general } = await androidPage(world, files, 0);
  await slowReads(a.page, 2500);

  step("five taps in the picker, their copies made at once");
  await a.page.evaluate(
    (picks) => {
      const key = (n) => `pick-key-number-${n}`;
      picks.forEach((_, n) => window.__native("picking", { key: key(n), kind: "image" }));
      picks.forEach((f, n) => window.__native("picked", { key: key(n), files: [f] }));
    },
    [0, 1, 2, 3, 4].map(copy),
  );
  await waitFor(async () => (await a.page.locator(".chips [role=listitem] img").count()) === 5, { timeout: 2000, message: "a card with its picture for each, before any is read" });
  await a.composer().fill("Five from the phone");
  await a.page.getByRole("button", { name: "Send", exact: true }).click();
  await waitFor(async () => (await a.page.locator(".pmsg .ptile").count()) === 5, { timeout: 1500, message: "the message with all five in the chat" });
  assert.equal(await a.composer().inputValue(), "", "the box is free");
  await shot(a, "five from the phone picker, after send");
  const m = await alice.waitForMessage(general, (x) => x.content.endsWith("Five from the phone"), { timeout: 60_000 });
  assert.deepEqual(widths(m), WIDTHS, "one message, in the order they were tapped");
});

// Composer holdSend, which the picker and the share sheet both use.
for (const via of ["the full photo picker", "the share sheet"]) {
  test(`Send pressed while ${via} still hands its files over: one message with all of them`, async ({ world, assert, step, waitFor }) => {
    const files = photos(world.dir, 3);
    const { alice, a, general } = await androidPage(world, files, 900);
    const picks = [0, 1, 2].map(copy);
    if (via === "the share sheet") await a.page.evaluate((files) => window.__native("shareIn", { files }), picks);
    else {
      await a.page.evaluate((files) => (window.__picks = files), picks);
      await a.page.evaluate(() => (window.__concordPickerForce = "fallback"));
      await a.page.locator(".composer .morebtn").click();
      await a.page.locator("#composer-dock").getByRole("button", { name: /^(Photos and videos|Open photos|Choose photos.*)$/ }).first().click();
    }
    await waitFor(async () => (await a.page.locator(".chips [role=listitem]").count()) >= 1, { message: "the first of them" });
    step("Send, with one of three in the tray");
    await a.composer().fill("All three");
    await a.composer().press("Enter");
    await a.page.waitForTimeout(200);
    if ((await a.composer().inputValue()) !== "") await a.page.getByRole("button", { name: "Send", exact: true }).click();
    const m = await alice.waitForMessage(general, (x) => x.content.endsWith("All three"), { timeout: 60_000 });
    assert.deepEqual(widths(m), WIDTHS.slice(0, 3), "none left behind in the tray");
    await waitFor(async () => (await a.page.locator(".chips [role=listitem]").count()) === 0, { message: "an empty tray" });
  });
}

test("the page goes away with a picture on its way: the words come back, and wait", async ({ world, assert, step, waitFor, shot }) => {
  const { alice, a, general } = await setup(world);
  const [one] = photos(world.dir, 1);
  await slowReads(a.page, 60_000);
  await a.attach(one);
  await a.composer().fill("Do not lose this");
  await a.composer().press("Enter");
  await a.page.locator(".pmsg").waitFor();
  a.page.on("dialog", (d) => d.accept());
  await a.page.evaluate(() => window.__concordPageStore?.flush?.());

  step("reload");
  await a.reload();
  await a.openChannel("general", "Photos");
  const row = a.page.locator(".pmsg.failed");
  await row.waitFor();
  await shot(a, "words back after a reload");
  const said = await row.innerText();
  assert.ok(said.includes("Do not lose this") && said.includes("picture with it is gone"), said);
  await a.page.waitForTimeout(1000);
  assert.equal((await alice.messages(general)).filter((m) => m.content.includes("Do not lose")).length, 0, "nothing went by itself");

  step("the words alone, because she says so");
  await row.getByRole("button", { name: "Send the words only" }).click();
  await alice.waitForMessage(general, "Do not lose this");
  await waitFor(async () => (await a.page.locator(".pmsg").count()) === 0, { message: "the row to settle" });
});

// A crash gives nothing back: the page's claim on the message stands until it
// lapses. Android rebuilds the page after one with the core still running.
test("the page crashes with a picture on its way: the words come back once its claim lapses", async ({ world, assert, step, waitFor }) => {
  const { alice, a, general } = await setup(world);
  const [one] = photos(world.dir, 1);
  await slowReads(a.page, 60_000);
  await a.attach(one);
  await a.composer().fill("Do not lose this");
  await a.composer().press("Enter");
  await a.page.locator(".pmsg").waitFor();
  // Less than the 300 ms the page's store gathers changes for: the row is
  // written as it is made, since a crash runs nothing on the way out.
  await a.page.waitForTimeout(150);
  const crashed = a.page.waitForEvent("crash");
  a.page.goto("chrome://crash").catch(() => {});
  await crashed;

  step("a new page a moment later, and a message from it");
  a.page = await a.ctx.newPage();
  await a.unlock();
  await a.openChannel("general", "Photos");
  await a.composer().fill("hello again");
  await a.composer().press("Enter");
  await alice.waitForMessage(general, "hello again");

  step("past the claim");
  const row = a.page.locator(".pmsg.failed");
  await row.waitFor({ timeout: 70_000 });
  const said = await row.innerText();
  assert.ok(said.includes("Do not lose this") && said.includes("picture with it is gone"), said);
  await a.composer().fill("and again");
  await a.composer().press("Enter");
  await alice.waitForMessage(general, "and again");
  await waitFor(async () => (await a.page.locator(".pmsg:not(.failed)").count()) === 0);
  assert.equal(await row.count(), 1, "still there");
  assert.equal((await alice.messages(general)).filter((m) => m.content.includes("Do not lose")).length, 0, "nothing went by itself");
});

// The core has the picture message from a page that never heard the answer. It
// lands either before the next page looks, or under that page's eyes.
for (const when of ["before the next page opens", "while the next page is open"]) {
  test(`a picture message lands ${when}, its own page gone: one message, and no row saying it did not go`, async ({ world, assert, step, waitFor }) => {
    const { alice, a, general } = await setup(world);
    let held = null;
    await a.page.route("**/rpc", (route) => {
      const req = route.request();
      if (!held && (req.postData() || "").includes('"SendAttachment"')) held = { body: req.postData(), type: req.headers()["content-type"] || "application/json" };
      else return route.continue();
    });
    const land = async () => {
      const r = await fetch(`${alice.url}/rpc`, { method: "POST", headers: { Authorization: `Bearer ${alice.token}`, "Content-Type": held.type }, body: held.body });
      const j = await r.json();
      assert.ok(!j.error, j.error);
    };
    await a.attach(...photos(world.dir, 1));
    await a.composer().fill("Went after all");
    await a.composer().press("Enter");
    await waitFor(() => held, { message: "the send to leave the page" });
    a.page.on("dialog", (d) => d.accept());

    step("the page goes, and the message lands");
    const row = a.page.locator(".pmsg");
    if (when.startsWith("before")) {
      await a.page.goto("about:blank");
      await land();
    }
    await a.reload();
    await a.openChannel("general", "Photos");
    if (when.startsWith("while")) {
      await a.page.locator(".pmsg.failed").waitFor();
      await land();
    }
    await a.page.locator(".msg, [data-mid]").filter({ hasText: "Went after all" }).first().waitFor();
    await waitFor(async () => (await row.count()) === 0, { message: "no row left waiting" });
    await a.page.waitForTimeout(1500);
    assert.equal(await row.count(), 0, "and none comes back");
    const got = (await alice.messages(general)).filter((m) => m.content.includes("Went after all"));
    assert.equal(got.length, 1);
    assert.deepEqual(widths(got[0]), [600], "with its picture");
  });
}

// The page stays; only the answer is lost.
test("a picture message whose answer is lost: one message, and no row saying it did not go", async ({ world, assert, waitFor }) => {
  const { alice, a, general } = await setup(world);
  let cut = 0;
  await a.page.route("**/rpc", async (route) => {
    if (cut || !(route.request().postData() || "").includes('"SendAttachment"')) return route.continue();
    cut++;
    await route.fetch();
    await route.abort("connectionreset");
  });
  await a.attach(...photos(world.dir, 1));
  await a.composer().fill("Got there");
  await a.composer().press("Enter");
  await waitFor(() => cut, { message: "the send to leave the page" });
  await alice.waitForMessage(general, (m) => m.content.includes("Got there"), { timeout: 30_000 });
  const row = a.page.locator(".pmsg");
  await waitFor(async () => (await row.count()) === 0, { message: "the row to go", timeout: 30_000 });
  await a.page.waitForTimeout(1500);
  assert.equal(await row.count(), 0, "and none comes back");
  const got = (await alice.messages(general)).filter((m) => m.content.includes("Got there"));
  assert.equal(got.length, 1);
  assert.deepEqual(widths(got[0]), [600], "with its picture");
});

test("a picture message discarded in one page is not shown by another that opens at once", async ({ world, assert, waitFor }) => {
  const { alice, a } = await setup(world);
  await a.page.route("**/rpc", (route) => ((route.request().postData() || "").includes('"SendAttachment"') ? route.fulfill({ json: { error: "the picture didn't arrive whole" } }) : route.continue()));
  await a.attach(...photos(world.dir, 1));
  await a.composer().fill("Better not");
  await a.composer().press("Enter");
  const row = a.page.locator(".pmsg.failed");
  await row.waitFor();
  const b = await alice.open();
  await b.openChannel("general", "Photos");
  await row.getByRole("button", { name: "Discard" }).click();
  await waitFor(async () => (await a.page.locator(".pmsg").count()) === 0);
  await b.reload();
  await b.openChannel("general", "Photos");
  await b.page.waitForTimeout(1500);
  assert.equal(await b.page.locator(".pmsg").count(), 0);
});

// A large file has no deadline while it uploads, so ending it is the person's.
test("Cancel on a large file still uploading: it is not sent, and nothing after it is held up", async ({ world, assert, step, waitFor, shot }) => {
  const { alice, a, general } = await setup(world);
  const big = path.join(world.dir, "holiday.zip");
  fs.writeFileSync(big, Buffer.alloc(30 * 1024 * 1024, 7));
  await slowLine(a, 100);
  await a.attach(big);
  await a.composer().fill("Changed my mind");
  await a.composer().press("Enter");
  const row = a.page.locator(".pmsg");
  const cancel = row.getByRole("button", { name: "Cancel" });
  await cancel.waitFor();
  await a.page.waitForTimeout(500);
  await shot(a, "a large file on its way, with Cancel");
  await cancel.click();
  await waitFor(async () => (await row.count()) === 0, { message: "the row to go" });

  step("the next message");
  await a.composer().fill("This one instead");
  await a.composer().press("Enter");
  await alice.waitForMessage(general, "This one instead", { timeout: 15_000 });
  await a.page.waitForTimeout(3000);
  assert.equal((await alice.messages(general)).filter((m) => m.content.includes("Changed my mind")).length, 0);
  assert.equal(await row.count(), 0);
});

// The first page renews nothing here, as one long hidden cannot in time.
test("a picture that failed in one page is not called gone in another, and Retry sends it", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Photos", members: [alice] });
  const a = await alice.open({
    init: () => {
      const every = window.setInterval;
      window.setInterval = (fn, ms, ...rest) => (ms === 15000 ? 0 : every(fn, ms, ...rest));
    },
  });
  await a.openChannel("general", "Photos");
  let broken = true;
  await a.page.route("**/rpc", (route) =>
    broken && (route.request().postData() || "").includes('"SendAttachment"') ? route.fulfill({ json: { error: "the picture didn't arrive whole" } }) : route.continue(),
  );
  await a.attach(...photos(world.dir, 1));
  await a.composer().fill("Still here");
  await a.composer().press("Enter");
  const row = a.page.locator(".pmsg.failed");
  await row.waitFor();
  await a.page.evaluate(() => window.__concordPageStore?.flush?.());

  step("another page, for longer than a claim lasts");
  const b = await alice.open();
  await b.openChannel("general", "Photos");
  await b.page.waitForTimeout(50_000);
  assert.equal(await b.page.locator(".pmsg").count(), 0, "the first page still has the picture");

  step("Retry in the first");
  broken = false;
  await row.getByRole("button", { name: "Retry" }).click();
  const m = await alice.waitForMessage(g.channels.general, (x) => x.content.endsWith("Still here"), { timeout: 30_000 });
  assert.deepEqual(widths(m), [600], "with its picture");
});

// Composer learnStaged, asked through the file's own load.
test("a document's note about its stored details survives a switch of conversation and a Retry", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1);
  await world.guild({ name: "Photos", members: [alice], channels: ["random"] });
  const a = await alice.open();
  await a.openChannel("general", "Photos");
  const pdf = path.join(world.dir, "minutes.pdf");
  fs.writeFileSync(pdf, "%PDF-1.4 tiny");
  const note = a.page.locator('[data-testid="as-is-note"]');

  step("away while it is read");
  await slowReads(a.page, 1200);
  await a.attach(pdf);
  await a.page.locator(".att-chip").waitFor();
  await a.openChannel("random", "Photos");
  await a.page.waitForTimeout(2000);
  assert.equal(await note.count(), 0);
  await a.openChannel("general", "Photos");
  await note.waitFor({ timeout: 10_000 });
  await a.page.getByRole("button", { name: "Remove attachment" }).click();
  await waitFor(async () => (await note.count()) === 0);

  step("a first read that fails, then Retry");
  await a.page.evaluate(() => {
    const read = FileReader.prototype.readAsDataURL;
    let n = 0;
    FileReader.prototype.readAsDataURL = function (blob) {
      if (n++) return read.call(this, blob);
      setTimeout(() => this.onerror(new Event("error")));
    };
  });
  await a.attach(pdf);
  await a.page.locator(".att-chip").getByRole("button", { name: "Retry" }).click();
  await note.waitFor({ timeout: 10_000 });
});

test("a spoiler set while a picture is read comes off, out loud, when it can only go as a file", async ({ world, assert, waitFor }) => {
  const { a } = await setup(world);
  const heic = path.join(world.dir, "face.heic");
  fs.writeFileSync(heic, Buffer.from("not a picture this browser can draw"));
  await a.page.evaluate(() => {
    const make = window.createImageBitmap;
    window.createImageBitmap = async (...args) => {
      await new Promise((r) => setTimeout(r, 1500));
      return make(...args);
    };
  });
  await a.page.locator('input[type="file"]').first().setInputFiles({ name: "face.heic", mimeType: "image/heic", buffer: fs.readFileSync(heic) });
  await a.page.getByRole("button", { name: "Mark as spoiler" }).click();
  await a.page.locator(".att-chip.spoilered").waitFor();
  await a.page.getByText("without its spoiler").and(a.page.locator(":not(.sr-only)")).first().waitFor();
  await waitFor(async () => (await a.page.locator(".att-chip.file").count()) === 1);
  assert.equal(await a.page.locator(".att-chip.spoilered").count(), 0, "the card does not promise what will not be sent");
});
