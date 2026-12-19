// A file of a gigabyte and more goes from one desktop to another twice: once
// from the message box, with the sender dropping off mid-download and coming
// back, so the receiver resumes where it stopped instead of starting again;
// and once as an attachment on a new forum post, which used to refuse
// anything over 25 MB. Both arrive with the sender's bytes. LARGE_FILE_MIB
// sets the size (1100 by default, over the 1 GiB line); throughput is logged.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const MIB = 1024 * 1024;
const SIZE = (Number(process.env.LARGE_FILE_MIB) || 1100) * MIB;

function bigFile(file) {
  const h = crypto.createHash("sha256");
  const fd = fs.openSync(file, "w");
  const piece = Buffer.alloc(4 * MIB);
  for (let done = 0; done < SIZE; done += piece.length) {
    crypto.randomFillSync(piece);
    const n = Math.min(piece.length, SIZE - done);
    fs.writeSync(fd, piece, 0, n);
    h.update(piece.subarray(0, n));
  }
  fs.closeSync(fd);
  return h.digest("hex");
}

async function readSum(peer, channelId, token) {
  const ticket = await peer.rpc("FileReadTicket", channelId, token);
  const res = await fetch(`http://127.0.0.1:${peer.port}/files/read?t=${ticket}`);
  if (res.status !== 200) throw new Error(`read ${res.status}`);
  const h = crypto.createHash("sha256");
  for await (const piece of res.body) h.update(piece);
  return h.digest("hex");
}

const tokenOf = (m) => m.content.match(/\[file\]\(concord:\/\/file\/v2\/[^)\s]+\)/)[0];

