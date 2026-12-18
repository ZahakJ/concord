// Before/after shots of the clean row and the two cards (MIGRATION-DISCORD
// 2.18): the feed across the seam (archived rows, the link's line, mirrored
// rows, the header and the composer), the sentence behind the time, the old
// name's card, the member's profile card, Use my old picture, search and
// pins, and the header when the copy is paused. Desktop and phone, light and
// dark. SHOTS_OUT copies them out; SHOTS_TAG=before runs the same scene on
// 0.69.22. Synthetic names only.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const SPACE = "1101234567890123456";

async function portrait(page, a, b, letter) {
  return page.evaluate(
    ([a, b, letter]) => {
      const c = document.createElement("canvas");
      c.width = c.height = 96;
      const g = c.getContext("2d");
      const grad = g.createLinearGradient(0, 0, 96, 96);
      grad.addColorStop(0, a);
      grad.addColorStop(1, b);
      g.fillStyle = grad;
      g.fillRect(0, 0, 96, 96);
      g.fillStyle = "rgba(255,255,255,0.92)";
      g.font = "600 46px system-ui, sans-serif";
      g.textAlign = "center";
      g.textBaseline = "middle";
      g.fillText(letter, 48, 52);
      return c.toDataURL("image/webp", 0.7);
    },
    [a, b, letter],
  );
}

