// Bot access, default-deny per guild (docs/BOT-ACCESS.md §10, slice 4),
// against a real `concord --bot` and, when E2E_OLD_BIN names one, a peer on
// the build before this feature. Issuing is off in this release; the spec
// turns it on with CONCORD_BOT_ACCESS=1.
import path from "node:path";
import { DatabaseSync } from "node:sqlite";
import { test } from "../harness.mjs";

const FLAG = { CONCORD_BOT_ACCESS: "1" };

test("a concord --bot: upgrade changes nothing, the suggested rule keeps it working, a withdrawn channel is deleted and comes back", async ({
  world,
  assert,
  step,
  waitFor,
  sleep,
}) => {
  const peers = await world.peers(2, { names: ["Alice", "Bob"], start: false });
  for (const p of peers) Object.assign(p.env, FLAG);
  await Promise.all(peers.map((p) => p.start()));
  await Promise.all(peers.map((p) => p.unlock()));
  const [alice, bob] = peers;
  const g = await world.guild({ name: "Workshop", members: peers, channels: ["requests"] });
  const general = g.allChannels.find((c) => c.name === "general");
  const requests = g.channel("requests");

  step("the bot joins and is marked; with no rule it reads every open channel");
  let robo = await world.bot({ name: "Robo", env: FLAG });
  const code = await alice.rpc("InviteCode", g.id);
  await waitFor(async () => (await robo.cmd({ cmd: "join", invite: code })).type === "joined", {
    timeout: 90000,
    interval: 2000,
    message: "Robo to join",
  });
  const fp = robo.fingerprint;
  await waitFor(async () => (await alice.rpc("Members", g.id)).find((x) => x.fingerprint === fp)?.bot === true, {
    timeout: 60000,
    message: "Robo marked",
  });
  const hello = await alice.send(general.id, "before any rule");
  await robo.waitEvent((e) => e.type === "message" && e.messageId === hello.id, { timeout: 60000, message: "Robo to read #general with no rule" });
  assert.equal((await alice.rpc("BotAccess", g.id)).on, false, "a rule is on that nobody signed");

  step("it posts in #requests; the suggested rule keeps it there");
  const posted = await robo.cmd({ cmd: "send", channel: requests, text: "ready" });
  assert.equal(posted.type, "sent", JSON.stringify(posted));
  await alice.waitForMessage(requests, "ready");
  let v = await alice.rpc("BotAccess", g.id);
  const line = (v.suggested?.bots || []).find((b) => b.bot === fp);
  assert.ok(line && line.ch.some((c) => c.id === requests) && !line.ch.some((c) => c.id === general.id), `suggested ${JSON.stringify(v.suggested)}`);
  await alice.rpc("SetBotAccess", g.id, JSON.stringify(v.suggested), v.version, false);
  await waitFor(async () => (await bob.rpc("ChannelAccess", g.id, general.id, "")).sealed === true, { message: "Bob to fold the rule" });

  step("#general is sealed from it; #requests still works both ways");
  const secret = await alice.send(general.id, "not for the bot");
  await bob.waitForMessage(general.id, "not for the bot");
  const ask = await alice.send(requests, "Robo, ping");
  await robo.waitEvent((e) => e.type === "message" && e.messageId === ask.id, { timeout: 60000, message: "Robo to hear #requests" });
  assert.ok(!robo.seen((e) => e.type === "message" && e.messageId === secret.id), "Robo heard #general under the rule");
  const refused = await robo.cmd({ cmd: "send", channel: general.id, text: "let me in" });
  assert.equal(refused.type, "error", "a send to #general was not refused");

  const rows = (sql, ...args) => {
    const db = new DatabaseSync(robo.dbPath, { readOnly: true });
    try {
      return db.prepare(sql).all(...args);
    } finally {
      db.close();
    }
  };

  step("withdrawn: #requests stops, and the bot's copy is deleted");
  v = await alice.rpc("BotAccess", g.id);
  await alice.rpc("SetBotAccess", g.id, JSON.stringify({ deny: true }), v.version, false);
  await waitFor(() => rows(`SELECT 1 FROM messages WHERE channel_id = ?`, requests).length === 0, {
    timeout: 60000,
    interval: 1000,
    message: "Robo to delete #requests",
  });
  const gone = await alice.send(requests, "while it may not read here");
  await bob.waitForMessage(requests, "while it may not read here");

  step("granted again with its history: sync brings #requests back");
  v = await alice.rpc("BotAccess", g.id);
  await alice.rpc("SetBotAccess", g.id, JSON.stringify({ deny: true, bots: [{ bot: fp, ch: [{ id: requests }] }] }), v.version, false);
  await robo.stop();
  robo = await world.bot({ name: "Robo", env: FLAG });
  await waitFor(() => rows(`SELECT 1 FROM messages WHERE id = ?`, ask.id).length === 1 && rows(`SELECT 1 FROM messages WHERE id = ?`, gone.id).length === 1, {
    timeout: 90000,
    interval: 1000,
    message: "Robo to sync #requests back",
  });
  await sleep(2000);
  assert.equal(rows(`SELECT 1 FROM messages WHERE id = ?`, secret.id).length, 0, "Robo holds the sealed #general message");
  await robo.stop();
});

