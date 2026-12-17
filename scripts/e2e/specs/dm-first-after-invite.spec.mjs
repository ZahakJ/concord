// A new member's first direct message to the owner, right after joining by
// an invitation: typed in the owner's profile card, which opens the
// conversation and sends in one go (state.startDM). The walkthrough's
// "Send to the owner" hit "Something went wrong on this device" here.
import { test, sleep } from "../harness.mjs";

test("dm: a new member's first message to the owner arrives", async ({ world, assert, step, waitFor, log }) => {
  const [owner, dana] = await world.peers(2, { names: ["Avicenna", "Dana"] });
  const A = await owner.open({ viewport: "desktop" });
  await A.createGuild("Benzene");
  const g = (await owner.rpc("Guilds")).find((x) => x.name === "Benzene");
  const code = await owner.rpc("InviteCode", g.id);

  step("Dana joins with the invitation");
  const D = await dana.open({ viewport: "desktop" });
  await D.joinGuild(code, "Benzene");
  await world.settleGuild(g, [owner, dana], ["general"]);
  await D.openChannel("general", "Benzene");

  step("she messages the owner from his card, at once");
  await D.page.locator(".member-row, [data-member]", { hasText: "Avicenna" }).first().click().catch(async () => {
    await D.page.getByText("Avicenna", { exact: true }).first().click();
  });
  const box = D.page.locator('input[placeholder^="Message @"], textarea[placeholder^="Message @"]').first();
  await box.waitFor({ timeout: 15000 });
  await box.fill("CONCORD-LINK TEST1-TEST2");
  await box.press("Enter");
  await sleep(3000);
  const raw = D.console.filter((l) => /unmapped error|error/i.test(l));
  log(`console: ${JSON.stringify(raw.slice(0, 10))}`);
  const toast = await D.page.locator(".toast").allInnerTexts().catch(() => []);
  log(`toasts: ${JSON.stringify(toast)}`);
  assert.ok(!toast.some((t) => /went wrong/.test(t)), `no generic failure: ${JSON.stringify(raw)}`);

  step("the owner has it");
  await waitFor(async () => {
    const dm = (await owner.rpc("Guilds")).find((x) => x.kind === "dm" && x.dmPeer === dana.fingerprint);
    if (!dm) return false;
    const ms = (await owner.rpc("Messages", dm.channels[0].id)) || [];
    return ms.some((m) => /TEST1-TEST2/.test(m.content));
  }, { timeout: 60000, message: "the owner to hold Dana's message" });
});
