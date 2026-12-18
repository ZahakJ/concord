// The guild Members sheet on a phone is a native list: one row per member at
// list height (48-72px), the name with roles and standing on one secondary
// line, filter chips in place of a dropdown, no placeholder dashes and no
// footer essay. Checkboxes exist only in select mode, entered by a long-press,
// with a contextual action bar that gives or takes a role from the selection.
// The desktop keeps its table, with chips and a select mode.
import { test, sleep } from "../harness.mjs";

async function openMembers(a, phone) {
  const { page } = a;
  if (phone) await a.openGuild("Pottery");
  else await a.openChannel("general", "Pottery");
  await page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
  await a.dialog().getByRole("button", { name: /^Members/ }).first().click();
  await a.dialog().getByRole("searchbox", { name: "Search members" }).or(a.dialog().getByRole("textbox", { name: "Search members" })).waitFor();
  await sleep(400);
}

test("phone: the Members sheet is a native list with long-press select mode", async ({ world, assert, step, shot, waitFor }) => {
  const [alice, bashir, cora, dan] = await world.peers(4, { names: ["Alice", "Bashir", "Cora", "Dan"] });
  const g = await world.guild({ name: "Pottery", members: [alice, bashir, cora, dan] });
  const crew = await alice.rpc("UpsertRole", g.id, "", "Kiln crew", "#e0803a", 0, 1);
  await alice.rpc("AssignRole", g.id, bashir.fingerprint, crew, true);

  for (const theme of ["dark", "light"]) {
    step(`phone ${theme}`);
    const a = await alice.open({ viewport: "phone", colorScheme: theme });
    await a.prefs({ theme });
    await a.reload();
    await openMembers(a, true);
    const dlg = a.dialog();
    await dlg.getByText("Kiln crew").first().waitFor();
    await shot(a, `members ${theme}`);

    const rows = dlg.locator(".m-row");
    assert.equal(await rows.count(), 4, "one row per member");
    const hs = await rows.evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().height)));
    for (const h of hs) assert.ok(h >= 48 && h <= 72, `a row is ${h}px tall: ${hs}`);
    assert.equal(await dlg.locator('input[type="checkbox"]:visible').count(), 0, "checkboxes outside select mode");
    assert.doesNotMatch(await dlg.innerText(), /^\s*—\s*$/m, "a placeholder dash");
    assert.doesNotMatch(await dlg.innerText(), /keeps no join dates/, "the footer essay");
    const chips = dlg.getByRole("radiogroup", { name: "Filter members" }).getByRole("radio");
    assert.ok((await chips.count()) >= 3, "filter chips: Everyone, No role, Kiln crew");
    await chips.filter({ hasText: "Kiln crew" }).click();
    // Dark gives Cora and Dan the role in select mode, so light sees three.
    assert.equal(await rows.count(), theme === "dark" ? 1 : 3, "the Kiln crew chip filters to who has it");
    await chips.first().click();
    assert.equal(await rows.count(), 4);

    if (theme === "dark") {
      step("long-press enters select mode with an action bar");
      await a.longPress(rows.filter({ hasText: "Cora" }));
      const cab = dlg.getByRole("toolbar", { name: "Selection" });
      await cab.waitFor();
      assert.match(await cab.innerText(), /1 selected/);
      await rows.filter({ hasText: "Dan" }).click();
      assert.match(await cab.innerText(), /2 selected/);
      assert.equal(await dlg.locator('.m-row[aria-pressed="true"]').count(), 2);
      await shot(a, "members select mode");
      await cab.getByRole("button", { name: "Give role" }).click();
      await a.page.getByRole("menuitem", { name: "Kiln crew" }).click();
      await cab.waitFor({ state: "detached" });
      const got = await alice.rpc("Members", g.id).catch(() => null);
      if (Array.isArray(got)) {
        for (const p of [cora, dan]) {
          const m = got.find((x) => x.fingerprint === p.fingerprint);
          assert.ok(m?.roleIds?.includes(crew), `${p.name} did not get Kiln crew`);
        }
      }
      step("Back leaves select mode, not the sheet");
      await a.longPress(rows.filter({ hasText: "Cora" }));
      await cab.waitFor();
      await cab.getByRole("button", { name: "Leave select mode" }).click();
      await cab.waitFor({ state: "detached" });
      assert.equal(await dlg.locator('input[type="checkbox"]:visible, .m-row[aria-pressed], .m-row .k-check').count(), 0);
    }
    await a.close();
  }

  step("desktop: a table, chips, no placeholders, checkboxes only in select mode");
  const d = await alice.open({ viewport: "desktop" });
  await openMembers(d, false);
  const dd = d.dialog();
  await dd.locator("table.tbl").waitFor();
  assert.equal(await dd.locator(".m-row").count(), 0);
  await dd.getByRole("radiogroup", { name: "Filter members" }).waitFor();
  assert.ok(!(await dd.locator("table.tbl").innerText()).includes("—"), "a dash in the table");
  assert.equal(await dd.getByRole("checkbox").count(), 0, "checkboxes drawn outside select mode");
  await shot(d, "members desktop");
  await dd.getByRole("button", { name: "Select", exact: true }).click();
  await dd.getByRole("toolbar", { name: "Selection" }).waitFor();
  assert.ok((await dd.getByRole("checkbox").count()) > 0, "no checkboxes in select mode");
  await shot(d, "members desktop select");
  await dd.getByRole("button", { name: "Leave select mode" }).click();
  await waitFor(async () => (await dd.getByRole("checkbox").count()) === 0, { message: "select mode did not end" });
});
