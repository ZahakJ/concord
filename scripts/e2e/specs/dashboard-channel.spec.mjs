// The dashboard channel (docs/CHANNEL-PANELS.md §12.3). An admin sets a text
// channel's layout to Dashboard in Channel settings; panels made there fill
// a grid; a panel by a member without Manage Channels stays out of the grid
// and is in the timeline behind the header toggle; a second member sees the
// same grid; on a phone the grid is one column of rows, each opening its
// sheet; a channel can be made a dashboard when it is created.
import { test, sleep } from "../harness.mjs";

const card = (scope, title) => scope.getByRole("region", { name: `Panel ${title}` });

async function nameAndCreate(page, title) {
  const dlg = page.getByRole("dialog", { name: "New panel" });
  await dlg.waitFor();
  await dlg.getByPlaceholder("Projects").fill(title);
  await dlg.getByRole("button", { name: "Create panel" }).click();
  await dlg.waitFor({ state: "detached" });
}

async function addFirstItem(page, scope, text) {
  await scope.getByPlaceholder("What is being built").waitFor();
  await page.waitForFunction(() => document.activeElement?.classList.contains("f-title"), null, { timeout: 10000 });
  await page.keyboard.type(text);
  await page.keyboard.press("Enter");
  await scope.getByRole("button", { name: text }).waitFor();
}

test("dashboard: set in Channel settings, panels in the grid, a member's panel only in the timeline, seen by a second member", async ({ world, assert, step, waitFor }) => {
  const [maya, brook, atlas] = await world.peers(3, { names: ["Maya", "Brook", "Atlas"] });
  const g = await world.guild({ name: "Workshop", members: [maya, brook, atlas], channels: ["status"] });
  const ch = g.channels.status;
  await brook.send(ch, "Where do we track 0.70?");

  const a = await maya.open({ viewport: { width: 1440, height: 900 } });
  const { page } = a;
  await a.openChannel("status", "Workshop");
  await a.settled();

  step("Channel settings › Layout › Dashboard");
  await page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
  await page.getByRole("menuitem", { name: /Channel settings/ }).click();
  const dlg = a.dialog();
  await dlg.getByRole("radiogroup", { name: "Layout" }).waitFor();
  assert.equal(await dlg.getByRole("radio", { name: /Timeline/ }).getAttribute("aria-checked"), "true", "a new channel is not a timeline");
  await dlg.getByRole("radio", { name: /Dashboard/ }).click();
  await dlg.getByRole("button", { name: "Save" }).click();
  await waitFor(async () => (await maya.rpc("Guilds")).find((x) => x.id === g.id)?.channels.find((c) => c.id === ch)?.view === "dashboard", {
    message: "the view was never set in the core",
  });
  await a.closeModals();

  step("the grid's empty state offers New panel");
  const dash = page.getByTestId("dashboard");
  await dash.getByRole("heading", { name: "Start the #status dashboard" }).waitFor();
  assert.equal(await page.getByRole("radio", { name: "Dashboard" }).getAttribute("aria-checked"), "true", "the header toggle is not on Dashboard");
  assert.equal(await page.locator(".feedwrap .feed").count(), 0, "the timeline is drawn under the grid");

  step("two panels, made from the grid");
  await dash.getByRole("button", { name: "New panel" }).click();
  await nameAndCreate(page, "Projects");
  await addFirstItem(page, card(dash, "Projects"), "Dashboard channels");
  await dash.getByRole("button", { name: "New panel" }).click();
  await nameAndCreate(page, "Release 0.70");
  await addFirstItem(page, card(dash, "Release 0.70"), "Signed builds");
  const titles = async (scope) => scope.locator(".card .title").allTextContents();
  await waitFor(async () => (await titles(dash)).join("|") === "Projects|Release 0.70", { message: "the grid does not hold the two panels in order" });
  // Two to a row once the grid has room for two status cards (the inspector
  // put away on a 1440 window); one to a row beside the inspector.
  const insp = page.getByRole("button", { name: "Close the inspector" });
  if (await insp.count()) await insp.click();
  await sleep(400);
  const [b1, b2] = await Promise.all([card(dash, "Projects").boundingBox(), card(dash, "Release 0.70").boundingBox()]);
  assert.ok(Math.abs(b1.y - b2.y) < 2 && b2.x > b1.x + b1.width, "the two panels are not side by side on a desktop");
  const anchors = await maya.rpc("ChannelPanels", ch);
  assert.equal(anchors.filter((p) => p.pinned).length, 0, "a panel made on a dashboard was pinned");

  step("a member without Manage Channels makes a panel: timeline only");
  const wish = await brook.rpc("PanelCreate", ch, "Brook wishlist");
  await waitFor(async () => (await maya.rpc("ChannelPanels", ch)).some((p) => p.id === wish), { message: "Brook's panel never arrived" });
  await sleep(800);
  assert.equal(await card(dash, "Brook wishlist").count(), 0, "a member's panel is in the grid");
  assert.equal((await maya.rpc("DashboardPanels", ch)).length, 2, "the core's grid holds more than the two");
  await dash.getByRole("button", { name: /in the timeline/ }).waitFor();

  step("the header toggle shows the timeline, with the member's panel inline");
  await page.getByRole("radio", { name: "Timeline" }).click();
  await dash.waitFor({ state: "detached" });
  await card(page.locator(".feedwrap"), "Brook wishlist").waitFor();
  await page.locator(".feedwrap").getByText("Where do we track 0.70?").waitFor();
  await page.getByRole("radio", { name: "Dashboard" }).click();
  await page.getByTestId("dashboard").waitFor();

  step("a message that lands under the grid is unread until the timeline shows it");
  await brook.send(ch, "Anyone seen the build?");
  let late;
  await waitFor(async () => (late = (await maya.messages(ch)).find((m) => m.content.includes("seen the build"))), { message: "Brook's message never arrived" });
  await sleep(1200);
  assert.ok(((await maya.rpc("ReadState"))[ch] || 0) < Date.parse(late.sent), "a message the grid does not draw was marked read");
  await page.getByRole("radio", { name: "Timeline" }).click();
  await page.locator(".feedwrap").getByText("Anyone seen the build?").waitFor();
  await waitFor(async () => ((await maya.rpc("ReadState"))[ch] || 0) >= Date.parse(late.sent), { message: "showing the timeline never marked the channel read" });
  await page.getByRole("radio", { name: "Dashboard" }).click();
  await page.getByTestId("dashboard").waitFor();

  step("a second member sees the grid");
  const b = await atlas.open({ viewport: { width: 1440, height: 900 } });
  await b.openChannel("status", "Workshop");
  const bd = b.page.getByTestId("dashboard");
  await card(bd, "Projects").getByRole("button", { name: "Dashboard channels" }).waitFor();
  await card(bd, "Release 0.70").getByRole("button", { name: "Signed builds" }).waitFor();
  assert.equal(await card(bd, "Brook wishlist").count(), 0, "the member's panel is in the second member's grid");
  assert.equal(await bd.getByRole("button", { name: "New panel" }).count(), 0, "a member without Manage Channels is offered New panel in the grid");

  step("what the second member sends shows: the view moves to the timeline");
  await b.send("Looks good");
  await bd.waitFor({ state: "detached" });
  await b.page.locator(".feedwrap").getByText("Looks good").waitFor();
  assert.equal(await b.page.getByRole("radio", { name: "Timeline" }).getAttribute("aria-checked"), "true");
});

