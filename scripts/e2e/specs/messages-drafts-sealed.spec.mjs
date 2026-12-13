// Drafts, failed sends and settings live in the account's sealed store, not
// in the browser's storage (docs/PERSONAL-INVITES.md 12.5, stage S1). Page
// storage is served before unlock: anyone who can open the page could read
// a draft there with the browser's own tools, no passphrase needed.
import { test, sleep } from "../harness.mjs";

// Every value in the page's localStorage and sessionStorage, as one string.
const pageStorage = (page) =>
  page.evaluate(() => {
    const all = [];
    for (const st of [localStorage, sessionStorage]) {
      for (let i = 0; i < st.length; i++) all.push(`${st.key(i)}=${st.getItem(st.key(i))}`);
    }
    return all.join("\n");
  });

test("a draft survives a reload and a restart, and is never in page storage", async ({ world, assert, step, log }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Drafts", members: [alice] });
  const ch = g.channels.general;
  let a = await alice.open({ viewport: "laptop" });
  await a.openChannel("general", "Drafts");

  step("type a draft");
  const draft = "meet me behind the library at nine";
  await a.composer().click();
  await a.composer().pressSequentially(draft, { delay: 10 });
  await sleep(800); // past the store's debounce
  assert.equal(await a.composer().inputValue(), draft);

  step("it is in the account's sealed store, and nowhere in page storage");
  const values = await alice.rpc("PageValues");
  assert.equal(values[`concord.draft.${ch}`], draft);
  const stored = await pageStorage(a.page);
  log(`page storage after typing:\n${stored}`);
  assert.ok(!stored.includes("library"), "the draft is not in page storage");

  step("a reload brings it back");
  await a.reload();
  await a.openChannel("general", "Drafts");
  assert.equal(await a.composer().inputValue(), draft);

  step("so does a restart of the core");
  await alice.restart();
  a = await alice.open({ viewport: "laptop" });
  await a.openChannel("general", "Drafts");
  assert.equal(await a.composer().inputValue(), draft);
  assert.ok(!(await pageStorage(a.page)).includes("library"));

  step("sent, it is gone from the sealed store too");
  await a.composer().press("Enter");
  await a.waitForMessage(draft);
  await sleep(800);
  assert.equal((await alice.rpc("PageValues"))[`concord.draft.${ch}`], undefined);
});

test("an older build's drafts are carried over, and page storage is left with its allowlist", async ({ world, assert, step }) => {
  const [bashir] = await world.peers(1, { names: ["Bashir"] });
  const g = await world.guild({ name: "Upgrade", members: [bashir] });
  const ch = g.channels.general;
  const b = await bashir.open({ viewport: "laptop" });

  step("page storage as an older build left it, plus a planted key");
  await b.page.evaluate((ch) => {
    localStorage.removeItem("concord.pageStore");
    localStorage.setItem(`concord.draft.${ch}`, "written by the old build");
    localStorage.setItem("concord.prefs", JSON.stringify({ theme: "light" })); // the sealed copy is newer and wins
    localStorage.setItem("concord.planted", "<img src=x onerror=alert(1)>");
    localStorage.setItem("concord.ringtone", "<b>not a ringtone</b>");
    sessionStorage.setItem("concord.pendingLink", "CL1-planted");
  }, ch);

  step("the next unlock moves the account's values into the sealed store and deletes them from page storage");
  await b.reload();
  await b.openChannel("general", "Upgrade");
  assert.equal(await b.composer().inputValue(), "written by the old build");
  await sleep(800);
  const values = await bashir.rpc("PageValues");
  assert.equal(values[`concord.draft.${ch}`], "written by the old build");
  const left = await b.page.evaluate(() => ({
    keys: Object.keys(localStorage).sort(),
    session: Object.keys(sessionStorage),
  }));
  for (const k of left.keys) {
    assert.ok(!k.startsWith("concord.draft.") && k !== "concord.prefs" && k !== "concord.planted" && k !== "concord.ringtone", `${k} left in page storage`);
  }
  assert.ok(left.keys.includes("concord.pageStore"));
  assert.deepEqual(left.session, []);

  step("a draft written to page storage later (an older build again) is carried, the sealed one winning, and deleted");
  await b.page.evaluate((ch) => localStorage.setItem(`concord.draft.${ch}`, "planted later"), ch);
  await b.reload();
  await b.openChannel("general", "Upgrade");
  assert.equal(await b.composer().inputValue(), "written by the old build");
  assert.equal(await b.page.evaluate((ch) => localStorage.getItem(`concord.draft.${ch}`), ch), null);
  assert.equal((await bashir.rpc("PageValues"))[`concord.draft.${ch}`], "written by the old build");
});

test("two open pages of one account see each other's changes, and a setting each changed keeps both", async ({ world, assert, step, waitFor }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Tabs", members: [alice] });
  const ch = g.channels.general;
  const a = await alice.open({ viewport: "laptop" });
  const b = await alice.open({ viewport: "laptop" });
  const get = (app, k) => app.page.evaluate((k) => window.__concordPageStore.get(k), k);
  const prefs = async (app) => JSON.parse((await get(app, "concord.prefs")) || "{}");

  step("a draft typed in one page reaches the other's copy");
  await a.openChannel("general", "Tabs");
  await a.composer().click();
  await a.composer().pressSequentially("from the first page", { delay: 5 });
  await waitFor(async () => (await get(b, `concord.draft.${ch}`)) === "from the first page", { message: "draft announced" });

  step("each page changes a different setting");
  // Through the page's own settings: the theme in one, the visual effect in the other.
  const da = await a.openSettings("Appearance");
  await da.getByRole("radiogroup", { name: "Theme", exact: true }).getByRole("radio", { name: "Light", exact: true }).click();
  const db = await b.openSettings("Appearance");
  await db.getByRole("radiogroup", { name: "Visual effect" }).getByRole("radio", { name: /Seasonal/ }).click();
  await waitFor(
    async () => {
      const [pa, pb] = [await prefs(a), await prefs(b)];
      return pa.theme === "light" && pb.theme === "light" && pa.themeFx === "seasonal" && pb.themeFx === "seasonal";
    },
    { message: "both changes in both pages" },
  );
  await a.page.evaluate(() => window.__concordPageStore.flush());
  await b.page.evaluate(() => window.__concordPageStore.flush());
  const saved = JSON.parse((await alice.rpc("PageValues"))["concord.prefs"]);
  assert.equal(saved.theme, "light");
  assert.equal(saved.themeFx, "seasonal");
});
