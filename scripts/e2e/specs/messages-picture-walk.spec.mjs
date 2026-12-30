// A picture opened in the chat walks on into the conversation's older and
// newer pictures. The viewer used to know only the pictures of the message it
// was opened from, so with one picture a swipe did nothing; and it lived in
// the message's row, so it went when the row did.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");

// A solid-colour PNG, its colour made of its number.
function picture(i, w = 160, h = 120) {
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type, "ascii"), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(zlib.crc32(td));
    return Buffer.concat([len, td, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  const row = Buffer.concat([Buffer.from([0]), Buffer.concat(Array(w).fill(Buffer.from([(i * 53) % 256, (i * 97) % 256, (i * 151) % 256])))]);
  const png = Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", zlib.deflateSync(Buffer.concat(Array(h).fill(row)))),
    chunk("IEND", Buffer.alloc(0)),
  ]);
  return `data:image/png;base64,${png.toString("base64")}`;
}
const post = (peer, ch, i, spoiler = false) => peer.rpc("SendAttachment", ch, picture(i), 160, 120, "", spoiler, "", `walk ${i}.`, `walk ${i}.`, "");

// A gallery item's token, covered as a spoiler.
const coveredToken = (it) =>
  `![image](concord://attach/v2/${it.blobId}/${it.keys}/${it.subtype}/${it.w}x${it.h}/1//${Buffer.from(it.desc).toString("base64url")})`;

const viewer = (page) => {
  const dlg = page.locator('[role="dialog"][aria-label="Image viewer"]');
  return {
    dlg,
    desc: async () => ((await dlg.locator(".mv-desc").count()) ? dlg.locator(".mv-desc").innerText() : ""),
    drawn: async () => (await dlg.locator("img.mv-media").count()) === 1,
    counter: async () => {
      const t = await dlg.locator(".mv-top-start .mv-pill:not(.mv-zoom)").allInnerTexts();
      return t.find((x) => / of /.test(x)) || "";
    },
  };
};
const frame = (page, id, n = 0) => page.locator(`.msg[data-msg-id="${id}"] .frame.done`).nth(n);

