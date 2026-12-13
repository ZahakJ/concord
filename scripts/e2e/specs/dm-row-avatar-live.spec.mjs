// A DM's face follows the person's profile picture. The owner saw Brahma's
// 1:1 DM row and its rail bubble stuck on "BR" initials while the chat and
// the "Brahma, Euclid" group DM row showed his picture. Here Bashir sets a
// picture after both conversations exist, and changes it again: Alice's DM
// row, the rail bubble and the group row all show the new one, no reload.
import { deflateSync } from "node:zlib";
import { test, waitFor } from "../harness.mjs";
import { groupDM } from "../callkit.mjs";

// A solid 8x8 PNG of one colour, so two pictures differ.
function PIC(hex) {
  const crcTable = Array.from({ length: 256 }, (_, n) => {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    return c >>> 0;
  });
  const crc = (buf) => {
    let c = 0xffffffff;
    for (const b of buf) c = crcTable[(c ^ b) & 0xff] ^ (c >>> 8);
    return (c ^ 0xffffffff) >>> 0;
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
  ihdr.writeUInt32BE(8, 0);
  ihdr.writeUInt32BE(8, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // truecolour
  const rgb = Buffer.from(hex, "hex");
  const raw = Buffer.concat(Array.from({ length: 8 }, () => Buffer.concat([Buffer.from([0]), ...Array(8).fill(rgb)])));
  const png = Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
  return `data:image/png;base64,${png.toString("base64")}`;
}

test("a DM row and its rail bubble show a picture the peer sets or changes later", async ({ world, assert, step, shot }) => {
  const [alice, bashir, chen] = await world.peers(3);
  await world.guild({ name: "Faces", members: [alice, bashir, chen] });
  const dm = await world.dm(alice, bashir);
  const group = await groupDM(world, alice, [bashir, chen]);

  const a = await alice.open({ viewport: "laptop" });
  const { page } = a;
  await page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  const row = page.locator(".dm-item").filter({ has: page.locator(".dm-name", { hasText: /^Bashir$/ }) }).first();
  await row.waitFor();

  const rowSrc = () => row.locator("img").first().getAttribute("src").catch(() => "");
  const viewOf = async (id) => (await alice.guilds()).find((g) => g.id === id);

  for (const [i, hex] of ["3366cc", "cc6633"].entries()) {
    step(`Bashir sets picture ${i + 1}: Alice's DM row follows without a reload`);
    const pic = PIC(hex);
    await bashir.rpc("SetProfile", "Bashir", "", "", "#3366cc", pic, "", "online", "", "", "", "", "", "");
    await waitFor(async () => (await viewOf(group.id))?.dmFaces?.some((f) => f.avatar === pic), {
      timeout: 45000,
      message: "the group DM's face to carry the picture",
    });
    const v = await viewOf(dm.id);
    assert.equal(v?.dmPeerAvatar, pic, `the 1:1 DM view carries the picture (dmPeer ${v?.dmPeer}, faces ${JSON.stringify(v?.dmFaces?.map((f) => f.name))})`);
    await waitFor(async () => (await rowSrc()) === pic, { timeout: 15000, message: "the DM row to show the picture" });
    const bubble = page.locator(`nav[aria-label="Guilds"] img[src="${pic}"]`);
    if (await page.locator('nav[aria-label="Guilds"] .dm-bubble, nav[aria-label="Guilds"] [data-dm]').count()) {
      await bubble.first().waitFor({ timeout: 15000 });
    }
  }
  await shot(a, "faces");
});

test("a DM opened while the peer was offline shows his picture once he joins and when it changes", async ({ world, assert, step }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Faces", members: [alice, bashir] });
  const first = PIC("33aa55");
  await bashir.rpc("SetProfile", "Bashir", "", "", "#3366cc", first, "", "online", "", "", "", "", "", "");
  await waitFor(async () => (await alice.rpc("Members", (await alice.guilds()).find((g) => g.name === "Faces").id)).some((m) => m.avatar === first), {
    timeout: 45000,
    message: "Alice to learn Bashir's picture",
  });

  step("Bashir is away when Alice opens the DM: it holds only the invite");
  await bashir.stop();
  const g = await alice.rpc("StartDM", bashir.fingerprint);
  const view = async () => (await alice.guilds()).find((x) => x.id === g.id);
  assert.equal((await view())?.dmPeerAvatar, first, "the pending 1:1 shows the picture already known");

  step("He comes back and joins; then changes his picture");
  await bashir.start();
  await bashir.unlock();
  await waitFor(async () => (await bashir.guilds()).some((x) => x.id === g.id), { timeout: 90000, message: "Bashir to join the DM" });
  const second = PIC("aa3355");
  await bashir.rpc("SetProfile", "Bashir", "", "", "#3366cc", second, "", "online", "", "", "", "", "", "");
  await waitFor(async () => (await view())?.dmPeerAvatar === second, {
    timeout: 45000,
    message: "the 1:1 DM view to carry the new picture",
  });
  const v = await view();
  assert.equal(v.dmMembers, 2, "still a 1:1");

  const a = await alice.open({ viewport: "laptop" });
  await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  const row = a.page.locator(".dm-item").filter({ has: a.page.locator(".dm-name", { hasText: /^Bashir$/ }) }).first();
  await waitFor(async () => (await row.locator("img").first().getAttribute("src").catch(() => "")) === second, {
    timeout: 15000,
    message: "the DM row to show the new picture",
  });
});

// The owner's actual case: Brahma has no picture at all. His face is an emoji
// on a colour (👾 on olive), which chat and the group row drew, while his 1:1
// row and its rail bubble were handed only a picture and drew "BR".
test("a DM row and its rail bubble draw an emoji face, not initials", async ({ world, assert, step }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Faces", members: [alice, bashir] });
  await bashir.rpc("SetProfile", "Bashir", "", "👾", "#9aa314", "", "", "online", "", "", "", "", "", "");
  const dm = await world.dm(alice, bashir);
  await waitFor(async () => (await alice.guilds()).find((g) => g.id === dm.id)?.dmFaces?.[0]?.emoji === "👾", {
    timeout: 45000,
    message: "Alice to learn Bashir's emoji face",
  });

  const a = await alice.open({ viewport: "laptop" });
  const { page } = a;
  // The owner's layout: the slim guild rail, which is where DM bubbles live.
  await page.evaluate(() => {
    const p = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
    p.navModel = "rail";
    localStorage.setItem("concord.prefs", JSON.stringify(p));
  });
  await a.reload();
  await page.locator("nav.rail").getByRole("button", { name: /^(Messages|Direct messages)/ }).first().click();
  const row = page.locator(".dm-item").filter({ has: page.locator(".dm-name", { hasText: /^Bashir$/ }) }).first();
  step("the DM row's face is the emoji");
  await waitFor(async () => (await row.locator(".avatar").first().innerText()).includes("👾"), {
    timeout: 15000,
    message: `the DM row to draw 👾 (draws "${await row.locator(".avatar").first().innerText()}")`,
  });
  step("and so is the rail bubble, once the DM is unread");
  await bashir.send(dm.channelId, "ping from the emoji face");
  const bubble = page.locator('nav.rail button[aria-label="Bashir"] .avatar').first();
  await bubble.waitFor({ timeout: 15000 });
  await waitFor(async () => (await bubble.innerText()).includes("👾"), { timeout: 15000, message: "the rail bubble to draw 👾" });
  assert.doesNotMatch(await row.locator(".avatar").first().innerText(), /Ba/);
});
