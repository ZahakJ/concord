// The channel header's panels button: an icon with a quiet count, shown only
// when the channel holds a panel, opening the dashboard grid over the channel
// (a side sheet on a desktop, a sheet on a phone). It reads the panels the
// device holds; nothing is set.
import { test, sleep } from "../harness.mjs";

const button = (page) => page.getByRole("button", { name: /panels? in this channel$/ });
const card = (scope, title) => scope.getByRole("region", { name: `Panel ${title}` });

test("panels button: hidden with no panel, counts them, opens the grid on a desktop", async ({ world, assert, step, waitFor }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, brook], channels: ["requests"] });
  const ch = g.channels.requests;
  await maya.send(ch, "Morning.");

  const b = await brook.open({ viewport: { width: 1440, height: 900 } });
  const { page } = b;
  await b.openChannel("requests", "Workshop");
  await b.settled();

  step("no panel, no button");
  await sleep(800);
  assert.equal(await button(page).count(), 0, "the button is drawn in a channel with no panel");

  step("two panels: the button counts them");
  const p1 = await maya.rpc("PanelCreate", ch, "Projects");
  await maya.rpc("PanelAddItem", ch, p1, JSON.stringify({ t: "Panels button", st: "building" }));
  await brook.rpc("PanelCreate", ch, "Brook wishlist");
  await button(page).waitFor();
  await waitFor(async () => (await button(page).getAttribute("aria-label")) === "2 panels in this channel", { message: "the count never reached 2" });
  assert.equal((await button(page).innerText()).trim(), "2", "the count beside the icon");

  step("it opens the grid over the channel, with every panel in it");
  await button(page).click();
  const side = page.getByRole("dialog", { name: "Panels in #requests" });
  await side.waitFor();
  const grid = side.getByTestId("panels-overlay");
  await card(grid, "Projects").getByRole("button", { name: "Panels button" }).waitFor();
  await card(grid, "Brook wishlist").waitFor();
  assert.equal(await grid.getByRole("button", { name: "New panel" }).count(), 0);
  await page.keyboard.press("Escape");
  await side.waitFor({ state: "detached" });
  await page.getByText("Morning.").waitFor();

  step("a dashboard channel showing its grid has no button");
  await maya.rpc("SetChannelView", g.id, ch, "dashboard");
  await page.getByTestId("dashboard").waitFor();
  assert.equal(await button(page).count(), 0, "the button is drawn over the grid it opens");
  await page.getByRole("radio", { name: "Timeline" }).click();
  await button(page).waitFor();
});

test("panels button: on a phone, the grid opens in a sheet", async ({ world, assert, step, waitFor }) => {
  const [maya, brook] = await world.peers(2, { names: ["Maya", "Brook"] });
  const g = await world.guild({ name: "Workshop", members: [maya, brook], channels: ["requests", "quiet"] });
  const ch = g.channels.requests;
  for (const t of ["Projects", "Release 0.70", "Incidents"]) {
    const id = await maya.rpc("PanelCreate", ch, t);
    await maya.rpc("PanelAddItem", ch, id, JSON.stringify({ t: `${t}: first`, st: "review" }));
  }
  await waitFor(async () => (await brook.rpc("ChannelPanels", ch)).length === 3, { message: "the panels never reached Brook" });

  const b = await brook.open({ viewport: "phone" });
  const { page } = b;
  await b.openChannel("quiet", "Workshop");
  await sleep(800);
  step("none in #quiet");
  assert.equal(await button(page).count(), 0);

  step("three in #requests, opening a sheet of rows");
  await b.phoneHome();
  await b.openChannel("requests", "Workshop");
  await waitFor(async () => (await button(page).getAttribute("aria-label").catch(() => "")) === "3 panels in this channel", { message: "the count never reached 3" });
  await button(page).tap();
  const sheet = page.getByRole("dialog", { name: "Panels in #requests" });
  await sheet.waitFor();
  for (const t of ["Projects", "Release 0.70", "Incidents"]) await card(sheet, t).waitFor();
  await sheet.getByText("Incidents: first").waitFor();
});
