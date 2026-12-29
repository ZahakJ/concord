// The Media tab of a channel with many pictures and videos: every tile ends
// in a picture or a clear state ("Not reachable", "Tap to load") within a few
// seconds, never a shimmer that runs forever, through a fast scroll, a close
// and a reopen; a video tile is never a loading shimmer; a picture nobody
// holds says so; and the gallery's fetches all finish (none left in flight).
//
// Tiles used to draw only what the feed or the viewer had already decrypted:
// in a channel of more pictures than the feed had shown (or than its cache of
// 30 kept), the rest shimmered forever even once they were on this device.
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { test, sleep } from "../harness.mjs";

const CRC = Array.from({ length: 256 }, (_, n) => {
  let c = n;
  for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  return c >>> 0;
});
function crc32(buf) {
  let c = 0xffffffff;
  for (const b of buf) c = CRC[(c ^ b) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}
function chunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const td = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(td));
  return Buffer.concat([len, td, crc]);
}
// A solid-colour PNG, so each picture is distinct and tiny.
function png(w, h, rgb) {
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) raw.set(rgb, y * (w * 3 + 1) + 1 + x * 3);
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", zlib.deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}
const dataUrl = (buf, mime = "image/png") => `data:${mime};base64,${buf.toString("base64")}`;
const COLOURS = [[200, 60, 60], [60, 160, 80], [60, 90, 200], [220, 180, 40]];

// Sends a captioned picture over RPC and returns the stored message.
async function sendPicture(peer, channelId, i, w = 320, h = 240) {
  await peer.rpc("SendAttachment", channelId, dataUrl(png(w, h, COLOURS[i % COLOURS.length])), w, h, "", false, "", "", `pic ${i}`, "");
  return peer.waitForMessage(channelId, (m) => m.content.includes(`pic ${i}`));
}


const tiles = (page) => page.locator('[data-testid="gallery-scroll"] .tile');

async function openMediaTab(app) {
  const page = app.page;
  if (!(await page.locator('aside[aria-label="Inspector"]').count())) {
    await page.getByRole("button", { name: "Members, pins and files" }).click();
  }
  await page.locator('aside[aria-label="Inspector"]').getByRole("tab", { name: "Media" }).click();
  await page.locator('[data-testid="gallery-scroll"]').waitFor();
}

// Every mounted tile on screen: settled (a picture, or a stated outcome) or
// still waiting.
const unsettled = (page) =>
  page.evaluate(() => {
    const sc = document.querySelector('[data-testid="gallery-scroll"]');
    const box = sc.getBoundingClientRect();
    const out = [];
    for (const t of sc.querySelectorAll(".tile")) {
      const r = t.getBoundingClientRect();
      if (r.bottom <= box.top || r.top >= box.bottom) continue;
      const img = t.querySelector("img");
      const done = (img && img.complete && img.naturalWidth > 0) || t.querySelector(".state:not(:has(.spin))") || t.querySelector(".ph");
      if (!done || t.classList.contains("wait") && !img) out.push(t.getAttribute("aria-label") || t.dataset.k);
    }
    return out;
  });

test("a channel of 40+ pictures and videos: every tile settles, none shimmers forever", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Album", members: [alice, bashir] });
  const ch = g.allChannels[0];

  step("Alice posts 44 pictures, 4 videos and one picture nobody holds");
  for (let i = 0; i < 44; i++) {
    const rgb = [(i * 53) % 256, (i * 97) % 256, (i * 151) % 256];
    await alice.rpc("SendAttachment", ch.id, dataUrl(png(96, 72, rgb)), 96, 72, "", false, "", "", `pic ${i}`, "");
  }
  const mp4 = Buffer.from("\0\0\0\x18ftypisom\0\0\x02\0isomiso2" + "V".repeat(64), "latin1");
  for (let i = 0; i < 4; i++) await alice.rpc("SendFileAsIs", ch.id, dataUrl(Buffer.concat([mp4, Buffer.from([i])]), "video/mp4"), `clip${i}.mp4`, "", "", "");
  const ghost = "e".repeat(64);
  await alice.rpc("SendMessage", ch.id, `![image](concord://attach/v1/${ghost}/${"A".repeat(75)}/png/96x72)`, "", "");
  await waitFor(async () => (await bashir.messages(ch.id)).length >= 49, { timeout: 90000, message: "all 49 messages at Bashir" });

  const b = await bashir.open({ viewport: { width: 1280, height: 800 } });
  await b.openChannel(ch.name, "Album");
  const page = b.page;

  const settle = async (when) => {
    await waitFor(async () => (await unsettled(page)).length === 0, { timeout: 30000, message: `${when}: every tile on screen settled` });
  };
  const sc = page.locator('[data-testid="gallery-scroll"]');

  step("the Media tab: every tile on screen settles");
  await openMediaTab(b);
  await settle("first open");

  step("a fast scroll to the end and back");
  for (const y of [400, 1200, 99999, 600, 0]) {
    await sc.evaluate((e, y) => (e.scrollTop = y), y);
    await page.waitForTimeout(60);
  }
  await sc.evaluate((e) => (e.scrollTop = e.scrollHeight));
  await settle("at the end");
  await sc.evaluate((e) => (e.scrollTop = 0));
  await settle("back at the top");

  step("the viewer: ten pictures in a row each show or say why not");
  await sc.evaluate((e) => (e.scrollTop = 0));
  await page.locator('[data-testid="gallery-scroll"] .tile img').first().click();
  const dlg = page.locator('[role="dialog"][aria-label="Image viewer"]');
  await dlg.waitFor();
  for (let i = 0; i < 10; i++) {
    await waitFor(
      async () => (await dlg.locator(".mv-spin").count()) === 0 && ((await dlg.locator("img.mv-media").count()) > 0 || (await dlg.locator(".mv-msg").count()) > 0),
      { timeout: 20000, message: `viewer item ${i + 1} shows a picture or says why not` },
    );
    await page.keyboard.press("ArrowRight");
  }
  await page.keyboard.press("Escape");
  await dlg.waitFor({ state: "detached" });

  step("the picture nobody holds says so");
  await sc.evaluate((e) => (e.scrollTop = 0));
  await waitFor(async () => (await page.locator('[data-testid="gallery-scroll"] .tile .state', { hasText: "Not reachable" }).count()) >= 1, {
    timeout: 60000,
    message: "the missing picture's tile says it is not reachable",
  });

  step("videos are never a loading shimmer");
  const videoWait = await page.evaluate(() => [...document.querySelectorAll('[data-testid="gallery-scroll"] .tile.wait .ph')].length);
  assert.equal(videoWait, 0, "a video tile shimmering");

  step("close and reopen: still settled, and no fetch left in flight");
  await page.locator('aside[aria-label="Inspector"]').getByRole("tab", { name: "Members" }).click().catch(() => {});
  await openMediaTab(b);
  await settle("reopened");
  await waitFor(() => page.evaluate(() => (globalThis.__concordMediaFetches ?? -1) === 0), { timeout: 30000, message: "the gallery's fetches all finished" });
}, { timeout: 300000 });

