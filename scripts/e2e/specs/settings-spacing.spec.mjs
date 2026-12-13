// Spacing audit of every settings page: at a desktop, a laptop and a phone
// width, in both themes, no text or control touches the edge of its card or
// pane, no siblings overlap, nothing overflows the screen and no text is
// clipped (scripts/e2e/layoutaudit.mjs).
import { test } from "../harness.mjs";
import { auditLayout } from "../layoutaudit.mjs";

const WIDTHS = [
  { w: 1440, h: 900 },
  { w: 1024, h: 768 },
  { w: 390, h: 844, phone: true },
];

test("settings: nothing touches an edge, overlaps or overflows", async ({ world, assert, step, sleep }) => {
  const [alice] = await world.peers(1);
  const all = [];
  for (const theme of ["dark", "light"]) {
    for (const vp of WIDTHS) {
      const tag = `${vp.w}-${theme}`;
      const app = await alice.open({
        viewport: vp.phone ? "phone" : { width: vp.w, height: vp.h },
        colorScheme: theme,
        init: new Function(`try{const p=JSON.parse(localStorage.getItem('concord.prefs')||'{}');p.theme='${theme}';localStorage.setItem('concord.prefs',JSON.stringify(p));}catch(e){}`),
      });
      await app.openSettings();
      for (const title of await app.settingsSections()) {
        step(`${tag} ${title}`);
        await app.settingsSection(title);
        await sleep(400);
        // Two crossings are the design: the profile preview's avatar straddles
        // its banner, and a form's pinned Save/Cancel footer rides over the
        // fields scrolling under it.
        const hits = await app.page.evaluate(auditLayout, { phone: !!vp.phone, edge: 8, screenEdge: 12, ignore: [".pv-card", ".actions"] });
        for (const h of hits) all.push(`${tag} ${title}: ${h.kind}${h.side ? ":" + h.side : ""} ${h.path || ""} ${h.text || ""}`);
      }
      await app.close();
    }
  }
  assert.deepEqual(all, [], `${all.length} layout hits:\n  ${all.slice(0, 20).join("\n  ")}`);
}, { timeout: 20 * 60 * 1000 });