test("a picture in the chat walks through the conversation, both ways", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Walk", members: [alice, bashir] });
  const ch = g.allChannels[0];

  step("40 pictures with a clip among them, chat that pushes them out of the feed, then more pictures and an album");
  for (let i = 1; i <= 40; i++) {
    await post(alice, ch.id, i);
    if (i === 20) {
      const mp4 = Buffer.from("\0\0\0\x18ftypisom\0\0\x02\0isomiso2" + "V".repeat(64), "latin1");
      await alice.rpc("SendFileAsIs", ch.id, `data:video/mp4;base64,${mp4.toString("base64")}`, "clip.mp4", "", "", "");
    }
  }
  for (let i = 0; i < 260; i++) await alice.sendRaw(ch.id, `chatter ${i}`);
  await post(alice, ch.id, 41);
  await post(alice, ch.id, 42, true);
  await post(alice, ch.id, 43);
  const msg = async (peer, i) => peer.waitForMessage(ch.id, (m) => m.content.includes(`walk ${i}.`), { timeout: 60000 });
  const tok = async (i) => (await msg(alice, i)).content.match(/!\[[^\]]*\]\([^)]+\)/)[0];
  await alice.sendRaw(ch.id, `${await tok(41)}\n${await tok(43)}\nthe album`);
  await post(alice, ch.id, 44);
  await msg(bashir, 44);
  await waitFor(async () => (await bashir.rpc("MediaCounts", ch.id)).visual === 47, { timeout: 90000, message: "every picture at Bashir" });
  // The first ones lie further back than Messages reads.
  const all = (await bashir.rpc("MediaPage", ch.id, 1, "", 100)).items;
  const ids = Object.fromEntries([2, 3, 4, 5, 44].map((i) => [i, all.find((it) => it.desc === `walk ${i}.`).messageId]));
  const album = (await bashir.waitForMessage(ch.id, (m) => m.content.includes("the album"))).id;

  const b = await bashir.open({ viewport: { width: 1280, height: 800 } });
  await b.openChannel(ch.name, "Walk");
  const page = b.page;
  const v = viewer(page);
  const at = (i) => waitFor(async () => (await v.desc()) === `walk ${i}.` && (await v.drawn()), { timeout: 20000, message: `picture ${i} on screen` });

  step("a message's own pictures first, in their order, then on");
  await frame(page, album, 1).click();
  await at(43);
  assert.equal(await v.counter(), "2 of 2", "the second of the message's two");
  await page.keyboard.press("ArrowLeft");
  await at(41);
  assert.equal(await v.counter(), "1 of 2");
  const next = v.dlg.getByRole("button", { name: "Next" });
  await page.keyboard.press("ArrowRight");
  await at(43);
  await waitFor(async () => !(await next.isDisabled()), { message: "a newer picture past the message" });
  await page.keyboard.press("ArrowRight");
  await at(44);
  assert.equal(await v.counter(), "", "one picture in its message: no count");
  assert.ok(await next.isDisabled(), "nothing newer");
  await page.keyboard.press("Escape");
  await v.dlg.waitFor({ state: "detached" });

  step("the row leaves the feed: the viewer stays");
  await frame(page, ids[44]).click();
  await at(44);
  await page.evaluate(() => (document.querySelector(".feed").scrollTop = 0));
  await waitFor(async () => (await page.locator(`.msg[data-msg-id="${ids[44]}"]`).count()) === 0, { message: "the row to leave" });
  await at(44);

  step("a covered picture stays covered on the way past");
  for (const i of [43, 41]) {
    await page.keyboard.press("ArrowLeft"); // the album
    await at(i);
  }
  await page.keyboard.press("ArrowLeft");
  await at(43);
  await page.keyboard.press("ArrowLeft");
  await v.dlg.getByRole("button", { name: "Show spoiler" }).waitFor();
  assert.equal(await v.desc(), "", "nor does its description tell");
  await page.keyboard.press("ArrowLeft");
  await at(41);

  step("on past the loaded feed to the first picture; the clip is not a stop");
  for (let i = 40; i >= 1; i--) {
    await page.keyboard.press("ArrowLeft");
    await at(i);
  }
  assert.ok(await v.dlg.getByRole("button", { name: "Previous" }).isDisabled(), "nothing older");

  step("the picture on screen is deleted: the next older one");
  await page.keyboard.press("ArrowRight");
  await at(2);
  await alice.rpc("DeleteMessage", ch.id, ids[2]);
  await at(1);
  await page.keyboard.press("ArrowRight");
  await at(3);

  step("an edit covers the picture on screen");
  await page.keyboard.press("ArrowRight");
  await at(4);
  await page.keyboard.press("ArrowRight");
  await at(5);
  await alice.rpc("EditMessage", ch.id, ids[5], coveredToken(all.find((it) => it.messageId === ids[5])), "");
  await v.dlg.getByRole("button", { name: "Show spoiler" }).waitFor();
  assert.equal(await v.desc(), "", "its description is covered too");
  await page.keyboard.press("ArrowLeft");
  await at(4);

  step("an edit takes the picture on screen out of its message: the next older one");
  await alice.rpc("EditMessage", ch.id, ids[4], "only words now", "");
  await at(3);

  step("Go to message");
  await v.dlg.getByRole("button", { name: "Go to message" }).click();
  await v.dlg.waitFor({ state: "detached" });
  await waitFor(async () => (await page.locator(`.msg[data-msg-id="${ids[3]}"]`).count()) === 1, { timeout: 30000, message: "its message in the feed" });
  assert.equal(b.errors.length, 0, `page errors: ${b.errors.join(" | ")}`);
}, { timeout: 300000 });

