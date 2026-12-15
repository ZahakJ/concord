// The two guild dialogs, Invite people and Create a guild, in both themes on
// a desktop and a phone. Copy invite puts a readable invitation on the
// clipboard (lib/invitetext.js) with no link in it, and is the only Copy; a
// friend pastes the whole invitation into Join and is in.
// Both dialogs pass the layout audit, and the screenshots are kept.
import { test, sleep } from "../harness.mjs";
import { auditLayout } from "../layoutaudit.mjs";
import { JOIN_HINT, inviteCodeIn, inviteText } from "../../../frontend/src/lib/invitetext.js";

async function clip(page, click) {
  await page.evaluate(() => navigator.clipboard.writeText(""));
  await click();
  let got = "";
  for (let i = 0; i < 50 && !got; i++) {
    got = await page.evaluate(() => navigator.clipboard.readText());
    if (!got) await sleep(100);
  }
  return got;
}

test("guild dialogs: invite copies the invitation, create is compact, both lay out clean", async ({ world, assert, step, waitFor, shot, log }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  const g = await world.guild({ name: "Lantern Makers", members: [alice], channels: ["ideas"] });

  const hitsOf = async (app, phone, where) => {
    await sleep(500);
    const hits = await app.page.evaluate(auditLayout, { phone, edge: 8, screenEdge: 12 });
    for (const h of hits) log(`${where}: ${h.kind}${h.side ? ":" + h.side : ""} ${h.path || ""} ${h.text || ""}`);
    return hits.length;
  };

  let invitation = "";
  for (const theme of ["dark", "light"]) {
    for (const vp of ["desktop", "phone"]) {
      const tag = `${vp} ${theme}`;
      const phone = vp === "phone";
      step(`invite, ${tag}`);
      const a = await alice.open({ viewport: vp, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      const { page } = a;
      if (phone) {
        await a.openGuild("Lantern Makers");
        await page.getByRole("button", { name: "Invite people", exact: true }).first().click();
      } else {
        await a.openChannel("general", "Lantern Makers");
        await page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
        await page.getByRole("menuitem", { name: "Invite people" }).click();
      }
      const dlg = a.dialog();
      await dlg.getByRole("button", { name: "Copy invite" }).waitFor({ state: "visible" });
      await dlg.locator(".qr img").waitFor({ state: "visible" });
      assert.equal(await dlg.locator(".gname").textContent(), "Lantern Makers", "the head names the guild");

      assert.equal(await hitsOf(a, phone, `invite ${tag}`), 0, `invite dialog layout, ${tag}`);
      await shot(a, `invite ${tag}`);

      const text = await clip(page, () => dlg.getByRole("button", { name: "Copy invite" }).click());
      const code = inviteCodeIn(text);
      assert.match(code, /^CI1/, "the invitation carries the code");
      assert.equal(text, inviteText("Lantern Makers", code), "Copy invite copies the invitation");
      assert.ok(text.startsWith("Join Lantern Makers on Concord: CI1"));
      assert.ok(text.endsWith(JOIN_HINT));
      assert.doesNotMatch(text, /https?:|www\.|:\/\//i, "no link in the invitation");
      // One way to copy, and no troubleshooting link in the sheet.
      assert.equal(await dlg.getByRole("button", { name: /^Cop(y|ied)\b/ }).count(), 1, "Copy invite is the only Copy");
      assert.equal(await dlg.getByText("Can people reach me?").count(), 0, "the reach check lives in Connection");
      invitation = text;
      await a.closeModals().catch(() => {});

      step(`create, ${tag}`);
      await a.switcherAction("Create a guild");
      const c = a.dialog();
      const field = c.getByLabel("Guild name");
      await field.waitFor({ state: "visible" });
      await field.fill("Night Owls");
      // The name is said once: in the field. No echo in a header.
      assert.equal(await c.getByText("Night Owls", { exact: true }).count(), 0, "no header echo of the name");
      assert.equal(await c.locator("textarea").count(), 0, "the description waits behind its link");
      assert.equal(await c.getByRole("radio").count(), 4, "four starter tiles");
      const empty = c.getByRole("radio", { name: /Start empty/ });
      assert.match(await empty.textContent(), /#general/, "Start empty says what it makes");
      await c.getByRole("radio", { name: /Community/ }).click();
      assert.equal(await c.getByRole("button", { name: /^Create/ }).count(), 1, "one primary");
      assert.equal(await hitsOf(a, phone, `create ${tag}`), 0, `create dialog layout, ${tag}`);
      await shot(a, `create ${tag}`);
      await c.getByRole("button", { name: "Add description" }).click();
      await c.locator("textarea").waitFor({ state: "visible" });
      assert.equal(await hitsOf(a, phone, `create+desc ${tag}`), 0, `create dialog with description, ${tag}`);
      await shot(a, `create desc ${tag}`);
      await a.closeModals().catch(() => {});
      await a.close();
    }
  }

  step("Bob pastes the whole invitation into Join and is in");
  const b = await bob.open();
  await b.joinGuild(invitation, "Lantern Makers");
  await waitFor(async () => (await bob.guilds()).some((x) => x.id === g.id), { message: "Bob never joined" });
}, { timeout: 15 * 60 * 1000 });
