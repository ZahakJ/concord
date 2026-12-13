// After watching a video, the app answers taps again, whichever way the video
// was left: the full-screen button, the system's own exit (Escape, a gesture),
// Back, or picture-in-picture. Back while a video is full screen once walked
// the app out of the conversation and left the full-screen picture on top of
// everything, inside the now-inert conversation pane: nothing under it could
// be touched, nor the picture itself, until the app was killed.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const CLIP = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "fixtures", "clip.mp4");

// Is the centre of loc's first match the element itself (or inside it), with
// no inert ancestor and nothing full screen?
async function clickable(loc) {
  return loc.first().evaluate((el) => {
    const r = el.getBoundingClientRect();
    const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
    return {
      hit: !!hit && (hit === el || el.contains(hit)),
      top: hit ? `${hit.tagName}.${hit.className}` : "nothing",
      inert: !!el.closest("[inert]"),
      fullscreen: !!document.fullscreenElement,
    };
  });
}

for (const device of ["phone", "desktop"]) {
  test(`after a video is left, the app answers taps again (${device})`, async ({ world, assert, step, waitFor }) => {
    const [alice, bashir] = await world.peers(2);
    const g = await world.guild({ name: "Screening", members: [alice, bashir] });
    const ch = g.channels.general;
    const clip = `data:video/mp4;base64,${fs.readFileSync(CLIP).toString("base64")}`;
    await alice.rpc("SendFileAsIs", ch, clip, "clip.mp4", "", "", "");
    await alice.rpc("SendMessage", ch, "after the clip", "", "");
    await waitFor(async () => (await bashir.messages(ch)).length >= 2, { message: "the clip to reach Bashir" });

    const phone = device === "phone";
    const b = await bashir.open(phone ? { viewport: { width: 412, height: 915 }, mobile: true } : { viewport: "desktop" });
    await b.openChannel("general", "Screening");
    const vp = b.page.getByTestId("video-player");
    const msg = b.page.locator(".feed").getByText("after the clip");

    const play = async () => {
      await vp.scrollIntoViewIfNeeded();
      const big = b.page.getByTestId("video-play");
      if (await big.isVisible().catch(() => false)) await big.click();
      await waitFor(() => vp.locator("video").evaluate((v) => !v.paused).catch(() => false), { message: "the clip playing" });
    };
    const enterFs = async () => {
      await vp.hover().catch(() => {});
      await vp.getByRole("button", { name: "Full screen (f)" }).click();
      await waitFor(() => b.page.evaluate(() => !!document.fullscreenElement), { message: "full screen" });
    };
    const check = async (how) => {
      await b.page.waitForTimeout(400);
      await waitFor(async () => (await msg.count()) > 0, { message: `${how}: the conversation still shown` });
      const m = await clickable(msg);
      assert.ok(!m.fullscreen, `${how}: nothing is left full screen`);
      assert.ok(m.hit && !m.inert, `${how}: a message is tappable (centre hits ${m.top}, inert ${m.inert})`);
      const row = b.page.locator(".channel, .ch-row, [data-channel-id]").first();
      if (!phone && (await row.count())) {
        const r = await clickable(row);
        assert.ok(r.hit && !r.inert, `${how}: a channel row is clickable (centre hits ${r.top})`);
      }
      await msg.first().click({ timeout: 3000 });
    };

    step("full screen, left by its own button");
    await play();
    await enterFs();
    await vp.getByRole("button", { name: "Leave full screen (f)" }).click();
    await check("the button");

    step("full screen, left by the system (Escape, a gesture)");
    await play();
    await enterFs();
    await b.page.evaluate(() => document.exitFullscreen());
    await check("the system exit");

    step("full screen, left by Back");
    await play();
    await enterFs();
    await b.page.goBack();
    await check("Back");

    if (await b.page.evaluate(() => document.pictureInPictureEnabled)) {
      step("picture-in-picture, entered and left");
      await play();
      await vp.getByRole("button", { name: /picture/i }).click();
      await waitFor(() => b.page.evaluate(() => !!document.pictureInPictureElement), { message: "picture-in-picture" });
      await b.page.evaluate(() => document.exitPictureInPicture());
      await check("picture-in-picture");
    }
  }, { timeout: 180000 });
}
