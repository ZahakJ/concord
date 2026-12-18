// Before | After pairs for contact links (docs/CONTACT-LINKS.md). Run once on
// the old build with SHOTS_TAG=before (shots only, nothing new is called),
// then on this build with SHOTS_TAG=after, both with SHOTS_OUT=<dir>; the
// after run stitches <dir>/pairs/*.png. Synthetic names. Crops are tight to
// what changed; only the New message pair carries an outline.
import crypto from "node:crypto";
import path from "node:path";
import { test, sleep, waitFor } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

// A link as long and as random-looking as a real one, for the old build,
// which cannot make one.
function lookalikeLink() {
  let b = Buffer.alloc(0);
  for (let i = 0; b.length < 290; i++) b = Buffer.concat([b, crypto.createHash("sha256").update(`contact-${i}`).digest()]);
  return "concord://contact?c=CC1" + b.subarray(0, 290).toString("base64url");
}

test("shots: contact links", async ({ world }) => {
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const after = tag === "after";
  const dir = path.join(out || ".", "pairs");
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const messages = (app) => app.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ });
  // Park the pointer on empty space so no tooltip is left showing.
  const rest = (app) => app.page.mouse.move(app.page.viewportSize().width - 4, app.page.viewportSize().height / 2);
  // A dialog's shot shows the dialog alone: whatever is behind it is hidden
  // for the moment of the shot, so no text shows through its corners.
  const clip = async (app, name, caption, region, { mark = null, pad = 8, alone = false } = {}) => {
    await rest(app);
    const style = alone
      ? await app.page.addStyleTag({
          content: "body * { visibility: hidden !important } [role=dialog], [role=dialog] * { visibility: visible !important }",
        })
      : null;
    await sleep(500);
    if (out) await pairClip(app.page, { dir, name, tag, caption, region, mark: after ? mark : null, pad });
    if (style) await style.evaluate((n) => n.remove());
  };
  const desk = { viewport: { width: 1280, height: 860 }, scale: 2 };

  const a = await alice.open(desk);

  // 1. The Account page: the row under who you are.
  let dlg = await a.openSettings("Account");
  await dlg.locator("div.who").waitFor();
  await clip(a, "1-account-row", "Account: Your contact link, under who you are",
    [dlg.locator("div.who"), dlg.locator(".row").first()]);
  await a.closeModals();

  // 2. New message.
  await messages(a).click();
  await a.page.getByRole("button", { name: "New message" }).first().click();
  dlg = a.dialog();
  await dlg.locator("input.search").waitFor();
  await clip(a, "2-new-message", "New message: Your contact link beside Invite by link; the search box takes a pasted link",
    dlg, { mark: dlg.getByRole("button", { name: "Your contact link" }), pad: 0, alone: true });

  // 3. Handing someone a way in.
  if (after) {
    await dlg.getByRole("button", { name: "Your contact link" }).click();
    await a.dialog().getByRole("button", { name: "Make your link" }).click();
    await a.page.locator('[data-testid="contact-link-main"] img.qr').waitFor();
  } else {
    await dlg.getByRole("button", { name: "Invite by link…" }).click();
    await a.dialog().locator("img").first().waitFor();
  }
  await clip(a, "3-give-a-link", "Giving someone a way in: a one-time DM code before, your contact link after",
    a.dialog(), { pad: 0, alone: true });
  await a.closeModals();

  // 4. Opening someone's link.
  const link = after ? (await alice.rpc("ContactLinks")).find((l) => l.live).url : lookalikeLink();
  const b = await bashir.open(desk);
  await messages(b).click();
  await b.page.getByRole("button", { name: "New message" }).first().click();
  await b.dialog().locator("input.search").fill(link);
  if (after) {
    await b.dialog().getByRole("button", { name: "Open this contact link" }).click();
    await b.page.locator('[data-testid="contact-open"]').waitFor();
  }
  await clip(b, "4-open-a-link", "Pasting a contact link: nothing before; after, whose it is and Send request, with nothing sent yet",
    b.dialog(), { pad: 0, alone: true });
  if (after) {
    await b.dialog().getByRole("textbox").fill("We met at the pottery class.");
    await b.dialog().getByRole("button", { name: "Send request" }).click();
    await b.dialog().getByText(/on its way|will go out/).waitFor();
    await waitFor(async () => (await alice.rpc("ContactRequests"))?.length, { timeout: 60000, message: "the request" });
  }
  await b.closeModals();

  // 5. The request in Alice's Messages list.
  await a.reload();
  await messages(a).click();
  const side = a.page.locator('nav[aria-label="Guilds and channels"]');
  if (after) await side.getByRole("button", { name: /Message requests/ }).first().waitFor();
  await side.locator(".dm-item").first().waitFor();
  await clip(a, "5-requests-row", "Messages: a contact request waits under Message requests",
    side.locator(".dm-item"));

  // 6. The tray, opened from Privacy & safety: empty before; Bashir's request after.
  dlg = await a.openSettings("Privacy & safety");
  await dlg.locator(".row", { hasText: "Message requests" }).first().click();
  if (after) {
    const row = a.page.locator('[data-testid="contact-request"]');
    await row.waitFor();
    await row.getByRole("button", { name: "Show their note" }).click();
  } else {
    await a.dialog().getByText("No requests").first().waitFor();
  }
  await clip(a, "6-requests-tray", "Message requests: empty before; after, Bashir's request with his face, his own name, safety number and note",
    a.dialog(), { pad: 0, alone: true });
  await a.closeModals();

  // 7. The phone's Account page, without the row and with it.
  const p = await alice.open({ viewport: "phone", scale: 2 });
  dlg = await p.openSettings("Account");
  await dlg.locator("div.who").waitFor();
  await clip(p, "7-phone-account", "Phone: the Account page, without the row and with it",
    [dlg.locator("div.who"), dlg.locator(".row").nth(1)]);

  if (out && after) await stitchPairs(dir, { page: a.page });
}, { timeout: 10 * 60 * 1000 });
