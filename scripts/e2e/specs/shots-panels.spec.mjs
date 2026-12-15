// Channel panels, slice 7 (docs/CHANNEL-PANELS.md §14): before/after shots of
// the status card on a Pixel-width phone and a 1440 desktop, light and dark,
// with 0, 8 and 100 items, and the live check that a row another member's
// core moves changes group on a second page without a reload. SHOTS_OUT
// copies the shots out. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const ITEMS = [
  ["Channel panels", "building", "0.70", 3],
  ["Call sounds, second pass", "review", "0.70", 1],
  ["Voice rejoin after sleep", "building", "0.70", -2],
  ["Game shelf on phones", "asked", "0.71", 12],
  ["Members panel search", "shipped", "0.69.6", -9],
  ["Connect Discord wizard", "shipped", "0.69.6", -6],
  ["Feeds for CI status", "asked", "", 0],
  ["Dashboard channels", "asked", "0.72", 30],
];

function day(offset) {
  if (!offset) return "";
  const d = new Date(Date.now() + offset * 86400000);
  return d.toISOString().slice(0, 10);
}

test("panels: shots, and a row moving group live", async ({ world, shot, waitFor, assert }) => {
  const names = ["Maya", "Atlas", "Brook"];
  const peers = await world.peers(3, { names });
  const [maya, atlas, brook] = peers;
  const g = await world.guild({ name: "Workshop", members: peers, channels: ["requests"] });
  const ch = g.channels.requests;
  await maya.send(ch, "Morning. What is in flight for 0.70?");
  await brook.send(ch, "Calls and the panel work. Atlas keeps the list.");
  await atlas.send(ch, "I will put it on a panel so nobody has to ask.");

  const out = process.env.SHOTS_OUT || "";
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  const views = [];
  for (const theme of ["light", "dark"]) for (const vp of ["phone", "desktop"]) views.push({ theme, vp });
  const openOn = async ({ theme, vp }) => {
    const a = await maya.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
    await a.prefs({ theme });
    await a.reload();
    await a.phoneHome();
    await a.openChannel("requests", "Workshop");
    await sleep(700);
    // The card rests collapsed after the first visit; the desktop shots show
    // it open.
    if (vp === "desktop") {
      const head = a.page.getByRole("region", { name: /Panel / }).locator(".h-main");
      if ((await head.count()) && (await head.getAttribute("aria-expanded")) === "false") {
        await head.click();
        await sleep(400);
      }
    }
    return a;
  };

  // Before: the channel as it is without a panel.
  for (const v of views) {
    const a = await openOn(v);
    await save(a, `panels-before-${v.vp}-${v.theme}`);
    await a.close();
  }

  // The owner makes the panel, lists the bot, pins it; the bot fills it.
  const pid = await maya.rpc("PanelCreate", ch, "Projects");
  await maya.rpc("PanelConfigure", ch, pid, JSON.stringify({ title: "Projects", writers: [{ fingerprint: atlas.fingerprint, slots: 128, name: "Atlas" }] }));
  await maya.rpc("PinMessage", ch, pid, "");
  await waitFor(async () => (await atlas.rpc("Panel", ch, pid)).canWrite, { message: "the bot was never listed" });
  // 0 items: the empty card.
  for (const v of views.filter((x) => x.theme === "dark")) {
    const a = await openOn(v);
    await save(a, `panels-after-${v.vp}-${v.theme}-0`);
    await a.close();
  }
  for (const [i, [t, st, rel, eta]] of ITEMS.entries()) {
    const o = i % 3 === 0 ? brook.fingerprint : i % 3 === 1 ? atlas.fingerprint : "Maya";
    await atlas.rpc("PanelAddItem", ch, pid, JSON.stringify({ t, st, rel, eta: day(eta), o, ord: i * 10, l: i === 0 ? "https://example.org/panels" : "" }));
  }
  await waitFor(async () => (await maya.rpc("Panel", ch, pid)).items.length === ITEMS.length, { message: "the eight items never landed" });

  // Live: a second member's page watches a row change group as the bot moves it.
  const b = await brook.open({ viewport: { width: 1440, height: 900 } });
  await b.openChannel("requests", "Workshop");
  const card = b.page.getByRole("region", { name: /Panel Projects/ });
  await card.waitFor();
  const reviewCount = () => card.locator(".g-head", { hasText: "Review" }).locator(".g-n").textContent();
  assert.equal((await reviewCount()).trim(), "1", "one item in review before the move");
  await atlas.rpc("PanelUpdateItem", ch, pid, 16, JSON.stringify({ t: "Channel panels", st: "review", rel: "0.70", eta: day(3), o: brook.fingerprint, l: "https://example.org/panels" }));
  await waitFor(async () => (await reviewCount()).trim() === "2", { message: "the moved row never changed group on the second page" });
  await card.getByText("Channel panels").first().waitFor();
  await b.close();
  await atlas.rpc("PanelUpdateItem", ch, pid, 16, JSON.stringify({ t: "Channel panels", st: "building", rel: "0.70", eta: day(3), o: brook.fingerprint, ord: 0, l: "https://example.org/panels" }));
  await sleep(1500);

  // After, 8 items.
  for (const v of views) {
    const a = await openOn(v);
    if (v.vp === "phone") {
      await save(a, `panels-after-${v.vp}-${v.theme}`);
      await a.page.getByRole("region", { name: /Panel Projects/ }).locator(".h-main").click();
      await sleep(700);
      await save(a, `panels-after-${v.vp}-${v.theme}-sheet`);
    } else {
      await save(a, `panels-after-${v.vp}-${v.theme}`);
      await a.page.getByRole("region", { name: /Panel Projects/ }).getByRole("button", { name: "Channel panels" }).click();
      await sleep(500);
      if (v.theme === "dark") await save(a, `panels-after-${v.vp}-${v.theme}-detail`);
      await a.page.keyboard.press("Escape");
      await a.page.getByRole("region", { name: /Panel Projects/ }).getByRole("button", { name: "Release", exact: true }).click();
      await sleep(500);
      if (v.theme === "dark") await save(a, `panels-after-${v.vp}-${v.theme}-release`);
      await a.page.getByRole("region", { name: /Panel Projects/ }).getByRole("button", { name: "Status", exact: true }).click();
    }
    await a.close();
  }

  // 100 items.
  for (let i = ITEMS.length; i < 100; i++) {
    const st = ["asked", "building", "review", "shipped"][i % 4];
    await atlas.rpc("PanelAddItem", ch, pid, JSON.stringify({ t: `Tracked item ${String(i).padStart(3, "0")}`, st, rel: `0.7${i % 3}`, ord: i * 10 }));
  }
  await waitFor(async () => (await maya.rpc("Panel", ch, pid)).items.length === 100, { timeout: 90000, message: "a hundred items never landed" });
  for (const v of views.filter((x) => x.theme === "dark")) {
    const a = await openOn(v);
    if (v.vp === "phone") await a.page.getByRole("region", { name: /Panel Projects/ }).locator(".h-main").click();
    await sleep(800);
    await save(a, `panels-after-${v.vp}-${v.theme}-100`);
    await a.close();
  }
}, { timeout: 30 * 60 * 1000 });
