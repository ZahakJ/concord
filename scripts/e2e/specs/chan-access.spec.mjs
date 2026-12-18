// Channel access (on by default; the spec sets CONCORD_CHANNEL_ACCESS=1 explicitly). The owner's first use:
// mark a bot from the member list, then keep bots out of #general from the
// channel's "Who can see this…" editor. The bot loses the channel; a member
// who may read but not post sees why instead of a composer.
import { test } from "../harness.mjs";

test("keep bots out of a channel, and read-only members see why", async ({ world, assert, step, waitFor, shot }) => {
  const peers = await world.peers(3, { names: ["Alice", "Bob", "Robo"], start: false });
  for (const p of peers) p.env.CONCORD_CHANNEL_ACCESS = "1";
  await Promise.all(peers.map((p) => p.start()));
  await Promise.all(peers.map((p) => p.unlock()));
  const [alice, bob, robo] = peers;
  const g = await world.guild({ name: "Workshop", members: peers });
  const general = g.allChannels.find((c) => c.type !== "voice") || g.allChannels[0];
  const sees = async (p) => ((await p.guilds()).find((x) => x.id === g.id)?.channels || []).some((c) => c.id === general.id);

  const a = await alice.open();
  await a.openChannel(general.name, "Workshop");

  step("Alice marks Robo as a bot from the member list");
  await a.page.locator(".mname", { hasText: "Robo" }).first().click({ button: "right" });
  await a.page.locator(".cm[role=menu]").getByText("Mark as bot", { exact: true }).click();
  await waitFor(async () => (await alice.rpc("Members", g.id)).find((m) => m.fingerprint === robo.fingerprint)?.bot === true, {
    message: "Robo was never marked as a bot",
  });

  step("Alice keeps bots out of #general");
  const row = a.page.locator(".channel").filter({ hasText: new RegExp(`^\\s*#?\\s*${general.name}(\\s|$)`) }).first();
  await row.click({ button: "right" });
  await a.page.locator(".cm[role=menu]").getByText("Who can see this…", { exact: true }).click();
  const dlg = a.dialog();
  await dlg.waitFor({ state: "visible" });
  await dlg.getByRole("radiogroup", { name: "Who can read" }).getByRole("radio", { name: "Everyone except…" }).click();
  // Bots are kept out by default once the rule restricts: the Bots token.
  const bots = dlg.getByRole("group", { name: "Keep out" }).locator(".token.bots");
  await bots.waitFor();
  assert.match(await bots.innerText(), /Bots\s*1 member/);
  await waitFor(async () => /Would lose access: Robo/.test(await dlg.innerText()), { message: "the preview never named Robo" });
  await dlg.locator(".enforced summary").click();
  const text = await dlg.innerText();
  assert.match(text, /What is enforced/);
  assert.match(text, /Members marked as bots are kept out/);
  await shot(a, "keep bots out");
  await dlg.getByRole("button", { name: "Review…" }).click();
  await dlg.getByRole("button", { name: "Save access" }).click();
  await dlg.waitFor({ state: "hidden" });

  step("Robo loses #general; Bob and Alice keep it");
  await waitFor(async () => !(await sees(robo)), { timeout: 60000, message: "Robo still sees #general" });
  assert.ok(await sees(bob), "Bob lost #general");
  const view = await alice.rpc("ChannelAccess", g.id, general.id, "");
  assert.ok(!(view.allowed || []).includes(robo.fingerprint), "Robo is in the allowed set");

  step("Alice and Bob still talk there");
  await alice.sendRaw(general.id, "bots are out");
  await waitFor(async () => (await bob.messages(general.id)).some((m) => m.content === "bots are out"), {
    timeout: 60000,
    message: "Bob never got the message sealed for #general",
  });

  step("Bob may read but not post: his composer says so");
  await alice.rpc(
    "SetChannelAccess",
    g.id,
    general.id,
    JSON.stringify({ v: { m: "deny", b: true }, s: { m: "deny", dp: [bob.fingerprint] } }),
  );
  await waitFor(
    async () => ((await bob.guilds()).find((x) => x.id === g.id)?.channels || []).find((c) => c.id === general.id)?.readOnly === true,
    { timeout: 60000, message: "Bob's #general never became read-only" },
  );
  const b = await bob.open();
  await b.openGuild("Workshop");
  await b.page.locator(".channel").filter({ hasText: new RegExp(`^\\s*#?\\s*${general.name}(\\s|$)`) }).first().click();
  const strip = b.page.locator(".locked-strip");
  await strip.waitFor({ state: "visible" });
  assert.match(await strip.innerText(), /You can read but not post here/);
  await shot(b, "read only composer");
});