test("dashboard: on a phone, one column of panel rows that open their sheets", async ({ world, assert, step, waitFor }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, brook], channels: ["status"] });
  const ch = g.channels.status;
  await maya.rpc("SetChannelView", g.id, ch, "dashboard");
  for (const t of ["Projects", "Release 0.70", "Incidents"]) {
    const id = await maya.rpc("PanelCreate", ch, t);
    await maya.rpc("PanelAddItem", ch, id, JSON.stringify({ t: `${t}: first`, st: "building" }));
  }
  await waitFor(async () => (await brook.rpc("DashboardPanels", ch)).length === 3, { message: "the grid never reached the second member" });

  const a = await brook.open({ viewport: "phone" });
  const { page } = a;
  await a.openChannel("status", "Workshop");
  const dash = page.getByTestId("dashboard");
  await card(dash, "Incidents").waitFor();

  step("one column, full width, in order");
  let boxes = [];
  const oneColumn = () => boxes.every((b) => Math.abs(b.x - boxes[0].x) < 1 && Math.abs(b.width - boxes[0].width) < 1);
  // The page slides in from Home; measure once it has come to rest.
  await waitFor(
    async () => {
      boxes = [];
      for (const t of ["Projects", "Release 0.70", "Incidents"]) boxes.push(await card(dash, t).boundingBox());
      return boxes[0].x >= 0 && boxes[0].x < 20 && oneColumn();
    },
    { message: "the rows never came to rest in one column" },
  );
  assert.ok(boxes.every((b) => Math.abs(b.x - boxes[0].x) < 1 && Math.abs(b.width - boxes[0].width) < 1), "the rows are not one column");
  assert.ok(boxes[0].y < boxes[1].y && boxes[1].y < boxes[2].y, "the rows are out of order");
  assert.ok(boxes[0].width > 330, "a row does not take the phone's width");

  step("a row opens its sheet");
  await card(dash, "Release 0.70").locator(".h-main").tap();
  const sheet = page.getByRole("dialog", { name: "Release 0.70" });
  await sheet.getByRole("button", { name: "Release 0.70: first" }).waitFor();
  await page.touchscreen.tap(195, 120);
  await sheet.waitFor({ state: "detached" });

  step("the top bar switches to the timeline and back");
  await page.getByRole("button", { name: "Show timeline" }).tap();
  await dash.waitFor({ state: "detached" });
  await page.getByRole("button", { name: "Show dashboard" }).tap();
  await page.getByTestId("dashboard").waitFor();
});

test("dashboard: a channel created as a dashboard", async ({ world, assert, step, waitFor }) => {
  const [maya] = await world.peers(1, { names: ["Maya"] });
  const g = await world.guild({ name: "Workshop", members: [maya], channels: ["general"] });
  const a = await maya.open({ viewport: { width: 1440, height: 900 } });
  const { page } = a;
  await a.openChannel("general", "Workshop");
  await a.settled();

  step("Create a channel › Dashboard");
  await page.getByRole("button", { name: "Add channel or category" }).first().click();
  await page.getByRole("menuitem", { name: /New channel/ }).or(page.getByText("New channel", { exact: true })).first().click();
  const dlg = a.dialog();
  await dlg.getByRole("button", { name: "Dashboard" }).click();
  await dlg.getByPlaceholder("channel-name").fill("wall");
  await dlg.getByRole("button", { name: "Create channel" }).click();
  await page.getByTestId("dashboard").getByRole("heading", { name: "Start the #wall dashboard" }).waitFor();
  const made = (await maya.rpc("Guilds")).find((x) => x.id === g.id).channels.find((c) => c.name === "wall");
  assert.equal(made.type || "text", "text");
  assert.equal(made.view, "dashboard");
});
