// Forwarding a message: a card that names the author and links back to the
// original within the guild, and carries no ids from one guild into another.
import { test, waitFor } from "../harness.mjs";

const FWD_RE = /^\[fwd\]\(concord:\/\/fwd\/v1\/([A-Za-z0-9_-]+)\)\n/;
const isCopyOf = (text) => (m) => (m.content || "").startsWith("[fwd](") && m.content.endsWith(`\n${text}`);
const metaOf = (content) => {
  const m = FWD_RE.exec(content || "");
  return m ? JSON.parse(Buffer.from(m[1], "base64url").toString("utf8")) : null;
};

async function forwardTo(page, text, channel, guild) {
  await page.messageAction(text, "Forward…");
  const dlg = page.dialog();
  await dlg.locator(".dest", { hasText: channel }).filter({ hasText: guild }).first().click();
  await dlg.waitFor({ state: "detached" }).catch(() => {});
}

test("a forward within a guild jumps to the original, paging history in", async ({ world, assert, step }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Axioms", members: [alice, bashir], channels: ["notes"] });
  const general = g.channel("general");
  const notes = g.channel("notes");

  const b = await bashir.open();
  await b.openChannel("general", "Axioms");

  step("Alice says something; Bashir forwards it to #notes");
  const orig = await alice.send(general, "the lemma holds for every prime");
  await b.waitForMessage("the lemma holds for every prime");
  await forwardTo(b, "the lemma holds for every prime", "#notes", "Axioms");

  const copy = await alice.waitForMessage(notes, isCopyOf("the lemma holds for every prime"));
  const meta = metaOf(copy.content);
  assert.ok(meta, `the copy carries a forward token: ${copy.content.slice(0, 80)}`);
  assert.equal(meta.g, g.id);
  assert.equal(meta.c, general);
  assert.equal(meta.m, orig.id);
  assert.equal(meta.k, alice.fingerprint);
  assert.equal(meta.n, "Alice");

  step("Two pages of chatter bury the original");
  for (let i = 0; i < 160; i++) await alice.sendRaw(general, `filler ${i}`);
  await bashir.waitForMessage(general, "filler 159");

  step("Bashir sees a linked card in #notes and clicks it");
  await b.openChannel("notes", "Axioms");
  const card = b.page.locator('.fwd[data-fwd-linked="1"]').last();
  await card.waitFor({ timeout: 30000 });
  const head = await card.locator(".fwd-head").innerText();
  assert.ok(head.includes("Alice") && head.includes("general"), `card names author and channel: ${head}`);
  assert.ok((await card.locator(".fwd-body").innerText()).includes("the lemma holds for every prime"));
  await card.locator("button.fwd-head").click();

  step("He lands on the original, highlighted");
  await waitFor(async () => (await b.composer().getAttribute("placeholder"))?.includes("general"), {
    timeout: 15000,
    message: "the feed to switch to #general",
  });
  const row = b.page.locator(`.msg[data-msg-id="${orig.id}"]`);
  await waitFor(async () => (await row.getAttribute("class").catch(() => ""))?.includes("flash-highlight"), {
    timeout: 30000,
    message: "the original row to flash",
  });
  const box = await row.boundingBox();
  const vh = b.page.viewportSize().height;
  assert.ok(box && box.y >= 0 && box.y < vh, `the original is on screen (y=${box?.y}, vh=${vh})`);
});

test("a forward into another guild carries no ids and is not a link", async ({ world, assert, step }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const src = await world.guild({ name: "Axioms", members: [alice] });
  const dst = await world.guild({ name: "Elsewhere", members: [alice, bashir] });
  const srcGeneral = src.channel("general");
  const dstGeneral = dst.channel("general");

  const a = await alice.open();
  await a.openChannel("general", "Axioms");
  step("Alice forwards her own message out of Axioms");
  const orig = await alice.send(srcGeneral, "a private aside");
  await a.waitForMessage("a private aside");
  await forwardTo(a, "a private aside", "#general", "Elsewhere");

  const copy = await bashir.waitForMessage(dstGeneral, isCopyOf("a private aside"));
  const meta = metaOf(copy.content);
  assert.ok(meta, "the copy carries a forward token");
  assert.deepEqual(Object.keys(meta).sort(), ["n", "t"], `only name and time cross guilds: ${JSON.stringify(meta)}`);
  for (const id of [src.id, srcGeneral, orig.id, alice.fingerprint])
    assert.ok(!copy.content.includes(id), `no ${id} in the copy`);

  step("Bashir sees a card that is not a link");
  const b = await bashir.open();
  await b.openChannel("general", "Elsewhere");
  const card = b.page.locator(".fwd").last();
  await card.waitFor({ timeout: 30000 });
  assert.equal(await card.getAttribute("data-fwd-linked"), "0");
  assert.equal(await card.locator("button.fwd-head").count(), 0);
  assert.ok((await card.innerText()).includes("Alice"));
  await card.locator(".fwd-body").click();
  await b.page.waitForTimeout(800);
  assert.ok((await b.composer().getAttribute("placeholder"))?.includes("general"), "a click leaves him where he was");

  step("Even Alice, who holds the source, gets no link from the copy");
  await a.openChannel("general", "Elsewhere");
  const mine = a.page.locator(".fwd").last();
  await mine.waitFor({ timeout: 30000 });
  assert.equal(await mine.getAttribute("data-fwd-linked"), "0");
});
