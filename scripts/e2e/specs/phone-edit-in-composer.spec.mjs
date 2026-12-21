// On a phone, editing a sent message happens in the composer at the bottom of
// the screen, not in a box under the message trailed by Cancel and Save
// buttons. A slim "Editing" bar over the composer quotes the original and
// carries the only way out besides Back; the send button becomes a check.
// Whatever was being written before the edit comes back after it, a picture's
// caption is edited as words (the picture stays), and an edit emptied of words
// offers to delete the message, as it always has.
import { test } from "../harness.mjs";

const PNG_B64 = "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAFElEQVR4nGP8z8DwnwEIGBmQAQMAKf4C/k9rnZgAAAAASUVORK5CYII=";

async function armTapProbe(page) {
  await page.evaluate(() => {
    window.__tapFocus = null;
    window.addEventListener(
      "click",
      () => {
        const el = document.activeElement;
        window.__tapFocus = el ? `${el.tagName.toLowerCase()}.${[...el.classList].join(".")}` : "none";
      },
      { once: true },
    );
  });
}

async function startEdit(a, text) {
  await a.longPress(a.message(text));
  await armTapProbe(a.page);
  await a.page.getByRole("menuitem", { name: "Edit", exact: true }).first().tap();
}

const editBar = (p) => p.locator(".edit-banner");
const saveBtn = (p) => p.getByRole("button", { name: "Save edit", exact: true });

test("phone: Edit opens in the composer, saves with the check, and gives the draft back", async ({
  world,
  assert,
  step,
  waitFor,
}) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Edits", members: [alice, bashir] });
  const ch = g.allChannels[0];
  await alice.send(ch.id, "teh first try");
  const a = await alice.open({ viewport: "phone" });
  await a.openChannel(ch.name, "Edits");
  await a.settled();
  await a.waitForMessage("teh first try");
  const p = a.page;

  step("a draft is waiting in the composer");
  await a.composer().fill("half a thought");

  step("Edit from the long-press sheet");
  await startEdit(a, "teh first try");
  assert.match(String(await p.evaluate(() => window.__tapFocus)), /^textarea\..*draft/, "focus lands in the composer inside the tap");
  assert.equal(await a.composer().inputValue(), "teh first try", "the composer holds the message's words");
  const caret = await a.composer().evaluate((el) => [el.selectionStart, el.value.length]);
  assert.equal(caret[0], caret[1], "the caret waits at the end");
  await editBar(p).waitFor();
  assert.match(await editBar(p).innerText(), /Editing/);
  assert.match(await editBar(p).innerText(), /teh first try/, "the bar quotes the original");
  const row = a.messageRow("teh first try");
  assert.equal(await row.locator("textarea, button:has-text('Save'), button:has-text('Cancel')").count(), 0, "no edit box or buttons on the row");
  assert.equal(await p.locator(".edit-input").count(), 0, "no inline edit box");
  await saveBtn(p).waitFor();

  step("save with the check");
  await a.composer().fill("the first try");
  await saveBtn(p).tap();
  await a.waitForMessage("the first try");
  await bashir.waitForMessage(ch.id, "the first try");
  await waitFor(async () => (await editBar(p).count()) === 0, { timeout: 5000, message: "the Editing bar to go" });
  assert.equal(await a.composer().inputValue(), "half a thought", "the draft came back");
  await waitFor(async () => (await p.getByRole("button", { name: "Send", exact: true }).count()) === 1, {
    timeout: 5000,
    message: "the send button to be Send again",
  });

  step("the draft is still the channel's draft, not the edit's words");
  const saved = await p.evaluate(() => Object.entries(localStorage).filter(([k]) => k.includes("concord.draft.")).map(([, v]) => v));
  assert.ok(!saved.some((v) => v.includes("first try")), `the edit's words were saved as a draft: ${JSON.stringify(saved)}`);
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});

test("phone: Back and the bar's cross cancel an edit; an emptied edit offers to delete", async ({
  world,
  assert,
  step,
  waitFor,
  sleep,
}) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Cancels", members: [alice, bashir] });
  const ch = g.allChannels[0];
  await alice.send(ch.id, "leave me be");
  const a = await alice.open({ viewport: "phone" });
  await a.openChannel(ch.name, "Cancels");
  await a.settled();
  await a.waitForMessage("leave me be");
  const p = a.page;

  step("Back cancels");
  await startEdit(a, "leave me be");
  await editBar(p).waitFor();
  await a.composer().fill("changed my mind");
  await p.evaluate(() => history.back());
  await waitFor(async () => (await editBar(p).count()) === 0, { timeout: 5000, message: "Back to cancel the edit" });
  assert.equal(await a.composer().inputValue(), "", "the composer is empty again");
  assert.ok(await a.composer().isVisible(), "Back stayed in the conversation");
  await sleep(500);
  assert.equal(await a.message("leave me be").count(), 1, "the message is unchanged");

  step("the cross cancels");
  await startEdit(a, "leave me be");
  await editBar(p).waitFor();
  await a.composer().fill("changed again");
  await p.getByRole("button", { name: "Cancel edit", exact: true }).tap();
  await waitFor(async () => (await editBar(p).count()) === 0, { timeout: 5000, message: "the cross to cancel the edit" });
  assert.equal(await a.composer().inputValue(), "");

  step("an emptied edit offers to delete");
  await startEdit(a, "leave me be");
  await editBar(p).waitFor();
  await a.composer().fill("");
  await saveBtn(p).tap();
  await p.getByText("Delete this message instead?").waitFor();
  await a.closeModals();
  assert.equal(await a.message("leave me be").count(), 1, "the message is still there");
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});

test("phone: editing a picture's caption edits only the words, and staged files wait", async ({
  world,
  assert,
  step,
  waitFor,
  sleep,
}) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Pictures", members: [alice, bashir] });
  const ch = g.allChannels[0];
  await alice.rpc("SendAttachment", ch.id, `data:image/png;base64,${PNG_B64}`, 2, 2, "", false, "", "", "a captoin", "");
  const a = await alice.open({ viewport: "phone" });
  await a.openChannel(ch.name, "Pictures");
  await a.settled();
  await a.waitForMessage("a captoin");
  const p = a.page;

  step("a file is staged in the composer");
  await p.locator('input[type="file"]').first().setInputFiles({ name: "staged.png", mimeType: "image/png", buffer: Buffer.from(PNG_B64, "base64") });
  const chips = p.locator('[aria-label="Attached to this message"] [role="listitem"]');
  await waitFor(async () => (await chips.count()) === 1, { timeout: 10000, message: "the staged chip" });

  step("edit the caption");
  await startEdit(a, "a captoin");
  await editBar(p).waitFor();
  assert.equal(await a.composer().inputValue(), "a captoin", "only the words are in the composer");
  assert.equal(await chips.count(), 0, "the staged file is not offered as part of the edit");
  await a.composer().fill("a caption");
  await saveBtn(p).tap();
  await a.waitForMessage("a caption");
  let m;
  await waitFor(
    async () => (m = (await bashir.messages(ch.id)).find((x) => x.content.includes("a caption"))),
    { timeout: 20000, message: "the edit to reach Bashir" },
  );
  assert.ok(m && m.content.includes("concord://attach/"), `the picture went with the edit: ${m?.content}`);
  assert.equal(await a.messageRow("a caption").locator("img, .att, [data-blob]").count() > 0, true, "the picture still draws");
  await waitFor(async () => (await chips.count()) === 1, { timeout: 5000, message: "the staged file to come back" });
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});
