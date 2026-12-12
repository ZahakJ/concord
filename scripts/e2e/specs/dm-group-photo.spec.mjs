// A group DM's photo: one member picks a picture, crops it, and every other
// member's list shows that photo in place of the member collage. Removing it
// brings the collage back everywhere.
import zlib from "node:zlib";
import { test } from "../harness.mjs";

// A 96×96 PNG with a diagonal indigo-to-gold ramp, built here so the spec
// carries no binary fixture.
function rampPNG(n = 96) {
  const raw = Buffer.alloc((n * 3 + 1) * n);
  for (let y = 0; y < n; y++) {
    raw[y * (n * 3 + 1)] = 0;
    for (let x = 0; x < n; x++) {
      const t = (x + y) / (2 * n);
      const o = y * (n * 3 + 1) + 1 + x * 3;
      raw[o] = Math.round(40 + t * 200);
      raw[o + 1] = Math.round(30 + t * 150);
      raw[o + 2] = Math.round(120 - t * 80);
    }
  }
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(zlib.crc32(td) >>> 0);
    return Buffer.concat([len, td, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(n, 0);
  ihdr.writeUInt32BE(n, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", zlib.deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

test("a group photo set by one member shows for the others", async ({ world, assert, step, waitFor, sleep, shot }) => {
  const [alice, bashir, chen] = await world.peers(3);
  await world.guild({ name: "Hub", members: [alice, bashir, chen] });
  for (const [p, q] of [[alice, bashir], [alice, chen]]) await p.rpc("VerifyFingerprint", q.fingerprint);
  const group = await alice.rpc("CreateGroupDM", [bashir.fingerprint, chen.fingerprint]);
  await alice.rpc("RenameDM", group.id, "Kiln crew");
  const iconOf = async (p) => (await p.guilds()).find((g) => g.id === group.id)?.icon || "";
  await waitFor(async () => (await bashir.guilds()).some((g) => g.id === group.id && g.name === "Kiln crew"), {
    timeout: 60000,
    message: "Bashir to have the named group",
  });

  step("Alice opens the group's menu and picks a photo");
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Kiln crew");
  const row = a.page.locator(".dm-item", { hasText: "Kiln crew" }).first();
  assert.equal(await row.locator(".collage.photo").count(), 0, "no photo yet: the member collage");
  await row.click({ button: "right" });
  await a.page.getByRole("menuitem", { name: "Change group photo" }).click();
  const dialog = a.page.getByRole("dialog");
  await dialog.getByText("Give the group a face of its own").waitFor();
  await sleep(400); // the dialog's entrance
  await shot(a, "group photo dialog empty");
  await dialog.locator('input[type="file"]').setInputFiles({ name: "kiln.png", mimeType: "image/png", buffer: rampPNG() });
  await dialog.getByTestId("group-photo-crop").waitFor();
  await shot(a, "group photo crop");
  await dialog.getByRole("button", { name: "Save photo" }).click();
  await dialog.waitFor({ state: "detached" });

  step("Alice's list shows the photo, and so do Bashir's and Chen's");
  await waitFor(async () => (await row.locator(".collage.photo img").count()) === 1, { message: "the photo in Alice's list" });
  const mine = await iconOf(alice);
  assert.match(mine, /^data:image\/(png|jpeg);base64,/, "a square data URI was stored");
  await waitFor(async () => (await iconOf(bashir)) === mine && (await iconOf(chen)) === mine, {
    timeout: 60000,
    message: "the photo to reach Bashir and Chen",
  });
  const b = await bashir.open({ viewport: "desktop" });
  await b.openDM("Kiln crew");
  const bRow = b.page.locator(".dm-item", { hasText: "Kiln crew" }).first();
  await waitFor(async () => (await bRow.locator(".collage.photo img").getAttribute("src").catch(() => "")) === mine, {
    message: "Bashir's list to draw the photo",
  });
  const size = await bRow.locator(".collage.photo").boundingBox();
  assert.ok(size && Math.abs(size.width - size.height) < 1, "the photo is square like the collage it replaces");
  await shot(b, "group photo in bashir's list");

  step("light theme and the phone layout draw it too");
  await b.page.evaluate(() => {
    const p = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
    p.theme = "light";
    localStorage.setItem("concord.prefs", JSON.stringify(p));
  });
  await b.reload();
  await b.openDM("Kiln crew");
  await b.page.locator(".dm-item", { hasText: "Kiln crew" }).first().locator(".collage.photo img").waitFor();
  await shot(b, "group photo light");
  const c = await chen.open({ viewport: "phone" });
  await c.page.getByRole("button", { name: /^Messages/ }).first().click();
  await waitFor(async () => (await c.page.locator(".collage.photo img").count()) > 0, {
    timeout: 30000,
    message: "Chen's phone to draw the photo",
  });
  await shot(c, "group photo phone");

  step("Bashir removes it, and the collage comes back for Alice");
  const bRow2 = b.page.locator(".dm-item", { hasText: "Kiln crew" }).first();
  await bRow2.click({ button: "right" });
  await b.page.getByRole("menuitem", { name: "Change group photo" }).click();
  const bDialog = b.page.getByRole("dialog");
  await bDialog.getByText("Everyone in the group sees this photo.").waitFor();
  await sleep(400);
  await shot(b, "group photo dialog set");
  await bDialog.getByRole("button", { name: "Remove photo" }).click();
  await bDialog.waitFor({ state: "detached" });
  await waitFor(async () => (await iconOf(alice)) === "", { timeout: 60000, message: "the removal to reach Alice" });
  await waitFor(async () => (await row.locator(".collage.photo").count()) === 0 && (await row.locator(".collage .cell").count()) > 0, {
    message: "Alice's list back to the collage",
  });
});
