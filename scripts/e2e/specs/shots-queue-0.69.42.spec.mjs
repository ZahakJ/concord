// Before | After pairs for the 0.69.42 cosmetics: the People line about bots
// when they are shown, the Media tab's count after a message is hidden, and an
// imported sticker whose name is a web address. SHOTS_OUT=<dir>; SHOTS_TAG=before
// on a build without the change, then after. Synthetic names only. Checks
// nothing: each change has its own unit test.
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";
import { PEOPLE, writePeopleExport } from "../fixtures/people-export.mjs";

function png(w, h, rgb) {
  const crc = (buf) => {
    let c = ~0;
    for (const b of buf) {
      c ^= b;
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
  const row = Buffer.concat([Buffer.from([0]), Buffer.alloc(w * 3).map((_, i) => rgb[i % 3])]);
  const raw = Buffer.concat(Array.from({ length: h }, () => row));
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}

test("queue 0.69.42: shots", async ({ world, step, waitFor, sleep }) => {
  const dir = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  if (!dir) return;
  const [amina, bashir] = await world.peers(2, { names: ["Amina", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [amina, bashir] });

  step("an export with a bot and a sticker named like an address");
  const ex = path.join(amina.home, "..", "queue-export");
  fs.mkdirSync(ex, { recursive: true });
  writePeopleExport(ex, PEOPLE);
  const file = fs.readdirSync(ex).find((f) => f.endsWith(".json"));
  const doc = JSON.parse(fs.readFileSync(path.join(ex, file), "utf8"));
  const last = doc.messages[doc.messages.length - 1];
  doc.messages.push({
    ...last,
    id: "1100000000000009999",
    timestamp: new Date(Date.parse(last.timestamp) + 60000).toISOString(),
    content: "",
    stickers: [{ id: "1300000000000000001", name: "https://stickers.example/wave", format: "Lottie", sourceUrl: "" }],
  });
  fs.writeFileSync(path.join(ex, file), JSON.stringify(doc));
  const job = await amina.rpc("ImportChatExport", g.id, ex, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await amina.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 180000, message: "the import" });

  const a = await amina.open({ viewport: "desktop", scale: 2 });
  await a.page.addStyleTag({ content: ".toasts { display: none !important; }" });
  await a.openChannel("general", "Benzene");

  step("the sticker line in the feed");
  const sticker = a.page.locator(".feed").getByText("[sticker:", { exact: false }).last();
  await sticker.waitFor({ timeout: 60000 });
  await sticker.scrollIntoViewIfNeeded();
  await sleep(800);
  await pairClip(a.page, {
    dir, name: "sticker-address-as-text", tag, region: sticker, pad: 40, mark: sticker,
    caption: "An imported sticker named like a web address: its name is plain text, not a link.",
  });

  step("People, bots shown");
  await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await a.dialog().locator("button.r-item", { hasText: /^\s*People\s*$/ }).first().click();
  await a.page.getByTestId("people-bots").waitFor({ timeout: 30000 });
  await a.page.getByTestId("people-bots-toggle").click();
  await sleep(600);
  await pairClip(a.page, {
    dir, name: "people-bots-shown", tag, region: a.page.getByTestId("people-bots"), pad: 24, mark: a.page.getByTestId("people-bots"),
    caption: "People with the bots shown: the line no longer says they are left out.",
  });
  await a.page.keyboard.press("Escape");
  await sleep(400);
  await a.page.keyboard.press("Escape");

  step("Media count after a hide");
  const gen = g.allChannels[0];
  const buf = png(320, 240, [60, 90, 200]);
  await amina.rpc("SendAttachment", gen.id, `data:image/png;base64,${buf.toString("base64")}`, 320, 240, "", false, "", "", "the picture", "");
  const pic = await amina.waitForMessage(gen.id, (m) => m.content.includes("the picture"));
  if (!(await a.page.locator('aside[aria-label="Inspector"]').count())) {
    await a.page.getByRole("button", { name: "Members, pins and files" }).click();
  }
  await a.page.locator('aside[aria-label="Inspector"]').getByRole("tab", { name: "Media" }).click();
  const count = a.page.locator(".gal-count");
  await waitFor(async () => /1 photo or video/.test(await count.innerText()), { timeout: 30000, message: "the count" });
  await amina.rpc("HideMessage", gen.id, pic.id);
  await sleep(2500);
  await pairClip(a.page, {
    dir, name: "media-count-after-hide", tag, region: a.page.locator('aside[aria-label="Inspector"] .insp-body'), pad: 8, mark: count,
    caption: "Media tab after the only picture's message is hidden: the count follows (before, it still said 1 photo).",
  });
  if (tag === "after") await stitchPairs(dir, a.page);
}, { timeout: 400000 });
