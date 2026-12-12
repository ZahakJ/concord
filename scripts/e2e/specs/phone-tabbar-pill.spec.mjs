// The phone's bottom bar: the current section sits in one pill that holds its
// icon and its label, on even padding, centred in its tab. It was a bubble
// behind the icon alone with the label hanging under it, touching. In both
// themes, and under reduced motion the pill is simply there (no scale).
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
      return {
        name: lbl.textContent.trim(),
        on: tab.getAttribute("aria-current") === "page",
        bar: { left: b.left, right: b.right, top: b.top, bottom: b.bottom - parseFloat(getComputedStyle(bar).paddingBottom) },
        tab: { left: t.left, right: t.right, top: t.top, bottom: t.bottom },
        pill: { left: p.left, right: p.right, top: p.top, bottom: p.bottom },
        content: { left: Math.min(ic.left, l.left), right: Math.max(ic.right, l.right), top: ic.top, bottom: l.bottom },
        clipped: lbl.scrollWidth > lbl.clientWidth + 0.5,
        fill: before.backgroundColor,
        opacity: Number(before.opacity),
        transform: before.transform,
      };
    });
  });
}

test("phone: the bottom bar's current section is one even pill", async ({ world, assert, step, waitFor, shot }) => {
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
    await page.evaluate(
      ([t, rm]) => {
        const p = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
        p.theme = t;
        if (rm) p.motion = "reduced";
        localStorage.setItem("concord.prefs", JSON.stringify(p));
      },
      [theme, reducedMotion],
    );
    await a.reload();
    const nav = page.locator('nav[aria-label="Sections"]');
    const back = page.getByRole("button", { name: /^Back to (channels|messages)$/ });
    await waitFor(async () => (await back.isVisible()) || (await nav.isVisible()), { message: "the phone shell up" });
    if (await back.isVisible()) await back.tap();
    await nav.waitFor({ state: "visible" });

    for (const name of ["Guilds", "Messages"]) {
      await nav.getByRole("button", { name: new RegExp(`^${name}`) }).tap();
      // Settled: the pill's light fully in (no transition left to run).
      await waitFor(async () => (await measure(page)).find((t) => t.name === name && t.on && t.opacity === 1), {
        message: `${name} lit`,
      });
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
        if (t.on) {
          assert.equal(t.name, name);
          assert.notEqual(t.fill, "rgba(0, 0, 0, 0)", `${tag}: the current pill has no fill`);
          assert.equal(t.opacity, 1);
          assert.equal(t.transform, "none", `${tag}: the lit pill is left transformed`);
        } else {
          assert.equal(t.opacity, 0, `${tag}: ${t.name} is lit but not current`);
        }
      }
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
