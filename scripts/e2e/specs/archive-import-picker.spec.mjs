// The import wizard's picker. With no native chooser (the suite gives the
// peers no desktop) the pick step is the in-app browser: quick places,
// breadcrumbs, a filter, an export badge, the keyboard. A link out of the
// home is not listed and cannot be browsed. A single exported file imports
// as one channel through the "Enter a path" field, and the last export used
// comes back as Recent. Where a native chooser exists (faked here at the
// RPC, so no dialog opens anywhere) the step offers it first.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const SHOTS = process.env.PICKER_SHOTS || "";

// A home of the test's own: the peer's HOME points here, so the browser
// lists this and never the home of whoever runs the suite.
function makeHome(base) {
  const home = path.join(base, "picker-home");
  const exp = path.join(home, "Downloads", "benzene-export");
  fs.mkdirSync(exp, { recursive: true });
  for (const d of ["Documents/notes", "Desktop", "Music", ".config", "Downloads/old-installers"]) {
    fs.mkdirSync(path.join(home, d), { recursive: true });
  }
  fs.writeFileSync(path.join(home, "Downloads", "invoice-2026.pdf"), Buffer.alloc(48_000));
  fs.writeFileSync(path.join(home, "Documents", "reading-list.md"), "# list\n");
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", exp], { cwd: repo, stdio: "ignore" });
  fs.symlinkSync("/etc", path.join(home, "escape"));
  return { home, exp };
}

async function openWizard(app) {
  if (app.opts.viewport === "phone") {
    await app.phoneHome();
    const gear = app.page.getByRole("button", { name: "Guild settings" }).first();
    if (!(await gear.isVisible().catch(() => false))) await app.page.getByRole("button", { name: /^Guilds/ }).tap();
    await gear.tap();
  } else {
    await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  }
  // Import is the history page's own action (guild settings › Imported history).
  await app.dialog().getByText("Imported history", { exact: true }).first().click();
  await app.dialog().getByRole("button", { name: "Import a chat archive" }).click();
}

async function save(app, shot, name) {
  await shot(app, name);
  if (SHOTS) {
    fs.mkdirSync(SHOTS, { recursive: true });
    await app.page.screenshot({ path: path.join(SHOTS, `${name.replace(/\s+/g, "-")}.png`) });
  }
}

