// Three card and sheet fixes of 0.69.32, with before/after pairs.
//
// 1. The owner, already linked to his own old name, opens another old name's
//    card: no second "This is me" (the core refuses it too), and an Invite
//    that mints the name's personal invite and copies the message.
// 2. The update sheet reads the notes' markers (shot, hero, headline,
//    tagline) the way the What's new deck does and never prints one.
// 3. A reaction pill whose emoji picture fails falls back to the character.
//
// SHOTS_TAG=before runs the same scenes on the previous build; the
// assertions on new behaviour run only in the after run. SHOTS_DIR collects
// the pairs (shots-pair.mjs).
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test, sleep } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const tag = process.env.SHOTS_TAG || "after";
const dir = process.env.SHOTS_DIR || path.join(repo, ".dev", "shots", "bugs-1227");

test("claim card: the linked owner gets Invite, not a second This is me", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir] });
  const exp = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(exp, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", exp], { cwd: repo, stdio: "ignore" });
  const job = await alice.rpc("ImportChatExport", g.id, exp, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  await alice.rpc("ChronicleLocateExport", g.id, exp);
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 50);
  const ada = authors.find((x) => x.name === "Ada");
  const grace = authors.find((x) => x.name === "Grace");
  assert.ok(ada && grace, "Ada and Grace are in the archive");

  step("Alice links herself to Ada");
  const r = await alice.rpc("ChronicleLinkClaim", g.id, chron.id, ada.index, "");
  await alice.rpc("ChronicleLinkConfirm", g.id, alice.fingerprint, r.claimId, "self", "", "");

  step("Grace's card, as Alice sees it");
  const a = await alice.open({ viewport: { width: 1280, height: 860 }, scale: 2 });
  await a.ctx?.grantPermissions?.(["clipboard-read", "clipboard-write"]).catch(() => {});
  await a.openChannel("general", "Benzene");
  await a.page.locator(".arc-sender", { hasText: "Grace" }).first().waitFor({ timeout: 30000 });
  await a.page.locator(".arc-sender", { hasText: "Grace" }).first().click();
  const card = a.page.locator(".arc-card", { has: a.page.locator(".pname", { hasText: "Grace" }) }).first();
  await card.waitFor();
  await sleep(700);
  await pairClip(a.page, {
    dir, name: "claim-card-owner-linked", tag, region: card,
    mark: [card.getByTestId("arc-self"), card.getByTestId("arc-invite")],
    caption: "Grace's card, seen by the owner already linked to Ada: This is me is gone, Invite is offered.",
  });
  if (tag !== "after") return;

  assert.equal(await card.getByTestId("arc-self").count(), 0, "no second This is me");
  const inv = card.getByTestId("arc-invite");
  assert.equal((await inv.innerText()).trim(), "Invite", "the owner's Invite");
  await inv.click();
  await a.page.getByText(/Invite for Grace copied|The invite is made/).first().waitFor({ timeout: 15000 });
  const clip = await a.page.evaluate(() => navigator.clipboard.readText().catch(() => "")).catch(() => "");
  if (clip) assert.match(clip, /^Grace, this is your personal invite to Benzene on Concord\. .* \S+$/, `the copied message: ${clip}`);

  step("the core refuses a second self link whatever the page does");
  let refused = false;
  try {
    await alice.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "");
  } catch {
    refused = true;
  }
  assert.ok(refused, "the core refused the owner a claim on a second name");

  step("Bashir, a member, sees no Invite");
  const b = await bashir.open({ viewport: "phone" });
  await waitFor(async () => (await bashir.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "Bashir to have the archive" });
  await b.openChannel("general", "Benzene");
  await b.page.locator(".arc-sender", { hasText: "Grace" }).first().waitFor({ timeout: 30000 });
  await b.page.locator(".arc-sender", { hasText: "Grace" }).first().click();
  const bcard = b.page.locator(".arc-card", { has: b.page.locator(".pname", { hasText: "Grace" }) }).first();
  await bcard.waitFor();
  assert.equal(await bcard.getByTestId("arc-invite").count(), 0, "no Invite for a member");
});

test("update sheet: the notes' markers are read, never printed", async ({ world, assert }) => {
  const [maya] = await world.peers(1, { names: ["Maya"] });
  const g = await world.guild({ name: "Northwind", members: [maya], channels: ["mixing"] });
  const notes = [
    "Concord 0.69.30 sends a picture together with the words typed after it.",
    "",
    "## Pictures with their words",
    "<!-- shot: picture-caption +phone -->",
    "<!-- hero: attach -->",
    "<!-- headline: A picture and its words, together -->",
    "<!-- tagline: Send waits for a loading picture, so the words never go first. -->",
    "- Send waits for the picture.",
    "",
    "## Also",
    "- Two guests who type the same name get two names.",
  ].join("\n");
  const fake = {
    CheckForUpdate: { available: true, latest: "0.69.30", current: "0.69.28", channel: "stable", notes },
    UpdateState: { phase: "idle", percent: 0 },
  };
  for (const viewport of [{ width: 1280, height: 860 }, "phone"]) {
    const m = await maya.open({ viewport, scale: 2, quiet: [g.id] });
    await m.page.route("**/rpc", async (route) => {
      let method = "";
      try {
        method = JSON.parse(route.request().postData() || "{}").method;
      } catch {}
      if (method in fake) return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: fake[method] }) });
      return route.continue();
    });
    await m.reload();
    // On a phone the Update button is on the guild's channel list.
    if (viewport === "phone") await m.openGuild("Northwind");
    else await m.openChannel("mixing", "Northwind");
    await m.page.getByRole("button", { name: "Update", exact: true }).first().click();
    const d = m.dialog();
    await d.locator(".notes").waitFor();
    await sleep(700);
    const phone = viewport === "phone";
    await pairClip(m.page, {
      dir, name: `update-sheet-${phone ? "phone" : "desktop"}`, tag, region: d, mark: d.locator(".notes"),
      caption: `The update sheet's notes${phone ? " on a phone" : ""}: the markers read as a headline and a line, none printed.`,
    });
    if (tag === "after") {
      const text = await d.locator(".notes").innerText();
      assert.ok(!text.includes("<!--") && !text.includes("-->"), `a marker was printed: ${text}`);
      assert.ok(text.includes("A picture and its words, together"), "the headline shows");
    }
    await m.close();
  }
});

