// A line of mixed Arabic and English reads the way most of its letters do.
// "ميزان for a scale app is honestly elite" is an English sentence that opens
// with an Arabic word; the first-strong rule (unicode-bidi: plaintext) laid it
// out right to left, the Arabic pushed to the far right and the English read
// backwards around it. The feed and the composer both use the majority now.
// BIDI_SHOTS=<dir> saves the screenshots.
import path from "node:path";
import { test } from "../harness.mjs";

const LINES = {
  arabic: "مرحبا بكم في كونكورد",
  english: "hello and welcome to Concord",
  arabicFirst: "ميزان for a scale app is honestly elite",
  englishInside: "هذا التطبيق اسمه Concord وهو رائع جدا",
};
const MULTI = `${LINES.arabicFirst}\n${LINES.englishInside}\nplain English line`;

// How each line of a rendered body is laid out, as the browser computed it:
// the direction of the isolate around the line where there is one, else the
// body's own paragraph direction for that line, measured by where its first
// and last letters were painted.
async function lineDirs(page, text) {
  return page.evaluate((text) => {
    const body = [...document.querySelectorAll(".msg .body")].find((b) => b.textContent.includes(text.split("\n")[0]));
    if (!body) return null;
    const spans = [...body.querySelectorAll(".bidi-ln")];
    return {
      isolates: spans.map((s) => getComputedStyle(s).direction),
      text: body.textContent,
    };
  }, text);
}

// Where the Arabic word sits within its line: its left edge against the
// line's English. An LTR line starts with it on the left.
async function arabicFirstLeftOfEnglish(page) {
  return page.evaluate((line) => {
    const body = [...document.querySelectorAll(".msg .body")].find((b) => b.textContent.trim() === line);
    const node = [...body.querySelectorAll("*"), body]
      .flatMap((el) => [...el.childNodes])
      .find((n) => n.nodeType === 3 && n.textContent.includes("ميزان"));
    const r = document.createRange();
    const at = node.textContent.indexOf("ميزان");
    r.setStart(node, at);
    r.setEnd(node, at + 5);
    const ar = r.getBoundingClientRect();
    const e = node.textContent.indexOf("elite");
    r.setStart(node, e);
    r.setEnd(node, e + 5);
    const en = r.getBoundingClientRect();
    return ar.left < en.left;
  }, LINES.arabicFirst);
}

test("mixed Arabic and English lines read the way most of their letters do", async ({ world, assert, step, shot, waitFor }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Bidi", members: [alice] });
  const ch = g.allChannels[0];
  for (const t of [LINES.arabic, LINES.english, LINES.arabicFirst, LINES.englishInside, MULTI]) await alice.send(ch.id, t);
  const a = await alice.open();
  await a.openChannel(ch.name, "Bidi");
  const { page } = a;
  await a.waitForMessage("plain English line");

  step("an Arabic word starting an English line: left to right, Arabic on the left");
  const first = await lineDirs(page, LINES.arabicFirst);
  assert.deepEqual(first.isolates, ["ltr"]);
  assert.ok(await arabicFirstLeftOfEnglish(page), "the Arabic word was not at the start of the line");

  step("an English word inside Arabic: right to left");
  assert.deepEqual((await lineDirs(page, LINES.englishInside)).isolates, ["rtl"]);

  step("pure Arabic: right to left; pure English: no isolate, left to right");
  assert.deepEqual((await lineDirs(page, LINES.arabic)).isolates, ["rtl"]);
  assert.deepEqual((await lineDirs(page, LINES.english)).isolates, []);

  step("multi-line mixed: each line its own way");
  const multi = await page.evaluate((first) => {
    const bodies = [...document.querySelectorAll(".msg .body")].filter((b) => b.textContent.includes(first));
    const b = bodies[bodies.length - 1];
    return [...b.querySelectorAll(".bidi-ln")].map((s) => getComputedStyle(s).direction);
  }, LINES.arabicFirst);
  assert.deepEqual(multi, ["ltr", "rtl"]);
  await shot(a, "feed");
  if (process.env.BIDI_SHOTS) await page.screenshot({ path: path.join(process.env.BIDI_SHOTS, "feed.png") });

  step("the composer: the mixed line takes left to right as it is typed");
  const box = a.composer();
  await box.fill(LINES.arabicFirst);
  await waitFor(async () => (await box.getAttribute("dir")) === "ltr", { message: "the draft is not left to right" });
  await box.fill(LINES.englishInside);
  await waitFor(async () => (await box.getAttribute("dir")) === "rtl", { message: "the Arabic draft is not right to left" });
  await box.fill(`${LINES.arabicFirst}\n${LINES.englishInside}`);
  await waitFor(async () => !(await box.getAttribute("dir")) && !(await box.getAttribute("style")), {
    message: `disagreeing lines did not go back to the per-line rule (dir=${await box.getAttribute("dir")} style=${await box.getAttribute("style")})`,
  });
  await box.fill(LINES.arabicFirst);
  await shot(a, "composer");
  if (process.env.BIDI_SHOTS) await page.screenshot({ path: path.join(process.env.BIDI_SHOTS, "composer.png") });
});