test("shots: the clean row and the two cards", async ({ world, waitFor, shot, step }) => {
  const [alice, bridge, bashir] = await world.peers(3, { names: ["Avicenna", "Bridge", "Malik"] });
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const after = tag === "after";
  const notes = [];
  const save = async (a, name, what, { still = false } = {}) => {
    // Off the row, so its hover toolbar is gone; not off a card that the
    // pointer leaving would close.
    if (!still) await a.page.mouse.move(2, 2).catch(() => {});
    await a.page.waitForTimeout(700);
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, `${name}-${tag}.png`) });
      notes.push(`${name}-${tag}.png  ${what}`);
    }
  };

  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 120000, message: "the import" });
  for (const p of [bridge, bashir]) await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 60000, message: "the archive" });
  const chron = await alice.rpc("ChronicleInfo", g.id);
  const generalArc = chron.channels.find((c) => c.name === "general" && c.mapped);
  const general = generalArc.mapped;
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 50);
  const grace = authors.find((a) => a.name === "Grace");

  step("Malik is linked to Grace; Ada stays an old name");
  const cl = await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, grace.index, "");
  await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === cl.claimId), { message: "the request" });
  await alice.rpc("ChronicleLinkConfirm", g.id, bashir.fingerprint, cl.claimId, "post", `CONCORD-LINK ${cl.code}`, "https://discord.com/channels/@me/1/2");

  step("the mirror: Grace's old account and Sara write there");
  const now = () => Math.floor(Date.now() / 1000);
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: general, remote: generalArc.id, mode: "mirror", local: false, since: now() - 3600 }],
  }));
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the policy" });
  const a0 = await alice.open();
  const saraPic = await portrait(a0.page, "#0ea5e9", "#6366f1", "S");
  await a0.close();
  const gracePid = "9a".repeat(16);
  const saraPid = "b2".repeat(16);
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: gracePid, name: "grace_on_discord" }));
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: saraPid, name: "Sara Haddad", avatar: saraPic }));
  await bridge.rpc("E2EPublishPersonaMap", g.id, JSON.stringify({ net: "discord", chronicle: chron.id, seq: 1, complete: true, map: [{ author: grace.index, pid: gracePid }] }));
  await waitFor(async () => (await alice.rpc("MirrorAuthors", g.id))?.proposal, { timeout: 60000, message: "the proposal" });
  await alice.rpc("MirrorAuthorsApply", g.id);
  const said = [
    [gracePid, "grace_on_discord", "Anyone have the answer key for problem set 7? The Grignard one is killing me."],
    [gracePid, "grace_on_discord", "Specifically 7c, where the ketone is next to the ester."],
    [saraPid, "Sara Haddad", "The ketone goes first: it is more electrophilic. Protect it if you want the ester to react instead."],
  ];
  let mid = 1201234567890123000n;
  for (const [pid, name, text] of said) {
    mid += 1n;
    await bridge.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: String(mid), pid, name, t: Date.now() - 100 }), `discord-${mid}`);
    await new Promise((r) => setTimeout(r, 300));
  }
  // Each status must be dated after the one before.
  let at = now();
  const statusAt = () => {
    at = Math.max(at + 1, now());
    return JSON.stringify({ guild: g.id, instance: "0123456789abcdef", at, state: "live", last: at - 12, rooms: { [general]: { state: "live", last: at - 12 } } });
  };
  await bridge.rpc("E2EPublishBridgeStatus", statusAt());
  await waitFor(async () => {
    const ms = await bashir.messages(general);
    return said.every(([, , t]) => ms.some((m) => m.content === t)) && ms.some((m) => m.mirror?.link?.look);
  }, { timeout: 60000, message: "Malik to hold the mirrored rows, Grace's drawn as him" });
  const sid = (await alice.messages(general)).find((m) => m.content === said[2][2])?.id;
  if (sid) await alice.rpc("PinMessage", general, sid);

  const rowOf = (a, text) => a.page.locator(".msg[data-msg-id]", { has: a.page.locator(".body", { hasText: text }) }).last();
  for (const theme of ["light", "dark"]) {
    for (const vp of ["desktop", "phone"]) {
      await bridge.rpc("E2EPublishBridgeStatus", statusAt());
      const a = await bashir.open({ viewport: vp, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      await a.openChannel("general", "Benzene", { readOnly: true });
      await a.waitForMessage(said[2][2]);
      // The seam in view, with the archive above and the mirror below.
      await a.page.locator(".arc-divider").first().scrollIntoViewIfNeeded().catch(() => {});
      await a.page.locator(".feed").evaluate((f) => (f.scrollTop = Math.max(0, f.scrollTop - 120)));
      await save(a, `feed-${vp}-${theme}`, "the feed across the seam: archived rows, the seam, the link's line, mirrored rows, header, composer");

      // The sentence behind the time.
      const t = rowOf(a, said[0][2]).locator(".msg-head .time").first();
      if (vp === "desktop") {
        if (after) await t.click();
        else await t.hover();
        await a.page.waitForTimeout(900);
        await save(a, `sentence-${vp}-${theme}`, "the sentence behind a mirrored row's time");
        if (after) await t.click();
      } else {
        await a.longPress(rowOf(a, said[0][2]).locator(".body"));
        await a.page.waitForTimeout(600);
        await save(a, `sentence-${vp}-${theme}`, "the long-press sheet of a mirrored row; its first line");
        await a.page.keyboard.press("Escape");
        await a.page.mouse.click(5, 5).catch(() => {});
      }

      // The old name's card: Sara, whom only the mirror knows.
      await rowOf(a, said[2][2]).locator(".sender").click();
      await a.page.waitForTimeout(500);
      await save(a, `card-mirror-${vp}-${theme}`, "the card of an old name only the mirror knows");
      await a.page.keyboard.press("Escape");
      await a.page.locator(".arc-card-x, .pc-x").first().click().catch(() => {});

      // The old name's card: Ada, an archived author.
      const ada = a.page.locator(".msg.arc .arc-sender", { hasText: /^Ada$/ }).first();
      await ada.scrollIntoViewIfNeeded();
      await ada.click();
      await a.page.locator(".arc-card").first().waitFor({ timeout: 10000 });
      await a.page.waitForTimeout(400);
      await save(a, `card-archive-${vp}-${theme}`, "the three-line card of an archived name, as a member sees it");
      await a.page.locator(".arc-card-x").first().click().catch(() => {});

      // The member's own profile card from Grace's row.
      await rowOf(a, said[0][2]).locator(".sender").click();
      const sec = a.page.getByTestId("persona-section").first();
      await sec.waitFor({ timeout: 15000 });
      if (after) await sec.getByTestId("persona-open").click();
      await a.page.waitForTimeout(500);
      await save(a, `profile-${vp}-${theme}`, "the member's profile card: Also wrote as (before: Imported as)", { still: true });
      // Use my old picture (before: Use this name and picture).
      await sec.getByTestId(after ? "persona-use-picture" : "persona-use-look").click();
      await a.page.waitForTimeout(1200);
      await save(a, `old-picture-${vp}-${theme}`, "Use my old picture: the profile editor (before: the look sheet)");
      await a.closeModals();

      if (vp === "desktop") {
        // Search: an archived hit and a mirrored one.
        await a.page.locator(".search-box").click();
        await a.page.keyboard.type("ketone");
        await a.page.keyboard.press("Enter");
        await a.page.locator(".search-panel .sp-hit").first().waitFor({ timeout: 30000 });
        await a.page.keyboard.press("Escape").catch(() => {});
        await a.page.locator(".search-box").click();
        await a.page.keyboard.press("Control+a");
        await a.page.keyboard.type("general");
        await a.page.keyboard.press("Enter");
        await a.page.waitForTimeout(1500);
        await save(a, `search-${vp}-${theme}`, "search: archived hits with the full byline");
        await a.page.keyboard.press("Escape");
        await a.page.keyboard.press("Escape");
        await a.page.locator(".search-box").click();
        await a.page.keyboard.press("Control+a");
        await a.page.keyboard.type("ketone");
        await a.page.keyboard.press("Enter");
        await a.page.waitForTimeout(1500);
        await save(a, `search-mirror-${vp}-${theme}`, "search: mirrored hits with the full byline");
        await a.page.keyboard.press("Escape");
        await a.page.keyboard.press("Escape");
        // Pins: the archive's and a mirrored one.
        if (!(await a.page.locator("aside.insp").count())) await a.page.keyboard.press("Control+u");
        await a.page.getByRole("tab", { name: /^Pins/ }).first().click().catch(() => {});
        await a.page.waitForTimeout(800);
        await save(a, `pins-${vp}-${theme}`, "the Pins tab: a mirrored pin and the archive's");
        await a.page.keyboard.press("Control+u").catch(() => {});
      }
      await a.close();
    }
  }

  // ---- pairs: each surface cropped to what changed, at 2x, outlined and
  // stitched Before | After (scripts/e2e/shots-pair.mjs) ----
  const pairs = out ? path.join(out, "pairs") : "";
  const pair = (a, name, caption, region, mark, pad) => pairs && pairClip(a.page, { dir: pairs, name, tag, caption, region, mark, pad });
  if (pairs) {
    for (const theme of ["light", "dark"]) {
      for (const vp of ["desktop", "phone"]) {
        const a = await bashir.open({ viewport: vp, colorScheme: theme, scale: 2 });
        await a.prefs({ theme });
        await a.reload();
        await a.openChannel("general", "Benzene", { readOnly: true });
        await a.waitForMessage(said[2][2]);
        const row = rowOf(a, said[0][2]);
        await a.page.locator(".arc-divider").first().scrollIntoViewIfNeeded().catch(() => {});
        await a.page.mouse.move(2, 2);
        await a.page.waitForTimeout(700);
        await pair(a, `feed-seam-${vp}-${theme}`,
          `The seam and the first mirrored row (${vp}, ${theme}): the head line's time is dotted and nothing else marks it; the seam says when the guild moved; the link draws one line where join lines go.`,
          [a.page.locator(".arc-divider > span").first(), row.locator(".av-btn"), row.locator(".msg-head > *")],
          [row.locator(".msg-head > *"), a.page.locator("[data-testid=link-note] > span")], 20);

        const t = row.locator(".msg-head .time").first();
        if (vp === "desktop") {
          if (after) await t.click();
          else await t.hover();
          await a.page.waitForTimeout(900);
          const shown = [a.page.getByTestId("prov-line"), a.page.locator(".app-tooltip.show")];
          await pair(a, `sentence-${vp}-${theme}`,
            `The sentence behind the time (${vp}, ${theme}): who wrote it, under which old name, who brought it here, and that it was not signed.`,
            [row.locator(".av-btn"), row.locator(".msg-head > *"), ...shown], shown, 20);
          if (after) await t.click();
        } else {
          await a.longPress(row.locator(".body").first());
          await a.page.waitForTimeout(700);
          await pair(a, `sentence-${vp}-${theme}`,
            `The long-press sheet of a mirrored row (${vp}, ${theme}): its first line is the sentence.`,
            a.page.locator(".bs-sheet").last(), a.page.locator(".bs-title").last());
          await a.page.keyboard.press("Escape");
          await a.page.mouse.click(5, 5).catch(() => {});
          await a.page.waitForTimeout(400);
        }

        // No reaction of its own on a brought-over row; Reply stays.
        if (vp === "desktop") {
          await row.locator(".body").first().hover();
          await a.page.waitForTimeout(500);
          const tools = row.locator(".msg-actions");
          await pair(a, `reactions-${vp}-${theme}`,
            `The tools on a mirrored row (${vp}, ${theme}): no reaction of its own, Reply and the menu stay.`,
            [row.locator(".msg-head > *"), tools], tools, 16);
          await a.page.mouse.move(2, 2);
        } else {
          await a.longPress(row.locator(".body").first());
          await a.page.waitForTimeout(700);
          const sheet = a.page.locator(".bs-sheet").last();
          const top = [sheet.locator(".bs-title"), sheet.locator(".as-quick"), sheet.getByRole("menuitem").first(), sheet.locator("button").filter({ hasText: /^Reply$/ })];
          await pair(a, `reactions-${vp}-${theme}`,
            `The long-press sheet of a mirrored row (${vp}, ${theme}): no reaction row; Reply stays.`,
            top, [sheet.locator(".as-quick"), sheet.locator(".bs-title")], 12);
          await a.page.keyboard.press("Escape");
          await a.page.mouse.click(5, 5).catch(() => {});
          await a.page.waitForTimeout(400);
        }

        await row.locator(".sender").click();
        const sec = a.page.getByTestId("persona-section").first();
        await sec.waitFor({ timeout: 15000 });
        if (after) await sec.getByTestId("persona-open").click();
        await a.page.waitForTimeout(600);
        await pair(a, `profile-${vp}-${theme}`,
          `The member's profile card (${vp}, ${theme}): one line, Also wrote as Grace, opened to the link and its controls (before: the Imported as section).`,
          a.page.locator(".pop-wrap").first(), sec);
        await a.close();
      }
    }
  }

  step("the owner pauses the mirror: the header says so");
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "paused", pausedAt: now(), auto: "ask",
    rooms: [{ channel: general, remote: generalArc.id, mode: "mirror", local: false, since: now() - 3600 }],
  }));
  await waitFor(async () => (await bashir.rpc("BridgePolicy", g.id, "discord"))?.state === "paused", { timeout: 60000, message: "the pause" });
  for (const theme of ["light", "dark"]) {
    for (const vp of ["desktop", "phone"]) {
      const a = await bashir.open({ viewport: vp, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      await a.openChannel("general", "Benzene", { readOnly: true });
      await a.waitForMessage(said[2][2]);
      await save(a, `paused-${vp}-${theme}`, "a paused copy: the header's one line (before: the chip)");
      if (pairs) {
        const z = await bashir.open({ viewport: vp, colorScheme: theme, scale: 2 });
        await z.prefs({ theme });
        await z.reload();
        await z.openChannel("general", "Benzene", { readOnly: true });
        await z.waitForMessage(said[2][2]);
        await z.page.mouse.move(2, 2);
        await z.page.waitForTimeout(700);
        // The title and what stands beside or under it, not the whole bar.
        const head = vp === "desktop" ? z.page.locator(".chat-head strong, .chat-head .chan-topic, .chat-head [data-testid=bridge-line], .chat-head .bridge-chip") : z.page.locator(".mtopbar:visible");
        const line = vp === "desktop" ? [z.page.getByTestId("bridge-line"), z.page.locator(".bridge-chip")] : z.page.locator(".mtopbar:visible .mtitle-sub");
        await pair(z, `paused-header-${vp}-${theme}`,
          `The header of a paused copy (${vp}, ${theme}): one plain sentence, Paused by Avicenna, in place of the chip${vp === "phone" ? "; on a phone, under the title, where nothing was said before" : ""}.`,
          head, line, 4);
        await pair(z, `paused-composer-${vp}-${theme}`,
          `The composer of a read-only copy (${vp}, ${theme}): it says where the conversation is.`,
          z.page.locator(".locked-strip").last(), z.page.locator(".locked-strip").last(), 8);
        await z.close();
      }
      await a.close();
    }
  }
  if (out) fs.appendFileSync(path.join(out, "shots.txt"), notes.join("\n") + "\n");
  if (pairs && after) await stitchPairs(pairs);
}, { timeout: 15 * 60 * 1000 });
