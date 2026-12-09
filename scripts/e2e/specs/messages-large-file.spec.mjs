// A 100 MiB file goes from one person's message box to another's device,
// through the large-file path (internal/app/largefile.go, filexfer.go): the
// composer streams it to the core ("Preparing"), the message carries a v2
// token, the receiver's card downloads it on a tap, shows its progress, and
// ends "Downloaded" with the same bytes the sender picked; the sender's card
// then says who has it. LARGE_FILE_MIB changes the size (2048 for the design's
// 2 GiB run).
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const MIB = 1024 * 1024;
const SIZE = (Number(process.env.LARGE_FILE_MIB) || 100) * MIB;

// A file of SIZE random bytes written in 4 MiB pieces, and its SHA-256.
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

test(
  "a 100 MiB file reaches a friend through the card",
  async ({ world, assert, step, waitFor, shot, log, sleep }) => {
    const [alice, bashir] = await world.peers(2);
    const g = await world.guild({ name: "Big files", members: [alice, bashir] });
    const general = g.channels.general;
    const file = path.join(world.dir, "holiday-footage.zip");
    const sum = bigFile(file);

    const a = await alice.open();
    const b = await bashir.open();
    await a.openChannel("general", "Big files");
    await b.openChannel("general", "Big files");

    step("the composer prepares it in the core, not in the page");
    const t0 = Date.now();
    await a.attach(file);
    const chip = a.page.locator(".att-large");
    await chip.waitFor();
    await waitFor(async () => /Ready to send/.test(await chip.innerText()), { timeout: 120_000, message: "the file to be prepared" });
    const prepared = Date.now() - t0;
    await shot(a, "composer ready");
    await a.composer().press("Enter");
    const sent = await alice.waitForMessage(general, (m) => m.content.includes("concord://file/v2/"), { timeout: 60_000 });
    assert.ok(sent.content.includes("\nLarge file. Update Concord to open it."), "the old-peer line rides after the token");

    step("the receiver's card offers the download, and the line is not shown");
    const card = b.page.locator(".lf").filter({ hasText: "holiday-footage.zip" });
    await card.waitFor({ timeout: 60_000 });
    assert.equal(await card.getAttribute("data-phase"), "idle");
    assert.match(await card.innerText(), /Download 100\.0 MB|Download 100 MB/);
    assert.equal(await b.page.getByText("Large file. Update Concord to open it.").count(), 0, "a build that knows the token drops the line");
    await shot(b, "card before download");

    step("one tap downloads it, with progress, to completion");
    const t1 = Date.now();
    await card.getByRole("button", { name: "Download" }).click();
    await waitFor(async () => (await card.getAttribute("data-phase")) === "ready", { timeout: 180_000, interval: 100, message: "the download to finish" });
    const pulled = Date.now() - t1;
    await shot(b, "card downloaded");
    log(`prepare ${prepared} ms; download ${pulled} ms (${((SIZE / MIB) / (pulled / 1000)).toFixed(0)} MiB/s through the UI)`);

    step("the bytes are the sender's");
    const token = sent.content.match(/\[file\]\(concord:\/\/file\/v2\/[^)\s]+\)/)[0];
    const ticket = await bashir.rpc("FileReadTicket", general, token);
    const res = await fetch(`http://127.0.0.1:${bashir.port}/files/read?t=${ticket}`);
    assert.equal(res.status, 200);
    const h = crypto.createHash("sha256");
    for await (const piece of res.body) h.update(piece);
    assert.equal(h.digest("hex"), sum, "the downloaded file differs");

    step("the sender's card says who has it");
    const own = a.page.locator(".lf").filter({ hasText: "holiday-footage.zip" });
    await waitFor(async () => (await own.getAttribute("data-phase")) === "delivered", { timeout: 30_000, message: "the sender's card to say delivered" });
    assert.match(await own.innerText(), /Delivered to Bashir/);
    await shot(a, "sender delivered");

    step("both themes, desktop and phone");
    const theme = (page, t) =>
      page.evaluate((t) => {
        const p = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
        p.theme = t;
        localStorage.setItem("concord.prefs", JSON.stringify(p));
      }, t);
    for (const t of ["light", "dark"]) {
      for (const viewport of ["desktop", "phone"]) {
        const app = await bashir.open({ viewport, colorScheme: t });
        await theme(app.page, t);
        await app.reload();
        // A phone reopens the conversation it was in.
        const lf = app.page.locator(".lf").first();
        if (!(await lf.isVisible().catch(() => false))) await app.openChannel("general", "Big files");
        await lf.waitFor();
        await sleep(900); // the ring's fill animates in
        await shot(app, `receiver ${viewport} ${t}`);
        await app.close();
      }
    }
  },
  { timeout: 600_000 },
);
