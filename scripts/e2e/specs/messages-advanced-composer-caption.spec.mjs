// The advanced composer sends what it holds: a picture added first and words
// typed after it both reach the conversation. The owner staged a picture,
// typed a line after it and only the picture arrived; the composer sends its
// attachments, then its text, so this pins that the text still goes, whether
// the picture was picked or pasted into the editor.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAFElEQVR4nGP8z8DwnwEIGBmQAQMAKf4C/k9rnZgAAAAASUVORK5CYII=",
  "base64",
);

for (const how of ["picked", "pasted"]) {
  test(`the advanced composer sends a picture and the words typed after it (${how})`, async ({ world, assert, step, waitFor }) => {
    const [alice, bashir] = await world.peers(2);
    const name = `Advanced ${how}`;
    const g = await world.guild({ name, members: [alice, bashir] });
    const general = g.channels.general;
    const pic = path.join(world.dir, "cap.png");
    fs.writeFileSync(pic, PNG);
    const words = `the words after the picture, ${how}`;

    const a = await alice.open();
    await a.openChannel("general", name);
    await a.composer().click();
    const opener = a.page.getByRole("button", { name: "Advanced composer" });
    if (!(await opener.isVisible().catch(() => false))) await a.composer().press("Control+Shift+F");
    await opener.click();
    const dlg = a.dialog();
    await dlg.waitFor({ state: "visible" });
    const editor = dlg.locator("textarea").first();

    step(`the picture, ${how}, then the words`);
    if (how === "picked") await dlg.locator('input[type="file"]').first().setInputFiles(pic);
    else {
      await editor.click();
      await a.page.evaluate((b64) => {
        const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
        const dt = new DataTransfer();
        dt.items.add(new File([bytes], "pasted.png", { type: "image/png" }));
        document.activeElement.dispatchEvent(new ClipboardEvent("paste", { clipboardData: dt, bubbles: true, cancelable: true }));
      }, PNG.toString("base64"));
    }
    await waitFor(async () => (await dlg.locator("img").count()) > 0, { message: "the picture in the composer's tray" });
    await editor.click();
    await editor.pressSequentially(words, { delay: 5 });
    await editor.press("Control+Enter");
    await dlg.waitFor({ state: "detached", timeout: 30000 });

    step("the receiver has the picture and the words");
    let msgs = [];
    await waitFor(
      async () => {
        msgs = await bashir.messages(general);
        return msgs.some((m) => /concord:\/\/attach\//.test(m.content)) && msgs.some((m) => m.content.includes(words));
      },
      { timeout: 90000, message: "the picture and the words to reach Bashir" },
    );
    const picIdx = msgs.findIndex((m) => /concord:\/\/attach\//.test(m.content));
    const wordIdx = msgs.findIndex((m) => m.content.includes(words));
    assert.ok(picIdx >= 0 && wordIdx >= 0, `got ${JSON.stringify(msgs.map((m) => m.content))}`);
  });
}