test("an older build in a guild with the rule: its posts arrive marked, it reads nothing sealed, nobody loses a message", async ({
  world,
  assert,
  step,
  waitFor,
  sleep,
  log,
}) => {
  const old = process.env.E2E_OLD_BIN;
  if (!old) {
    log("E2E_OLD_BIN not set: skipped (point it at a concord-web built before bot access)");
    return;
  }
  const peers = await world.peers(3, { names: ["Alice", "Bob", "Robo"], start: false });
  const [bashir] = await world.peers(1, { names: ["Bashir"], start: false });
  for (const p of peers) Object.assign(p.env, FLAG);
  bashir.bin = path.resolve(old);
  await Promise.all([...peers, bashir].map((p) => p.start()));
  await Promise.all([...peers, bashir].map((p) => p.unlock()));
  const [alice, bob, robo] = peers;
  const g = await world.guild({ name: "Mixed", members: [alice, bob, robo, bashir] });
  const general = g.allChannels.find((c) => c.name === "general");
  await alice.rpc("MarkBot", g.id, robo.fingerprint, true);
  await waitFor(async () => (await bob.rpc("Members", g.id)).find((m) => m.fingerprint === robo.fingerprint)?.bot === true, { message: "mark" });

  step("the owner is told about the old build, and signs anyway");
  let v = await alice.rpc("BotAccess", g.id);
  await waitFor(async () => (v = await alice.rpc("BotAccess", g.id)).oldBuilds.includes(bashir.fingerprint), {
    timeout: 30000,
    message: "Bashir counted as an old build",
  });
  let err = "";
  try {
    await alice.rpc("SetBotAccess", g.id, JSON.stringify({ deny: true }), v.version, false);
  } catch (e) {
    err = String(e);
  }
  assert.match(err, /older|cannot read|last seen/i, "signed without the override while a member is on an old build");
  await alice.rpc("SetBotAccess", g.id, JSON.stringify({ deny: true }), v.version, true);
  await waitFor(async () => (await bob.rpc("ChannelAccess", g.id, general.id, "")).sealed === true, { message: "Bob to fold the rule" });

  step("the old build's post reaches everyone, marked unprotected");
  await bashir.send(general.id, "from the old build");
  await alice.waitForMessage(general.id, "from the old build");
  await bob.waitForMessage(general.id, "from the old build");
  const mine = (await bob.messages(general.id)).find((m) => m.content === "from the old build");
  assert.equal(mine?.unprotected, true, "the old build's post is not marked");

  step("updated members read each other; the old build reads nothing sealed");
  await alice.send(general.id, "sealed from Alice");
  await bob.waitForMessage(general.id, "sealed from Alice");
  await bob.send(general.id, "sealed from Bob");
  await alice.waitForMessage(general.id, "sealed from Bob");
  await sleep(3000);
  const bs = (await bashir.messages(general.id)).map((m) => m.content);
  assert.ok(!bs.includes("sealed from Alice") && !bs.includes("sealed from Bob"), "the old build read a sealed message");
  const rs = (await robo.messages(general.id)).map((m) => m.content);
  assert.ok(!rs.includes("sealed from Alice"), "the bot read a sealed message");
});
