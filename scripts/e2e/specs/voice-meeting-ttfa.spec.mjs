// Time to first audio in an instant meeting, for a member who has just joined
// it. A meeting's calls are relay-only (the host's IP stays hidden from
// guests), so this is the path the owner and a friend took when the friend
// joined a meeting and was not heard for most of a minute. Measured from the
// newcomer's click on the room to the first audio decoded on each end.
import { test } from "../harness.mjs";

const TTFA_MS = Number(process.env.TTFA_MS || 4000);
const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();

async function watchFirstAudio(app) {
  await app.page.evaluate(() => {
    window.__firstAudioAt = 0;
    clearInterval(window.__firstAudioPoll);
    window.__firstAudioPoll = setInterval(async () => {
      for (const pc of window.__pcs || []) {
        if (pc.connectionState === "closed") continue;
        (await pc.getStats()).forEach((r) => {
          if (r.type === "inbound-rtp" && r.kind === "audio" && (r.totalSamplesReceived || r.packetsReceived) > 0 && !window.__firstAudioAt) {
            window.__firstAudioAt = Date.now();
            clearInterval(window.__firstAudioPoll);
          }
        });
      }
    }, 10);
  });
}
const firstAudio = (app) => app.page.evaluate(() => window.__firstAudioAt || 0);

test("time to first audio: a member who just joined an instant meeting", async ({ world, assert, step, waitFor }) => {
  assert.ok(world.gateway, "the harness names the rendezvous's gateway");
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "T", members: [alice, bashir] });
  for (const p of [alice, bashir]) {
    p.env.CONCORD_GUEST_BASE = world.gateway;
    p.env.CONCORD_DEV_STAGED_RELAY = "1";
    await p.restart();
  }
  const cfg = await alice.rpc("CallIceServers");
  assert.ok(cfg.relayAvailable, "the meeting has the rendezvous relay to force");

  step("Alice starts a meeting and sits in its call");
  const m = await alice.rpc("StartMeeting");
  const name = m.guild.name;
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  await a.openGuild(name);
  await room(a, "meeting").click();
  await bar(a).waitFor({ timeout: 45000 });

  step("Bashir joins the meeting by its code");
  const tj = Date.now();
  // Both cores restarted moments ago and the host's listeners may still be
  // coming up, so the join is retried the way every harness join is
  // (joinWithRetry): what this spec times is the call, not the first dial.
  await waitFor(
    async () => {
      await bashir.rpc("JoinViaInvite", m.code);
      return true;
    },
    { timeout: 90000, interval: 2000, message: "Bashir to join the meeting by its code" },
  );
  await waitFor(async () => (await bashir.guilds()).some((g) => g.id === m.guild.id), { timeout: 60000, message: "Bashir in the meeting" });
  console.log(`meeting joined in ${Date.now() - tj} ms`);
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await b.openGuild(name);
  await room(b, "meeting").waitFor({ timeout: 30000 });
  await Promise.all([watchFirstAudio(a), watchFirstAudio(b)]);

  step("Bashir joins the call");
  const t0 = Date.now();
  await room(b, "meeting").click();
  await waitFor(async () => (await firstAudio(a)) && (await firstAudio(b)), { timeout: 90000, message: "first audio on both ends" });
  const ms = [(await firstAudio(a)) - t0, (await firstAudio(b)) - t0];
  console.log(`TTFA meeting newcomer (host / newcomer): ${ms[0]} ms / ${ms[1]} ms`);
  for (const x of ms) assert.ok(x < TTFA_MS, `first audio after ${x} ms (limit ${TTFA_MS})`);
}, { timeout: 300000 });
