// Appearance › Eastern Arabic digits: off by default; on, the times the app
// prints switch to ٠١٢٣ at once, while digits somebody typed stay as typed.
// DIGITS_SHOTS=<dir> saves the screenshots.
import path from "node:path";
import { test } from "../harness.mjs";

const TEXT = "meet at 12:30, room 42";
const EASTERN = /[٠-٩]/;
const WESTERN = /[0-9]/;

test("Eastern Arabic digits: the app's own numbers only", async ({ world, assert, step, shot, waitFor }) => {
  const [alice] = await world.peers(1);
  const g = await world.guild({ name: "Digits", members: [alice] });
  const ch = g.allChannels[0];
  await alice.send(ch.id, TEXT);
  const a = await alice.open();
  await a.openChannel(ch.name, "Digits");
  const { page } = a;
  await a.waitForMessage("room 42");
  const stamp = () => page.locator(".msg .time").first().textContent();
  const body = () => page.locator(".msg .body").first().textContent();

  step("off by default: Western digits");
  assert.ok(!(await a.savedPrefs()).easternDigits, "the setting starts on");
  assert.ok(WESTERN.test(await stamp()) && !EASTERN.test(await stamp()), `stamp ${await stamp()}`);
  if (process.env.DIGITS_SHOTS) await page.screenshot({ path: path.join(process.env.DIGITS_SHOTS, "digits-off.png") });

  step("switch it on in Appearance");
  await a.openSettings("Appearance");
  const sw = a.dialog().getByRole("switch", { name: "Eastern Arabic digits" });
  assert.equal(await sw.isChecked(), false);
  await sw.click({ force: true });
  await waitFor(async () => await sw.isChecked(), { message: "the switch did not turn on" });
  await shot(a, "appearance");
  if (process.env.DIGITS_SHOTS) await page.screenshot({ path: path.join(process.env.DIGITS_SHOTS, "digits-setting.png") });
  await page.keyboard.press("Escape");

  step("the feed's time goes Eastern at once; the message keeps its digits");
  await waitFor(async () => EASTERN.test(await stamp()) && !WESTERN.test(await stamp()), {
    message: `the timestamp did not switch (${await stamp()})`,
  });
  assert.equal((await body()).trim(), TEXT);
  assert.equal((await a.savedPrefs()).easternDigits, true);
  await shot(a, "feed");
  if (process.env.DIGITS_SHOTS) await page.screenshot({ path: path.join(process.env.DIGITS_SHOTS, "digits-on.png") });
});
