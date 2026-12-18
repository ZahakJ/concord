// Private rooms have no peeks: a DM call, a group DM call and a meeting.
// PeekVoice refuses each, and a raw "want" from a member's node never reaches
// the other side's page.
import { test } from "../harness.mjs";
import { withPeek, signalsFrom } from "../peekkit.mjs";

test("DMs, group DMs and meetings refuse peeks", async ({ world, assert, step, waitFor, log, sleep }) => {
  const [alice, bashir, carol] = await world.peers(3, { names: ["Alice", "Bashir", "Carol"] });
  await world.guild({ name: "Studio", members: [alice, bashir, carol] });
  const dm = await world.dm(alice, carol);
  for (const q of [bashir, carol]) await alice.rpc("VerifyFingerprint", q.fingerprint);
  const group = await alice.rpc("CreateGroupDM", [bashir.fingerprint, carol.fingerprint]);
  const meeting = (await alice.rpc("StartMeeting")).guild;
  const code = await alice.rpc("InviteCode", meeting.id);
  await waitFor(async () => {
    await carol.rpc("JoinViaInvite", code);
    return true;
  }, { timeout: 90000, interval: 2000, message: "Carol to join the meeting" });
  const roomOf = async (peer, gid) => {
    const g = (await peer.guilds()).find((x) => x.id === gid);
    return g?.channels?.[0]?.id;
  };
  const rooms = {
    dm: dm.channelId,
    group: await waitFor(() => roomOf(carol, group.id), { timeout: 60000, message: "Carol to see the group" }),
    meeting: await waitFor(() => roomOf(carol, meeting.id), { timeout: 60000, message: "Carol to see the meeting" }),
  };
  log(`rooms: ${JSON.stringify(rooms)}`);
  const c = await carol.open({ viewport: "laptop" });
  await withPeek(c);

  for (const [kind, ch] of Object.entries(rooms)) {
    step(`${kind}: Alice is in the call; Carol cannot peek`);
    await alice.rpc("JoinVoice", ch, "", false);
    await sleep(1500);
    let err = null;
    try {
      await carol.rpc("PeekVoice", ch, "");
    } catch (e) {
      err = e;
    }
    assert.ok(err, `PeekVoice of a ${kind} did not refuse`);
    assert.equal(await c.page.evaluate((ch) => window.__concordPeek.canPeek(ch), ch), false, `the page would peek at a ${kind}`);
    const heard = signalsFrom(alice, carol.peerId);
    for (const t of ["want", "answer", "offer", "ice"]) {
      await carol.rpc("RelaySignal", alice.peerId, JSON.stringify({ peek: ch, t, n: `raw-${kind}`, kind: "screen", sdp: "v=0\r\n" }));
    }
    await sleep(3000);
    assert.deepEqual(heard.list(), [], `a peek blob for a ${kind} reached Alice's page`);
    assert.equal(await c.page.locator(".ch-peek-live, .peek-live-btn, .peek-card").count(), 0, `a ${kind} showed a peek mark or card`);
    heard.close();
    await alice.rpc("LeaveVoice", ch, "", "");
  }
});
