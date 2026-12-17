// The whole Discord move, as the owner lives it, on a desktop and a phone, in
// dark and light: import an export into a new guild, connect the mirror and
// watch live messages arrive, settle People (one name linked, one request
// declined, the rest unclaimed), pause and resume, end the mirror, read the
// move record, make an invite, and a new member joins with it, claims her
// old name and reads the history the move brought over.
//
// A release-bar walkthrough, not a regression test: every screen is saved,
// numbered, to WALK_OUT (default ~/.local/share/concord-bots/jabir/out/
// walkthrough), and a step that errors is recorded and the walk goes on, so
// one broken screen does not hide the rest. The test fails at the end if any
// step did. Workarounds are listed in WALK_OUT/notes.txt.
//
// Where the suite cannot be real: the wizard's questions to the bridge child
// (DiscordHost*) are answered with page.route, as shots-connect-discord does,
// and Start signs the owner's real policy over RPC. The bridge is a peer
// driven through the e2ehooks methods (internal/bridge/mirror_e2e.go): its
// live status, Discord's authors and the copied messages. Synthetic names.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { test, sleep } from "../harness.mjs";
import { inviteCodeIn } from "../../../frontend/src/lib/invitetext.js";
import { writePeopleExport } from "../fixtures/people-export.mjs";

const OUT = process.env.WALK_OUT || path.join(os.homedir(), ".local/share/concord-bots/jabir/out/walkthrough");
const SPACE = "1090000000000000001"; // the export's server id
const GENERAL = "1100000000000000101"; // the export's #general
const OFFTOPIC = "1100000000000000102"; // a Discord channel the export lacks
const APP = "1101234567890123456";

const NAMES = [
  { name: "Amina", messages: 40, portrait: true },
  { name: "Malikovnikov's Rule", messages: 34, portrait: true },
  { name: "deuterium", messages: 21, portrait: true },
  { name: "quinoline", messages: 18 },
  { name: "Layla H.", messages: 12, portrait: true },
  { name: "Binary", messages: 11, bot: true },
  { name: "Kepler's Third", messages: 9, portrait: true },
  { name: "Noor", messages: 7, portrait: true },
  { name: "Deleted User", messages: 5, deleted: true },
  { name: "Sami", messages: 3, portrait: true },
];

async function clip(page, click) {
  await page.evaluate(() => navigator.clipboard.writeText("")).catch(() => {});
  await click();
  let got = "";
  for (let i = 0; i < 50 && !got; i++) {
    got = await page.evaluate(() => navigator.clipboard.readText()).catch(() => "");
    if (!got) await sleep(100);
  }
  return got;
}