test("what changes while the older pictures are on their way counts when they arrive", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Late", members: [alice, bashir] });
  const ch = g.allChannels[0];
  for (const i of [1, 2, 3, 4]) await post(alice, ch.id, i);
  await waitFor(async () => (await bashir.rpc("MediaCounts", ch.id)).visual === 4, { timeout: 60000, message: "every picture at Bashir" });
  const all = (await bashir.rpc("MediaPage", ch.id, 1, "", 10)).items;
  const pic = (i) => all.find((it) => it.desc === `walk ${i}.`);
  const b = await bashir.open({ viewport: { width: 1280, height: 800 } });
  await b.openChannel(ch.name, "Late");
  await b.settled();
  const page = b.page;
  const v = viewer(page);
  const at = (i) => waitFor(async () => (await v.desc()) === `walk ${i}.` && (await v.drawn()), { timeout: 20000, message: `picture ${i} on screen` });
  let release;
  const held = new Promise((ok) => (release = ok));
  let read = 0;
  await page.route(/\/rpc$/, async (route) => {
    if (route.request().postDataJSON()?.method !== "MediaPage") return route.continue();
    const answer = await route.fetch(); // read now, handed over later
    read++;
    await held;
    await route.fulfill({ response: answer });
  });

  step("the older pictures are read, not yet here: one is deleted, one covered, and the one on screen");
  await frame(page, pic(4).messageId).click();
  await at(4);
  await waitFor(() => read > 0, { message: "the older pictures to be read" });
  await alice.rpc("DeleteMessage", ch.id, pic(3).messageId);
  await alice.rpc("EditMessage", ch.id, pic(2).messageId, coveredToken(pic(2)), "");
  await alice.rpc("EditMessage", ch.id, pic(4).messageId, coveredToken(pic(4)), "");
  await v.dlg.getByRole("button", { name: "Show spoiler" }).waitFor();
  await waitFor(async () => (await frame(page, pic(3).messageId).count()) === 0, { message: "the deleted picture to leave the feed" });
  await page.locator(`.msg[data-msg-id="${pic(2).messageId}"] .spoiler-tag`).waitFor();
  release();

  step("none comes back as it was");
  await waitFor(async () => !(await v.dlg.getByRole("button", { name: "Previous" }).isDisabled()), { message: "older pictures to join" });
  await v.dlg.getByRole("button", { name: "Show spoiler" }).click();
  await at(4);
  await page.keyboard.press("ArrowLeft");
  await v.dlg.getByRole("button", { name: "Show spoiler" }).waitFor();
  assert.equal(await v.desc(), "", "the covered one tells nothing");
  await page.keyboard.press("ArrowLeft");
  await at(1);
  assert.equal(b.errors.length, 0, `page errors: ${b.errors.join(" | ")}`);
});

// Runs in the page before the app's first script: its event streams, to speak on.
function keepStreams() {
  const Real = window.EventSource;
  window.__streams = [];
  window.EventSource = class extends Real {
    constructor(...a) {
      super(...a);
      window.__streams.push(this);
    }
  };
}

test("the viewer follows a body replaced without an edit, and closes when events were lost", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Lost", members: [alice] });
  const ch = g.allChannels[0];
  for (const i of [1, 2, 3]) await post(alice, ch.id, i);
  const msgs = {};
  for (const i of [1, 2, 3]) msgs[i] = await alice.waitForMessage(ch.id, (m) => m.content.includes(`walk ${i}.`));
  const a = await alice.open({ viewport: { width: 1280, height: 800 }, init: keepStreams });
  await a.openChannel(ch.name, "Lost");
  await a.settled();
  const page = a.page;
  const v = viewer(page);
  const at = (i) => waitFor(async () => (await v.desc()) === `walk ${i}.` && (await v.drawn()), { timeout: 20000, message: `picture ${i} on screen` });
  const say = (name, data) =>
    page.evaluate(([n, d]) => window.__streams.at(-1).dispatchEvent(new MessageEvent(n, { data: d })), [name, JSON.stringify(data)]);
  const openLast = async () => {
    await frame(page, msgs[3].id).click();
    await at(3);
    await waitFor(async () => !(await v.dlg.getByRole("button", { name: "Previous" }).isDisabled()), { message: "older pictures to join" });
  };

  step("a body replaced and not marked as edited: its picture goes");
  await openLast();
  await page.keyboard.press("ArrowLeft");
  await at(2);
  assert.ok(!msgs[2].edited, "not an edited message");
  await say("message", { ...msgs[2], channelId: ch.id, content: "the author's own words" });
  await at(1);
  await page.keyboard.press("Escape");
  await v.dlg.waitFor({ state: "detached" });

  step("an event that changes nothing leaves the picture");
  await openLast();
  await say("message", { ...msgs[1], channelId: ch.id });
  await page.waitForTimeout(300);
  await at(3);

  step("the core dropped events for this page");
  await say("events-lost", null);
  await v.dlg.waitFor({ state: "detached" });

  step("the stream came back after a gap");
  await openLast();
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true })));
  await v.dlg.waitFor({ state: "detached" });
  assert.equal(a.errors.length, 0, `page errors: ${a.errors.join(" | ")}`);
});

