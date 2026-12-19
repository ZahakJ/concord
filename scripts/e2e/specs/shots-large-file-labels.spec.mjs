// Pictures of the two places that say how large a file can be: the "+" menu's
// file row (its hint) and the drop screen over the feed. SHOTS_OUT is the
// folder; SHOTS_TAG names the build ("before", "after"). Without SHOTS_OUT
// it does nothing.
import path from "node:path";
import { test } from "../harness.mjs";

const out = process.env.SHOTS_OUT || "";
const tag = process.env.SHOTS_TAG || "build";

test("the file size the app promises, in pictures", async ({ world, step }) => {
  if (!out) {
    step("SHOTS_OUT unset: nothing to do");
    return;
  }
  const [alice] = await world.peers(1, { names: ["Alice"] });
  await world.guild({ name: "Big files", members: [alice] });
  const a = await alice.open();
  await a.openChannel("general", "Big files");

  step("the drop screen");
  await a.page.evaluate(() => {
    const dt = new DataTransfer();
    dt.items.add(new File(["x"], "x.bin"));
    document.querySelector('[role="log"][aria-label="Messages"]').dispatchEvent(new DragEvent("dragenter", { dataTransfer: dt, bubbles: true }));
  });
  const card = a.page.locator(".drop-card");
  await card.waitFor({ timeout: 10000 });
  await card.screenshot({ path: path.join(out, `drop-screen-${tag}.png`) });
  await a.page.evaluate(() => {
    document.querySelector('[role="log"][aria-label="Messages"]').dispatchEvent(new DragEvent("dragleave", { bubbles: true }));
  });
  await a.page.keyboard.press("Escape");

  step("the + menu's file row and its hint");
  await a.page.getByRole("button", { name: "Add to your message" }).click();
  const row = a.page.locator('[title^="Up to 5 MB"], [title^="Any file up to"]').first();
  await row.waitFor({ timeout: 10000 });
  const hint = await row.getAttribute("title");
  await row.hover();
  // The hint is a native tooltip, which a screenshot does not show: it is
  // drawn beside the row for the picture, in the page's own type.
  await a.page.evaluate((t) => {
    const el = document.querySelector(`[title="${t}"]`);
    const r = el.getBoundingClientRect();
    const tip = document.createElement("div");
    tip.textContent = t;
    tip.style.cssText = `position:fixed;left:${r.left}px;top:${r.bottom + 6}px;padding:4px 8px;border-radius:6px;background:var(--bg-3,#222);color:var(--text,#eee);font:13px system-ui;z-index:99999`;
    document.body.appendChild(tip);
  }, hint);
  const box = await row.boundingBox();
  await a.page.screenshot({ path: path.join(out, `file-row-hint-${tag}.png`), clip: { x: Math.max(0, box.x - 12), y: Math.max(0, box.y - 12), width: 320, height: box.height + 56 } });
});
