// A name too long for its call tile ends in an ellipsis; its start is never
// cut. The full view's rail of people centred each name in a flex box, where
// text-overflow does nothing, so a long name overflowed both sides equally and
// was clipped at both ends: "omás Herrer" for Tomás Herrera.
import { test } from "../harness.mjs";
import { joinRoom, open } from "../callkit.mjs";

// For every name label in the call view: whether its text starts inside the
// label's box, and whether a name that does not fit is ellipsised.
const labels = (app) =>
  app.page.evaluate(() => {
    const out = [];
    for (const el of document.querySelectorAll(".voice-panel .rail-name, .voice-panel .tile .name, .voice-panel .screen-label")) {
      const box = el.getBoundingClientRect();
      if (!box.width) continue;
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      let first = null;
      while (walker.nextNode()) if (walker.currentNode.textContent.trim()) { first = walker.currentNode; break; }
      if (!first) continue;
      const r = document.createRange();
      const at = first.textContent.search(/\S/);
      r.setStart(first, at);
      r.setEnd(first, at + 1);
      const glyph = r.getBoundingClientRect();
      const cs = getComputedStyle(el);
      out.push({
        text: el.textContent.trim(),
        startsInside: glyph.left >= box.left - 0.5,
        overflows: el.scrollWidth > el.clientWidth + 1,
        ellipsis: cs.textOverflow === "ellipsis" && !/flex|grid/.test(cs.display),
      });
    }
    return out;
  });

test("a long name in the call's rail ends in an ellipsis and keeps its start", async ({ world, assert, step, waitFor, shot }) => {
  const peers = await world.peers(3, { names: ["Alice", "Tomás Herrera", "Chen"] });
  const [alice, tomas, chen] = peers;
  await world.guild({ name: "Studio", members: peers, channels: [{ name: "Lounge", type: "voice" }] });
  const a = await open(alice, { viewport: "desktop" });
  const t = await open(tomas, { viewport: "desktop", tone: 470 });
  const c = await open(chen, { viewport: "desktop" });
  for (const app of [a, t, c]) await joinRoom(app, "Studio", "Lounge");
  await a.page.getByRole("button", { name: "Return to call" }).first().click();
  const tile = a.page.locator(".voice-panel .tile").filter({ has: a.page.locator(".name", { hasText: "Chen" }) }).first();
  await tile.waitFor({ timeout: 30000 });
  await a.page.locator(".voice-panel .tile .name", { hasText: "Tomás Herrera" }).waitFor({ timeout: 30000 });

  step("full view of Chen: everyone is in the rail");
  await tile.hover({ position: { x: 12, y: 12 } });
  await tile.getByRole("button", { name: "Full view of Chen" }).click();
  await a.page.locator(".cinema-rail .rail-name", { hasText: "Tomás" }).waitFor({ timeout: 10000 });
  await a.page.waitForTimeout(400);
  await shot(a, "rail");

  const all = await labels(a);
  const rail = all.find((l) => /Tomás/.test(l.text));
  assert.ok(rail, `no label for Tomás: ${JSON.stringify(all)}`);
  assert.ok(rail.overflows, `the name fits its rail item, so this says nothing: ${JSON.stringify(rail)}`);
  for (const l of all) {
    assert.ok(l.startsInside, `the start of "${l.text}" is cut off: ${JSON.stringify(l)}`);
    if (l.overflows) assert.ok(l.ellipsis, `"${l.text}" overflows with no ellipsis: ${JSON.stringify(l)}`);
  }
});