test("walkthrough: the Discord move, import to invite", async ({ world, assert, step, waitFor, log }) => {
  fs.rmSync(OUT, { recursive: true, force: true });
  fs.mkdirSync(OUT, { recursive: true });
  const notes = [];
  const failed = [];
  let n = 0;
  const note = (s) => {
    notes.push(s);
    log(`NOTE: ${s}`);
  };

  // snap: one numbered full-page screenshot.
  const snap = async (app, label) => {
    n++;
    const file = path.join(OUT, `${String(n).padStart(3, "0")}-${label.replace(/[^a-z0-9]+/gi, "-").toLowerCase()}.png`);
    await app.page.mouse.move(2, 2).catch(() => {});
    await app.page.waitForTimeout(500);
    await app.page.screenshot({ path: file, fullPage: true }).catch((e) => note(`screenshot ${label} failed: ${e.message}`));
  };
  // attempt: a step whose failure is recorded, shot, and walked past.
  const attempt = async (label, fn, apps = []) => {
    step(label);
    const t0 = Date.now();
    try {
      await fn();
    } catch (e) {
      const msg = String(e?.message || e).split("\n")[0];
      failed.push(`${label}: ${msg}`);
      note(`FAILED ${label}: ${msg}`);
      for (const a of apps) await snap(a, `FAILED ${label}`);
    }
    const s = Math.round((Date.now() - t0) / 1000);
    if (s > 90) note(`slow: ${label} took ${s}s`);
  };

  const [owner, bridge, bashir, chen, dana] = await world.peers(5, { names: ["Avicenna", "Concord Bridge", "Bashir", "Chen", "Dana"] });
  const dir = path.join(owner.home, "..", "Benzene export");
  fs.mkdirSync(dir, { recursive: true });
  writePeopleExport(dir, NAMES);

  const D = await owner.open({ viewport: "desktop" });
  const P = await owner.open({ viewport: "phone" });
  const owners = [D, P];
  let g = null; // { id, name }

  // Each step's screen on both of the owner's devices, dark then light.
  const theme = async (peer, t) => {
    await peer.patchPrefs({ theme: t });
    await sleep(500);
  };
  const views = async (label, go, apps = owners, peer = owner) => {
    for (const app of apps) {
      const kind = app.isPhone ? "phone" : "desktop";
      try {
        await go(app);
      } catch (e) {
        note(`${label}, ${kind}: could not reach the screen: ${String(e?.message || e).split("\n")[0]}`);
      }
      for (const t of ["dark", "light"]) {
        await theme(peer, t);
        await snap(app, `${label} ${kind} ${t}`);
      }
      await theme(peer, "dark");
    }
  };
  const gear = async (app) => {
    await app.closeModals();
    if (app.isPhone) await app.openGuild("Benzene");
    else await app.openChannel("general", "Benzene");
    await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
    await app.dialog().waitFor();
  };
  const page = async (app, title) => {
    await gear(app);
    const dlg = app.dialog();
    // The hub's rail has a group called People too; on a desktop the page is a
    // button.r-item, on a phone a row with the same words.
    const rail = dlg.locator("button.r-item", { hasText: new RegExp(`^\\s*${title}\\s*$`) }).first();
    if (await rail.isVisible().catch(() => false)) await rail.click();
    else await dlg.getByRole("button", { name: new RegExp(`^${title}\\b(?! history)`) }).first().click();
    await app.page.waitForTimeout(600);
  };
  const general = async (app) => {
    await app.closeModals();
    await app.openChannel("general", "Benzene");
  };
  let mirroring = false;
  let paused = false; // the owner keeps his composer while paused

  // ------------------------------------------------------------ a. import
  await attempt("a. create the guild and import the export", async () => {
    await D.createGuild("Benzene");
    const gs = await owner.rpc("Guilds");
    const made = gs.find((x) => x.name === "Benzene");
    g = { id: made.id, name: "Benzene" };
    await snap(D, "a1 new guild desktop dark");
    const imp = D.page.getByRole("button", { name: /Import from Discord/ }).first();
    if (await imp.waitFor({ timeout: 8000 }).then(() => true, () => false)) {
      await imp.click();
    } else {
      note("a: the setup card's Import from Discord was not on screen; went through Guild settings › Imported history › Import");
      await D.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
      await D.dialog().getByText("Imported history", { exact: true }).first().click();
      await D.dialog().getByRole("button", { name: "Import a chat archive" }).click();
    }
    await D.page.waitForTimeout(600);
    await snap(D, "a2 import pick desktop dark");
    await D.dialog().getByRole("button", { name: "Enter a path" }).click();
    await D.page.locator("#chron-dir").fill(dir);
    await snap(D, "a3 import path desktop dark");
    await D.page.getByRole("button", { name: "Read", exact: true }).click();
    await D.page.getByRole("button", { name: "Choose what to keep" }).waitFor({ timeout: 60000 });
    await snap(D, "a4 import bill desktop dark");
    await D.page.getByRole("button", { name: "Choose what to keep" }).click();
    await D.page.waitForTimeout(400);
    await snap(D, "a5 import policy desktop dark");
    await D.page.getByRole("button", { name: /^Import/ }).last().click();
    // The running state stays on screen a moment however fast the import is.
    await D.page.getByTestId("import-running").waitFor({ timeout: 5000 });
    await snap(D, "a6 import running desktop dark");
    await D.page.getByText(/messages? imported/).first().waitFor({ timeout: 120000 });
    await snap(D, "a7 import done desktop dark");
    await D.closeModals();
  }, [D]);
  assert.ok(g, "no guild: the walk cannot go on");
  await views("a8 imported history", general);

  // The members the move already has: the bridge and two regulars.
  step("the bridge, Bashir and Chen join (over RPC: not the journey)");
  const code = await owner.rpc("InviteCode", g.id);
  for (const p of [bridge, bashir, chen]) {
    await waitFor(async () => (await p.rpc("JoinViaInvite", code), true), { timeout: 90000, interval: 2000, message: `${p.name} to join` });
  }
  await world.settleGuild(g, [owner, bridge, bashir, chen], ["general"]);
  for (const p of [bridge, bashir, chen]) await waitFor(async () => (await p.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: `${p.name} to have the archive` });
  const chron = await owner.rpc("ChronicleInfo", g.id);
  const authors = await owner.rpc("ChronicleAuthors", g.id, "", 50);
  const ix = (name) => authors.find((a) => a.name === name)?.index;
  const generalId = (await owner.rpc("Guilds")).find((x) => x.id === g.id).channels.find((c) => c.name === "general").id;

  // ------------------------------------------------------------ b. connect
  const rooms = [
    { id: GENERAL, name: "general", kind: "text" },
    { id: OFFTOPIC, name: "off-topic", kind: "text" },
    { id: "1100000000000000103", name: "mods", kind: "text", private: true },
  ];
  const probe = {
    name: "Concord Bridge", appId: APP, content: true, servers: [{ id: SPACE, name: "Benzene" }],
    invite: `https://discord.com/oauth2/authorize?client_id=${APP}&permissions=66560&scope=bot`,
  };
  let hosted = true;
  let connectErr = "";
  const fake = async (app) => {
    await app.page.route("**/rpc", async (route) => {
      let body = {};
      try {
        body = JSON.parse(route.request().postData() || "{}");
      } catch {}
      const answers = {
        DiscordHostBegin: { hosted: true, state: "setup", fpr: "ABCD EFGH" },
        DiscordHostCheck: { ok: true, probe, last4: "…x4Qz" },
        DiscordHostServers: { ok: true, probe },
        DiscordHostRooms: { ok: true, rooms },
        DiscordHostStatus: { hosted: true, state: "running", fpr: bridge.fingerprint, hasToken: true, last4: "…x4Qz" },
      };
      if (!hosted || !(body.method in answers || body.method === "DiscordHostConnect")) return route.continue();
      if (body.method === "DiscordHostConnect") {
        // Start: the owner's device signs the real policy for the peer
        // standing in for the bridge child.
        try {
          const input = JSON.parse(body.args[1] || "{}");
          const now = Math.floor(Date.now() / 1000);
          const out = [];
          for (const r of input.rooms || []) {
            let channel = r.channel;
            if (!channel) channel = (await owner.rpc("CreateChannel", g.id, r.name, "", ""))?.id;
            out.push({ channel, remote: r.remote, mode: "mirror", local: false, since: now });
          }
          await owner.rpc("SetBridgePolicy", g.id, JSON.stringify({
            bridge: bridge.fingerprint, net: "discord", space: input.space || SPACE, spaceName: input.spaceName || "Benzene",
            state: "on", auto: input.auto || "ask", rooms: out,
          }));
          const pol = await owner.rpc("BridgePolicy", g.id, "discord");
          return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: { ok: true, fpr: bridge.fingerprint, pol } }) });
        } catch (e) {
          connectErr = String(e?.message || e);
          return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: { ok: false, error: connectErr } }) });
        }
      }
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ result: answers[body.method] }) });
    });
  };
  await fake(D);
  await fake(P);
  note("b: the wizard's bridge-child questions (DiscordHost*) are faked with page.route; Start signs the real policy over RPC for a test peer standing in for the bridge (no real bridge child or Discord fake process in the web e2e harness)");

  await attempt("b. connect the mirror through the wizard", async () => {
    await page(D, "Discord");
    const dlg = D.dialog();
    await dlg.getByText("Mirror your Discord server").waitFor();
    await snap(D, "b1 wizard intro desktop dark");
    await dlg.getByRole("button", { name: "Get started" }).click();
    await dlg.getByText("Make a bot").waitFor();
    await snap(D, "b2 wizard bot desktop dark");
    await dlg.getByLabel("Bot token").fill("MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.not-a-real-token-only-its-shape-xxxxxx");
    await dlg.getByText("Connected as").waitFor();
    await snap(D, "b3 wizard bot checked desktop dark");
    await dlg.getByRole("button", { name: "Continue" }).click();
    await dlg.getByText("Add it to your server").waitFor();
    await snap(D, "b4 wizard server desktop dark");
    await dlg.getByRole("button", { name: "Continue" }).click();
    await dlg.getByText("Choose channels").waitFor();
    await dlg.locator(".chan").first().waitFor();
    await snap(D, "b5 wizard channels desktop dark");
    await dlg.getByRole("button", { name: /^Mirror \d+ channel/ }).click();
    await dlg.getByText("Tell people on Discord").waitFor();
    await dlg.getByText("I've told my members").click();
    await snap(D, "b6 wizard start desktop dark");
    await dlg.getByRole("button", { name: "Start the mirror" }).click();
    await waitFor(async () => (await owner.rpc("BridgePolicy", g.id, "discord"))?.state === "on", { timeout: 60000, message: `the policy (${connectErr})` });
    mirroring = true;
    await D.page.waitForTimeout(1500);
    await snap(D, "b7 after start desktop dark");
  }, [D]);

  const now = () => Math.floor(Date.now() / 1000);
  const policyRooms = async () => (await owner.rpc("BridgePolicy", g.id, "discord"))?.rooms || [];
  const status = async (state = "live") => {
    const rs = {};
    for (const r of await policyRooms()) rs[r.channel] = { state, last: now() - 5 };
    await bridge.rpc("E2EPublishBridgeStatus", JSON.stringify({ guild: g.id, instance: "0123456789abcdef", at: now(), state, last: now() - 5, rooms: rs }));
  };
  await attempt("b. the bridge reports live; Discord writes in #general", async () => {
    await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the bridge to hold the policy" });
    await status("live");
    await views("b8 discord page live", (a) => page(a, "Discord"));
    await general(D);
    await general(P);
    const pids = { amina: "a1".repeat(16), sara: "b2".repeat(16), deut: "c3".repeat(16) };
    await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: pids.amina, name: "amina.k" }));
    await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: pids.sara, name: "Sara Haddad" }));
    await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: pids.deut, name: "deuterium" }));
    const lines = [
      [pids.amina, "amina.k", "Is the new place up yet? I can't find the invite."],
      [pids.sara, "Sara Haddad", "The ketone goes first: it is more electrophilic."],
      [pids.deut, "deuterium", "Protect it if you want the ester to react instead."],
      [pids.sara, "Sara Haddad", "Office hours move to Thursday this week."],
    ];
    for (const [i, [pid, name, said]] of lines.entries()) {
      await bridge.rpc("E2ESendMirrored", generalId, said, JSON.stringify({ net: "discord", mid: `120123456789012300${i}`, pid, name, t: Date.now() - 1000 + i }), `discord-${i}`);
      if (i === 1) await snap(D, "b9 live messages arriving desktop dark");
    }
    await D.waitForMessage(lines[3][2]);
    await P.waitForMessage(lines[3][2]).catch(() => note("b: the phone did not show the newest mirrored line in time"));
    await views("b10 general with live mirror", async () => {});
    // Discord's authors, matched by the mirror: Amina's account wrote the archive's Amina.
    await bridge.rpc("E2EPublishPersonaMap", g.id, JSON.stringify({ net: "discord", chronicle: chron.id, seq: 1, complete: true, map: [{ author: ix("Amina"), pid: pids.amina }, { author: ix("deuterium"), pid: pids.deut }] }));
    await waitFor(async () => (await owner.rpc("MirrorAuthors", g.id))?.proposal, { timeout: 60000, message: "the mirror's proposal" });
  }, owners);

  // ------------------------------------------------------------ c. people
  await attempt("c. People: apply the mirror's author matches", async () => {
    await page(D, "People");
    await snap(D, "c1 migration proposal desktop dark");
    const apply = D.page.getByTestId("apply-mirror-authors");
    await apply.waitFor({ timeout: 20000 });
    await apply.click();
    await waitFor(async () => (await apply.count()) === 0, { timeout: 30000, message: "the proposal applied" });
    await snap(D, "c2 migration applied desktop dark");
  }, [D]);

  await attempt("c. People: link Bashir, decline Chen, leave the rest", async () => {
    const rb = await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, ix("deuterium"), "");
    const rc = await chen.rpc("ChronicleLinkClaim", g.id, chron.id, ix("quinoline"), "");
    note("c: Bashir's and Chen's requests were made over RPC (their side of the claim is walked by Dana in h)");
    await waitFor(async () => {
      const q = (await owner.rpc("ChronicleLinkQueue", g.id)) || [];
      return q.some((x) => x.claimId === rb.claimId) && q.some((x) => x.claimId === rc.claimId);
    }, { timeout: 60000, message: "both requests to reach the owner" });
    await views("c3 people with requests", (a) => page(a, "People"));
    await page(D, "People");
    const sheet = D.page.getByTestId("people-sheet");
    await D.page.getByTestId("people-wait-row").filter({ hasText: "deuterium" }).click();
    await sheet.waitFor();
    await snap(D, "c4 deuterium request sheet desktop dark");
    await sheet.getByTestId("people-link").first().click();
    await waitFor(async () => /is Bashir since/.test(await sheet.getByTestId("people-state").innerText()), { timeout: 30000, message: "deuterium is Bashir's" });
    await snap(D, "c5 deuterium linked desktop dark");
    await sheet.locator("button.back").click();
    await D.page.getByTestId("people-wait-row").filter({ hasText: "quinoline" }).click();
    await sheet.waitFor();
    await snap(D, "c6 quinoline request sheet desktop dark");
    await sheet.getByTestId("people-decline").click();
    await waitFor(async () => {
      const m = ((await chen.rpc("ChronicleLinkMine", g.id)) || []).find((x) => x.claimId === rc.claimId);
      return m && m.state !== "pending";
    }, { timeout: 60000, message: "Chen to hear the decline" });
    await D.page.waitForTimeout(800);
    await snap(D, "c7 quinoline declined desktop dark");
    await sheet.locator("button.back").click().catch(() => {});
    await views("c8 people settled", (a) => page(a, "People"));
  }, [D]);

  // ------------------------------------------------------------ d. pause
  await attempt("d. pause, then resume", async () => {
    await page(D, "Discord");
    const dlg = D.dialog();
    await dlg.getByRole("button", { name: "Pause", exact: true }).click();
    await waitFor(async () => (await owner.rpc("BridgePolicy", g.id, "discord"))?.state === "paused", { timeout: 30000, message: "paused" });
    paused = true;
    await status("paused");
    await D.page.waitForTimeout(1200);
    await views("d1 discord page paused", (a) => (a === D ? Promise.resolve() : page(a, "Discord")));
    // The owner keeps his composer while paused (the core lets the owner post).
    await views("d2 general while paused", async (a) => {
      await a.closeModals();
      await a.openChannel("general", "Benzene");
    });
    await page(D, "Discord");
    await D.dialog().getByRole("button", { name: "Resume", exact: true }).click();
    await waitFor(async () => (await owner.rpc("BridgePolicy", g.id, "discord"))?.state === "on", { timeout: 30000, message: "resumed" });
    paused = false;
    await status("live");
    await D.page.waitForTimeout(1200);
    await views("d3 discord page resumed", (a) => (a === D ? Promise.resolve() : page(a, "Discord")));
  }, owners);

  // ------------------------------------------------------------ e. end
  await attempt("e. end the mirror", async () => {
    await page(D, "Discord");
    const dlg = D.dialog();
    await dlg.getByRole("button", { name: "End the mirror…" }).click();
    await D.page.waitForTimeout(500);
    await snap(D, "e1 end confirm desktop dark");
    await dlg.getByRole("button", { name: "End the mirror", exact: true }).click();
    await waitFor(async () => (await owner.rpc("BridgePolicy", g.id, "discord"))?.state === "off", { timeout: 30000, message: "the end" });
    hosted = false;
    mirroring = false;
    // The stand-in does what a real bridge does when it reads the end
    // (TestEndedBridgeLeavesTheGuild): it leaves the guild, quietly.
    await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.state === "off", { timeout: 60000, message: "the bridge to read the end" });
    await bridge.rpc("E2ELeaveQuietly", g.id);
    await waitFor(async () => !((await owner.rpc("Members", g.id)) || []).some((m) => m.fingerprint === bridge.fingerprint), { timeout: 60000, message: "the owner to stop listing the bridge" }).catch(() => note("e: the owner's guild still lists the bridge after it left"));
    await D.page.waitForTimeout(1500);
    await snap(D, "e2 just ended desktop dark");
    for (const p of [bashir, chen]) await waitFor(async () => (await p.rpc("BridgePolicy", g.id, "discord"))?.state === "off", { timeout: 60000, message: `${p.name} to hold the end` });
    await views("e3 general after the end", general);
  }, [D]);

  // ------------------------------------------------------------ f. record
  await attempt("f. the move record", async () => {
    const r = await owner.rpc("MoveRecord", g.id);
    if (!r?.mirror) note("f: MoveRecord says no mirror");
    await views("f1 move record", async (a) => {
      await page(a, "Discord");
      const rec = a.dialog().locator("[data-move-record]");
      await rec.waitFor({ timeout: 20000 });
      await rec.scrollIntoViewIfNeeded();
    });
  }, owners);

  // ------------------------------------------------------------ g. invite
  let invitation = "";
  await attempt("g. create an invite", async () => {
    await views("g1 invite dialog", async (a) => {
      await a.closeModals();
      if (a.isPhone) {
        await a.openGuild("Benzene");
        await a.page.getByRole("button", { name: "Invite people", exact: true }).first().click();
      } else {
        await a.openChannel("general", "Benzene");
        await a.page.locator("header.chat-head").getByRole("button", { name: "More", exact: true }).click();
        await a.page.getByRole("menuitem", { name: "Invite people" }).click();
      }
      await a.dialog().getByRole("button", { name: "Copy invite" }).waitFor({ state: "visible" });
    });
    invitation = await clip(D.page, () => D.dialog().getByRole("button", { name: "Copy invite" }).click());
    if (!inviteCodeIn(invitation)) throw new Error(`Copy invite gave no code: ${JSON.stringify(invitation)}`);
    await snap(D, "g2 invite copied desktop dark");
    await D.closeModals();
  }, [D]);

  // ------------------------------------------------------------ h. Dana
  const DD = await dana.open({ viewport: "desktop" });
  const DP = await dana.open({ viewport: "phone" });
  await attempt("h. Dana joins with the invite", async () => {
    if (!invitation) invitation = await owner.rpc("InviteCode", g.id);
    await DD.switcherAction("Join with an invite code");
    await DD.page.locator('textarea[placeholder="Paste invite code here…"]').fill(invitation);
    await snap(DD, "h1 dana pastes invitation desktop dark");
    await DD.dialog().getByRole("button", { name: "Join", exact: true }).click();
    await DD.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: "Benzene", exact: true }).first().waitFor({ timeout: 90000 });
    await DD.page.waitForTimeout(1500);
    await snap(DD, "h2 dana joined desktop dark");
    await world.settleGuild(g, [owner, dana], ["general"]);
    await waitFor(async () => (await dana.rpc("ChronicleInfo", g.id))?.id, { timeout: 90000, message: "Dana to have the archive" });
  }, [DD]);

  await attempt("h. Dana reads the history and claims Noor", async () => {
    await views("h3 dana reads general", (a) => a.openChannel("general", "Benzene"), [DD, DP], dana);
    await DD.openChannel("general", "Benzene");
    const noor = DD.page.locator(".arc-sender", { hasText: "Noor" }).first();
    await waitFor(async () => {
      if (await noor.isVisible().catch(() => false)) return true;
      await DD.page.locator(".feed, .messages, [data-feed]").first().hover().catch(() => {});
      await DD.page.mouse.wheel(0, -2000);
      return false;
    }, { timeout: 60000, message: "a row by Noor on screen" });
    await noor.click();
    const card = DD.page.locator(".arc-card").first();
    await card.waitFor();
    await snap(DD, "h4 noor card desktop dark");
    await card.getByTestId("arc-claim").click();
    await DD.page.getByTestId("claim-consent").waitFor();
    await DD.page.waitForTimeout(400);
    await snap(DD, "h5 claim sheet desktop dark");
    await DD.page.getByTestId("claim-ask").click();
    await DD.page.locator("[data-testid=arc-code]").first().waitFor({ timeout: 15000 });
    await snap(DD, "h6 claim code desktop dark");
    // She sends it to the owner from the card, as a direct message.
    const send = DD.page.getByTestId("arc-send").first();
    if (await send.isVisible().catch(() => false)) {
      await send.click();
      // The direct message opens with the code written; she sends it.
      const box = DD.composer();
      await waitFor(async () => /CONCORD-LINK/.test(await box.inputValue().catch(() => "")), { timeout: 20000, message: "the code written in the direct message" });
      await box.focus();
      await DD.page.keyboard.press("Enter");
      await DD.page.waitForTimeout(1500);
      await snap(DD, "h6b code sent by direct message desktop dark");
    } else note("h: no Send to the owner on the code card");
    await DD.closeModals();
  }, [DD]);

  await attempt("h. the owner links Noor to Dana", async () => {
    await waitFor(async () => ((await owner.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.member === dana.fingerprint), { timeout: 60000, message: "Dana's request to reach the owner" });
    await page(D, "People");
    await D.page.getByTestId("people-wait-row").filter({ hasText: "Noor" }).click();
    const sheet = D.page.getByTestId("people-sheet");
    await sheet.waitFor();
    await waitFor(async () => /arrived/.test(await sheet.getByTestId("people-dm-check").innerText().catch(() => "")), { timeout: 30000, message: "the code to show as arrived" }).catch(() => note("h: the owner's sheet did not show Dana's code as arrived"));
    await snap(D, "h7 owner sees dana's request desktop dark");
    await sheet.getByTestId("people-link").first().click();
    await waitFor(async () => /is Dana since/.test(await sheet.getByTestId("people-state").innerText()), { timeout: 30000, message: "Noor is Dana's" });
    await snap(D, "h8 noor linked desktop dark");
    await D.closeModals();
    await waitFor(async () => ((await dana.rpc("ChronicleLinks", g.id)) || []).some((l) => l.member === dana.fingerprint), { timeout: 60000, message: "Dana to hear the link" });
  }, [D]);

  await attempt("h. Dana reads the brought-over history as herself", async () => {
    // Her old rows, scrolled to, not the bottom of the feed: Noor's rows
    // now carry her name, and her card names Noor.
    const toNoorRows = async (a) => {
      await a.closeModals();
      await a.openChannel("general", "Benzene");
      const row = a.page.locator(".arc-sender", { hasText: "Dana" }).first();
      await waitFor(async () => {
        if (await row.isVisible().catch(() => false)) return true;
        await a.page.locator(".feed, .messages, [data-feed]").first().hover().catch(() => {});
        await a.page.mouse.wheel(0, -1500);
        return false;
      }, { timeout: 60000, message: "a row of Noor's drawn as Dana" });
      await row.scrollIntoViewIfNeeded();
    };
    await views("h9 dana general after link", toNoorRows, [DD, DP], dana);
    await toNoorRows(DD);
    await DD.page.locator(".arc-sender", { hasText: "Dana" }).first().click();
    // A row drawn as a member opens that member's own card, which names the
    // old name as hers.
    await DD.page.getByText("Also wrote as").first().waitFor({ timeout: 20000 });
    await snap(DD, "h10 dana's card names noor desktop dark");
  }, [DD, DP]);

  // ------------------------------------------------------------ the end
  const errs = [...owners, DD, DP].flatMap((a) => a.errors.map((e) => `${a.isPhone ? "phone" : "desktop"}: ${e}`));
  if (errs.length) note(`console errors: ${[...new Set(errs)].slice(0, 20).join(" | ")}`);
  fs.writeFileSync(path.join(OUT, "notes.txt"), notes.join("\n") + "\n");
  log(`${n} screenshots in ${OUT}`);
  assert.deepEqual(failed, [], "every step of the walk");
});
