// "New panel" through the interface. Panels shipped in 0.69.16 with no way to
// make one from the app: the core had PanelCreate and the page had
// api.panelCreate, but nothing called it, and the panel specs never noticed
// because they made their panels over RPC. These make the panel the way a
// person does — the composer's add menu on a desktop, + › More on a phone,
// the channel menu — add the first item in the form the card opens, and check
// a second member sees it. And the entry is not offered where the core would
// refuse: an announcement channel to a member without moderation rights, and
// anywhere to an account marked as a bot.
import zlib from "node:zlib";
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

// A solid-colour PNG, so each picture is distinct and tiny.
const CRC = Array.from({ length: 256 }, (_, n) => {
  let c = n;
  for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  return c >>> 0;
});
function crc32(buf) {
  let c = 0xffffffff;
  for (const b of buf) c = CRC[(c ^ b) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}
function chunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const td = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(td));
  return Buffer.concat([len, td, crc]);
}
function png(w, h, rgb) {
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) raw.set(rgb, y * (w * 3 + 1) + 1 + x * 3);
  return Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}
const dataUrl = (buf) => `data:image/png;base64,${buf.toString("base64")}`;

// A tracker row can link to a message, and the picture of the fix is usually
// in that message. The row's detail shows the linked message's first two
// pictures in place, a tap opens the app's viewer, and a link to a message
// this device does not have, or one that was deleted, is a quiet sentence.
test("panels: a row linked to a message shows that message's pictures in its detail", async ({ world, assert, step, waitFor }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, brook], channels: ["requests", "shots"] });
  const ch = g.channels.requests;
  const shots = g.channels.shots;

  step("Maya posts a before and an after in #shots, as one message with two pictures");
  const tokens = [];
  for (const [i, rgb] of [[200, 60, 60], [60, 160, 80]].entries()) {
    await maya.rpc("SendAttachment", shots, dataUrl(png(320, 240, rgb)), 320, 240, "", false, "", "", `shot ${i}`, "");
    const m = await maya.waitForMessage(shots, (x) => x.content.includes(`shot ${i}`));
    tokens.push(m.content.replace(`shot ${i}`, "").trim());
  }
  const pair = await maya.send(shots, `Inbox, before and after\n${tokens.join("\n")}`);
  const gone = await maya.send(shots, `An old one\n${tokens[0]}`);
  await brook.waitForMessage(shots, (x) => x.id === gone.id);

  step("and a panel in #requests whose rows link to them");
  const pid = await maya.rpc("PanelCreate", ch, "Projects");
  await maya.rpc("PinMessage", ch, pid, "");
  const link = (id) => `concord://msg/${shots}/${id}`;
  await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t: "Inbox redesign", st: "shipped", l: link(pair.id) }));
  await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t: "Never synced", st: "asked", l: `concord://msg/${shots}/${"ab".repeat(16)}` }));
  await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t: "Retired shot", st: "review", l: link(gone.id) }));
  await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t: "No link at all", st: "building" }));
  await waitFor(async () => (await brook.rpc("Panel", ch, pid)).items.length === 4, { message: "the four items never reached Brook" });
  await maya.rpc("DeleteMessage", shots, gone.id);
  await waitFor(async () => !!(await brook.messages(shots)).find((x) => x.id === gone.id)?.deleted, { message: "the deletion never reached Brook" });

  for (const viewport of ["desktop", "phone"]) {
    step(`${viewport}: Brook opens the row's detail`);
    const b = await brook.open({ viewport });
    await b.openChannel("requests", "Workshop");
    await b.settled();
    const c = card(b.page, "Projects");
    await c.waitFor();
    const phone = viewport === "phone";
    if (phone) await c.locator(".h-main").tap();
    else if ((await c.locator(".h-main").getAttribute("aria-expanded")) === "false") await c.locator(".h-main").click();
    const scope = phone ? b.page.getByRole("dialog", { name: "Projects" }) : b.page;
    const rows = phone ? scope : c;
    // Shipped is folded by default.
    const shipped = rows.locator(".g-head", { hasText: "Shipped" });
    if ((await shipped.getAttribute("aria-expanded")) === "false") await shipped.click();
    const detail = phone ? scope.locator(".sheet-detail") : b.page.getByRole("dialog", { name: "Inbox redesign" });
    const close = async () => (phone ? scope.getByRole("button", { name: "All items" }).click() : b.page.keyboard.press("Escape"));

    await rows.getByRole("button", { name: "Inbox redesign", exact: true }).click();
    const pics = detail.locator(".d-pics .d-pic");
    await pics.first().waitFor({ timeout: 20000 });
    assert.equal(await pics.count(), 2, "both pictures of the linked message");
    await waitFor(async () => (await detail.locator(".d-pics img").evaluateAll((els) => els.filter((el) => el.complete && el.naturalWidth > 0).length)) === 2, {
      timeout: 30000,
      message: "the two pictures to load",
    });
    const framed = await pics.evaluateAll((els) => els.filter((el) => parseFloat(getComputedStyle(el).borderTopWidth) > 0 || getComputedStyle(el).boxShadow !== "none").length);
    assert.equal(framed, 0, "the pictures have no frame");
    assert.equal(await detail.locator(".d-note").count(), 0, "and no note");

    step(`${viewport}: a tap opens the image viewer`);
    await detail.locator(".d-pics img").first().click();
    const viewer = b.page.locator('[role="dialog"]').filter({ has: b.page.getByRole("button", { name: "Copy image" }) });
    await viewer.waitFor({ timeout: 10000 });
    await b.page.keyboard.press("Escape");
    await viewer.waitFor({ state: "detached", timeout: 10000 });
    if (!(await detail.isVisible().catch(() => false))) await rows.getByRole("button", { name: "Inbox redesign", exact: true }).click();
    await close();

    step(`${viewport}: a message this device does not have, a deleted one, and no link`);
    await rows.getByRole("button", { name: "Never synced", exact: true }).click();
    const d2 = phone ? detail : b.page.getByRole("dialog", { name: "Never synced" });
    await d2.locator(".d-note").waitFor({ timeout: 20000 });
    assert.match(await d2.locator(".d-note").innerText(), /not on this device yet/, "a quiet sentence for a message not held");
    assert.equal(await d2.locator(".d-pics").count(), 0, "no pictures");
    await close();
    await rows.getByRole("button", { name: "Retired shot", exact: true }).click();
    const d3 = phone ? detail : b.page.getByRole("dialog", { name: "Retired shot" });
    await d3.locator(".d-note").waitFor({ timeout: 20000 });
    assert.match(await d3.locator(".d-note").innerText(), /was deleted/, "a quiet sentence for a deleted message");
    assert.equal(await d3.locator(".d-pics").count(), 0, "no pictures of a deleted message");
    await close();
    await rows.getByRole("button", { name: "No link at all", exact: true }).click();
    const d4 = phone ? detail : b.page.getByRole("dialog", { name: "No link at all" });
    await d4.getByText("Written by").waitFor();
    assert.equal(await d4.locator(".d-note, .d-pics").count(), 0, "a row with no link shows neither");
    assert.deepEqual(b.errors, [], "no page errors");
    await b.close();
  }
});
