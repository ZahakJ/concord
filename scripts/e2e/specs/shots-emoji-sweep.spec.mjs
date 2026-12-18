// Before/after shots of the emoji sweep's three most visible changes: the
// feed's "Jump to latest" bar, the command palette's key hint, and a message
// link chip. Run once on the old build and once on the new with SHOTS_OUT and
// SHOTS_TAG (before|after). Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: emoji sweep", async ({ world, shot }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Amina", "Bashir"] });
  const g = await world.guild({ name: "Axioms", members: [alice, bashir] });
  const general = g.channel("general");
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const save = async (a, n, clip) => {
    await shot(a, `${n}-${tag}`);
    if (!out) return;
    fs.mkdirSync(out, { recursive: true });
    await a.page.screenshot({ path: path.join(out, `emoji-sweep-${n}-${tag}.png`), clip });
  };
  const pad = (r, w, h) => ({ x: Math.max(0, r.x - w), y: Math.max(0, r.y - h), width: r.width + 2 * w, height: r.height + 2 * h });

  const first = await alice.send(general, "the first line of a long thread");
  for (let i = 0; i < 40; i++) await alice.sendRaw(general, `line ${i} of the reading notes`);
  await alice.sendRaw(general, `the thread starts here: concord://msg/${general}/${first.id}`);

  const b = await bashir.open({ viewport: { width: 1280, height: 760 } });
  await b.openChannel("general", "Axioms");
  await b.waitForMessage("the thread starts here");
  await sleep(500);

  // 01: the message link chip.
  const chip = b.page.locator(".msg-link").last();
  await chip.waitFor();
  await save(b, "01", pad(await b.messageRow("the thread starts here").boundingBox(), 8, 6));

  // 02: the command palette's key hint.
  await b.page.keyboard.press("Control+k");
  const sw = b.page.locator(".switcher");
  await sw.waitFor();
  await sleep(400);
  await save(b, "02", pad(await sw.boundingBox(), 12, 12));
  await b.page.keyboard.press("Escape");
  await sleep(300);

  // 03: the "Jump to latest" bar over older messages.
  await b.page.locator(".feed").first().evaluate((el) => (el.scrollTop = 0));
  const bar = b.page.locator(".older-bar");
  await bar.waitFor({ timeout: 15000 });
  await sleep(500);
  await save(b, "03", pad(await bar.boundingBox(), 160, 40));
});
