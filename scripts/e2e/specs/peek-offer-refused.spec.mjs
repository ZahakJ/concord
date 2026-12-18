// Only a member of the room ever offers on a peek, and only to somebody who
// asked. Carol announces a peek at Lounge, where Alice (sharing her screen)
// and Bashir are talking, and then her node relays straight to Alice:
//   (a) a mesh offer, with an audio section, as if she were in the room;
//   (b) a peek blob of type "offer", with an audio section;
//   (c) after asking properly, a peek answer with an added m=audio sendrecv.
// Alice must answer none of it, make no connection with an audio sender for
// it, and send her microphone to nobody but Bashir. Open room and locked.
import { test } from "../harness.mjs";
import { withPeek, joinRoom, channelId, pcReport, signalsFrom, sdpWithAudio } from "../peekkit.mjs";

async function refused({ world, assert, step, waitFor, log, sleep }, locked) {
  const [alice, bashir, carol] = await world.peers(3, { names: ["Alice", "Bashir", "Carol"] });
  await world.guild({ name: "Studio", members: [alice, bashir, carol], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  const c = await carol.open({ viewport: "laptop" });
  await withPeek(a);
  await withPeek(b);
  const lounge = await channelId(carol, "Lounge");

  step(`Alice and Bashir in Lounge, Alice sharing${locked ? ", the room locked" : ""}`);
  await joinRoom(a, "Studio", "Lounge");
  await joinRoom(b, "Studio", "Lounge");
  await a.waitForMedia("audio");
  await a.page.getByRole("button", { name: "Share screen" }).first().click();
  await b.waitForMedia("video");
  if (locked) {
    if (!(await a.page.getByRole("button", { name: "Lock call" }).count())) {
      await a.page.getByRole("button", { name: /^Return/ }).first().click();
    }
    await a.page.getByRole("button", { name: "Lock call" }).first().click();
    await a.page.getByRole("button", { name: "Unlock call" }).first().waitFor({ timeout: 10000 });
  }
  // Past the door's settling time, so a refusal is not just "too early".
  await sleep(4500);
  const before = await pcReport(a);
  const micLinks = (r) => r.filter((p) => p.state !== "closed" && p.audioSenders > 0).length;
  assert.equal(micLinks(before), 1, "before: one connection with a microphone (Bashir's)");

  step("Carol's node announces a peek and relays the three blobs straight to Alice");
  const heard = signalsFrom(carol, alice.peerId);
  await carol.rpc("PeekVoice", lounge, "");
  const renew = setInterval(() => carol.rpc("PeekVoice", lounge, "").catch(() => {}), 2000);
  try {
    await sleep(1500);
    const offerSdp = await sdpWithAudio(c);
    // (a)
    await carol.rpc("RelaySignal", alice.peerId, JSON.stringify({ channelId: lounge, s: "evil-a", description: { type: "offer", sdp: offerSdp } }));
    // (b)
    await carol.rpc("RelaySignal", alice.peerId, JSON.stringify({ peek: lounge, t: "offer", n: "evil-b", sdp: offerSdp }));
    // (c) ask properly, then answer with sound added.
    await carol.rpc("RelaySignal", alice.peerId, JSON.stringify({ peek: lounge, t: "want", n: "evil-c", kind: "screen", tier: "thumb" }));
    let offer = null;
    try {
      offer = await waitFor(() => heard.list().find((m) => m.t === "offer" && m.n === "evil-c"), { timeout: locked ? 6000 : 20000, message: "Alice's peek offer" });
    } catch {}
    if (locked) {
      assert.equal(offer, null, "a locked room offered a peek");
      await waitFor(() => heard.list().find((m) => m.t === "deny" && m.n === "evil-c"), { timeout: 10000, message: "a deny from the locked room" });
      assert.equal(heard.list().find((m) => m.t === "deny")?.why, "locked", "the deny says locked");
    } else {
      assert.ok(offer, "an open room offers a peek to a watcher who asked");
      assert.equal(offer.kind, "peek");
      assert.ok(!/\nm=audio/.test(offer.sdp), "Alice's peek offer has an audio section");
      const answer = await c.page.evaluate(async (sdp) => {
        const pc = new RTCPeerConnection();
        await pc.setRemoteDescription({ type: "offer", sdp });
        const ans = await pc.createAnswer();
        pc.close();
        return ans.sdp + "m=audio 9 UDP/TLS/RTP/SAVPF 111\r\nc=IN IP4 0.0.0.0\r\na=mid:9\r\na=sendrecv\r\na=rtpmap:111 opus/48000/2\r\n";
      }, offer.sdp);
      await carol.rpc("RelaySignal", alice.peerId, JSON.stringify({ peek: lounge, t: "answer", n: "evil-c", sdp: answer }));
    }
    await sleep(6000);
  } finally {
    clearInterval(renew);
  }

  const after = await pcReport(a);
  const got = heard.list();
  heard.close();
  log(`what reached Carol from Alice: ${JSON.stringify(got.map((m) => ({ kind: m.kind, t: m.t, n: m.n, type: m.description?.type })))}`);
  log(`Alice's pcs after: ${JSON.stringify(after)}`);
  assert.ok(!got.some((m) => m.description?.type === "answer"), "Alice answered the mesh offer");
  assert.ok(!got.some((m) => m.kind !== "peek"), "a mesh signal from Alice reached Carol");
  assert.ok(!got.some((m) => m.n === "evil-a" || m.n === "evil-b"), "Alice answered an offer from a watcher");
  assert.equal(micLinks(after), 1, "after: still one connection with a microphone");
  assert.ok(!after.some((p) => p.state !== "closed" && p.audioSenders > 0 && p.peek), "a peek connection with an audio sender");
  const toOthers = after.filter((p) => p.audioSenders === 0 || p.peek).reduce((n, p) => n + p.outAudio, 0);
  assert.equal(toOthers, 0, "audio sent outside the mesh to Bashir");
  assert.ok(!after.some((p) => p.peek && p.state === "connected"), "the tampered peek connected");
}

test("a watcher's offers and doctored answer are refused in an open room", (t) => refused(t, false));
test("a watcher's offers are refused in a locked room", (t) => refused(t, true));
