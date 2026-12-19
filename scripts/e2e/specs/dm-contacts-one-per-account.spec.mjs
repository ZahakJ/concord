// The New message picker lists people, not devices. A contact with a phone and
// a laptop used to come back as two rows under one name (the picker keys rows
// by account, so the second was a duplicate key and the list broke), and the
// verified mark followed whichever row the device had been verified through.
import { test } from "../harness.mjs";

test("a contact with two devices is one person in the New message picker", async ({ world, assert, step, waitFor, shot, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Devices", members: [alice, bashir] });

  step("Alice verifies Bashir; he then links a phone, and Alice meets it");
  // Verified before the phone exists: the phone's row is recorded after.
  await alice.rpc("VerifyFingerprint", bashir.fingerprint);
  const phone = await world.linkDevice(bashir, { name: "BashirPhone" });
  await world.settleGuild({ id: g.id, name: g.name }, [alice, bashir, phone]);
  // The core's own view of whom Alice has seen, whatever shape it answers in:
  // one row per device before, one per account with its devices after.
  const seen = async () => {
    const rows = ((await alice.rpc("Contacts")) || []).filter((c) => c.fingerprint === bashir.fingerprint);
    return rows.reduce((n, c) => n + (c.devices ? c.devices.length : c.peerId.startsWith("fpr:") ? 0 : 1), 0);
  };
  await waitFor(async () => (await seen()) >= 2, { timeout: 90000, interval: 1000, message: "Alice to see both of Bashir's devices" });

  step("the picker shows him once, verified");
  const a = await alice.open();
  await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  await a.page.getByRole("button", { name: "New message" }).first().click();
  const rows = a.page.locator(".row", { has: a.page.locator(".nm", { hasText: bashir.name }) });
  await rows.first().waitFor({ state: "visible" });
  await sleep(600); // the dialog fades in; this is only for the picture
  await shot(a, "new-message-picker");
  assert.equal(await rows.count(), 1, "Bashir has more than one row");
  assert.equal(await rows.first().locator(".vbadge").count(), 1, "Bashir's row has no verified mark");
  assert.deepEqual(a.errors, [], a.errors.join("\n"));

  step("the core lists him once, verified, with both devices");
  const contacts = (await alice.rpc("Contacts")).filter((c) => c.fingerprint === bashir.fingerprint);
  assert.equal(contacts.length, 1, `Bashir listed ${contacts.length} times`);
  assert.ok(contacts[0].verified, "Bashir verified, his contact not");
  assert.ok(contacts[0].devices.includes(bashir.peerId) && contacts[0].devices.includes(phone.peerId), JSON.stringify(contacts[0]));
});