test(
  "a gigabyte file survives the sender dropping off, and goes on a forum post",
  async ({ world, assert, step, waitFor, log, shot }) => {
    const [alice, bashir] = await world.peers(2);
    const g = await world.guild({ name: "Big files", members: [alice, bashir], channels: [{ name: "board", type: "forum" }] });
    const general = g.channel("general");
    const file = path.join(world.dir, "season-footage.bin");
    const sum = bigFile(file);

    let a = await alice.open();
    const b = await bashir.open();
    await a.openChannel("general", "Big files");
    await b.openChannel("general", "Big files");

    step(`Alice prepares and sends ${SIZE / MIB} MiB from the message box`);
    const t0 = Date.now();
    await a.attach(file);
    const chip = a.page.locator(".att-large");
    await waitFor(async () => /Ready to send/.test(await chip.innerText()), { timeout: 900_000, interval: 500, message: "the file to be prepared" });
    log(`prepare ${Date.now() - t0} ms (${(SIZE / MIB / ((Date.now() - t0) / 1000)).toFixed(0)} MiB/s into the store)`);
    await a.composer().press("Enter");
    const sent = await alice.waitForMessage(general, (m) => m.content.includes("concord://file/v2/"), { timeout: 60_000 });
    const token = tokenOf(sent);

    step("Bashir starts the download; Alice drops off partway");
    const card = b.page.locator(".lf").filter({ hasText: "season-footage.bin" });
    await card.waitFor({ timeout: 60_000 });
    const t1 = Date.now();
    await card.getByRole("button", { name: "Download" }).click();
    let at = 0;
    await waitFor(
      async () => {
        const st = await bashir.rpc("LargeFileStatus", token);
        at = st?.chunks ? st.have / st.chunks : 0;
        return at >= 0.3;
      },
      { timeout: 600_000, interval: 100, message: "the download to reach 30%" },
    );
    const before = await bashir.rpc("LargeFileStatus", token);
    await a.close();
    await alice.stop();
    log(`Alice stopped at ${before.have}/${before.chunks} chunks (${Math.round((100 * before.have) / before.chunks)}%)`);
    await waitFor(async () => !(await bashir.rpc("LargeFileStatus", token))?.complete, { timeout: 5000, message: "the download to be incomplete" });
    await shot(b, "sender gone");
    const held = await bashir.rpc("LargeFileStatus", token);
    assert.ok(held.have >= before.have && held.have < held.chunks, `the chunks so far are kept: ${JSON.stringify(held)}`);

    step("Alice comes back; the download goes on from where it stopped");
    await alice.start();
    await alice.unlock();
    a = await alice.open();
    const resumedFrom = (await bashir.rpc("LargeFileStatus", token)).have;
    // The card resumes by itself when the sender is back; a press is what a
    // person would do if it did not.
    await waitFor(
      async () => {
        const st = await bashir.rpc("LargeFileStatus", token);
        if (st?.complete) return true;
        if (!st?.downloading) {
          const btn = card.getByRole("button", { name: /^(Resume|Download)$/ });
          if (await btn.count()) await btn.first().click().catch(() => {});
        }
        return false;
      },
      { timeout: 900_000, interval: 1000, message: "the download to finish after Alice is back" },
    );
    const took = Date.now() - t1;
    assert.ok(resumedFrom >= before.have, "nothing was thrown away on the way back");
    const got = await readSum(bashir, general, token);
    log(`message box: ${SIZE} bytes, ${took} ms wall with the outage (${(SIZE / MIB / (took / 1000)).toFixed(1)} MiB/s); resumed from chunk ${resumedFrom}`);
    log(`sha256 sent ${sum}  received ${got}`);
    assert.equal(got, sum, "the resumed download differs from the file sent");
    await shot(b, "resumed and done");

    step("Alice puts the same file on a new forum post");
    await a.openChannel("general", "Big files");
    await a.page.getByRole("button", { name: "board" }).first().click();
    await a.page.getByRole("button", { name: "New post" }).first().click();
    await a.page.getByPlaceholder("What's this post about?").fill("The season's footage");
    await a.page.getByPlaceholder("Start the discussion…").fill("All of it, uncut.");
    await a.dialog().locator('input[type="file"]').setInputFiles(file);
    const pchip = a.dialog().locator(".chip.file");
    await pchip.waitFor({ timeout: 60_000 });
    assert.equal(await a.page.getByText("File too large (max 25 MB)").count(), 0, "no 25 MB refusal");
    await waitFor(async () => !/Preparing/.test(await pchip.innerText()), { timeout: 900_000, interval: 500, message: "the post's file to be prepared" });
    await shot(a, "post with a gigabyte file");
    await a.dialog().getByRole("button", { name: /^(Post|Create post|Publish)$/ }).first().click();
    let postMsg = null;
    let postCh = "";
    await waitFor(
      async () => {
        const view = (await bashir.guilds()).find((x) => x.id === g.id);
        for (const c of view?.channels || []) {
          if (c.parent !== g.channel("board")) continue;
          const m = (await bashir.messages(c.id)).find((x) => x.content.includes("concord://file/v2/"));
          if (m) {
            postMsg = m;
            postCh = c.id;
            return true;
          }
        }
        return false;
      },
      { timeout: 180_000, interval: 1000, message: "the post's attachment to reach Bashir" },
    );
    const ptoken = tokenOf(postMsg);
    const t2 = Date.now();
    await bashir.rpc("DownloadLargeFile", postCh, ptoken);
    await waitFor(async () => (await bashir.rpc("LargeFileStatus", ptoken))?.complete, { timeout: 900_000, interval: 250, message: "the post's file to download" });
    const pt = Date.now() - t2;
    const pgot = await readSum(bashir, postCh, ptoken);
    log(`forum post: ${SIZE} bytes in ${pt} ms (${(SIZE / MIB / (pt / 1000)).toFixed(1)} MiB/s)`);
    log(`sha256 sent ${sum}  received ${pgot}`);
    assert.equal(pgot, sum, "the post's file differs from the file sent");
    fs.rmSync(file, { force: true });
  },
  { timeout: 3_600_000 },
);
