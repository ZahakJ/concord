// A voice signal comes only from somebody in the room. Alice sits alone in a
// guild voice room, locked or not. Bashir is a member of the guild but never
// joins the room, never knocks and never announces himself: his node relays a
// raw WebRTC offer straight to Alice's (RelaySignal). Alice's page must not
// answer it, make a connection for it, or send him her microphone.
import { test } from "../harness.mjs";

const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
const bar = (app) => app.page.locator(".voice-bar, .voice-line");

// Node-side SSE reader on Bashir's core: collects voice-signal events.
function listen(peer, onSignal) {
  const ac = new AbortController();
  (async () => {
    const r = await fetch(`${peer.url}/events`, { headers: { Authorization: `Bearer ${peer.token}` }, signal: ac.signal });
    const rd = r.body.getReader();
    const dec = new TextDecoder();
    let buf = "";
    for (;;) {
      const { value, done } = await rd.read();
      if (done) return;
      buf += dec.decode(value, { stream: true });
      let i;
      while ((i = buf.indexOf("\n\n")) >= 0) {
        const block = buf.slice(0, i);
        buf = buf.slice(i + 2);
        const ev = /^event: (.*)$/m.exec(block)?.[1];
        const data = block.split("\n").filter((l) => l.startsWith("data: ")).map((l) => l.slice(6)).join("\n");
        if (ev === "voice-signal") {
          try {
            onSignal(JSON.parse(data));
          } catch {}
        }
      }
    }
  })().catch(() => {});
  return () => ac.abort();
}

async function walkIn({ world, assert, step, log, waitFor, sleep }, locked) {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop" });

  step(locked ? "Alice joins Lounge alone and locks it" : "Alice joins Lounge alone");
  await a.openGuild("Studio");
  await room(a, "Lounge").click();
  await bar(a).waitFor({ timeout: 45000 });
  const NOLOCK = !locked;
  // The call opens in the floating window; the lock is on the full call view.
  if (NOLOCK) log("variant: room left unlocked");
  else if (!(await a.page.getByRole("button", { name: "Lock call" }).count())) {
    await a.page.getByRole("button", { name: /^Return/ }).first().click();
  }
  if (!NOLOCK) {
    await a.page.getByRole("button", { name: "Lock call" }).first().click();
    await a.page.getByRole("button", { name: "Unlock call" }).first().waitFor({ timeout: 10000 });
  }
  const pcsBefore = await a.page.evaluate(() => (window.__pcs || []).length);
  log(`Alice locked the room; her page holds ${pcsBefore} pc(s)`);

  const guilds = await bashir.rpc("Guilds");
  const ch = guilds.flatMap((g) => g.channels || []).find((c) => c.name === "Lounge");
  assert.ok(ch, "Bashir sees Lounge");

  step("Bashir (not admitted, no presence) relays a raw offer to Alice's peer");
  const got = [];
  const stop = listen(bashir, (v) => {
    if (v.from === alice.peerId) got.push(v.data);
  });
  await sleep(1000);
  const offer = await b.page.evaluate(async () => {
    const pc = new RTCPeerConnection();
    window.__evil = pc;
    pc.addTransceiver("audio", { direction: "recvonly" });
    await pc.setLocalDescription(await pc.createOffer());
    await new Promise((res) => {
      if (pc.iceGatheringState === "complete") return res();
      pc.onicegatheringstatechange = () => pc.iceGatheringState === "complete" && res();
      setTimeout(res, 5000);
    });
    return pc.localDescription.sdp;
  });
  await bashir.rpc("RelaySignal", alice.peerId, JSON.stringify({ channelId: ch.id, s: "walkin-1", description: { type: "offer", sdp: offer } }));

  let answered = false;
  try {
    await waitFor(() => got.some((d) => JSON.parse(d).description?.type === "answer"), { timeout: 20000, message: "an answer from Alice" });
    answered = true;
  } catch {}
  log(`Alice's page answered the walk-in's offer: ${answered}`);

  let connected = false, bytes = 0;
  if (answered) {
    // Feed the answer and any trickled candidates to Bashir's pc, keep feeding new ones.
    let fed = 0;
    const feed = async () => {
      for (; fed < got.length; fed++) {
        const m = JSON.parse(got[fed]);
        await b.page.evaluate(async (m) => {
          const pc = window.__evil;
          if (m.description) await pc.setRemoteDescription(m.description);
          else if (m.candidate) await pc.addIceCandidate(m.candidate).catch(() => {});
        }, m);
      }
    };
    try {
      await waitFor(async () => {
        await feed();
        const s = await b.page.evaluate(async () => {
          const pc = window.__evil;
          let bytes = 0;
          (await pc.getStats()).forEach((r) => r.type === "inbound-rtp" && r.kind === "audio" && (bytes += r.bytesReceived || 0));
          return { state: pc.connectionState, bytes };
        });
        connected = s.state === "connected";
        bytes = s.bytes;
        return connected && bytes > 2000;
      }, { timeout: 30000, message: "audio from Alice to the walk-in" });
    } catch {}
  }
  stop();
  const aState = await a.page.evaluate(() => (window.__pcs || []).map((pc) => {
    const senders = pc.getSenders().filter((s) => s.track && s.track.kind === "audio" && s.track.readyState === "live").length;
    return { state: pc.connectionState, liveMicSenders: senders };
  }));
  log(`walk-in pc: connected=${connected}, audio bytes from Alice=${bytes}`);
  log(`Alice's pcs: ${JSON.stringify(aState)}`);
  assert.ok(!answered, "Alice's page answered an offer from somebody not in the room");
  assert.equal(aState.length, 0, "Alice's page made a peer connection for somebody not in the room");
  assert.ok(!(connected || bytes > 0), `Alice's microphone reached somebody not in the room (${bytes} bytes)`);
}

test("a member outside a locked room cannot offer their way in", (t) => walkIn(t, true));
test("a member outside an open room cannot listen in unseen", (t) => walkIn(t, false));
