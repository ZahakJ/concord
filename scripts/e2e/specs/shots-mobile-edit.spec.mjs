// Before | After pairs for editing a message on a phone: it moved from a box
// under the message, trailed by Cancel and Save buttons, into the composer,
// with an Editing bar over it and a check for Save. SHOTS_OUT=<dir>;
// SHOTS_TAG=before on a build without the change, then after. Synthetic
// names only. Checks nothing: phone-edit-in-composer has the behaviour.
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

for (const theme of ["dark", "light"]) {
  test(`mobile edit: shots (${theme})`, async ({ world, step, sleep }) => {
    const dir = process.env.SHOTS_OUT || "";
    const tag = process.env.SHOTS_TAG || "after";
    if (!dir) return;
    const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
    const g = await world.guild({ name: "Studio", members: [alice, bashir] });
    const ch = g.allChannels[0];
    await bashir.send(ch.id, "Where are we meeting tomorrow?");
    await alice.send(ch.id, "At the north gate, at 7");
    await bashir.send(ch.id, "The north gate is closed for repairs");
    await alice.send(ch.id, "Meet at the south gate at 7");
    const a = await alice.open({ viewport: "phone", scale: 2 });
    await a.prefs({ theme: theme === "light" ? "light" : "dark" }).catch(() => {});
    await a.openChannel(ch.name, "Studio");
    await a.settled();
    await a.waitForMessage("south gate");
    await a.page.addStyleTag({ content: ".toasts { display: none !important; }" });
    const p = a.page;

    step("editing");
    const id = await a.messageRow("south gate").getAttribute("data-msg-id");
    const row = p.locator(`.msg[data-msg-id="${id}"]`);
    await a.longPress(a.message("south gate"));
    await p.getByRole("menuitem", { name: "Edit", exact: true }).first().tap();
    const box = (await p.locator(".edit-input").count()) ? p.locator(".edit-input") : a.composer();
    await box.fill("Meet at the south gate at 7:30");
    await sleep(800);
    await pairClip(p, {
      dir,
      name: `phone-edit-${theme}`,
      tag,
      region: [row.locator(".msg-main"), p.locator("form.composer")],
      pad: 8,
      mark: [p.locator(".edit-wrap"), p.locator(".edit-banner"), p.locator(".savebtn")],
      caption: `Editing a message on a phone (${theme}): no Cancel / Save pair under the message. The words go into the composer, an Editing bar quotes the original with a cross to cancel (Back cancels too), and the send button becomes a check.`,
    });
    if (tag === "after" && theme === "light") await stitchPairs(dir);
  });
}
