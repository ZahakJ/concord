// The owner links himself to his own archived persona in one tap
// (docs/MIGRATION-DISCORD.md 2.5). He made the export, so there is no code,
// no post and no Confirm step: This is me on the card signs his claim and
// confirms it on basis self together. The link shows on his card at once,
// reaches a member as "Linked by Alice to themselves", and leaves nothing
// waiting in Link requests. From then on Ada's rows draw Alice's live name
// and picture with "imported as Ada" beside them, with no switch to turn
// on, and the name opens Alice's own profile card with its "Imported as Ada"
// section. A member, on the same card, is pointed at the
// personal invite and offered the code flow only behind a quiet link.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

// An 8x8 PNG, Alice's live picture.
const AVATAR =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAgAAAAICAIAAABLbSncAAAAEklEQVR4nGP4z8CAFWEXHbQSACj/P8Fu7N9hAAAAAElFTkSuQmCC";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");

test("the owner claims his own archived persona in one tap, and the link shows", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  step("Alice imports the export");
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  await waitFor(async () => (await bashir.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "Bashir to have the archive" });
  const ada = (await alice.rpc("ChronicleAuthors", g.id, "", 50)).find((x) => x.name === "Ada");
  assert.ok(ada, "Ada is in the archive");

  step("on Ada's card Alice sees one button, This is me, and what it does");
  const a = await alice.open({ viewport: "desktop" });
  await a.openChannel("general", "Benzene");
  await a.page.locator(".arc-sender", { hasText: "Ada" }).first().waitFor({ timeout: 30000 });
  await a.page.locator(".arc-sender", { hasText: "Ada" }).first().click();
  const card = a.page.locator(".arc-card", { has: a.page.locator(".pname", { hasText: "Ada" }) }).first();
  await card.waitFor();
  const self = card.getByTestId("arc-self");
  assert.equal(await self.innerText(), "This is me", "the owner's button");
  assert.equal(await card.getByTestId("arc-claim").count(), 0, "no code flow for the owner");
  assert.ok(/at once/.test(await card.getByTestId("arc-next").innerText()), "one line says what happens next");
  await shot(a, "owner card before the tap dark desktop");

  step("one tap: the link shows on the card, with no request left waiting");
  await self.click();
  const line = card.getByTestId("arc-link-line");
  await line.waitFor({ timeout: 15000 });
  assert.ok(/^Linked by Alice to themselves on /.test((await line.innerText()).trim()), `the link line: ${await line.innerText()}`);
  assert.equal(await a.page.locator(".modal, .dialog").count(), 0, "no sheet opened on the way");
  await shot(a, "owner card linked dark desktop");
  const links = await alice.rpc("ChronicleLinks", g.id);
  assert.equal(links.length, 1, "one link");
  assert.equal(links[0].basis, "self", "on basis self");
  assert.equal(links[0].member, alice.fingerprint, "to Alice");
  assert.equal(((await alice.rpc("ChronicleLinkQueue", g.id)) || []).length, 0, "nothing waits in Link requests");

  step("Ada's rows now draw Alice, and open Alice's profile card");
  await a.page.locator(".arc-card-x").click().catch(() => {});
  const adaRow = a.page.locator(".msg.arc", { has: a.page.getByTestId("arc-imported-as") }).first();
  await adaRow.waitFor({ timeout: 15000 });
  assert.equal((await adaRow.getByTestId("arc-imported-as").innerText()).trim(), "· imported as Ada", "the archive's name stays on the row");
  assert.equal((await adaRow.locator(".arc-sender").innerText()).trim(), "Alice", "the row draws Alice's live name");
  assert.ok(links[0].look, "drawn as the member with no record of hers");
  await adaRow.locator(".arc-sender").click();
  const section = a.page.getByTestId("persona-section");
  await section.waitFor({ timeout: 10000 });
  assert.ok(/Imported as Ada/.test(await section.innerText()), "her profile card carries Imported as Ada");
  assert.equal(await a.page.locator(".arc-card").count(), 0, "no archive card for her linked persona");
  for (const id of ["persona-use-look", "persona-leave", "persona-unlink"]) {
    assert.equal(await section.getByTestId(id).count(), 1, `${id} is on her card`);
  }
  assert.equal(await section.getByTestId("persona-live-notice").count(), 0, "a link made in this build gets no one-time line");
  await a.page.waitForTimeout(500); // the card's entrance
  await shot(a, "owner profile card imported as dark desktop");
  await a.page.keyboard.press("Escape");

  step("with her live name the same as the archive's, the row still draws her live picture");
  await alice.rpc("SetProfile", "Ada", "", "", "#e8743b", AVATAR, "", "online", "", "", "", "", "", "");
  await waitFor(async () => {
    const rows = a.page.locator(".msg.arc", { has: a.page.locator(".arc-sender", { hasText: /^Ada$/ }) });
    if ((await rows.count()) === 0) return false;
    const row = rows.first();
    if ((await row.getByTestId("arc-imported-as").count()) !== 0) return false;
    return (await row.locator(".avatar img").first().getAttribute("src").catch(() => "")) === AVATAR;
  }, { timeout: 30000, message: "Ada's row to draw Alice's live picture with no imported-as" });
  await alice.rpc("SetProfile", "Alice", "", "", "#e8743b", "", "", "online", "", "", "", "", "", "");
  await waitFor(async () => (await a.page.getByTestId("arc-imported-as").count()) > 0, { timeout: 30000, message: "imported as Ada back on her rows" });

  step("Bashir reads the same link, and his own way in is the personal invite");
  await waitFor(async () => (await bashir.rpc("ChronicleLinks", g.id))?.[0]?.basis === "self", { timeout: 60000, message: "Bashir to receive the link" });
  const b = await bashir.open({ viewport: "phone", prefs: { theme: "light" } });
  await b.openChannel("general", "Benzene");
  await b.page.locator(".arc-linkmark").first().waitFor({ timeout: 30000 });
  await waitFor(async () => (await b.page.locator(".msg.arc .arc-sender", { hasText: "Alice" }).count()) > 0, {
    timeout: 30000, message: "Bashir to see Ada's rows drawn as Alice",
  });
  await b.page.locator(".arc-sender", { hasText: "Grace" }).first().click();
  const gcard = b.page.locator(".arc-card", { has: b.page.locator(".pname", { hasText: "Grace" }) }).first();
  await gcard.waitFor();
  assert.equal(await gcard.getByTestId("arc-self").count(), 0, "a member has no one-tap");
  assert.ok(/personal invite/.test(await gcard.getByTestId("arc-invite-way").innerText()), "the personal invite comes first");
  assert.equal(await gcard.getByTestId("arc-claim").innerText(), "Joined without an invite?", "the code flow is the quiet link");
  await shot(b, "member card light phone");
});