// The viewer used to stop at what the grid had loaded (120 items): only a
// scroll of the grid asked for more. And it held a place in the list, so a
// picture that arrived while it was open changed the one on screen.
test("the Media tab's viewer walks past the first page and keeps its picture when the list changes", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Longroll", members: [alice, bashir] });
  const ch = g.allChannels[0];
  const N = 130;

  step(`Alice posts ${N} pictures`);
  const post = (i) => alice.rpc("SendAttachment", ch.id, dataUrl(png(96, 72, [(i * 53) % 256, (i * 97) % 256, (i * 151) % 256])), 96, 72, "", false, "", `roll ${i}.`, `roll ${i}.`, "");
  for (let i = 1; i <= N; i++) await post(i);
  await waitFor(async () => (await bashir.rpc("MediaCounts", ch.id)).visual === N, { timeout: 120000, message: `all ${N} pictures at Bashir` });

  const b = await bashir.open({ viewport: { width: 1280, height: 800 } });
  await b.openChannel(ch.name, "Longroll");
  const page = b.page;
  await openMediaTab(b);
  await page.locator('[data-testid="gallery-scroll"] .tile').first().click();
  const dlg = page.locator('[role="dialog"][aria-label="Image viewer"]');
  await dlg.waitFor();
  const pill = () => dlg.locator(".mv-top-start .mv-pill").first().innerText();
  const desc = () => dlg.locator(".mv-desc").innerText();
  await waitFor(async () => (await desc()) === `roll ${N}.`, { message: "the newest picture first" });
  assert.equal(await pill(), "1 of 120+", "the counter says there is more than what is loaded");

  step("a picture arrives while the viewer is on the second one: it stays on it");
  await page.keyboard.press("ArrowRight");
  await waitFor(async () => (await desc()) === `roll ${N - 1}.`, { message: "the second picture" });
  await post(N + 1);
  await waitFor(async () => (await pill()).startsWith("3 of "), { timeout: 30000, message: "the new picture to join in front" });
  assert.equal(await desc(), `roll ${N - 1}.`, "the same picture on screen");

  step("that picture is deleted: the next older one takes its place");
  const gone = (await bashir.messages(ch.id)).find((m) => m.content.includes(`roll ${N - 1}.`));
  await alice.rpc("DeleteMessage", ch.id, gone.id);
  await waitFor(async () => (await desc()) === `roll ${N - 2}.`, { timeout: 30000, message: "the next older picture" });

  step("on to the very first picture, without touching the grid");
  // At the pace of somebody looking: each picture is drawn before the next.
  let whole = 0; // the place at which the rest of the list had arrived
  for (let i = N - 3; i >= 1; i--) {
    await page.keyboard.press("ArrowRight");
    await waitFor(async () => (await desc()) === `roll ${i}.` && (await dlg.locator("img.mv-media").count()) === 1, { timeout: 10000, message: `picture ${i}` });
    const p = await pill();
    if (!whole && !p.endsWith("+")) whole = parseInt(p, 10);
  }
  step(`the second page was there at picture ${whole}`);
  assert.ok(whole > 50 && whole < 110, `the next page comes before the end is reached (at ${whole})`);
  assert.equal(await pill(), `${N} of ${N}`, "the whole history, and the counter says so");
  assert.ok(await dlg.getByRole("button", { name: "Next" }).isDisabled(), "nothing older");
  await waitFor(async () => (await dlg.locator("img.mv-media").count()) === 1, { timeout: 20000, message: "the first picture drawn" });

  step("back works, and Escape closes");
  await page.keyboard.press("ArrowLeft");
  await waitFor(async () => (await desc()) === "roll 2.", { message: "one newer" });
  await page.keyboard.press("Escape");
  await dlg.waitFor({ state: "detached" });
  assert.equal(b.errors.length, 0, `page errors: ${b.errors.join(" | ")}`);
}, { timeout: 300000 });
