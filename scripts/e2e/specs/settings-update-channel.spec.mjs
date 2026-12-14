// Settings › Account › About & updates: the update channel. Stable by default;
// Dev is kept by the core across a reload; Back to stable appears only on a
// dev build, and puts the device back on Stable.
import { test } from "../harness.mjs";

test("the update channel: Stable by default, Dev kept, Back to stable on a dev build", async ({ world, assert, step }) => {
  const [ada] = await world.peers(1, { names: ["Ada"] });
  let app = await ada.open({ viewport: "desktop" });
  let dlg = await app.openSettings("Account");
  const channel = (d) => d.getByRole("radiogroup", { name: "Update channel" });
  step("Stable by default, no Back to stable on a release");
  await channel(dlg).waitFor();
  assert.equal(await channel(dlg).getByRole("radio", { name: "Stable" }).getAttribute("aria-checked"), "true");
  assert.equal(await dlg.getByRole("button", { name: "Back to stable" }).count(), 0);
  step("Dev, kept by the core");
  await channel(dlg).getByRole("radio", { name: "Dev" }).click();
  assert.equal(await ada.rpc("UpdateChannel"), "dev");
  await app.close();
  app = await ada.open({ viewport: "desktop" });
  dlg = await app.openSettings("Account");
  await channel(dlg).waitFor();
  assert.equal(await channel(dlg).getByRole("radio", { name: "Dev" }).getAttribute("aria-checked"), "true");
  step("a dev build offers Back to stable, which puts the device on Stable");
  await app.close();
  app = await ada.open({ viewport: "desktop" });
  await app.page.route("**/rpc", (route) =>
    /"method"\s*:\s*"AppVersion"/.test(route.request().postData() || "")
      ? route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: "v0.66.0-dev.2" }) })
      : route.continue(),
  );
  await app.page.reload();
  const wn = app.page.getByText("What's new", { exact: false }).first();
  if (await wn.waitFor({ timeout: 4000 }).then(() => true, () => false)) await app.page.keyboard.press("Escape");
  dlg = await app.openSettings("Account");
  const back = dlg.getByRole("button", { name: "Back to stable" });
  await back.click();
  await channel(dlg).getByRole("radio", { name: "Stable" }).and(app.page.locator('[aria-checked="true"]')).waitFor();
  assert.equal(await ada.rpc("UpdateChannel"), "stable");
});
