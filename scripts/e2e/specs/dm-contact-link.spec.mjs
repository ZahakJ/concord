// Contact links (docs/CONTACT-LINKS.md), end to end through the UI: Alice
// makes her link on the Account page; Bashir, who shares no guild with her,
// pastes it into New message, sees whose it is and sends a request; nothing
// opens until Alice accepts it in Message requests; then the one-to-one opens
// on both sides and carries a message.
import { test } from "../harness.mjs";

test("a contact link brings a stranger in only through Accept", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);

  step("Alice makes her link on the Account page");
  const a = await alice.open();
  await a.openSettings("Account");
  await a.dialog().getByText("Your contact link", { exact: true }).click();
  await a.dialog().getByRole("button", { name: "Make your link" }).click();
  const urlEl = a.page.locator('[data-testid="contact-link-main"] code');
  await urlEl.waitFor();
  const url = (await urlEl.textContent()).trim();
  assert.match(url, /^concord:\/\/contact\?c=CC1[A-Za-z0-9_-]+$/);
  await a.closeModals();

  step("Bashir pastes it into New message and sees whose it is");
  const b = await bashir.open();
  await b.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  await b.page.getByRole("button", { name: "New message" }).first().click();
  await b.dialog().locator("input.search").fill(url);
  await b.dialog().getByRole("button", { name: "Open this contact link" }).click();
  const open = b.page.locator('[data-testid="contact-open"]');
  await open.waitFor();
  assert.equal((await open.locator(".name").textContent()).trim(), "Alice");
  assert.equal((await open.locator(".fpr").textContent()).trim(), alice.fingerprint);
  await b.dialog().getByRole("textbox").fill("from the reading group");
  await b.dialog().getByRole("button", { name: "Send request" }).click();
  await b.dialog().getByText(/on its way|will go out/).waitFor();

  step("the request waits in Alice's tray; nobody has joined anything");
  const reqs = await waitFor(async () => {
    const r = await alice.rpc("ContactRequests");
    return r?.length ? r : null;
  }, { timeout: 60000, message: "the request never reached Alice" });
  assert.equal(reqs[0].from, bashir.fingerprint);
  assert.equal(reqs[0].note, "from the reading group");
  const dmsOf = async (p) => (await p.guilds()).filter((g) => g.kind === "dm" && !g.dmNotes && !g.dmNotesCopy);
  assert.equal((await dmsOf(bashir)).length, 0, "Bashir holds a conversation before the accept");

  step("Alice accepts in Message requests");
  await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  await a.page.getByRole("button", { name: /Message requests/ }).first().click();
  const row = a.page.locator('[data-testid="contact-request"]');
  await row.waitFor();
  await row.getByRole("button", { name: "Show their note" }).click();
  await row.getByText("from the reading group").waitFor();
  await row.getByRole("button", { name: "Accept" }).click();
  await row.waitFor({ state: "detached" });

  step("the one-to-one opens on both sides and carries a message");
  const dm = await waitFor(async () => {
    const d = await dmsOf(bashir);
    return d.length === 1 ? d[0] : null;
  }, { timeout: 90000, message: "Bashir never got the conversation" });
  const ch = dm.channels?.[0]?.id;
  assert.ok(ch, "the conversation has a channel");
  await bashir.send(ch, "hello Alice");
  await alice.waitForMessage(ch, "hello Alice", { timeout: 60000 });
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
  assert.deepEqual(b.errors, [], b.errors.join("\n"));
});
