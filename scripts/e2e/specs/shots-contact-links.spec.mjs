// Before | After pairs for contact links (docs/CONTACT-LINKS.md). Run once on
// the old build with SHOTS_TAG=before (shots only, nothing new is called),
// then on this build with SHOTS_TAG=after, both with SHOTS_OUT=<dir>; the
// after run stitches <dir>/pairs/*.png. Synthetic names.
import path from "node:path";
import { test, sleep, waitFor } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

test("shots: contact links", async ({ world }) => {
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const after = tag === "after";
  const dir = path.join(out || ".", "pairs");
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const messages = (app) => app.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ });
  const clip = (app, name, caption, region, mark) =>
    out ? pairClip(app.page, { dir, name, tag, caption, region, mark: after ? mark : null }) : null;

  const a = await alice.open({ viewport: { width: 1280, height: 860 }, scale: 2 });

  // 1. The Account page: where your link lives.
  let dlg = await a.openSettings("Account");
  await dlg.locator("div.who").waitFor();
  await sleep(400);
  await clip(a, "1-account-row", "Account: Your contact link sits under who you are",
    dlg, dlg.locator(".row", { hasText: "Your contact link" }));
  await a.closeModals();

  // 2. New message: the way to your link, and a pasted link opens.
  await messages(a).click();
  await a.page.getByRole("button", { name: "New message" }).first().click();
  dlg = a.dialog();
  await dlg.locator("input.search").waitFor();
  await sleep(400);
  await clip(a, "2-new-message", "New message: Your contact link beside Invite by link, and the search box takes a pasted link",
    dlg, [dlg.locator("input.search"), dlg.locator(".foot")]);

  // 3. Handing someone a way to reach you: the one-shot DM code before, the
  // contact link page after.
  if (after) {
    await dlg.getByRole("button", { name: "Your contact link" }).click();
    await a.dialog().getByRole("button", { name: "Make your link" }).click();
    await a.page.locator('[data-testid="contact-link-main"] img.qr').waitFor();
  } else {
    await dlg.getByRole("button", { name: "Invite by link…" }).click();
    await a.dialog().locator("img").first().waitFor();
  }
  await sleep(600);
  await clip(a, "3-give-a-link", "Giving someone a way in: a one-time DM code before, your contact link after",
    a.dialog(), a.page.locator('[data-testid="contact-link-main"]'));
  await a.closeModals();

  // 4. Opening someone's link.
  const link = after
    ? (await alice.rpc("ContactLinks")).find((l) => l.live).url
    : "concord://contact?c=CC1" + "A".repeat(300);
  const b = await bashir.open({ viewport: { width: 1280, height: 860 }, scale: 2 });
  await messages(b).click();
  await b.page.getByRole("button", { name: "New message" }).first().click();
  await b.dialog().locator("input.search").fill(link);
  if (after) {
    await b.dialog().getByRole("button", { name: "Open this contact link" }).click();
    await b.page.locator('[data-testid="contact-open"]').waitFor();
  }
  await sleep(600);
  await clip(b, "4-open-a-link", "Opening a contact link: nothing before; after, whose it is and Send request, and nothing sent yet",
    b.dialog(), b.dialog());
  if (after) {
    await b.dialog().getByRole("textbox").fill("We met at the pottery class.");
    await b.dialog().getByRole("button", { name: "Send request" }).click();
    await b.dialog().getByText(/on its way|will go out/).waitFor();
    await waitFor(async () => (await alice.rpc("ContactRequests"))?.length, { timeout: 60000, message: "the request" });
  }
  await b.closeModals();

  // 5. The request in Alice's Messages: the row, then the tray.
  await a.reload();
  await messages(a).click();
  const side = a.page.locator('nav[aria-label="Guilds and channels"]');
  if (after) await a.page.getByRole("button", { name: /Message requests/ }).first().waitFor();
  await sleep(500);
  await clip(a, "5-requests-row", "Messages: a contact request waits under Message requests",
    side, a.page.getByRole("button", { name: /Message requests/ }).first());
  if (after) {
    await a.page.getByRole("button", { name: /Message requests/ }).first().click();
    const row = a.page.locator('[data-testid="contact-request"]');
    await row.waitFor();
    await row.getByRole("button", { name: "Show their note" }).click();
  }
  await sleep(500);
  await clip(a, "6-requests-tray", "Message requests: who asked, by the name they gave themselves, their safety number, the link and the note",
    after ? a.dialog() : side, a.page.locator(".contacts"));
  await a.closeModals();

  // 7. On a phone, the link page.
  const p = await alice.open({ viewport: "phone", scale: 2 });
  dlg = await p.openSettings("Account");
  if (after) {
    await dlg.getByText("Your contact link", { exact: true }).click();
    await p.page.locator('[data-testid="contact-link-main"] img.qr').waitFor();
  }
  await sleep(600);
  await clip(p, "7-phone-link", "Phone: the Account page before; your contact link after",
    p.page.locator("body"), p.page.locator('[data-testid="contact-link-main"]'));

  if (out && after) await stitchPairs(dir, { page: a.page });
}, { timeout: 10 * 60 * 1000 });