test("the import picker: browse, badge, keyboard, containment, a single file, recent", async ({ world, assert, step, waitFor, shot }) => {
  const [alice] = await world.peers(1, { names: ["Alice"], start: false });
  const { home, exp } = makeHome(path.dirname(alice.home));
  alice.env.HOME = home;
  for (const k of ["DOWNLOAD", "DOCUMENTS", "DESKTOP"]) alice.env[`XDG_${k}_DIR`] = "";
  await alice.start();
  await alice.unlock();
  const g = await world.guild({ name: "Benzene", members: [alice] });

  step("the core refuses to list outside the home, and through a link out");
  for (const p of ["/etc", path.join(home, "escape"), path.join(home, "..")]) {
    let refused = false;
    try {
      await alice.rpc("BrowseDir", p);
    } catch {
      refused = true;
    }
    assert.ok(refused, `BrowseDir ${p} was refused`);
  }
  {
    let refused = false;
    try {
      await alice.rpc("BrowseDir", path.join(home, ".config"));
    } catch {
      refused = true;
    }
    assert.ok(refused, "a hidden folder is not listed unless hidden names are asked for");
    const top = await alice.rpc("BrowseDir", home);
    assert.ok(!top.entries.some((e) => e.name.startsWith(".")), "no hidden names by default");
    const all = await alice.rpc("BrowseDir", home, true);
    assert.ok(all.entries.some((e) => e.name === ".config"), "Show hidden lists them");
  }

  const app = await alice.open({ viewport: "desktop" });
  await app.openChannel(g.allChannels[0].name || "general", "Benzene");
  await openWizard(app);
  const d = app.dialog();

  step("no native chooser: the step is the browser, at home, with places");
  const list = d.getByRole("listbox", { name: "Folder contents" });
  await list.waitFor();
  const places = d.getByRole("navigation", { name: "Places" });
  for (const p of ["Home", "Downloads", "Documents", "Desktop"]) {
    await places.getByRole("button", { name: p, exact: true }).waitFor();
  }
  const names = await list.locator(".nm").allInnerTexts();
  assert.ok(!names.includes("escape"), `a link to /etc is not listed: ${names}`);
  assert.ok(!names.includes(".config"), "hidden folders stay hidden");
  assert.equal(names[0], "Desktop", `folders first, by name: ${names}`);
  await d.getByLabel("Show hidden").check();
  await list.locator(".nm", { hasText: ".config" }).waitFor();
  await d.getByLabel("Show hidden").uncheck();
  await waitFor(async () => !(await list.locator(".nm").allInnerTexts()).includes(".config"), { message: ".config hidden again" });

  step("the keyboard: type-ahead, Enter opens, the export is badged and first");
  await list.focus();
  await app.page.keyboard.type("dow");
  await app.page.keyboard.press("Enter");
  await waitFor(async () => (await d.locator(".crumb.last").innerText()) === "Downloads", { message: "Downloads open" });
  const first = list.locator(".row").first();
  assert.equal(await first.locator(".nm").innerText(), "benzene-export", "the export sorts first");
  assert.ok(await first.locator(".badge").isVisible(), "the export wears its badge");
  await save(app, shot, "picker browser desktop dark");

  step("filter, then into the export, then use it");
  await d.getByRole("textbox", { name: "Filter this folder" }).fill("benz");
  assert.equal(await list.locator(".row").count(), 1, "the filter leaves the export");
  await app.page.keyboard.press("Enter"); // the one row
  await d.locator(".here-export").waitFor();
  await d.locator(".crumb.last", { hasText: "benzene-export" }).waitFor();
  await save(app, shot, "picker inside export desktop dark");
  await d.getByRole("button", { name: "Use this folder" }).click();
  await app.page.locator('[data-testid="clone-plan"]').waitFor({ timeout: 30000 });

  step("Backspace from the browser goes up; back at pick, Recent has the export");
  await d.locator(".actions").getByRole("button", { name: "Back", exact: true }).click();
  await list.waitFor();
  await d.getByRole("navigation", { name: "Places" }).getByRole("button", { name: "benzene-export" }).waitFor();
  await d.locator(".crumb.last", { hasText: "benzene-export" }).waitFor();
  await list.focus();
  await app.page.keyboard.press("Backspace");
  await d.locator(".crumb.last", { hasText: "Downloads" }).waitFor();

  step("a single exported file, through Enter a path");
  const one = fs.readdirSync(exp).find((n) => n.endsWith(".json") && n !== "guild.json");
  await d.getByRole("button", { name: "Enter a path" }).click();
  await app.page.locator("#chron-dir").fill(path.join(exp, one));
  await save(app, shot, "picker typed path desktop dark");
  await d.getByRole("button", { name: "Read", exact: true }).click();
  await waitFor(async () => (await d.getByTestId("import-facts").count()) > 0, { timeout: 30000, message: "the bill for one file" });
  const stats = await alice.rpc("ScanChatExport", path.join(exp, one));
  assert.equal(stats.channels.length, 1, "one file is one channel");
  assert.ok(!stats.clone, "the sidecar is not read for one file");
  await app.close();

  step("both themes, desktop and phone");
  for (const t of ["light", "dark"]) {
    for (const viewport of ["desktop", "phone"]) {
      const a = await alice.open({ viewport, colorScheme: t, prefs: { theme: t } });
      if (viewport !== "phone") await a.openChannel(g.allChannels[0].name || "general", "Benzene");
      await openWizard(a);
      const l = a.dialog().getByRole("listbox", { name: "Folder contents" });
      await l.waitFor();
      await a.dialog().getByRole("navigation", { name: "Places" }).getByRole("button", { name: "Downloads", exact: true }).click();
      await a.dialog().locator(".crumb.last", { hasText: "Downloads" }).waitFor();
      await save(a, shot, `picker browser ${viewport} ${t}`);
      await a.close();
    }
  }

  step("a native chooser, faked at the RPC: tiles first, a pick reads the folder");
  for (const t of ["light", "dark"]) {
    for (const viewport of ["desktop", "phone"]) {
      const a = await alice.open({ viewport, colorScheme: t, prefs: { theme: t } });
      let asked = 0;
      await a.page.route("**/rpc", async (route) => {
        const body = route.request().postDataJSON?.() || {};
        if (body.method === "ImportPicker") {
          const real = await route.fetch();
          const j = await real.json();
          return route.fulfill({ json: { result: { ...j.result, native: true, via: "portal" } } });
        }
        if (body.method === "ChooseImportPath") {
          asked++;
          return route.fulfill({ json: { result: exp } });
        }
        return route.fallback();
      });
      if (viewport !== "phone") await a.openChannel(g.allChannels[0].name || "general", "Benzene");
      await openWizard(a);
      const tile = a.dialog().getByRole("button", { name: /Choose a folder/ });
      await tile.waitFor();
      assert.equal(asked, 0, "the chooser opens only on a click");
      await save(a, shot, `picker native ${viewport} ${t}`);
      if (viewport === "desktop" && t === "dark") {
        await tile.click();
        await a.page.locator('[data-testid="clone-plan"]').waitFor({ timeout: 30000 });
        assert.equal(asked, 1, "one click, one chooser");
      }
      await a.close();
    }
  }
}, { timeout: 600_000 });
