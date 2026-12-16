// "New panel" through the interface. Panels shipped in 0.69.16 with no way to
// make one from the app: the core had PanelCreate and the page had
// api.panelCreate, but nothing called it, and the panel specs never noticed
// because they made their panels over RPC. These make the panel the way a
// person does — the composer's add menu on a desktop, + › More on a phone,
// the channel menu — add the first item in the form the card opens, and check
// a second member sees it. And the entry is not offered where the core would
// refuse: an announcement channel to a member without moderation rights, and
// anywhere to an account marked as a bot.
import { test, sleep } from "../harness.mjs";

const card = (page, title) => page.getByRole("region", { name: `Panel ${title}` });

async function nameAndCreate(page, title) {
  const dlg = page.getByRole("dialog", { name: "New panel" });
  await dlg.waitFor();
  await dlg.getByPlaceholder("Projects").fill(title);
  await dlg.getByRole("button", { name: "Create panel" }).click();
  await dlg.waitFor({ state: "detached" });
}

// The first item's form opens by itself with its title field focused; type
// and submit with Enter.
async function addFirstItem(page, scope, text) {
  const field = scope.getByPlaceholder("What is being built");
  await field.waitFor();
  await page.waitForFunction(() => document.activeElement?.classList.contains("f-title"), null, { timeout: 10000 });
  await page.keyboard.type(text);
  await page.keyboard.press("Enter");
}

test("panels: a panel made from the desktop add menu, seen by a second member", async ({ world, assert, step, waitFor }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, brook], channels: ["requests"] });
  const ch = g.channels.requests;

  const a = await maya.open({ viewport: "desktop" });
  const { page } = a;
  await a.openChannel("requests", "Workshop");
  await a.settled();

  step("the channel menu offers it");
  await page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
  await page.getByRole("menuitem", { name: "New panel" }).waitFor();
  await page.keyboard.press("Escape");

  step("+ › New panel › a title");
  await page.getByRole("button", { name: "Add to your message" }).click();
  await page.getByRole("menuitem", { name: "New panel" }).click();
  await nameAndCreate(page, "Roadmap");

  step("the card is pinned at the top, with the first item's form open and focused");
  const c = card(page, "Roadmap");
  await c.waitFor();
  assert.equal(await page.locator(".feedwrap .card:not(.inline)", { hasText: "Roadmap" }).count() >= 1, true, "the card is not the sticky one");
  await addFirstItem(page, c, "Search in panels");
  await c.getByRole("button", { name: "Search in panels" }).waitFor();

  step("a second member sees it");
  const pid = (await maya.rpc("ChannelPanels", ch)).find((p) => p.title === "Roadmap")?.id;
  assert.ok(pid, "no panel in the core");
  await waitFor(async () => ((await brook.rpc("Panel", ch, pid))?.items || []).some((r) => r.item.t === "Search in panels"), {
    message: "the item never reached the second member",
  });
  const b = await brook.open({ viewport: "desktop" });
  await b.openChannel("requests", "Workshop");
  const bc = card(b.page, "Roadmap");
  await bc.waitFor();
  if ((await bc.locator(".h-main").getAttribute("aria-expanded")) === "false") await bc.locator(".h-main").click();
  await bc.getByRole("button", { name: "Search in panels" }).waitFor();
});

test("panels: a panel made from the phone's + › More, seen by a second member", async ({ world, assert, step, waitFor }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, brook], channels: ["requests"] });
  const ch = g.channels.requests;

  const a = await maya.open({ viewport: "phone" });
  const { page } = a;
  await a.openChannel("requests", "Workshop");
  await a.settled();

  step("+ › More › New panel");
  await page.getByRole("button", { name: "Add photos and more" }).tap();
  await page.getByRole("button", { name: "More to add" }).tap();
  await page.getByRole("group", { name: "More to add" }).getByRole("button", { name: "New panel" }).tap();
  await nameAndCreate(page, "Releases");

  step("the sheet opens on the first item's form");
  const sheet = page.getByRole("dialog", { name: "Releases" });
  await sheet.waitFor();
  await addFirstItem(page, sheet, "Phone panels");
  await sheet.getByRole("button", { name: "Phone panels" }).waitFor();
  await page.touchscreen.tap(195, 300);
  await sheet.waitFor({ state: "detached" });
  await card(page, "Releases").waitFor();

  step("the channel menu offers it on a phone too");
  await page.getByRole("button", { name: "More options" }).tap();
  await page.getByRole("menuitem", { name: "New panel" }).waitFor();

  step("a second member sees it");
  const pid = (await maya.rpc("ChannelPanels", ch)).find((p) => p.title === "Releases")?.id;
  assert.ok(pid, "no panel in the core");
  await waitFor(async () => ((await brook.rpc("Panel", ch, pid))?.items || []).some((r) => r.item.t === "Phone panels"), {
    message: "the item never reached the second member",
  });
  const b = await brook.open({ viewport: "phone" });
  await b.openChannel("requests", "Workshop");
  await card(b.page, "Releases").locator(".h-main").tap();
  await b.page.getByRole("dialog", { name: "Releases" }).getByRole("button", { name: "Phone panels" }).waitFor();
});

