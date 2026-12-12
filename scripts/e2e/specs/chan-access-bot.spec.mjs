// Channel access against a real `concord --bot` (on by default; the spec sets CONCORD_CHANNEL_ACCESS=1 explicitly).
// The owner's first use: Workshop's #general keeps bots out, #requests stays
// open. The bot declares itself and is marked on admission with nobody
// clicking anything; once #general keeps bots out it loses the channel, holds
// no key for it, is wrapped into no grant, gets none of its history by sync
// (even after a restart), and still reads and answers in #requests.
import { DatabaseSync } from "node:sqlite";
import { test } from "../harness.mjs";

const FLAG = { CONCORD_CHANNEL_ACCESS: "1" };

test("a concord --bot is kept out of a bots-out channel and keeps working elsewhere", async ({ world, assert, step, waitFor, sleep }) => {
  const peers = await world.peers(2, { names: ["Alice", "Bob"], start: false });
  for (const p of peers) Object.assign(p.env, FLAG);
  await Promise.all(peers.map((p) => p.start()));
  await Promise.all(peers.map((p) => p.unlock()));
  const [alice, bob] = peers;
  const g = await world.guild({ name: "Workshop", members: peers, channels: ["requests"] });
  const general = g.allChannels.find((c) => c.name === "general") || g.allChannels.find((c) => c.name !== "requests" && c.type !== "voice");
  const requests = g.channel("requests");

  step("the bot joins with an invite, as a script would");
  let robo = await world.bot({ name: "Robo", env: FLAG });
  assert.equal((await robo.cmd({ cmd: "name", text: "Robo" })).type, "ok");
  const code = await alice.rpc("InviteCode", g.id);
  await waitFor(async () => (await robo.cmd({ cmd: "join", invite: code })).type === "joined", {
    timeout: 90000,
    interval: 2000,
    message: "Robo to join Workshop",
  });
  const fp = robo.fingerprint;

  step("it is marked as a bot on admission, with nobody marking it");
  await waitFor(
    async () => {
      const m = (await alice.rpc("Members", g.id)).find((x) => x.fingerprint === fp);
      return m?.bot === true && m?.declaresBot === true;
    },
    { timeout: 60000, message: "Robo was not auto-marked as a bot" },
  );
  const before = await alice.send(general.id, "before the rule");
  await robo.waitEvent((e) => e.type === "message" && e.messageId === before.id, { timeout: 60000, message: "Robo to read #general while it is open" });

  step("#general keeps bots out");
  await alice.rpc("SetChannelAccess", g.id, general.id, JSON.stringify({ v: { m: "deny", b: true }, s: { m: "open" } }));
  const listed = async () => {
    const r = await robo.cmd({ cmd: "list" });
    return (r.guilds.find((x) => x.id === g.id)?.channels || []).map((c) => c.id);
  };
  await waitFor(async () => !(await listed()).includes(general.id), { timeout: 60000, message: "#general to leave Robo's list" });
  assert.ok((await listed()).includes(requests), "Robo lost #requests too");
  const refused = await robo.cmd({ cmd: "send", channel: general.id, text: "let me in" });
  assert.equal(refused.type, "error", `a send to #general was not refused: ${JSON.stringify(refused)}`);
  const view = await alice.rpc("ChannelAccess", g.id, general.id, "");
  assert.ok(!(view.allowed || []).includes(fp), "Robo is in #general's allowed set");
  assert.ok((view.allowed || []).includes(bob.fingerprint), "Bob is not in #general's allowed set");

  step("what is said in #general after that never reaches the bot");
  const secret = await alice.send(general.id, "the bot can't see this");
  await bob.waitForMessage(general.id, "the bot can't see this");

  step("#requests still works both ways");
  const ask = await alice.send(requests, "Robo, ping");
  await robo.waitEvent((e) => e.type === "message" && e.messageId === ask.id, { timeout: 60000, message: "Robo to hear #requests" });
  const sent = await robo.cmd({ cmd: "send", channel: requests, text: "pong" });
  assert.equal(sent.type, "sent", JSON.stringify(sent));
  await alice.waitForMessage(requests, (m) => m.content === "pong" && m.sender === fp);

  step("offline, then back: sync brings #requests, never #general");
  await robo.stop();
  const away = await alice.send(requests, "while you were away");
  const secret2 = await alice.send(general.id, "still not for bots");
  robo = await world.bot({ name: "Robo", env: FLAG });
  assert.equal(robo.fingerprint, fp);
  const rows = (sql, ...args) => {
    const db = new DatabaseSync(robo.dbPath, { readOnly: true });
    try {
      return db.prepare(sql).all(...args);
    } finally {
      db.close();
    }
  };
  await waitFor(() => rows(`SELECT 1 FROM messages WHERE id = ?`, away.id).length === 1, {
    timeout: 90000,
    interval: 1000,
    message: "Robo to sync #requests after its restart",
  });
  await sleep(3000); // a sync round that would have carried #general too
  assert.ok(!robo.seen((e) => e.type === "message" && e.channelId === general.id), "Robo got a #general message after restart");
  await robo.stop();

  step("its store: nothing of #general, no key, no grant naming it");
  for (const id of [before.id, secret.id, secret2.id]) {
    assert.equal(rows(`SELECT 1 FROM messages WHERE id = ?`, id).length, 0, `Robo holds #general message ${id}`);
  }
  assert.equal(rows(`SELECT 1 FROM messages WHERE channel_id = ?`, general.id).length, 0, "Robo holds #general rows");
  assert.equal(rows(`SELECT 1 FROM channel_keys WHERE channel_id = ?`, general.id).length, 0, "Robo holds a #general key");
  for (const { grant_json } of rows(`SELECT grant_json FROM channel_grants WHERE channel_id = ?`, general.id)) {
    const gr = JSON.parse(Buffer.from(grant_json).toString());
    assert.ok(!(gr.r || []).includes(fp), "a #general grant wraps the key for Robo");
  }
});