test("reaction pill: a picture that fails falls back to the character", async ({ world, assert, waitFor }) => {
  const [maya, tomas] = await world.peers(2, { names: ["Maya", "Tomas"] });
  const g = await world.guild({ name: "Northwind", members: [maya, tomas], channels: ["mixing"] });
  // Every Twemoji picture fails, as a missing or blocked file would; set
  // before the page loads, so nothing comes from the browser's cache.
  const m = await maya.open({ viewport: { width: 1280, height: 860 }, scale: 2, quiet: [g.id] });
  await m.ctx.route("**/twemoji/**", (route) => route.fulfill({ status: 404, body: "" }));
  await m.reload();
  await m.openChannel("mixing", "Northwind");
  await m.send("the mix is done");
  await m.react("the mix is done", "👍");
  const p2 = m.page.locator(".reaction").first();
  await p2.waitFor();
  await m.page.mouse.move(5, 5);
  await sleep(1200);
  console.log(`[${tag}] img.remoji-img in the pill: ${await p2.locator("img.remoji-img").count()}`);
  const msg = m.page.locator(".msg", { hasText: "the mix is done" }).first();
  await pairClip(m.page, {
    dir, name: "reaction-fallback", tag, region: msg, mark: p2,
    caption: "A reaction whose picture failed: before, a broken image; after, the character.",
  });
  if (tag === "after") {
    const animated = await p2.locator(".remoji").count();
    assert.ok(animated > 0, "the pill rendered");
    await waitFor(async () => (await p2.locator("img.remoji-img").count()) === 0, { timeout: 5000, message: "the failed picture to fall back" });
    assert.ok((await p2.innerText()).includes("👍"), "the character shows");
    await stitchPairs(dir, { page: m.page }).catch(() => stitchPairs(dir));
  }
});

// Real Instagram, reached from this machine: a reel (4:5 media, a 9:16
// video letterboxed in it) and a square photo post, desktop and phone.
// Skipped when Instagram cannot be reached.
test("Instagram: only the media shows, cropped out of the embed page", async ({ world, assert, waitFor }) => {
  const posts = [
    ["reel", "https://www.instagram.com/reel/Cc6Rir3lIvB/"],
    ["square", "https://www.instagram.com/p/C30DPiVOUPo/"],
  ];
  const [maya, tomas] = await world.peers(2, { names: ["Maya", "Tomas"] });
  const g = await world.guild({ name: "Northwind", members: [maya, tomas], channels: ["mixing"] });
  const ch = g.allChannels.find((c) => c.name === "mixing");
  for (const [, link] of posts) await tomas.send(ch.id, link);
  for (const viewport of [{ width: 1280, height: 1000 }, "phone"]) {
    const phone = viewport === "phone";
    const m = await maya.open({ viewport, scale: 2, quiet: [g.id] });
    await m.openChannel("mixing", "Northwind");
    for (const [name, link] of posts) {
      const row = m.page.locator(".feed .msg", { has: m.page.locator(".igw") }).filter({ has: m.page.locator(`[data-link-href="${link}"]`) }).first();
      await row.waitFor({ timeout: 20000 });
      await row.evaluate((e) => e.scrollIntoView({ block: "center" }));
      await row.getByRole("button", { name: /^Play Instagram/ }).click();
      await waitFor(async () => (await row.locator("iframe.ready").count()) === 1, { timeout: 25000, message: `the ${name} player` });
      await sleep(2500);
      await row.evaluate((e) => e.scrollIntoView({ block: "center" }));
      await sleep(400);
      await m.page.mouse.move(2, 2);
      await pairClip(m.page, {
        dir, name: `instagram-${name}-${phone ? "phone" : "desktop"}`, tag, region: row, mark: row.locator(".igw"),
        caption: `An Instagram ${name === "reel" ? "reel" : "square post"}${phone ? " on a phone" : ""}: only the media, no header, likes, comment box or link line.`,
      });
      if (tag === "after") {
        assert.equal(await row.locator(".ig.cropped").count(), 1, `the ${name} is cropped`);
        assert.ok(!(await row.innerText()).includes("instagram.com/"), "no raw link line");
      }
    }
    await m.close();
  }
  if (tag === "after") await stitchPairs(dir).catch(() => {});
});