test("phone: a swipe right in the chat's viewer goes to the older picture", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Shared", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  for (const i of [1, 2, 3]) await post(alice, dm.channelId, i);
  const last = await bashir.waitForMessage(dm.channelId, (m) => m.content.includes("walk 3."), { timeout: 60000 });
  const b = await bashir.open({ viewport: "phone" });
  await b.openDM("Alice");
  await b.settled();
  const page = b.page;
  const v = viewer(page);
  const at = (i) => waitFor(async () => (await v.desc()) === `walk ${i}.` && (await v.drawn()), { timeout: 20000, message: `picture ${i} on screen` });
  await frame(page, last.id).tap();
  await at(3);
  await waitFor(async () => !(await v.dlg.getByRole("button", { name: "Previous" }).isDisabled()), { message: "older pictures to join" });
  await page.waitForTimeout(500);
  const cdp = (b.cdp ||= await b.ctx.newCDPSession(page));
  const touch = (type, x) => cdp.send("Input.dispatchTouchEvent", { type, touchPoints: x === undefined ? [] : [{ x, y: 420, id: 0 }] });
  const swipe = async (from, to) => {
    await touch("touchStart", from);
    for (let k = 1; k <= 8; k++) {
      await touch("touchMove", from + ((to - from) * k) / 8);
      await page.waitForTimeout(16);
    }
    await touch("touchEnd");
  };
  step("right for older, left for newer");
  await swipe(90, 320);
  await at(2);
  await page.waitForTimeout(500);
  await swipe(90, 320);
  await at(1);
  await page.waitForTimeout(500);
  await swipe(320, 90);
  await at(2);
  assert.equal(b.errors.length, 0, `page errors: ${b.errors.join(" | ")}`);
});

test("the walk goes from live pictures into the imported archive and back", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Benzene", members: [alice] });
  const dir = path.join(alice.home, "..", "walk-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  const general = (await alice.rpc("Guilds")).find((x) => x.id === g.id).channels.find((c) => c.name === "general");
  await post(alice, general.id, 1);
  const live = await alice.waitForMessage(general.id, (m) => m.content.includes("walk 1."));
  const page1 = await alice.rpc("MediaPage", general.id, 1, "", 50);
  const old = page1.items.filter((it) => it.archived && it.kind === 1);
  assert.ok(old.length >= 1, "the archive has a picture in general");

  const a = await alice.open({ viewport: { width: 1280, height: 800 } });
  await a.openChannel("general", "Benzene");
  const page = a.page;
  const v = viewer(page);
  const prev = v.dlg.getByRole("button", { name: "Previous" });
  const next = v.dlg.getByRole("button", { name: "Next" });

  step("from the live picture back into the archive");
  await frame(page, live.id).click();
  await waitFor(async () => (await v.desc()) === "walk 1.", { message: "the live picture" });
  await waitFor(async () => !(await prev.isDisabled()), { message: "an older picture" });
  for (let i = 0; i < old.length; i++) {
    await page.keyboard.press("ArrowLeft");
    await waitFor(async () => (await v.dlg.locator(".mv-sender").innerText()) === old[i].senderName, { message: `archived picture ${i + 1}` });
  }
  assert.ok(await prev.isDisabled(), "the archive's first picture");
  await page.keyboard.press("Escape");
  await v.dlg.waitFor({ state: "detached" });

  step("opened from the archived message, forward to the live one");
  await page.locator(".msg.arc .frame.done").first().click();
  await v.dlg.waitFor();
  await waitFor(async () => !(await next.isDisabled()), { message: "a newer picture" });
  for (let i = 0; i < old.length && (await v.desc()) !== "walk 1."; i++) {
    await page.keyboard.press("ArrowRight");
    await page.waitForTimeout(400);
  }
  assert.equal(await v.desc(), "walk 1.", "the live picture, from the archive");
  assert.equal(a.errors.length, 0, `page errors: ${a.errors.join(" | ")}`);
}, { timeout: 240000 });
