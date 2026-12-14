// No letter-spacing inside Arabic. Arabic letters join, and tracking spaces
// each one apart: WebKit (the Linux and Apple builds) breaks every joined word
// open, a theme pack's tracking or a label's 0.04em included. Text that may be
// Arabic wears data-cursive or sits in a .bidi-ln, and app.css zeroes the
// tracking there; English keeps its tracking. ARABIC_SHOTS=<dir> saves the
// screenshot.
import path from "node:path";
import { test } from "../harness.mjs";

const GUILD = "مجلس الأصدقاء";
const AR = "**مرحبا** بكم في كونكورد";
const VOWELLED = "بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ";
const EN = "**hello** and welcome to Concord";

// The computed tracking, in px, of the first element matching `sel` inside the
// message body holding `text`.
async function spacing(page, text, sel) {
  return page.evaluate(
    ({ text, sel }) => {
      const body = [...document.querySelectorAll(".msg .body")].find((b) => b.textContent.includes(text));
      const el = body && (sel ? body.querySelector(sel) : body);
      if (!el) return null;
      const v = getComputedStyle(el).letterSpacing;
      return v === "normal" ? 0 : parseFloat(v);
    },
    { text, sel },
  );
}

test("Arabic text carries no letter-spacing; English keeps it", async ({ world, assert, step, shot }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: GUILD, members: [alice] });
  const ch = g.allChannels[0];
  for (const t of [AR, VOWELLED, EN]) await alice.send(ch.id, t);
  const a = await alice.open();
  await a.openChannel(ch.name, GUILD);
  const { page } = a;
  await a.waitForMessage("welcome to Concord");

  step("a theme with wide tracking");
  await page.evaluate(() => document.documentElement.style.setProperty("--tracking", "0.1em"));

  step("English keeps the tracking, bold included");
  assert.ok((await spacing(page, "welcome to Concord", null)) > 0.5, "English lost the theme's tracking");
  assert.ok((await spacing(page, "welcome to Concord", "strong")) > 0, "English bold lost its 0.01em");

  step("the Arabic message has none, in its bold and in its line");
  assert.equal(await spacing(page, "كونكورد", "strong"), 0);
  assert.equal(await spacing(page, "كونكورد", ".bidi-ln"), 0);
  assert.equal(await spacing(page, "كونكورد", null), 0);
  assert.equal(await spacing(page, "الرَّحِيمِ", null), 0);

  step("an Arabic guild name in the sidebar header: none, though the rule asks for -0.01em");
  const head = await page.evaluate((name) => {
    const el = [...document.querySelectorAll(".ph-name")].find((n) => n.textContent.includes(name));
    return el && { cursive: el.hasAttribute("data-cursive"), ls: getComputedStyle(el).letterSpacing, dir: getComputedStyle(el).direction };
  }, GUILD);
  assert.ok(head, "no sidebar header with the guild name");
  assert.ok(head.cursive, "the Arabic guild name is not marked data-cursive");
  assert.ok(head.ls === "normal" || parseFloat(head.ls) === 0, `guild name tracking ${head.ls}`);
  // Right to left, so a long name loses its end to the ellipsis, not its start.
  assert.equal(head.dir, "rtl");

  await shot(a, "feed");
  if (process.env.ARABIC_SHOTS) await page.screenshot({ path: path.join(process.env.ARABIC_SHOTS, "tracking-feed.png") });
});
