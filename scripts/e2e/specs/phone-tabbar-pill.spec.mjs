// The phone's bottom bar: every section is its icon over its label, centred
// in its tab on even padding. The current one is told by ink and weight
// (accent, 650) and by nothing drawn round it: no fill, no edge, no box. It
// was a filled, edged pill. In both themes, and under reduced motion.
import { test } from "../harness.mjs";

function measure(page) {
  return page.evaluate(() => {
    const bar = document.querySelector('nav[aria-label="Sections"]');
    const b = bar.getBoundingClientRect();
    return [...bar.querySelectorAll(".tab")].map((tab) => {
      const t = tab.getBoundingClientRect();
      const pill = tab.querySelector(".tab-pill");
      const p = pill.getBoundingClientRect();
      const ic = tab.querySelector(".tab-ic").getBoundingClientRect();
      const lbl = tab.querySelector(".tab-lbl");
      const l = lbl.getBoundingClientRect();
      const before = getComputedStyle(pill, "::before");
      const own = getComputedStyle(pill);
      return {
        name: lbl.textContent.trim(),
        on: tab.getAttribute("aria-current") === "page",
        bar: { left: b.left, right: b.right, top: b.top, bottom: b.bottom - parseFloat(getComputedStyle(bar).paddingBottom) },
        tab: { left: t.left, right: t.right, top: t.top, bottom: t.bottom },
        pill: { left: p.left, right: p.right, top: p.top, bottom: p.bottom },
        content: { left: Math.min(ic.left, l.left), right: Math.max(ic.right, l.right), top: ic.top, bottom: l.bottom },
        clipped: lbl.scrollWidth > lbl.clientWidth + 0.5,
        // Anything painted round the content: the layout box's own fill and
        // edge, and a pseudo-element behind it.
        boxed:
          (before.content !== "none" && before.backgroundColor !== "rgba(0, 0, 0, 0)") ||
          own.backgroundColor !== "rgba(0, 0, 0, 0)" ||
          (own.boxShadow !== "none" && own.boxShadow !== "") ||
          parseFloat(own.borderTopWidth) > 0,
        color: getComputedStyle(lbl).color,
        weight: Number(getComputedStyle(lbl).fontWeight),
        transform: own.transform,
      };
    });
  });
}

test("phone: the bottom bar's current section is inked, not boxed", async ({ world, assert, step, waitFor, shot }) => {
  const [alice] = await world.peers(1);
  await world.guild({ name: "Pocket", members: [alice] });

  for (const [theme, reducedMotion] of [
    ["dark", false],
    ["light", false],
    ["dark", true],
  ]) {
    const tag = `${theme}${reducedMotion ? " reduced" : ""}`;
    step(tag);
    const a = await alice.open({ viewport: { width: 412, height: 915 }, mobile: true, colorScheme: theme, reducedMotion });
    const { page } = a;
    await a.prefs({ theme, ...(reducedMotion ? { motion: "reduced" } : {}) });
    await a.reload();
    const nav = page.locator('nav[aria-label="Sections"]');
    const back = page.getByRole("button", { name: /^Back to (channels|messages)$/ });
    await waitFor(async () => (await back.isVisible()) || (await nav.isVisible()), { message: "the phone shell up" });
    if (await back.isVisible()) await back.tap();
    await nav.waitFor({ state: "visible" });

    for (const name of ["Guilds", "Messages"]) {
      await nav.getByRole("button", { name: new RegExp(`^${name}`) }).tap();
      await waitFor(async () => (await measure(page)).find((t) => t.name === name && t.on && t.weight >= 600 && t.transform === "none"), {
        message: `${name} lit`,
      });
      await page.waitForTimeout(250); // the colour's short transition
      const tabs = await measure(page);
      for (const t of tabs) {
        const pad = {
          l: t.content.left - t.pill.left,
          r: t.pill.right - t.content.right,
          t: t.content.top - t.pill.top,
          b: t.pill.bottom - t.content.bottom,
        };
        assert.ok(!t.clipped, `${tag}: "${t.name}" label is cut`);
        // Inside its tab and inside the bar.
        assert.ok(t.pill.left >= t.tab.left - 0.5 && t.pill.right <= t.tab.right + 0.5, `${tag}: ${t.name} pill leaves its tab`);
        assert.ok(t.pill.top >= t.bar.top && t.pill.bottom <= t.bar.bottom + 0.5, `${tag}: ${t.name} pill leaves the bar ${JSON.stringify(t)}`);
        assert.ok(t.tab.right <= 412 + 0.5 && t.tab.left >= -0.5, `${tag}: ${t.name} tab off screen`);
        // Centred in the tab.
        const dc = (t.pill.left + t.pill.right) / 2 - (t.tab.left + t.tab.right) / 2;
        const dm = (t.pill.top + t.pill.bottom) / 2 - (t.tab.top + t.tab.bottom) / 2;
        assert.ok(Math.abs(dc) <= 1 && Math.abs(dm) <= 1, `${tag}: ${t.name} pill off centre by ${dc}, ${dm}`);
        // The pill holds the icon AND the label, with room on every side.
        assert.ok(pad.l >= 8 && pad.r >= 8 && pad.t >= 4 && pad.b >= 4, `${tag}: ${t.name} padding ${JSON.stringify(pad)}`);
        assert.ok(Math.abs(pad.l - pad.r) <= 1, `${tag}: ${t.name} uneven sides ${JSON.stringify(pad)}`);
        assert.ok(Math.abs(pad.t - pad.b) <= 2, `${tag}: ${t.name} uneven top/bottom ${JSON.stringify(pad)}`);
        assert.ok(!t.boxed, `${tag}: ${t.name} has a box drawn round it`);
        if (t.on) {
          assert.equal(t.name, name);
          assert.ok(t.weight >= 600, `${tag}: the current tab is not set heavier (${t.weight})`);
          assert.equal(t.transform, "none", `${tag}: the current tab is left transformed`);
        } else {
          assert.ok(t.weight < 600, `${tag}: ${t.name} is heavy but not current`);
        }
      }
      // Told by ink as well as weight: the current tab's colour is its own.
      const cur = tabs.find((t) => t.on);
      assert.ok(tabs.filter((t) => !t.on).every((t) => t.color !== cur.color), `${tag}: the current tab is the same colour as the rest`);
      if (reducedMotion) {
        // Identity at every moment, not only at rest.
        const off = tabs.find((t) => !t.on);
        assert.equal(off.transform, "none", `${tag}: the unlit pill is scaled under reduced motion`);
      }
      if (!reducedMotion) await shot(a, `${tag} ${name} current`);
    }
    await a.close();
  }
});
