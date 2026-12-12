// A PDF's card fits the phone. The posted card was capped at 340px with no
// regard for the column it sat in, so on a phone (under 300px beside the
// avatar) a long name ran the card off the right edge. Staged (the chip and
// its options), replied to, and posted, small and large, at 360 and 412, in
// both themes: nothing the file puts on screen reaches past the viewport, and
// the name is cut with an ellipsis rather than pushing the card wider.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const LONG = "Quarterly-financial-statement-and-auditors-report-2026-final-revised.pdf";
const BIG = "Scanned_contract_signed_copy_with_all_appendices_A_through_F.pdf";

// Every visible element of the file's cards and the composer whose box ends
// past the viewport's right edge (or starts left of 0).
function overflowing(page) {
  return page.evaluate(() => {
    const sel = ".file-card, .file-card *, .lf, .lf *, .composer, .composer *";
    const out = [];
    for (const e of document.querySelectorAll(sel)) {
      if (e.closest('[aria-hidden="true"], [inert]')) continue;
      if (e.checkVisibility && !e.checkVisibility()) continue;
      const r = e.getBoundingClientRect();
      if (!r.width || !r.height) continue;
      // What shows: the box cut by every clipping ancestor (an ellipsized
      // name's text box is wider than its line, and that is the point).
      let left = r.left;
      let right = r.right;
      for (let p = e.parentElement; p; p = p.parentElement) {
        if (getComputedStyle(p).overflowX === "visible") continue;
        const q = p.getBoundingClientRect();
        left = Math.max(left, q.left);
        right = Math.min(right, q.right);
      }
      if (right <= left) continue;
      if (right > innerWidth + 0.5 || left < -0.5) {
        out.push(`${e.tagName.toLowerCase()}.${String(e.className).split(" ")[0]} [${Math.round(left)}, ${Math.round(right)}] > ${innerWidth}`);
      }
    }
    return out;
  });
}

test("phone: PDF cards fit the screen, staged, replied to and posted", async ({ world, assert, step, waitFor, shot }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Paperwork", members: [alice] });
  const ch = g.allChannels[0];
  const small = path.join(world.dir, LONG);
  fs.writeFileSync(small, "%PDF-1.4\n%%EOF\n" + "x".repeat(40000));
  const big = path.join(world.dir, BIG);
  fs.writeFileSync(big, Buffer.alloc(26 * 1024 * 1024 + 10));

  for (const [w, theme] of [
    [412, "dark"],
    [412, "light"],
    [384, "dark"],
    [360, "light"],
  ]) {
    const tag = `${w} ${theme}`;
    step(tag);
    const a = await alice.open({ viewport: { width: w, height: 860 }, mobile: true, colorScheme: theme });
    const { page } = a;
    await page.evaluate((t) => {
      const p = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
      p.theme = t;
      localStorage.setItem("concord.prefs", JSON.stringify(p));
    }, theme);
    await a.reload();
    // A phone reopens the last conversation; the first pass has none.
    const back = page.getByRole("button", { name: /^Back to (channels|messages)$/ });
    const tabs = page.locator('nav[aria-label="Sections"]');
    await waitFor(async () => (await back.isVisible()) || (await tabs.isVisible()), { message: "the phone shell up" });
    if (!(await back.isVisible())) await a.openChannel(ch.name, "Paperwork");
    await a.settled();
    const send = page.getByRole("button", { name: /^Send/ }).first();
    const fits = async (what) => {
      const o = await overflowing(page);
      assert.deepEqual(o, [], `${tag}: ${what} runs past the screen`);
    };

    step(`${tag}: the small PDF, staged and its options open`);
    await a.attach(small);
    const chip = page.locator(".chips .chip").first();
    await chip.waitFor();
    await chip.tap({ position: { x: 20, y: 44 } });
    await page.locator(".att-edit").first().waitFor();
    await fits("the staged PDF's options");
    if (w === 412) await shot(a, `${tag} staged options`);
    await send.tap();
    const card = page.locator(".file-card").filter({ hasText: "Quarterly" }).last();
    await card.waitFor();

    step(`${tag}: the posted card ellipsizes and fits`);
    const m = await card.evaluate((el) => {
      const r = el.getBoundingClientRect();
      const name = el.querySelector(".name");
      return {
        right: r.right,
        vw: innerWidth,
        cut: name.scrollWidth > name.clientWidth || /…|\.\.\./.test(name.textContent),
        ellipsis: getComputedStyle(name).textOverflow,
      };
    });
    assert.ok(m.right <= m.vw, `${tag}: the card ends at ${m.right}, past ${m.vw}`);
    assert.equal(m.ellipsis, "ellipsis");
    assert.ok(m.cut, `${tag}: the long name was shown whole`);
    await fits("the posted PDF");

    step(`${tag}: a large PDF, staged, then posted`);
    await a.attach(big);
    await waitFor(async () => (await page.locator(".chips .prep.ready").count()) > 0, { timeout: 60_000, message: "the large PDF prepared" });
    await page.locator(".chips .chip").first().tap({ position: { x: 20, y: 44 } });
    await page.locator(".att-edit").first().waitFor();
    await fits("the staged large PDF's options");
    await send.tap();
    await page.locator(".lf").filter({ hasText: "Scanned" }).last().waitFor({ timeout: 60_000 });
    await fits("the posted large PDF");

    step(`${tag}: replying to the PDF`);
    const row = page.locator(".msg[data-msg-id]").filter({ has: page.locator(".file-card") }).last();
    await row.scrollIntoViewIfNeeded();
    await a.longPress(row, { at: { x: 8, y: 8 } });
    await page.getByRole("menuitem", { name: "Reply", exact: true }).first().tap();
    const banner = page.locator(".composer .reply-banner").first();
    await banner.waitFor();
    await fits("the reply to a PDF");
    if (w === 412) {
      await page.waitForTimeout(400); // the banner's rise
      await shot(a, `${tag} posted and replying`);
    }
    await a.close();
  }
});
