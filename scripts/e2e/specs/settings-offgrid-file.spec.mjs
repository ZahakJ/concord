// The file link from the settings page: switched on, a message sent in the
// guild waits in its outbox, Save writes it to a .bundles file, and the other
// member's Read a file takes it in through the link (its received count
// moves), with neither the words nor the group in the file.
import { test } from "../harness.mjs";

test("a guild message travels in a saved file", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Field site", members: [alice, bashir] });
  const ch = g.allChannels[0].id;

  step("both switch the file link on");
  const a = await alice.open({ viewport: "desktop" });
  const dlg = await a.openSettings("Off-grid links");
  await shot(a, "offgrid-off");
  await dlg.getByRole("switch", { name: /File \/ USB/ }).click();
  await waitFor(async () => (await alice.rpc("OffGrid")).links.find((l) => l.name === "file")?.running);
  await bashir.rpc("SetLinkEnabled", "file", true);

  step("a message waits in the outbox and is saved");
  await alice.send(ch, "water at the north ridge");
  const save = dlg.getByText(/Save 1 waiting as a file/);
  await save.waitFor();
  await shot(a, "offgrid-queued");
  const [dl] = await Promise.all([a.page.waitForEvent("download"), save.click()]);
  const file = await dl.createReadStream().then(async (s) => {
    const parts = [];
    for await (const c of s) parts.push(c);
    return Buffer.concat(parts);
  });
  assert.ok(file.subarray(0, 18).toString() === "CONCORD-BUNDLES/2\n", "a pack");
  assert.ok(!file.includes("north ridge"), "the words are not in the file");

  step("the other member reads the file through the link");
  const n = await bashir.rpc("ImportLinkPack", file.toString("base64"));
  assert.equal(n, 1);
  const view = await bashir.rpc("OffGrid");
  assert.equal(view.links.find((l) => l.name === "file").received, 1, "the bundle opened on Bashir's side");
  await bashir.waitForMessage(ch, "water at the north ridge");
});
