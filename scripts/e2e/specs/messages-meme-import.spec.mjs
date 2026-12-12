// The meme editor's own templates: a pack imported from a .zip lands in the
// data directory, shows in the gallery, and is still there after the core
// restarts — which is the whole point, since release builds bundle none and
// an update replaces everything except the data directory. Removing them
// takes the gallery back to the bring-your-own card with its import hint.
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { test } from "../harness.mjs";

// A stored (uncompressed) zip, enough for a test pack.
function zipStore(entries) {
  const locals = [];
  const centrals = [];
  let offset = 0;
  for (const { name, data } of entries) {
    const n = Buffer.from(name);
    const crc = zlib.crc32(data);
    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt32LE(crc, 14);
    local.writeUInt32LE(data.length, 18);
    local.writeUInt32LE(data.length, 22);
    local.writeUInt16LE(n.length, 26);
    const central = Buffer.alloc(46);
    central.writeUInt32LE(0x02014b50, 0);
    central.writeUInt16LE(20, 4);
    central.writeUInt16LE(20, 6);
    central.writeUInt32LE(crc, 16);
    central.writeUInt32LE(data.length, 20);
    central.writeUInt32LE(data.length, 24);
    central.writeUInt16LE(n.length, 28);
    central.writeUInt32LE(offset, 42);
    locals.push(local, n, data);
    centrals.push(central, n);
    offset += 30 + n.length + data.length;
  }
  const cd = Buffer.concat(centrals);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(entries.length, 8);
  end.writeUInt16LE(entries.length, 10);
  end.writeUInt32LE(cd.length, 12);
  end.writeUInt32LE(offset, 16);
  return Buffer.concat([...locals, cd, end]);
}

async function pngIn(page, colour) {
  const b64 = await page.evaluate((c) => {
    const cv = Object.assign(document.createElement("canvas"), {
      width: 120,
      height: 90,
    });
    const x = cv.getContext("2d");
    x.fillStyle = c;
    x.fillRect(0, 0, 120, 90);
    return cv.toDataURL("image/png").split(",")[1];
  }, colour);
  return Buffer.from(b64, "base64");
}

async function openMeme(app) {
  const box = app.composer();
  await box.fill("/meme");
  await box.press("Enter");
  const gallery = app.page.locator('[aria-label="Meme editor"]');
  await gallery.waitFor({ timeout: 15000 });
  return gallery;
}

test("an imported template pack shows in the gallery and survives a restart", async ({
  world,
  assert,
  step,
  waitFor,
  shot,
}) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Memes", members: [alice] });
  const general = g.allChannels[0];
  let app = await alice.open({ viewport: "laptop" });
  await app.openChannel(general.name, "Memes");

  step("no templates: the bring-your-own card stays, with the import hint");
  let gallery = await openMeme(app);
  await gallery.getByText("Your own image").waitFor();
  await gallery.getByText("Got a template pack?").waitFor();

  step(
    "import a .zip: two pictures, a manifest naming one, and junk the core drops",
  );
  const red = await pngIn(app.page, "#c33");
  const blue = await pngIn(app.page, "#33c");
  const manifest = JSON.stringify([
    { file: "red_square.png", label: "Angry square", tags: ["mad", "red"] },
  ]);
  const zip = zipStore([
    { name: "pack/red_square.png", data: red },
    { name: "pack/blue_box.png", data: blue },
    { name: "pack/manifest.json", data: Buffer.from(manifest) },
    { name: "pack/readme.txt", data: Buffer.from("hello") },
    { name: "pack/fake.png", data: Buffer.from("<svg onload=alert(1)>") },
  ]);
  const file = path.join(alice.home, "..", "pack.zip");
  fs.writeFileSync(file, zip);
  await app.page
    .locator('input[aria-label="Import a template pack"]')
    .setInputFiles(file);
  await app.page
    .locator(".t-text", { hasText: "Added 2 templates · 2 files skipped" })
    .waitFor({ timeout: 15000 });
  await gallery.getByText("Angry square").waitFor();
  await gallery.getByText("blue box").waitFor();
  await waitFor(
    async () => (await gallery.locator(".card .thumb img").count()) === 2,
    {
      message: "both thumbnails to load",
    },
  );
  assert.equal(
    await gallery.getByText("Got a template pack?").count(),
    0,
    "the hint goes once there are templates",
  );
  const dir = path.join(alice.home, "memes");
  assert.deepEqual(fs.readdirSync(dir).sort(), [
    "blue_box.png",
    "manifest.json",
    "red_square.png",
  ]);
  await shot(app, "gallery with the imported pack");

  step(
    "search finds an imported template by its tag; opening it loads the editor",
  );
  await gallery.getByLabel("Search templates").fill("mad");
  await gallery.getByText("Angry square").click();
  await app.page.locator('[aria-label="Meme editor"] canvas').waitFor();

  step("the core restarts; the templates are still there");
  await app.close();
  await alice.restart();
  app = await alice.open({ viewport: "laptop" });
  await app.openChannel(general.name, "Memes");
  gallery = await openMeme(app);
  await gallery.getByText("Angry square").waitFor({ timeout: 15000 });
  await gallery.getByText("blue box").waitFor();
  const listed = await alice.rpc("UserMemes");
  assert.deepEqual(
    listed.map((t) => t.file),
    ["red_square.png", "blue_box.png"],
  );

  step("remove all: two steps, then back to the bring-your-own card");
  await gallery
    .getByRole("button", { name: "Remove all my templates" })
    .click();
  await gallery.getByRole("button", { name: "Remove 2?" }).click();
  await gallery.getByText("Got a template pack?").waitFor({ timeout: 15000 });
  assert.equal(fs.existsSync(dir), false, "the folder is gone");
});
