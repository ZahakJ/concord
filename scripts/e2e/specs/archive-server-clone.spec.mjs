// A Discord server export with a guild sidecar (guild.json) imported through
// the wizard: the dry run says what will be made before anything is, and
// afterwards the guild is the server: categories and channels in order, a
// forum whose post renders, roles colouring archived authors (display only),
// the pack emoji in a reaction, a sticker as a picture, and the source's pin
// in the Pins tab.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");

test("a server export with guild.json imports as the server", async ({ world, assert, step, waitFor, shot }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Benzene", members: [alice] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  const app = await alice.open({ viewport: "desktop" });
  await app.openChannel(g.allChannels[0].name || "general", "Benzene");

  step("the wizard reads the folder and dry-runs the server");
  await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  // Import is the history page's own action (guild settings › Imported history).
  await app.dialog().getByText("Imported history", { exact: true }).first().click();
  await app.dialog().getByRole("button", { name: "Import a chat archive" }).click();
  await app.dialog().getByRole("button", { name: "Enter a path" }).click();
  await app.page.locator("#chron-dir").fill(dir);
  await app.page.getByRole("button", { name: "Read", exact: true }).click();
  const plan = app.page.locator('[data-testid="clone-plan"]');
  await plan.waitFor({ timeout: 30000 });
  const text = await plan.innerText();
  for (const want of ["3 categories", "1 forum", "1 voice room", "2 threads and forum posts", "3 roles", "1 sticker", "invite splash", "age-restricted"]) {
    assert.ok(text.includes(want), `the dry run says "${want}": ${text}`);
  }
  await shot(app, "dry run of the server");

  step("import it");
  await app.page.getByRole("button", { name: "Choose what to keep" }).click();
  await app.page.getByRole("button", { name: /^Import/ }).last().click();
  await app.page.getByText(/messages? imported/).first().waitFor({ timeout: 60000 });
  await shot(app, "import result");
  await app.closeModals();

  step("categories and channels are in the source's order");
  const guild = await waitFor(async () => {
    const gs = await alice.rpc("Guilds");
    const x = gs.find((y) => y.id === g.id);
    return x && x.channels.some((c) => c.name === "Crash on start") ? x : null;
  }, { message: "the cloned channels" });
  const cats = [...(guild.categories || [])].sort((a, b) => a.position - b.position).map((c) => c.name);
  assert.ok(cats.join(",").endsWith("Info,Chat,Empty"), `categories ${cats}`);
  const pos = (n) => guild.channels.find((c) => c.name === n)?.position;
  assert.ok(pos("rules") < pos("news") && pos("news") < pos("memes") && pos("memes") < pos("general") && pos("general") < pos("help") && pos("help") < pos("Lounge"), "channel order (a fresh guild's #general takes the source's place)");
  const help = guild.channels.find((c) => c.name === "help");
  const post = guild.channels.find((c) => c.name === "Crash on start");
  assert.equal(post.parent, help.id, "the forum post is a post of the forum");
  assert.equal(help.forumTags?.length, 2, "the forum keeps its tags");
  await shot(app, "sidebar of the cloned server");

  step("an archived author is drawn in quiet ink, without the old role colour, and the card is three lines (MIGRATION-DISCORD 2.18)");
  await app.openChannel("general", "Benzene");
  const ada = app.page.locator(".arc-sender", { hasText: "Ada" }).first();
  await ada.waitFor({ timeout: 30000 });
  const [colour, muted] = await ada.evaluate((el) => [getComputedStyle(el).color, getComputedStyle(el).getPropertyValue("--text-muted")]);
  assert.notEqual(colour, "rgb(233, 30, 99)", "no old role colour (Admin pink)");
  assert.ok(await ada.evaluate((el) => el.classList.contains("quiet")), `quiet ink: ${colour} (${muted.trim()})`);
  await ada.click();
  const card = app.page.locator(".arc-card");
  await card.getByTestId("arc-card-line").waitFor();
  assert.equal(await card.locator(".arc-role").count(), 0, "no old roles on the card");
  await shot(app, "archive profile card");
  // The face opens the same card as the name.
  await app.page.locator(".arc-card-x").click();
  await card.waitFor({ state: "detached" });
  await app.page.getByRole("button", { name: "Ada, before the move" }).first().click();
  await card.getByTestId("arc-card-line").waitFor();

  step("the reaction shows the pack emoji and the sticker is a picture");
  await waitFor(async () => (await app.page.locator('.msg.arc img[alt=":pog:"], .msg.arc img[title=":pog:"], .msg.arc .reaction img').count()) > 0, {
    message: "the :pog: reaction picture",
  });
  await waitFor(async () => (await app.page.locator('.msg.arc img[src^="blob:"], .msg.arc img[src^="data:"]').count()) >= 4, {
    message: "the sticker picture and the imported attachment (and the two portraits)",
  });
  await shot(app, "archived reaction emoji, sticker and imported picture");

  step("the source's pin is in the Pins tab");
  await app.page.locator(".arc-card-x").click();
  await app.page.getByRole("button", { name: "Pinned messages" }).click();
  await app.page.locator(".arc-pin-row", { hasText: "Welcome to the general channel" }).waitFor({ timeout: 15000 });
  const pinAv = await app.page.locator(".arc-pin-row img").count();
  assert.ok(pinAv >= 1, "the archived pin shows the author's picture");
  await shot(app, "archived pin in the Pins tab");

  step("the imported pictures are in the Media tab, and one opens at its archived message");
  await app.page.getByRole("tab", { name: "Media" }).or(app.page.getByRole("button", { name: "Media", exact: true })).first().click();
  await waitFor(async () => (await app.page.locator('.tile[data-msg^="arc:"] img').count()) >= 2, {
    message: "the archived picture and sticker tiles",
    timeout: 30000,
  });
  await shot(app, "media tab with the imported pictures");
  await app.page.locator('.tile[data-msg^="arc:"]').last().click({ button: "right" });
  await app.page.getByRole("menuitem", { name: "Go to message" }).click();
  await waitFor(async () => (await app.page.locator(".msg.arc.flash-highlight").count()) > 0, {
    message: "the archived message, flashed",
    timeout: 15000,
  });
  await shot(app, "media tab item opened at its archived message");

  step("the forum post renders");
  await app.page.locator(".chan-list, nav").getByText("help", { exact: true }).first().click();
  await shot(app, "forum board with the imported post");
  await app.page.getByRole("button", { name: "Open post: Crash on start" }).click();
  // The post's body, not the board's excerpt of it, which can still be on
  // screen beside or behind the opened post.
  await app.page.getByRole("log", { name: "Messages" }).getByText("It crashes when I open it").waitFor({ timeout: 30000 });
  await shot(app, "forum post from the archive");
});