test("panels: no New panel where the core would refuse it", async ({ world, assert, step, waitFor }) => {
  const [maya, brook, robo] = await world.peers(3, { names: ["Maya", "Brook", "Robo"] });
  const g = await world.guild({
    name: "Workshop",
    members: [maya, brook, robo],
    channels: ["requests", { name: "news", type: "announcement" }],
  });
  await maya.rpc("MarkBot", g.id, robo.fingerprint, true);
  await waitFor(async () => ((await robo.rpc("Members", g.id)) || []).find((m) => m.fingerprint === robo.fingerprint)?.bot === true, {
    message: "Robo never saw its own bot mark",
  });

  const headerMenuHas = async (page) => {
    await page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
    await page.getByRole("menuitem", { name: "Mark as read" }).waitFor();
    const n = await page.getByRole("menuitem", { name: "New panel" }).count();
    await page.keyboard.press("Escape");
    await sleep(200);
    return n > 0;
  };
  const addMenuHas = async (page) => {
    const plus = page.getByRole("button", { name: "Add to your message" });
    if (!(await plus.count())) return false;
    await plus.click();
    await page.getByRole("menuitem", { name: "Doodle" }).waitFor();
    const n = await page.getByRole("menuitem", { name: "New panel" }).count();
    await page.keyboard.press("Escape");
    await sleep(200);
    return n > 0;
  };

  step("announcement channel: a member without moderation rights");
  const b = await brook.open({ viewport: "desktop" });
  await b.openChannel("news", "Workshop", { readOnly: true });
  await b.settled();
  assert.equal(await headerMenuHas(b.page), false, "a member who may not post in #news was offered New panel");
  assert.equal(await addMenuHas(b.page), false, "a member who may not post in #news had an add menu with New panel");
  step("the same member in a channel they may post in");
  await b.openChannel("requests", "Workshop");
  await b.settled();
  assert.equal(await headerMenuHas(b.page), true, "a member was not offered New panel in #requests");

  step("announcement channel: the owner");
  const a = await maya.open({ viewport: "desktop" });
  await a.openChannel("news", "Workshop");
  await a.settled();
  assert.equal(await headerMenuHas(a.page), true, "the owner was not offered New panel in #news");
  assert.equal(await addMenuHas(a.page), true, "the owner's add menu lacks New panel in #news");

  step("on a phone: the member in #news");
  const bp = await brook.open({ viewport: "phone" });
  const phoneMenuHas = async (app) => {
    await app.page.getByRole("button", { name: "More options" }).tap();
    await app.page.getByRole("menuitem", { name: "Mark as read" }).waitFor();
    const n = await app.page.getByRole("menuitem", { name: "New panel" }).count();
    await app.closeModals();
    await app.page.keyboard.press("Escape");
    await sleep(300);
    return n > 0;
  };
  await bp.openChannel("news", "Workshop", { readOnly: true });
  await bp.settled();
  assert.equal(await phoneMenuHas(bp), false, "a member who may not post in #news was offered New panel on a phone");
  assert.equal(await bp.page.getByRole("button", { name: "Add photos and more" }).count(), 0, "a composer + in #news for a member");
  await bp.close();

  step("a bot-marked account, anywhere");
  const r = await robo.open({ viewport: "desktop" });
  await r.openChannel("requests", "Workshop");
  await r.settled();
  assert.equal(await headerMenuHas(r.page), false, "a bot was offered New panel in the channel menu");
  assert.equal(await addMenuHas(r.page), false, "a bot was offered New panel in the add menu");
  const rp = await robo.open({ viewport: "phone" });
  await rp.openChannel("requests", "Workshop");
  await rp.settled();
  assert.equal(await phoneMenuHas(rp), false, "a bot was offered New panel in the phone's channel menu");
  await rp.page.getByRole("button", { name: "Add photos and more" }).tap();
  await rp.page.getByRole("button", { name: "More to add" }).tap();
  await rp.page.getByRole("group", { name: "More to add" }).getByRole("button", { name: /Doodle$/ }).waitFor();
  assert.equal(
    await rp.page.getByRole("group", { name: "More to add" }).getByRole("button", { name: "New panel" }).count(),
    0,
    "a bot was offered New panel in the phone's add panel",
  );
});

// An unpinned panel drawn in the timeline on a phone drew the desktop row grid
// (title, owner, release, eta columns), so at phone width the title column
// collapsed to nothing and every row showed only its owner. The rows must read
// as titles at 360 and 412 px.
test("panels: an unpinned panel in the timeline shows its titles on a phone", async ({ world, assert, step }) => {
  const [maya] = await world.peers(1, { names: ["Maya"] });
  const g = await world.guild({ name: "Workshop", members: [maya], channels: ["requests"] });
  const ch = g.channels.requests;
  const pid = await maya.rpc("PanelCreate", ch, "Projects");
  const titles = ["Since you were away moves into the Inbox", "Call relay on for everyone", "Phone reply stutter"];
  for (const [i, t] of titles.entries()) {
    await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t, st: i ? "building" : "review", o: "Von Neumann", rel: "0.69.17" }));
  }
  for (const width of [360, 412]) {
    step(`at ${width} px`);
    const a = await maya.open({ viewport: "phone" });
    await a.page.setViewportSize({ width, height: 800 });
    await a.openChannel("requests", "Workshop");
    await a.settled();
    const c = card(a.page, "Projects");
    await c.waitFor();
    if ((await c.locator(".h-main").getAttribute("aria-expanded")) === "false") await c.locator(".h-main").click();
    for (const t of titles) {
      const cell = c.locator(".row .t", { hasText: t }).first();
      await cell.waitFor();
      const w = (await cell.boundingBox())?.width || 0;
      assert.ok(w > 120, `"${t}" drew ${w}px wide at ${width}px`);
    }
    await a.page.close();
  }
});
