// The members panel never covers the composer. In a desktop window too narrow
// to dock it (the conversation would keep under 640px), the panel opens as an
// overlay over the conversation's right edge — and it ran to the bottom of the
// window, over the composer's send row and the right half of the input. Now
// the overlay stops above the composer (--composer-h) and the docked panel is
// a grid column. Checked at widths either side of the dock breakpoint and in
// the narrow band, with the panel open: every point of the composer belongs
// to the composer, it takes a click, and a message typed there is sent.
import { test, sleep } from "../harness.mjs";

const WIDTHS = [
  { width: 780, height: 640 }, // just above the phone shell, narrow band
  { width: 1000, height: 700 }, // the overlay's home ground
  { width: 1180, height: 720 }, // laptop: still overlay with the default widths
  { width: 1300, height: 760 }, // docked
];

test("members panel leaves the composer visible and usable", async ({ world, assert, step, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir] });

  for (const viewport of WIDTHS) {
    step(`${viewport.width}×${viewport.height}`);
    const a = await alice.open({ viewport });
    const { page } = a;
    await a.openChannel("general", "Studio");
    const toggle = page.getByRole("button", { name: "Members, pins and files" }).first();
    if ((await toggle.getAttribute("aria-pressed")) !== "true") await toggle.click();
    const slot = page.locator(".insp-slot");
    await slot.waitFor();
    await sleep(500); // the panel's slide
    const mode = await page.locator(".app").getAttribute("data-inspector");
    await shot(a, `members ${viewport.width} ${mode}`);

    const geo = await page.evaluate(() => {
      const r = (el) => {
        const b = el.getBoundingClientRect();
        return { left: b.left, top: b.top, right: b.right, bottom: b.bottom };
      };
      const wrap = document.querySelector(".composer-wrap");
      const form = wrap.querySelector("form.composer");
      const panel = document.querySelector(".insp-slot");
      const c = r(form);
      // Points across the composer's row, edge to edge, and up its height.
      const pts = [];
      for (const fx of [0.02, 0.25, 0.5, 0.75, 0.98])
        for (const fy of [0.2, 0.5, 0.8]) pts.push([c.left + (c.right - c.left) * fx, c.top + (c.bottom - c.top) * fy]);
      const covered = pts.filter(([x, y]) => !wrap.contains(document.elementFromPoint(x, y))).map((p) => p.map(Math.round));
      return { composer: c, panel: r(panel), covered, vw: innerWidth, vh: innerHeight };
    });
    const { composer: c, panel: p } = geo;
    assert.ok(c.right <= geo.vw + 0.5 && c.bottom <= geo.vh + 0.5 && c.left >= 0, `composer inside the window at ${viewport.width}: ${JSON.stringify(c)}`);
    const overlaps = p.left < c.right - 0.5 && p.right > c.left + 0.5 && p.top < c.bottom - 0.5 && p.bottom > c.top + 0.5;
    assert.ok(!overlaps, `${mode} panel ${JSON.stringify(p)} overlaps the composer ${JSON.stringify(c)} at ${viewport.width}`);
    assert.deepEqual(geo.covered, [], `composer points covered at ${viewport.width} (${mode})`);
    assert.ok(await slot.isVisible(), "the panel is still open");

    const text = `hello at ${viewport.width}`;
    await a.send(text);
    await a.close();
  }
});
