// The channel editor, after the owner's first real use of "Who can see this":
// it worked (the bots lost #general) but the screen was hard to read, role
// picking was not obvious, the bots note sat tucked under the mode, the bots
// were still listed as members of #general, and channel editing could not be
// reached from Guild settings.
//
//  1. Access leads with a live summary of who can see the channel, then one
//     choice of three: Everyone, Everyone except…, Only….
//  2. Bots, roles and people are all picked in one place; the guild's roles
//     are offered as chips without searching.
//  3. The access state is one chip in the channel header (and in the
//     editor), in the core's words: "Everyone except bots".
//  4. A channel's members are who may read it, in the core (ChannelMembers,
//     the key's holders) and therefore in the member list, its count and the
//     mention picker.
//  5. Guild settings › Channels lists every channel and opens the same
//     editor: name, topic, order, category, access, delete.
import { test } from "../harness.mjs";

const setTheme = (app, theme) => app.prefs({ theme, memberPanel: true });

test("who can see a channel: one clear editor, the header says it, the member list follows it, Guild settings reaches it", async ({
  world,
  assert,
  step,
  waitFor,
  shot,
}) => {
  const [alice, bob, carol, robo] = await world.peers(4, { names: ["Alice", "Bob", "Carol", "Robo"] });
  const g = await world.guild({ name: "Workshop", members: [alice, bob, carol, robo] });
  const general = g.allChannels.find((c) => c.name === "general");
  const mods = await alice.rpc("UpsertRole", g.id, "", "Moderators", "#5b8def", 0, 2);
  const guests = await alice.rpc("UpsertRole", g.id, "", "Guests", "#e0a030", 0, 1);
  await alice.rpc("AssignRole", g.id, bob.fingerprint, mods, true);
  await alice.rpc("AssignRole", g.id, carol.fingerprint, guests, true);
  await alice.rpc("MarkBot", g.id, robo.fingerprint, true);
  await waitFor(async () => (await alice.rpc("Members", g.id)).find((m) => m.fingerprint === robo.fingerprint)?.bot === true, {
    message: "Robo marked",
  });
  const sees = async (p) => ((await p.guilds()).find((x) => x.id === g.id)?.channels || []).some((c) => c.id === general.id);

  const a = await alice.open({ viewport: "desktop", colorScheme: "dark" });
  const { page } = a;
  await setTheme(a, "dark");
  await a.reload();
  await a.openChannel("general", "Workshop");
  await a.settled();

  step("1. Who can see this opens the editor on Access, with the answer first");
  const row = page.locator(".channel").filter({ hasText: /^\s*#?\s*general(\s|$)/ }).first();
  await row.click({ button: "right" });
  await page.locator(".cm[role=menu]").getByText("Who can see this…", { exact: true }).click();
  const dlg = a.dialog();
  await dlg.waitFor({ state: "visible" });
  assert.equal(await dlg.getByRole("tab", { name: /Access/ }).getAttribute("aria-selected"), "true", "the editor did not open on Access");
  const modes = dlg.getByRole("radiogroup", { name: "Who can read" });
  for (const m of ["Everyone", "Everyone except…", "Only…"]) await modes.getByRole("radio", { name: m, exact: true }).waitFor();
  const summary = dlg.locator(".summary");
  await waitFor(async () => /Everyone\s+can see\s+#general/.test(await summary.innerText()), { message: "no summary for an open channel" });
  assert.match(await summary.innerText(), /4 of 4 members/);
  await shot(a, "dark access open");

  step("Everyone except…: bots are kept out by default, and the summary says who that is");
  await modes.getByRole("radio", { name: "Everyone except…" }).click();
  const keepOut = dlg.getByRole("group", { name: "Keep out" });
  await keepOut.locator(".token.bots").waitFor();
  await waitFor(async () => /Would lose access: Robo/.test(await summary.innerText()), { message: "the preview never named Robo" });
  assert.match(await summary.innerText(), /Everyone except bots\s+can see\s+#general/);
  assert.match(await summary.innerText(), /3 of 4 members/);

  step("2. Roles are offered without searching, next to bots and people");
  const offers = keepOut.locator(".offers");
  assert.ok(await offers.getByRole("button", { name: "Moderators" }).isVisible(), "Moderators is not offered");
  assert.ok(await offers.getByRole("button", { name: "Guests" }).isVisible(), "Guests is not offered");
  assert.ok(await keepOut.getByRole("searchbox", { name: /Add a person/ }).isVisible(), "no way to add a person");
  await offers.getByRole("button", { name: "Guests" }).click();
  await waitFor(async () => /Would lose access: Carol, Robo|Would lose access: Robo, Carol/.test(await summary.innerText()), {
    message: "keeping Guests out did not take Carol",
  });
  assert.match(await summary.innerText(), /Everyone except bots and Guests/);
  await shot(a, "dark access except");
  await keepOut.getByRole("button", { name: "Remove Guests" }).click();

  step("Only…: let in by role");
  await modes.getByRole("radio", { name: "Only…" }).click();
  const letIn = dlg.getByRole("group", { name: "Let in" });
  await letIn.locator(".offers").getByRole("button", { name: "Moderators" }).click();
  await waitFor(async () => /Only Moderators/.test(await summary.innerText()), { message: "Only Moderators not summarised" });
  await waitFor(async () => /2 of 4 members/.test(await summary.innerText()), { message: "Only Moderators should be Alice and Bob" });
  await shot(a, "dark access only");

  step("back to Everyone except bots, and save");
  await modes.getByRole("radio", { name: "Everyone except…" }).click();
  await waitFor(async () => /Everyone except bots\s+can see/.test(await summary.innerText()), { message: "not back to except bots" });
  await dlg.getByRole("button", { name: "Review…" }).click();
  await dlg.getByRole("button", { name: "Save access" }).click();
  await dlg.waitFor({ state: "hidden" });
  await waitFor(async () => !(await sees(robo)), { timeout: 60000, message: "Robo still sees #general" });

  step("4. The core: #general's members are who may read it, Robo is still in the guild");
  const members = await alice.rpc("ChannelMembers", g.id, general.id);
  assert.deepEqual([...members].sort(), [alice.fingerprint, bob.fingerprint, carol.fingerprint].sort());
  const keyed = (await alice.rpc("ChannelAccess", g.id, general.id, "")).allowed;
  assert.deepEqual([...members].sort(), [...keyed].sort(), "members differ from the key's holders");
  // Bob's node learns the new access from Alice's commit, whenever that
  // reaches it: wait for it to agree rather than ask at once.
  const want = JSON.stringify([...members].sort());
  await waitFor(async () => JSON.stringify([...(await bob.rpc("ChannelMembers", g.id, general.id))].sort()) === want, {
    timeout: 60000,
    message: "Bob's node to agree on #general's members",
  });
  assert.ok((await alice.rpc("Members", g.id)).some((m) => m.fingerprint === robo.fingerprint), "Robo left the guild");

  step("3. The header says who can see it, in one chip");
  const chip = page.locator(".chat-head .access-pill");
  await waitFor(async () => /Everyone except bots/.test((await chip.innerText().catch(() => "")) || ""), {
    timeout: 20000,
    message: "the header chip does not say Everyone except bots",
  });

  step("4. …and the member list, its count and the mention picker follow the core");
  const panel = page.locator(".member-name");
  await waitFor(async () => (await panel.filter({ hasText: "Robo" }).count()) === 0, { message: "Robo is still listed as a member of #general" });
  assert.ok((await panel.filter({ hasText: "Bob" }).count()) > 0, "Bob vanished from the list");
  assert.match(await page.locator(".chan-scope").innerText(), /1 kept out/);
  assert.equal((await page.locator(".chat-head .n.count").innerText()).trim(), "3", "the header counts the guild, not the channel");
  await a.composer().click();
  await a.composer().fill("@Ro");
  await page.waitForTimeout(400);
  assert.equal(await page.locator(".suggest-item", { hasText: "Robo" }).count(), 0, "Robo is offered for a mention where it cannot read");
  await a.composer().fill("");
  await shot(a, "dark header and members");

  step("the header chip opens the editor on Access; its head says the same");
  await chip.click();
  await dlg.waitFor({ state: "visible" });
  assert.equal(await dlg.getByRole("tab", { name: /Access/ }).getAttribute("aria-selected"), "true");
  assert.match(await dlg.locator(".access-chip").innerText(), /Everyone except bots/);
  await a.closeModals();

  step("5. Guild settings › Channels lists every channel and opens the same editor");
  await alice.rpc("CreateChannel", g.id, "random", "", "");
  await waitFor(async () => ((await alice.guilds()).find((x) => x.id === g.id)?.channels || []).some((c) => c.name === "random"), {
    message: "random was never created",
  });
  await page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await dlg.getByRole("button", { name: /^Channels/ }).click();
  const list = dlg.locator(".col");
  await list.locator('[data-channel="random"]').waitFor();
  assert.match(await list.locator('[data-channel="general"] .k-meta').innerText(), /Everyone except bots/);
  await page.waitForTimeout(300);
  await shot(a, "dark guild channels");

  step("move general below random, and back");
  const order = async () => list.locator(".k-row").evaluateAll((els) => els.map((e) => e.dataset.channel));
  const before = await order();
  const gi = before.indexOf("general");
  const ri = before.indexOf("random");
  assert.ok(gi >= 0 && ri >= 0, `both listed: ${before}`);
  await dlg.getByRole("button", { name: "Reorder", exact: true }).click();
  await list.getByRole("button", { name: "Move #general", exact: true }).focus();
  if (gi < ri) {
    await page.keyboard.press("ArrowDown");
    await waitFor(async () => (await order()).indexOf("general") > (await order()).indexOf("random"), { message: "general did not move down" });
  } else {
    await page.keyboard.press("ArrowUp");
    await waitFor(async () => (await order()).indexOf("general") < (await order()).indexOf("random"), { message: "general did not move up" });
  }
  await dlg.getByRole("button", { name: "Done" }).click();

  step("edit #general's topic from Guild settings: the same editor, rail kept");
  await list.getByRole("button", { name: "Edit #general" }).click();
  await dlg.getByRole("tab", { name: /General/ }).waitFor();
  assert.ok(await dlg.locator("nav, .rail, [class*=rail]").first().isVisible(), "the editor lost the guild rail");
  await dlg.getByRole("textbox", { name: "Topic" }).fill("Where the workshop talks");
  await dlg.getByRole("button", { name: "Save", exact: true }).click();
  await waitFor(
    async () => ((await alice.guilds()).find((x) => x.id === g.id)?.channels || []).find((c) => c.id === general.id)?.topic === "Where the workshop talks",
    { message: "the topic was not saved" },
  );
  await dlg.getByRole("tab", { name: /Access/ }).click();
  await dlg.getByRole("radiogroup", { name: "Who can read" }).waitFor();
  await shot(a, "dark editor from guild settings");

  step("delete #random from its editor's danger zone");
  await page.keyboard.press("Escape");
  await list.locator('[data-channel="random"]').waitFor();
  await list.getByRole("button", { name: "Edit #random" }).click();
  await dlg.locator(".set-sec.danger").getByRole("button", { name: "Delete channel" }).click();
  await a.dialog().getByRole("button", { name: /^Delete/ }).last().click();
  await waitFor(async () => !((await alice.guilds()).find((x) => x.id === g.id)?.channels || []).some((c) => c.name === "random"), {
    message: "random was not deleted",
  });
  await list.locator('[data-channel="general"]').waitFor();
  assert.equal(await list.locator('[data-channel="random"]').count(), 0, "random is still listed");
  await a.closeModals();

  step("light: the same screens");
  const l = await alice.open({ viewport: "desktop", colorScheme: "light" });
  await setTheme(l, "light");
  await l.reload();
  await l.openChannel("general", "Workshop");
  await l.settled();
  await l.page.waitForTimeout(500);
  await shot(l, "light header and members");
  await l.page.locator(".chat-head .access-pill").click();
  await l.dialog().locator(".summary").waitFor();
  await l.page.waitForTimeout(500);
  await shot(l, "light access");
  await l.closeModals();
  await l.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  await l.dialog().getByRole("button", { name: /^Channels/ }).click();
  await l.dialog().locator(".col .k-row").first().waitFor();
  await l.page.waitForTimeout(300);
  await shot(l, "light guild channels");
});
